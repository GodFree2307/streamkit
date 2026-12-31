package counters

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/bot"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/chat"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
)

const (
	defaultTickInterval   = 1 * time.Second
	defaultStreamPollSpan = 30 * time.Second
	maxBodyBytes          = 16384
)

type Options struct {
	DataDir          string
	OverlayHTML      []byte
	DockHTML         []byte
	ThemeExists      func(string) bool
	Chat             ChatSender
	OBS              OBSSwitcher
	Stream           StreamProvider
	BroadcasterLogin func() string
	TickInterval     time.Duration
	DisableAutoTick  bool
	Now              func() time.Time
}

type Service struct {
	ctx   context.Context
	store *Store
	audio *AudioStore
	bus   *events.Bus
	opts  Options

	mu              sync.Mutex
	streamLive      bool
	streamStartedAt time.Time
	lastStreamCheck time.Time
	pendingZeros    []Counter
}

func Register(ctx context.Context, mux *http.ServeMux, db *sql.DB, bus *events.Bus, opts Options) *Service {
	svc := NewService(ctx, db, bus, opts)
	svc.RegisterRoutes(mux)
	svc.Start()
	return svc
}

func NewService(ctx context.Context, db *sql.DB, bus *events.Bus, opts Options) *Service {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.TickInterval <= 0 {
		opts.TickInterval = defaultTickInterval
	}
	audioDir := ""
	if opts.DataDir != "" {
		audioDir = filepath.Join(opts.DataDir, "media", "counters")
	}
	store := NewStore(db, opts.Now)
	_ = store.EnsureSeeded(ctx, opts.ThemeExists)

	svc := &Service{
		ctx:   ctx,
		store: store,
		audio: NewAudioStore(audioDir),
		bus:   bus,
		opts:  opts,
	}
	if opts.Stream != nil {
		live, started := opts.Stream.StreamStatus(ctx)
		svc.streamLive = live
		svc.streamStartedAt = started
		svc.lastStreamCheck = opts.Now().UTC()
	}
	svc.reconcileTimers(ctx, true)
	return svc
}

func (s *Service) Store() *Store { return s.store }

func (s *Service) Start() {
	if s.bus != nil {
		ch, unsub := s.bus.Subscribe()
		go s.busLoop(s.ctx, ch, unsub)
	}
	// Fire any zero-actions detected during startup reconciliation outside constructor.
	s.flushPendingZeros()
	if !s.opts.DisableAutoTick {
		go s.tickLoop(s.ctx)
	}
}

func (s *Service) ResetTheme(ctx context.Context, slug string) error {
	if err := s.store.ResetTheme(ctx, slug); err != nil {
		return err
	}
	list, err := s.store.ListCounters(ctx)
	if err != nil {
		return err
	}
	for _, c := range list {
		if c.Theme == ThemeBadge {
			s.publishUpdated(ctx, c)
		}
	}
	return nil
}

func (s *Service) getLiveState() (bool, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streamLive, s.streamStartedAt
}

func (s *Service) setLiveState(ctx context.Context, live bool, startedAt time.Time) {
	s.mu.Lock()
	changed := s.streamLive != live
	s.streamLive = live
	if live {
		if !startedAt.IsZero() {
			s.streamStartedAt = startedAt
		} else if s.streamStartedAt.IsZero() {
			s.streamStartedAt = s.opts.Now().UTC()
		}
	} else {
		s.streamStartedAt = time.Time{}
	}
	s.lastStreamCheck = s.opts.Now().UTC()
	s.mu.Unlock()

	if changed {
		s.applyLiveTransition(ctx, live)
	}
}

func (s *Service) maybeRefreshLive(ctx context.Context) {
	if s.opts.Stream == nil {
		return
	}
	now := s.opts.Now().UTC()
	s.mu.Lock()
	due := s.lastStreamCheck.IsZero() || now.Sub(s.lastStreamCheck) >= defaultStreamPollSpan
	s.mu.Unlock()
	if !due {
		return
	}
	live, started := s.opts.Stream.StreamStatus(ctx)
	s.setLiveState(ctx, live, started)
}

func (s *Service) applyLiveTransition(ctx context.Context, live bool) {
	now := s.opts.Now().UTC()
	counters, err := s.store.ListCounters(ctx)
	if err != nil {
		return
	}
	for _, c := range counters {
		if !IsTimerKind(c.Kind) || !c.OnlyWhenLive || c.TimerState != StateRunning {
			continue
		}
		changed := false
		if !live {
			// Freeze timestamp anchors while preserving running state.
			if IsCountdownKind(c.Kind) && c.TimerTargetAt != "" {
				rem := round6(s.computeRemaining(c, now, true))
				if rem <= 0 {
					s.finishAtZero(ctx, c, now, false)
					continue
				}
				c.RemainingSeconds = rem
				c.TimerTargetAt = ""
				changed = true
			} else if c.Kind == KindStopwatch && c.TimerStartedAt != "" {
				c.ElapsedSeconds = round6(s.computeElapsed(c, now, true))
				c.TimerStartedAt = ""
				changed = true
			}
		} else {
			// Resume timestamp anchors from preserved remaining/elapsed values.
			if IsCountdownKind(c.Kind) && c.TimerTargetAt == "" && c.RemainingSeconds > 0 {
				c.TimerTargetAt = now.Add(secondsDuration(c.RemainingSeconds)).Format(time.RFC3339Nano)
				changed = true
			} else if c.Kind == KindStopwatch && c.TimerStartedAt == "" {
				c.TimerStartedAt = now.Format(time.RFC3339Nano)
				changed = true
			}
		}
		if changed {
			if saved, err := s.store.SaveCounter(ctx, c); err == nil {
				s.publishUpdated(ctx, saved)
			}
		}
	}
}

func secondsDuration(sec float64) time.Duration {
	if !isFinite(sec) || sec <= 0 {
		return 0
	}
	return time.Duration(sec * float64(time.Second))
}

func (s *Service) computeRemaining(c Counter, now time.Time, live bool) float64 {
	if c.TimerState == StateRunning && (!c.OnlyWhenLive || live) && c.TimerTargetAt != "" {
		if target, err := time.Parse(time.RFC3339Nano, c.TimerTargetAt); err == nil {
			rem := target.Sub(now).Seconds()
			if rem < 0 {
				return 0
			}
			return rem
		}
	}
	if c.RemainingSeconds < 0 {
		return 0
	}
	return c.RemainingSeconds
}

func (s *Service) computeElapsed(c Counter, now time.Time, live bool) float64 {
	if c.TimerState == StateRunning && (!c.OnlyWhenLive || live) && c.TimerStartedAt != "" {
		if started, err := time.Parse(time.RFC3339Nano, c.TimerStartedAt); err == nil {
			add := now.Sub(started).Seconds()
			if add > 0 {
				return c.ElapsedSeconds + add
			}
		}
	}
	if c.ElapsedSeconds < 0 {
		return 0
	}
	return c.ElapsedSeconds
}

func (s *Service) buildSnapshot(c Counter, bindings []Binding) CounterSnapshot {
	now := s.opts.Now().UTC()
	live, startedAt := s.getLiveState()
	if bindings == nil {
		bindings = []Binding{}
	}
	var (
		effective float64
		display   string
		status    string
		running   bool
	)
	switch c.Kind {
	case KindNumber:
		effective = c.CurrentValue
		display = c.Prefix + FormatNumber(effective) + c.Suffix
		status = "Счётчик"
	case KindUptime:
		if live && !startedAt.IsZero() {
			effective = math.Max(0, now.Sub(startedAt).Seconds())
			display = c.Prefix + FormatDuration(effective) + c.Suffix
			status = "В эфире"
			running = true
		} else {
			display = c.Prefix + "офлайн" + c.Suffix
			status = "Офлайн"
		}
	case KindStopwatch:
		effective = s.computeElapsed(c, now, live)
		display = c.Prefix + FormatDuration(effective) + c.Suffix
		if c.TimerState == StateRunning {
			if c.OnlyWhenLive && !live {
				status = "Ждёт эфира"
			} else {
				status = "Идёт"
				running = true
			}
		} else {
			status = "На паузе"
		}
	case KindCountdown, KindSubathon:
		effective = s.computeRemaining(c, now, live)
		if c.TimerState == StateFinished && c.ZeroText != "" {
			display = c.ZeroText
			status = "Завершён"
		} else {
			display = c.Prefix + FormatDuration(effective) + c.Suffix
			switch c.TimerState {
			case StateRunning:
				if c.OnlyWhenLive && !live {
					status = "Ждёт эфира"
				} else {
					status = "Идёт"
					running = true
				}
			case StateFinished:
				status = "Завершён"
			default:
				status = "На паузе"
			}
		}
	}
	return CounterSnapshot{
		Counter:        c,
		EffectiveValue: round6(effective),
		DisplayValue:   display,
		StatusLabel:    status,
		Running:        running,
		Live:           live,
		ZeroSoundURL:   SoundURLFor(c.ZeroSound),
		OverlayURL:     "/overlay/counter/" + c.ID,
		Bindings:       bindings,
	}
}

func (s *Service) publishUpdated(ctx context.Context, c Counter) {
	if s.bus == nil {
		return
	}
	bindings, _ := s.store.ListBindings(ctx, c.ID)
	snap := s.buildSnapshot(c, bindings)
	if data, err := json.Marshal(snap); err == nil {
		s.bus.Publish(events.Event{Topic: "counter.updated", Data: string(data)})
	}
}

func (s *Service) publishDeleted(id string) {
	if s.bus == nil {
		return
	}
	if data, err := json.Marshal(map[string]string{"id": id}); err == nil {
		s.bus.Publish(events.Event{Topic: "counter.deleted", Data: string(data)})
	}
}

func (s *Service) executeZeroActions(ctx context.Context, c Counter, test bool) {
	now := s.opts.Now().UTC().Format(time.RFC3339)
	if s.bus != nil {
		ze := ZeroEvent{
			CounterID:    c.ID,
			Name:         c.Name,
			Kind:         c.Kind,
			ZeroSound:    c.ZeroSound,
			ZeroSoundURL: SoundURLFor(c.ZeroSound),
			ZeroText:     c.ZeroText,
			Test:         test,
			FiredAt:      now,
		}
		if data, err := json.Marshal(ze); err == nil {
			s.bus.Publish(events.Event{Topic: "counter.zero", Data: string(data)})
		}
	}
	// Run external integrations lock-free.
	if s.opts.Chat != nil && strings.TrimSpace(c.ZeroChatMessage) != "" {
		msg := bot.ExpandTemplate(c.ZeroChatMessage, map[string]string{
			"name": c.Name,
			"id":   c.ID,
		})
		s.opts.Chat.SendMessage(msg)
	}
	if s.opts.OBS != nil && strings.TrimSpace(c.ZeroOBSScene) != "" {
		go func(scene string) {
			obsCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
			defer cancel()
			_ = s.opts.OBS.SwitchScene(obsCtx, scene)
		}(c.ZeroOBSScene)
	}
}

func (s *Service) flushPendingZeros() {
	s.mu.Lock()
	pending := s.pendingZeros
	s.pendingZeros = nil
	s.mu.Unlock()
	for _, c := range pending {
		s.executeZeroActions(s.ctx, c, false)
	}
}

func (s *Service) reconcileTimers(ctx context.Context, queueZero bool) {
	now := s.opts.Now().UTC()
	live, _ := s.getLiveState()
	list, err := s.store.ListCounters(ctx)
	if err != nil {
		return
	}
	for _, c := range list {
		if !IsCountdownKind(c.Kind) || c.TimerState != StateRunning {
			continue
		}
		if c.OnlyWhenLive && !live {
			if c.TimerTargetAt != "" {
				c.RemainingSeconds = round6(s.computeRemaining(c, now, true))
				c.TimerTargetAt = ""
				if saved, err := s.store.SaveCounter(ctx, c); err == nil {
					s.publishUpdated(ctx, saved)
				}
			}
			continue
		}
		if c.TimerTargetAt == "" {
			if c.RemainingSeconds <= 0 {
				s.finishAtZero(ctx, c, now, queueZero)
				continue
			}
			c.TimerTargetAt = now.Add(secondsDuration(c.RemainingSeconds)).Format(time.RFC3339Nano)
			if saved, err := s.store.SaveCounter(ctx, c); err == nil {
				s.publishUpdated(ctx, saved)
			}
			continue
		}
		rem := s.computeRemaining(c, now, live)
		if rem <= 0 {
			s.finishAtZero(ctx, c, now, queueZero)
		}
	}
}

func (s *Service) finishAtZero(ctx context.Context, c Counter, now time.Time, queueZero bool) {
	if c.ZeroFired && c.TimerState == StateFinished {
		return
	}
	oldVal := s.computeRemaining(c, now, true)
	c.RemainingSeconds = 0
	c.TimerTargetAt = ""
	c.TimerState = StateFinished
	c.ZeroFired = true
	saved, err := s.store.SaveCounter(ctx, c)
	if err != nil {
		return
	}
	_, _ = s.store.AppendLog(ctx, LogEntry{
		CounterID: c.ID,
		Action:    "zero",
		Delta:     -oldVal,
		OldValue:  oldVal,
		NewValue:  0,
		Source:    "timer",
		Note:      "Достигнут ноль",
		CreatedAt: now.Format(time.RFC3339),
	})
	s.publishUpdated(ctx, saved)
	if queueZero {
		s.mu.Lock()
		s.pendingZeros = append(s.pendingZeros, saved)
		s.mu.Unlock()
	} else {
		s.executeZeroActions(ctx, saved, false)
	}
}

func (s *Service) TickNow(ctx context.Context) {
	s.maybeRefreshLive(ctx)
	s.reconcileTimers(ctx, false)
}

func (s *Service) tickLoop(ctx context.Context) {
	ticker := time.NewTicker(s.opts.TickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.TickNow(ctx)
		}
	}
}

// Adjust applies a manual, chat, or binding mutation atomically, persists it to SQLite,
// appends an audit log entry, and publishes updates (plus zero-actions if crossed).
func (s *Service) Adjust(ctx context.Context, id string, req AdjustRequest) (CounterSnapshot, error) {
	c, err := s.store.GetCounter(ctx, id)
	if err != nil {
		return CounterSnapshot{}, err
	}
	now := s.opts.Now().UTC()
	live, _ := s.getLiveState()
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "add"
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "manual"
	}

	var (
		oldVal   float64
		newVal   float64
		logDelta float64
		fireZero bool
	)

	switch {
	case c.Kind == KindUptime:
		return CounterSnapshot{}, fmt.Errorf("%w: uptime counter is read-only", ErrInvalidInput)

	case c.Kind == KindNumber:
		oldVal = c.CurrentValue
		switch action {
		case "increment":
			d := c.Step
			if req.Delta != nil && isFinite(*req.Delta) {
				d = *req.Delta
			}
			newVal = ClampValue(oldVal+d, c.MinValue, c.MaxValue)
		case "decrement":
			d := c.Step
			if req.Delta != nil && isFinite(*req.Delta) {
				d = *req.Delta
			}
			newVal = ClampValue(oldVal-d, c.MinValue, c.MaxValue)
		case "add":
			if req.Delta == nil || !isFinite(*req.Delta) {
				return CounterSnapshot{}, fmt.Errorf("%w: delta is required", ErrInvalidInput)
			}
			newVal = ClampValue(oldVal+*req.Delta, c.MinValue, c.MaxValue)
		case "set":
			if req.Value == nil || !isFinite(*req.Value) {
				return CounterSnapshot{}, fmt.Errorf("%w: value is required", ErrInvalidInput)
			}
			newVal = ClampValue(*req.Value, c.MinValue, c.MaxValue)
		case "reset":
			newVal = ClampValue(c.InitialValue, c.MinValue, c.MaxValue)
		default:
			return CounterSnapshot{}, fmt.Errorf("%w: unsupported action %q", ErrInvalidInput, action)
		}
		c.CurrentValue = newVal
		logDelta = round6(newVal - oldVal)

	case IsCountdownKind(c.Kind):
		oldVal = s.computeRemaining(c, now, live)
		switch action {
		case "start", "resume":
			if oldVal <= 0 {
				if c.InitialValue > 0 {
					oldVal = c.InitialValue
				} else {
					oldVal = 60
				}
			}
			c.RemainingSeconds = round6(oldVal)
			c.TimerState = StateRunning
			c.ZeroFired = false
			if !c.OnlyWhenLive || live {
				c.TimerTargetAt = now.Add(secondsDuration(oldVal)).Format(time.RFC3339Nano)
			} else {
				c.TimerTargetAt = ""
			}
			newVal = c.RemainingSeconds
		case "pause":
			c.RemainingSeconds = round6(oldVal)
			c.TimerState = StatePaused
			c.TimerTargetAt = ""
			newVal = c.RemainingSeconds
		case "reset":
			c.RemainingSeconds = math.Max(0, round6(c.InitialValue))
			c.TimerState = StatePaused
			c.TimerTargetAt = ""
			c.ZeroFired = false
			newVal = c.RemainingSeconds
		case "add", "increment", "decrement":
			d := c.Step
			if action == "decrement" {
				d = -d
			}
			if req.Delta != nil && isFinite(*req.Delta) {
				d = *req.Delta
				if action == "decrement" && d > 0 {
					d = -d
				}
			}
			newVal = round6(oldVal + d)
			if newVal < 0 {
				newVal = 0
			}
			if c.MaxValue != nil && newVal > *c.MaxValue {
				newVal = round6(*c.MaxValue)
			}
			if c.MinValue != nil && newVal < *c.MinValue {
				newVal = round6(*c.MinValue)
			}
			c.RemainingSeconds = newVal
			if newVal > 0 {
				c.ZeroFired = false
				if c.TimerState == StateFinished {
					c.TimerState = StatePaused
				}
				if c.TimerState == StateRunning && (!c.OnlyWhenLive || live) {
					c.TimerTargetAt = now.Add(secondsDuration(newVal)).Format(time.RFC3339Nano)
				}
			} else {
				wasRunning := c.TimerState == StateRunning
				c.TimerTargetAt = ""
				if wasRunning {
					c.TimerState = StateFinished
					if !c.ZeroFired {
						c.ZeroFired = true
						fireZero = true
					}
				}
			}
		case "set":
			if req.Value == nil || !isFinite(*req.Value) || *req.Value < 0 {
				return CounterSnapshot{}, fmt.Errorf("%w: value must be >= 0", ErrInvalidInput)
			}
			newVal = round6(*req.Value)
			c.RemainingSeconds = newVal
			if newVal > 0 {
				c.ZeroFired = false
				if c.TimerState == StateFinished {
					c.TimerState = StatePaused
				}
				if c.TimerState == StateRunning && (!c.OnlyWhenLive || live) {
					c.TimerTargetAt = now.Add(secondsDuration(newVal)).Format(time.RFC3339Nano)
				}
			} else {
				c.TimerTargetAt = ""
				if c.TimerState == StateRunning {
					c.TimerState = StateFinished
				}
			}
		default:
			return CounterSnapshot{}, fmt.Errorf("%w: unsupported action %q", ErrInvalidInput, action)
		}
		logDelta = round6(newVal - oldVal)

	case c.Kind == KindStopwatch:
		oldVal = s.computeElapsed(c, now, live)
		switch action {
		case "start", "resume":
			c.ElapsedSeconds = round6(oldVal)
			c.TimerState = StateRunning
			if !c.OnlyWhenLive || live {
				c.TimerStartedAt = now.Format(time.RFC3339Nano)
			} else {
				c.TimerStartedAt = ""
			}
			newVal = c.ElapsedSeconds
		case "pause":
			c.ElapsedSeconds = round6(oldVal)
			c.TimerState = StatePaused
			c.TimerStartedAt = ""
			newVal = c.ElapsedSeconds
		case "reset":
			c.ElapsedSeconds = math.Max(0, round6(c.InitialValue))
			c.TimerState = StatePaused
			c.TimerStartedAt = ""
			newVal = c.ElapsedSeconds
		case "add", "increment", "decrement":
			d := c.Step
			if action == "decrement" {
				d = -d
			}
			if req.Delta != nil && isFinite(*req.Delta) {
				d = *req.Delta
				if action == "decrement" && d > 0 {
					d = -d
				}
			}
			newVal = math.Max(0, round6(oldVal+d))
			c.ElapsedSeconds = newVal
			if c.TimerState == StateRunning && (!c.OnlyWhenLive || live) {
				c.TimerStartedAt = now.Format(time.RFC3339Nano)
			}
		case "set":
			if req.Value == nil || !isFinite(*req.Value) || *req.Value < 0 {
				return CounterSnapshot{}, fmt.Errorf("%w: value must be >= 0", ErrInvalidInput)
			}
			newVal = round6(*req.Value)
			c.ElapsedSeconds = newVal
			if c.TimerState == StateRunning && (!c.OnlyWhenLive || live) {
				c.TimerStartedAt = now.Format(time.RFC3339Nano)
			}
		default:
			return CounterSnapshot{}, fmt.Errorf("%w: unsupported action %q", ErrInvalidInput, action)
		}
		logDelta = round6(newVal - oldVal)
	}

	saved, err := s.store.SaveCounter(ctx, c)
	if err != nil {
		return CounterSnapshot{}, err
	}
	_, _ = s.store.AppendLog(ctx, LogEntry{
		CounterID: saved.ID,
		Action:    action,
		Delta:     logDelta,
		OldValue:  oldVal,
		NewValue:  newVal,
		Actor:     req.Actor,
		Source:    source,
		Note:      req.Note,
		CreatedAt: now.Format(time.RFC3339),
	})
	bindings, _ := s.store.ListBindings(ctx, saved.ID)
	snap := s.buildSnapshot(saved, bindings)
	s.publishUpdated(ctx, saved)
	if fireZero {
		s.executeZeroActions(ctx, saved, false)
	}
	return snap, nil
}

// ProcessIncomingEvent evaluates all enabled counter bindings matching ev,
// persists remainder updates even when steps == 0, and applies resulting deltas.
func (s *Service) ProcessIncomingEvent(ctx context.Context, ev IncomingEvent) {
	bindings, err := s.store.ListBindings(ctx, "")
	if err != nil || len(bindings) == 0 {
		return
	}
	for _, b := range bindings {
		matched, delta, newRem, steps := MatchAndCompute(b, ev)
		if !matched {
			continue
		}
		if b.Mode == ModePerUnit && newRem != b.Remainder {
			if err := s.store.UpdateBindingRemainder(ctx, b.ID, newRem); err == nil {
				// Notify dashboard so remainder display stays accurate even when steps == 0.
				if steps == 0 {
					if c, err := s.store.GetCounter(ctx, b.CounterID); err == nil {
						s.publishUpdated(ctx, c)
					}
				}
			}
		}
		if steps > 0 && delta != 0 {
			d := delta
			note := ev.Note
			if note == "" {
				note = fmt.Sprintf("%s (%s)", ev.EventType, ev.Actor)
			}
			_, _ = s.Adjust(ctx, b.CounterID, AdjustRequest{
				Action: "add",
				Delta:  &d,
				Actor:  ev.Actor,
				Source: ev.Source,
				Note:   note,
			})
		}
	}
}

func (s *Service) HandleChatMessage(ctx context.Context, msg chat.Message) {
	if msg.IsBot {
		return
	}
	trimmed := strings.TrimSpace(msg.Text)
	if !strings.HasPrefix(trimmed, "!") {
		return
	}
	list, err := s.store.ListCounters(ctx)
	if err != nil {
		return
	}
	role := bot.RoleFromBadges(msg.Badges)
	if s.opts.BroadcasterLogin != nil {
		if bLogin := strings.ToLower(strings.TrimSpace(s.opts.BroadcasterLogin())); bLogin != "" && strings.EqualFold(msg.Login, bLogin) {
			role = bot.RoleBroadcaster
		}
	}
	for _, c := range list {
		if c.Command == "" {
			continue
		}
		parsed, ok := ParseCounterCommand(trimmed, c.Command, c.Kind)
		if !ok {
			continue
		}
		if parsed.Action == "query" {
			snap := s.buildSnapshot(c, nil)
			if s.opts.Chat != nil {
				s.opts.Chat.SendMessage(fmt.Sprintf("%s: %s", c.Name, snap.DisplayValue))
			}
			return
		}
		if !bot.RoleAllows(role, bot.Role(c.CommandRole)) {
			return
		}
		req := AdjustRequest{
			Action: parsed.Action,
			Actor:  msg.Author,
			Source: "chat",
			Note:   trimmed,
		}
		switch parsed.Action {
		case "add":
			v := parsed.Value
			req.Delta = &v
		case "set":
			v := parsed.Value
			req.Value = &v
		}
		if snap, err := s.Adjust(ctx, c.ID, req); err == nil && s.opts.Chat != nil {
			s.opts.Chat.SendMessage(fmt.Sprintf("%s: %s", c.Name, snap.DisplayValue))
		}
		return
	}
}

func (s *Service) busLoop(ctx context.Context, ch <-chan events.Event, unsub func()) {
	defer unsub()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			switch ev.Topic {
			case "chat":
				var msg chat.Message
				if json.Unmarshal([]byte(ev.Data), &msg) == nil && msg.Source == "twitch" {
					s.HandleChatMessage(ctx, msg)
				}
			case "donation":
				var d donations.Donation
				if json.Unmarshal([]byte(ev.Data), &d) != nil || d.IsTest {
					continue
				}
				amt := d.AmountBase
				if amt <= 0 {
					amt = d.Amount
				}
				s.ProcessIncomingEvent(ctx, IncomingEvent{
					EventType: EventDonation,
					Units:     amt,
					Amount:    amt,
					Text:      d.Message,
					Actor:     d.DonorName,
					Source:    "donation",
					Note:      fmt.Sprintf("Донат %.2f от %s", amt, d.DonorName),
				})
			case "channel.event":
				var cev donations.ChannelEvent
				if json.Unmarshal([]byte(ev.Data), &cev) != nil {
					continue
				}
				switch cev.Type {
				case donations.EventStreamOnline:
					s.setLiveState(ctx, true, s.opts.Now().UTC())
					continue
				case donations.EventStreamOffline:
					s.setLiveState(ctx, false, time.Time{})
					continue
				case donations.EventDonation:
					// Handled via dedicated "donation" topic with IsTest protection.
					continue
				}
				units := 1.0
				amount := 0.0
				if cev.Type == donations.EventBits {
					if parsed, err := strconv.ParseFloat(strings.TrimSpace(cev.Amount), 64); err == nil && parsed > 0 {
						units = parsed
						amount = parsed
					}
				} else if cev.Type == donations.EventGiftSub {
					if parsed, err := strconv.ParseFloat(strings.TrimSpace(cev.Amount), 64); err == nil && parsed > 0 {
						units = parsed
						amount = parsed
					}
				} else if cev.Type == donations.EventRaid && cev.Viewers > 0 {
					units = float64(cev.Viewers)
					amount = float64(cev.Viewers)
				}
				s.ProcessIncomingEvent(ctx, IncomingEvent{
					EventType: cev.Type,
					Units:     units,
					Amount:    amount,
					Text:      cev.Message,
					Actor:     cev.User,
					Source:    "event",
					Note:      fmt.Sprintf("%s от %s", cev.Type, cev.User),
				})
			case "channel.redemption":
				var red donations.RedemptionEvent
				if json.Unmarshal([]byte(ev.Data), &red) != nil {
					continue
				}
				s.ProcessIncomingEvent(ctx, IncomingEvent{
					EventType:   EventRedemption,
					Units:       1,
					Amount:      0,
					Text:        red.UserInput + " " + red.RewardTitle,
					RewardTitle: red.RewardTitle,
					Actor:       red.UserName,
					Source:      "redemption",
					Note:        fmt.Sprintf("Награда «%s» от %s", red.RewardTitle, red.UserName),
				})
			}
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrBindingNotFound), errors.Is(err, ErrAudioNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrExists):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrInvalidInput), errors.Is(err, ErrInvalidAudio), errors.Is(err, ErrLimitReached):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrAudioTooLarge):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	default:
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func (s *Service) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /overlay/counter/{id}", s.handleOverlayHTML)
	mux.HandleFunc("GET /dock/counters", s.handleDockHTML)

	mux.HandleFunc("GET /counters", s.handleList)
	mux.HandleFunc("POST /counters", s.handleCreate)
	mux.HandleFunc("GET /counters/audio", s.handleListAudio)
	mux.HandleFunc("POST /counters/audio", s.handleUploadAudio)
	mux.HandleFunc("DELETE /counters/audio/{name}", s.handleDeleteAudio)

	mux.HandleFunc("GET /counters/{id}", s.handleGet)
	mux.HandleFunc("PUT /counters/{id}", s.handleUpdate)
	mux.HandleFunc("DELETE /counters/{id}", s.handleDelete)
	mux.HandleFunc("POST /counters/{id}/adjust", s.handleAdjust)
	mux.HandleFunc("GET /counters/{a}/{b}", s.handleNestedGet)
	mux.HandleFunc("POST /counters/{id}/test-zero", s.handleTestZero)
	mux.HandleFunc("POST /counters/{id}/bindings", s.handleCreateBinding)
	mux.HandleFunc("PUT /counters/{id}/bindings/{bid}", s.handleUpdateBinding)
	mux.HandleFunc("DELETE /counters/{id}/bindings/{bid}", s.handleDeleteBinding)
}

func (s *Service) handleNestedGet(w http.ResponseWriter, r *http.Request) {
	a := r.PathValue("a")
	b := r.PathValue("b")
	if a == "audio" {
		s.audio.ServeFile(w, r, b)
		return
	}
	if b == "log" {
		r.SetPathValue("id", a)
		s.handleLog(w, r)
		return
	}
	http.NotFound(w, r)
}

func (s *Service) handleOverlayHTML(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if !validSlugRE.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.opts.OverlayHTML)
}

func (s *Service) handleDockHTML(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.opts.DockHTML)
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListCounters(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	allBindings, _ := s.store.ListBindings(r.Context(), "")
	byCounter := make(map[string][]Binding, len(list))
	for _, b := range allBindings {
		byCounter[b.CounterID] = append(byCounter[b.CounterID], b)
	}
	snaps := make([]CounterSnapshot, 0, len(list))
	for _, c := range list {
		snaps = append(snaps, s.buildSnapshot(c, byCounter[c.ID]))
	}
	audioFiles, _ := s.audio.List()
	writeJSON(w, http.StatusOK, map[string]any{
		"counters": snaps,
		"presets":  StarterPresets(),
		"sounds":   BuiltInSounds(),
		"audio":    audioFiles,
	})
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	c, err := s.store.GetCounter(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	bindings, _ := s.store.ListBindings(r.Context(), c.ID)
	writeJSON(w, http.StatusOK, s.buildSnapshot(c, bindings))
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	var in CounterInput
	if err := decodeJSON(w, r, &in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	id := strings.ToLower(strings.TrimSpace(in.ID))
	if id == "" {
		id = randomID("cnt")
	}
	c, err := NormalizeCounter(id, in, nil, s.opts.ThemeExists)
	if err != nil {
		writeError(w, err)
		return
	}
	saved, err := s.store.CreateCounter(r.Context(), c)
	if err != nil {
		writeError(w, err)
		return
	}
	s.publishUpdated(r.Context(), saved)
	writeJSON(w, http.StatusCreated, s.buildSnapshot(saved, []Binding{}))
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, err := s.store.GetCounter(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	var in CounterInput
	if err := decodeJSON(w, r, &in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	updated, err := NormalizeCounter(existing.ID, in, &existing, s.opts.ThemeExists)
	if err != nil {
		writeError(w, err)
		return
	}
	saved, err := s.store.SaveCounter(r.Context(), updated)
	if err != nil {
		writeError(w, err)
		return
	}
	bindings, _ := s.store.ListBindings(r.Context(), saved.ID)
	s.publishUpdated(r.Context(), saved)
	writeJSON(w, http.StatusOK, s.buildSnapshot(saved, bindings))
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if err := s.store.DeleteCounter(r.Context(), id); err != nil {
		writeError(w, err)
		return
	}
	s.publishDeleted(id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleAdjust(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req AdjustRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if req.Source == "" {
		req.Source = "dashboard"
	}
	snap, err := s.Adjust(r.Context(), id, req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Service) handleLog(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if _, err := s.store.GetCounter(r.Context(), id); err != nil {
		writeError(w, err)
		return
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	entries, err := s.store.ListLog(r.Context(), id, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (s *Service) handleTestZero(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	c, err := s.store.GetCounter(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	s.executeZeroActions(r.Context(), c, true)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "counterId": c.ID})
}

func (s *Service) handleCreateBinding(w http.ResponseWriter, r *http.Request) {
	counterID := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	var in BindingInput
	if err := decodeJSON(w, r, &in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	b, err := NormalizeBinding(randomID("bind"), counterID, in, nil)
	if err != nil {
		writeError(w, err)
		return
	}
	saved, err := s.store.CreateBinding(r.Context(), b)
	if err != nil {
		writeError(w, err)
		return
	}
	if c, err := s.store.GetCounter(r.Context(), counterID); err == nil {
		s.publishUpdated(r.Context(), c)
	}
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Service) handleUpdateBinding(w http.ResponseWriter, r *http.Request) {
	counterID := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	bid := strings.TrimSpace(r.PathValue("bid"))
	existing, err := s.store.GetBinding(r.Context(), counterID, bid)
	if err != nil {
		writeError(w, err)
		return
	}
	var in BindingInput
	if err := decodeJSON(w, r, &in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	updated, err := NormalizeBinding(existing.ID, counterID, in, &existing)
	if err != nil {
		writeError(w, err)
		return
	}
	saved, err := s.store.UpdateBinding(r.Context(), updated)
	if err != nil {
		writeError(w, err)
		return
	}
	if c, err := s.store.GetCounter(r.Context(), counterID); err == nil {
		s.publishUpdated(r.Context(), c)
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Service) handleDeleteBinding(w http.ResponseWriter, r *http.Request) {
	counterID := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	bid := strings.TrimSpace(r.PathValue("bid"))
	if err := s.store.DeleteBinding(r.Context(), counterID, bid); err != nil {
		writeError(w, err)
		return
	}
	if c, err := s.store.GetCounter(r.Context(), counterID); err == nil {
		s.publishUpdated(r.Context(), c)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleListAudio(w http.ResponseWriter, _ *http.Request) {
	list, err := s.audio.List()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"audio": list})
}

func (s *Service) handleUploadAudio(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxAudioFileBytes+(1<<20))
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		http.Error(w, "invalid upload", http.StatusBadRequest)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "file field required", http.StatusBadRequest)
		return
	}
	defer file.Close()
	saved, err := s.audio.SaveUpload(header.Filename, file)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Service) handleServeAudio(w http.ResponseWriter, r *http.Request) {
	s.audio.ServeFile(w, r, r.PathValue("name"))
}

func (s *Service) handleDeleteAudio(w http.ResponseWriter, r *http.Request) {
	if err := s.audio.Delete(r.PathValue("name")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
