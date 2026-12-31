package bot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/chat"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/twitch"
)

const (
	defaultSendInterval = 2 * time.Second
	defaultTimerTick    = 5 * time.Second
	maxQueueSize        = 64
	sentIDRingSize      = 64
	maxBotBodyBytes     = 8192
)

type Options struct {
	MessagesURL       string
	StreamsURL        string
	HTTPClient        *http.Client
	SendInterval      time.Duration
	TimerTickInterval time.Duration
	StreamCacheTTL    time.Duration
	Now               func() time.Time
}

type Invocation struct {
	Trigger string
	Args    []string
	RawArgs string
	Message chat.Message
	Role    Role
	Stream  StreamInfo
	Now     time.Time
}

type BuiltinCommand struct {
	Trigger        string
	Description    string
	Group          string
	Permission     Role
	CooldownGlobal int
	CooldownUser   int
	Handler        func(ctx context.Context, inv Invocation) (string, error)
}

type BuiltinInfo struct {
	Trigger        string `json:"trigger"`
	Description    string `json:"description"`
	Group          string `json:"group"`
	Permission     Role   `json:"permission"`
	CooldownGlobal int    `json:"cooldownGlobal"`
	CooldownUser   int    `json:"cooldownUser"`
}

type ChannelEvent struct {
	Type     string `json:"type"`
	User     string `json:"user,omitempty"`
	Amount   string `json:"amount,omitempty"`
	Currency string `json:"currency,omitempty"`
	Months   int    `json:"months,omitempty"`
	Viewers  int    `json:"viewers,omitempty"`
	Title    string `json:"title,omitempty"`
	Message  string `json:"message,omitempty"`
}

type Status struct {
	Enabled    bool   `json:"enabled"`
	Connected  bool   `json:"connected"`
	CanWrite   bool   `json:"canWrite"`
	Login      string `json:"login,omitempty"`
	QueueDepth int    `json:"queueDepth"`
	SentCount  int    `json:"sentCount"`
	LastError  string `json:"lastError,omitempty"`
}

type queuedMessage struct {
	text      string
	replyToID string
}

type Service struct {
	ctx       context.Context
	store     *Store
	bus       *events.Bus
	auth      sessionSource
	helix     *helixClient
	cooldowns *CooldownTracker
	opts      Options
	queue     chan queuedMessage

	mu           sync.Mutex
	enabled      bool
	builtins     map[string]BuiltinCommand
	chatLines    int64
	timerLastRun map[string]time.Time
	timerLastLn  map[string]int64
	sentIDs      map[string]struct{}
	sentRing     [sentIDRingSize]string
	sentRingPos  int
	sentCount    int
	lastError    string
}

// Register wires chat bot HTTP routes, event listeners, timers, and outbound pacing worker.
func Register(ctx context.Context, mux *http.ServeMux, db *sql.DB, bus *events.Bus, auth *twitch.Auth, opts Options) *Service {
	var src sessionSource
	if auth != nil {
		src = auth
	}
	return register(ctx, mux, db, bus, src, opts)
}

func register(ctx context.Context, mux *http.ServeMux, db *sql.DB, bus *events.Bus, auth sessionSource, opts Options) *Service {
	if opts.SendInterval <= 0 {
		opts.SendInterval = defaultSendInterval
	}
	if opts.TimerTickInterval <= 0 {
		opts.TimerTickInterval = defaultTimerTick
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	store := NewStore(db)
	svc := &Service{
		ctx:          ctx,
		store:        store,
		bus:          bus,
		auth:         auth,
		helix:        newHelixClient(auth, opts),
		cooldowns:    NewCooldownTracker(),
		opts:         opts,
		queue:        make(chan queuedMessage, maxQueueSize),
		enabled:      store.GetEnabled(ctx),
		builtins:     make(map[string]BuiltinCommand),
		timerLastRun: make(map[string]time.Time),
		timerLastLn:  make(map[string]int64),
		sentIDs:      make(map[string]struct{}, sentIDRingSize),
	}
	_ = svc.RegisterBuiltin(BuiltinCommand{
		Trigger:        "!commands",
		Description:    "Список доступных команд",
		Group:          "system",
		Permission:     RoleEveryone,
		CooldownGlobal: 5,
		CooldownUser:   10,
		Handler:        svc.handleCommandsList,
	})
	svc.registerRoutes(mux)

	if auth != nil {
		unsub := auth.OnChange(func(twitch.Session) {
			svc.publishStatus()
		})
		go func() {
			<-ctx.Done()
			unsub()
		}()
	}
	if bus != nil {
		go svc.busLoop(ctx)
	}
	go svc.sendLoop(ctx)
	go svc.timerLoop(ctx)
	return svc
}

func (s *Service) Store() *Store {
	return s.store
}

func (s *Service) RegisterBuiltin(cmd BuiltinCommand) error {
	trig, ok := ValidTrigger(cmd.Trigger)
	if !ok || cmd.Handler == nil {
		return fmt.Errorf("%w: invalid builtin command", ErrInvalid)
	}
	if cmd.Permission == "" {
		cmd.Permission = RoleEveryone
	}
	if !ValidRole(cmd.Permission) {
		return fmt.Errorf("%w: invalid builtin permission", ErrInvalid)
	}
	cmd.Trigger = trig
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.builtins[trig]; exists {
		return fmt.Errorf("%w: builtin %s already registered", ErrExists, trig)
	}
	s.builtins[trig] = cmd
	return nil
}

func (s *Service) isBuiltin(trigger string) bool {
	t := strings.ToLower(strings.TrimSpace(trigger))
	s.mu.Lock()
	_, ok := s.builtins[t]
	s.mu.Unlock()
	return ok
}

func (s *Service) listBuiltins() []BuiltinInfo {
	s.mu.Lock()
	out := make([]BuiltinInfo, 0, len(s.builtins))
	for _, b := range s.builtins {
		out = append(out, BuiltinInfo{
			Trigger:        b.Trigger,
			Description:    b.Description,
			Group:          b.Group,
			Permission:     b.Permission,
			CooldownGlobal: b.CooldownGlobal,
			CooldownUser:   b.CooldownUser,
		})
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Trigger < out[j].Trigger })
	return out
}

func (s *Service) handleCommandsList(ctx context.Context, inv Invocation) (string, error) {
	triggers := make([]string, 0)
	for _, b := range s.listBuiltins() {
		if RoleAllows(inv.Role, b.Permission) {
			triggers = append(triggers, b.Trigger)
		}
	}
	if s.store.db != nil {
		cmds, _, err := s.store.ListCommands(ctx, "", "")
		if err == nil {
			for _, c := range cmds {
				if c.Enabled && RoleAllows(inv.Role, c.Permission) {
					triggers = append(triggers, c.Trigger)
				}
			}
		}
	}
	sort.Strings(triggers)
	if len(triggers) == 0 {
		return "Доступных команд пока нет.", nil
	}
	return "Команды: " + strings.Join(triggers, ", "), nil
}

func (s *Service) isEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

func (s *Service) statusSnapshot() Status {
	var (
		connected, canWrite bool
		login               string
	)
	if s.auth != nil {
		sess := s.auth.Session()
		connected = sess.Active
		canWrite = sess.Active && sess.HasScope(twitch.ScopeWriteChat)
		if sess.Active {
			login = sess.Login
		}
	}
	s.mu.Lock()
	st := Status{
		Enabled:    s.enabled,
		Connected:  connected,
		CanWrite:   canWrite,
		Login:      login,
		QueueDepth: len(s.queue),
		SentCount:  s.sentCount,
		LastError:  s.lastError,
	}
	s.mu.Unlock()
	return st
}

func (s *Service) publishStatus() {
	if s.bus == nil {
		return
	}
	data, err := json.Marshal(s.statusSnapshot())
	if err != nil {
		return
	}
	s.bus.Publish(events.Event{Topic: "bot.status", Data: string(data)})
}

func (s *Service) recordSentID(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	if old := s.sentRing[s.sentRingPos]; old != "" {
		delete(s.sentIDs, old)
	}
	s.sentRing[s.sentRingPos] = id
	s.sentIDs[id] = struct{}{}
	s.sentRingPos = (s.sentRingPos + 1) % sentIDRingSize
	s.mu.Unlock()
}

func (s *Service) isSentByBot(id string) bool {
	if id == "" {
		return false
	}
	s.mu.Lock()
	_, ok := s.sentIDs[id]
	s.mu.Unlock()
	return ok
}

func (s *Service) enqueue(text, replyToID string) bool {
	clean := SanitizeOutgoing(text)
	if clean == "" {
		return false
	}
	select {
	case s.queue <- queuedMessage{text: clean, replyToID: replyToID}:
		return true
	default:
		return false
	}
}

// SendMessage enqueues an outbound Twitch chat message through the bot's
// sanitized, burst-paced delivery queue.
func (s *Service) SendMessage(text string) bool {
	if s == nil {
		return false
	}
	return s.enqueue(text, "")
}

// StreamStatus returns cached live state and start time for the connected Twitch channel.
func (s *Service) StreamStatus(ctx context.Context) (bool, time.Time) {
	if s == nil || s.auth == nil || s.helix == nil {
		return false, time.Time{}
	}
	sess := s.auth.Session()
	if !sess.Active || sess.UserID == "" {
		return false, time.Time{}
	}
	info, err := s.helix.StreamInfo(ctx, sess.UserID)
	if err != nil {
		return false, time.Time{}
	}
	return info.Live, info.StartedAt
}

// BroadcasterLogin returns the connected Twitch broadcaster login in lowercase, or "".
func (s *Service) BroadcasterLogin() string {
	if s == nil || s.auth == nil {
		return ""
	}
	sess := s.auth.Session()
	if !sess.Active {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(sess.Login))
}

func (s *Service) sendLoop(ctx context.Context) {
	var lastSent time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case item := <-s.queue:
			if !s.isEnabled() || s.auth == nil {
				continue
			}
			sess := s.auth.Session()
			if !sess.Active || sess.UserID == "" || !sess.HasScope(twitch.ScopeWriteChat) {
				continue
			}
			if !lastSent.IsZero() {
				wait := s.opts.SendInterval - time.Since(lastSent)
				if wait > 0 {
					timer := time.NewTimer(wait)
					select {
					case <-ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
					}
				}
			}
			msgID, err := s.helix.SendChatMessage(ctx, sess.UserID, sess.UserID, item.text, item.replyToID)
			lastSent = time.Now()
			if err != nil {
				s.mu.Lock()
				s.lastError = sanitizeBotError(err.Error())
				s.mu.Unlock()
				s.publishStatus()
				continue
			}
			s.recordSentID(msgID)
			s.mu.Lock()
			s.sentCount++
			s.lastError = ""
			s.mu.Unlock()
			s.publishStatus()
		}
	}
}

func (s *Service) busLoop(ctx context.Context) {
	ch, unsub := s.bus.Subscribe()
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
				if err := json.Unmarshal([]byte(ev.Data), &msg); err != nil {
					continue
				}
				if msg.Source != "twitch" || msg.IsBot || s.isSentByBot(msg.ID) {
					continue
				}
				s.mu.Lock()
				s.chatLines++
				s.mu.Unlock()
				s.HandleChatMessage(ctx, msg)
			case "channel.event":
				var cev ChannelEvent
				if err := json.Unmarshal([]byte(ev.Data), &cev); err != nil {
					continue
				}
				s.HandleChannelEvent(ctx, cev)
			}
		}
	}
}

func (s *Service) timerLoop(ctx context.Context) {
	ticker := time.NewTicker(s.opts.TimerTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.checkTimers(ctx)
		}
	}
}

func (s *Service) checkTimers(ctx context.Context) {
	if !s.isEnabled() || s.store.db == nil || s.auth == nil {
		return
	}
	sess := s.auth.Session()
	if !sess.Active || !sess.HasScope(twitch.ScopeWriteChat) {
		return
	}
	timers, err := s.store.ListTimers(ctx)
	if err != nil || len(timers) == 0 {
		return
	}
	now := s.opts.Now().UTC()
	var (
		info       StreamInfo
		infoLoaded bool
	)
	for _, t := range timers {
		if !t.Enabled {
			continue
		}
		s.mu.Lock()
		lastRun, hasRun := s.timerLastRun[t.ID]
		lastLn := s.timerLastLn[t.ID]
		lines := s.chatLines
		s.mu.Unlock()

		if hasRun && now.Sub(lastRun) < time.Duration(t.IntervalSeconds)*time.Second {
			continue
		}
		if lines-lastLn < int64(t.MinChatLines) {
			continue
		}
		if t.OnlyWhenLive || strings.Contains(t.Message, "{uptime}") || strings.Contains(t.Message, "{viewers}") {
			if !infoLoaded {
				info, _ = s.helix.StreamInfo(ctx, sess.UserID)
				infoLoaded = true
			}
			if t.OnlyWhenLive && !info.Live {
				continue
			}
		}
		vars := map[string]string{
			"uptime":  FormatUptime(info, now),
			"viewers": strconv.Itoa(info.ViewerCount),
			"title":   info.Title,
			"game":    info.GameName,
		}
		msg := ExpandTemplate(t.Message, vars)
		s.mu.Lock()
		s.timerLastRun[t.ID] = now
		s.timerLastLn[t.ID] = lines
		s.mu.Unlock()
		s.enqueue(msg, "")
	}
}

func (s *Service) HandleChatMessage(ctx context.Context, msg chat.Message) {
	if !s.isEnabled() {
		return
	}
	trigger, args, rawArgs, ok := ParseCommand(msg.Text)
	if !ok {
		return
	}
	now := s.opts.Now().UTC()
	role := RoleFromBadges(msg.Badges)
	if s.auth != nil {
		sess := s.auth.Session()
		if sess.Active && sess.Login != "" && strings.EqualFold(msg.Login, sess.Login) {
			role = RoleBroadcaster
		}
	}

	s.mu.Lock()
	builtin, isBuiltin := s.builtins[trigger]
	s.mu.Unlock()

	if isBuiltin {
		if !RoleAllows(role, builtin.Permission) {
			return
		}
		if !s.cooldowns.Allow(trigger, msg.Login, builtin.CooldownGlobal, builtin.CooldownUser, now) {
			return
		}
		var info StreamInfo
		if s.auth != nil {
			if sess := s.auth.Session(); sess.Active {
				info, _ = s.helix.StreamInfo(ctx, sess.UserID)
			}
		}
		reply, err := builtin.Handler(ctx, Invocation{
			Trigger: trigger,
			Args:    args,
			RawArgs: rawArgs,
			Message: msg,
			Role:    role,
			Stream:  info,
			Now:     now,
		})
		if err == nil && reply != "" {
			s.enqueue(reply, msg.ID)
		}
		return
	}

	if s.store.db == nil {
		return
	}
	cmd, found, err := s.store.GetCommandByTrigger(ctx, trigger)
	if err != nil || !found || !cmd.Enabled {
		return
	}
	if !RoleAllows(role, cmd.Permission) {
		return
	}
	if !s.cooldowns.Allow(trigger, msg.Login, cmd.CooldownGlobal, cmd.CooldownUser, now) {
		return
	}
	_ = s.store.IncrementUsage(ctx, cmd.ID)
	count := cmd.UsageCount + 1

	var info StreamInfo
	if (strings.Contains(cmd.Response, "{uptime}") || strings.Contains(cmd.Response, "{viewers}") || strings.Contains(cmd.Response, "{title}") || strings.Contains(cmd.Response, "{game}")) && s.auth != nil {
		if sess := s.auth.Session(); sess.Active {
			info, _ = s.helix.StreamInfo(ctx, sess.UserID)
		}
	}
	user := msg.Author
	if user == "" {
		user = msg.Login
	}
	vars := map[string]string{
		"user":    user,
		"args":    rawArgs,
		"count":   strconv.Itoa(count),
		"uptime":  FormatUptime(info, now),
		"viewers": strconv.Itoa(info.ViewerCount),
		"title":   info.Title,
		"game":    info.GameName,
	}
	for i, arg := range args {
		vars[strconv.Itoa(i+1)] = arg
	}
	reply := ExpandTemplate(cmd.Response, vars)
	s.enqueue(reply, msg.ID)
}

func (s *Service) HandleChannelEvent(ctx context.Context, ev ChannelEvent) {
	if !s.isEnabled() || s.store.db == nil {
		return
	}
	eventType := strings.ToLower(strings.TrimSpace(ev.Type))
	replies, err := s.store.ListReplies(ctx)
	if err != nil {
		return
	}
	var match *EventReply
	for i := range replies {
		if replies[i].EventType == eventType {
			match = &replies[i]
			break
		}
	}
	if match == nil || !match.Enabled || strings.TrimSpace(match.Template) == "" {
		return
	}
	vars := map[string]string{
		"user":     ev.User,
		"amount":   ev.Amount,
		"currency": ev.Currency,
		"months":   strconv.Itoa(ev.Months),
		"viewers":  strconv.Itoa(ev.Viewers),
		"title":    ev.Title,
		"message":  ev.Message,
	}
	s.enqueue(ExpandTemplate(match.Template, vars), "")
}

func sanitizeBotError(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > 160 {
		r := []rune(s)
		return string(r[:160])
	}
	return s
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBotBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}

func writeBotError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrExists):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, "Bot error", http.StatusInternalServerError)
	}
}

type commandRequest struct {
	Trigger        *string `json:"trigger"`
	Response       *string `json:"response"`
	Group          *string `json:"group"`
	Permission     *string `json:"permission"`
	CooldownGlobal *int    `json:"cooldownGlobal"`
	CooldownUser   *int    `json:"cooldownUser"`
	Enabled        *bool   `json:"enabled"`
}

func buildCommandFromReq(req commandRequest) (Command, error) {
	if req.Trigger == nil || req.Response == nil {
		return Command{}, fmt.Errorf("%w: trigger and response are required", ErrInvalid)
	}
	cmd := Command{
		Trigger:        *req.Trigger,
		Response:       *req.Response,
		Group:          "",
		Permission:     RoleEveryone,
		CooldownGlobal: 5,
		CooldownUser:   15,
		Enabled:        true,
	}
	if req.Group != nil {
		cmd.Group = *req.Group
	}
	if req.Permission != nil {
		cmd.Permission = Role(*req.Permission)
	}
	if req.CooldownGlobal != nil {
		cmd.CooldownGlobal = *req.CooldownGlobal
	}
	if req.CooldownUser != nil {
		cmd.CooldownUser = *req.CooldownUser
	}
	if req.Enabled != nil {
		cmd.Enabled = *req.Enabled
	}
	return cmd, nil
}

type timerRequest struct {
	Name            *string `json:"name"`
	Message         *string `json:"message"`
	IntervalSeconds *int    `json:"intervalSeconds"`
	MinChatLines    *int    `json:"minChatLines"`
	OnlyWhenLive    *bool   `json:"onlyWhenLive"`
	Enabled         *bool   `json:"enabled"`
}

func buildTimerFromReq(req timerRequest) (Timer, error) {
	if req.Name == nil || req.Message == nil {
		return Timer{}, fmt.Errorf("%w: name and message are required", ErrInvalid)
	}
	t := Timer{
		Name:            *req.Name,
		Message:         *req.Message,
		IntervalSeconds: 900,
		MinChatLines:    5,
		OnlyWhenLive:    true,
		Enabled:         true,
	}
	if req.IntervalSeconds != nil {
		t.IntervalSeconds = *req.IntervalSeconds
	}
	if req.MinChatLines != nil {
		t.MinChatLines = *req.MinChatLines
	}
	if req.OnlyWhenLive != nil {
		t.OnlyWhenLive = *req.OnlyWhenLive
	}
	if req.Enabled != nil {
		t.Enabled = *req.Enabled
	}
	return t, nil
}

func (s *Service) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /bot/commands", func(w http.ResponseWriter, r *http.Request) {
		cmds, groups, err := s.store.ListCommands(r.Context(), r.URL.Query().Get("q"), r.URL.Query().Get("group"))
		if err != nil {
			http.Error(w, "Could not list bot commands", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"commands": cmds,
			"builtins": s.listBuiltins(),
			"groups":   groups,
		})
	})

	mux.HandleFunc("POST /bot/commands", func(w http.ResponseWriter, r *http.Request) {
		var req commandRequest
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "Invalid command payload", http.StatusBadRequest)
			return
		}
		cmd, err := buildCommandFromReq(req)
		if err != nil {
			writeBotError(w, err)
			return
		}
		if s.isBuiltin(cmd.Trigger) {
			http.Error(w, "Trigger conflicts with built-in command", http.StatusConflict)
			return
		}
		created, err := s.store.CreateCommand(r.Context(), cmd)
		if err != nil {
			writeBotError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(created)
	})

	mux.HandleFunc("PUT /bot/commands/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req commandRequest
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "Invalid command payload", http.StatusBadRequest)
			return
		}
		cmd, err := buildCommandFromReq(req)
		if err != nil {
			writeBotError(w, err)
			return
		}
		if s.isBuiltin(cmd.Trigger) {
			http.Error(w, "Trigger conflicts with built-in command", http.StatusConflict)
			return
		}
		updated, err := s.store.UpdateCommand(r.Context(), r.PathValue("id"), cmd)
		if err != nil {
			writeBotError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(updated)
	})

	mux.HandleFunc("DELETE /bot/commands/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.store.DeleteCommand(r.Context(), r.PathValue("id")); err != nil {
			writeBotError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /bot/timers", func(w http.ResponseWriter, r *http.Request) {
		timers, err := s.store.ListTimers(r.Context())
		if err != nil {
			http.Error(w, "Could not list bot timers", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"timers": timers})
	})

	mux.HandleFunc("POST /bot/timers", func(w http.ResponseWriter, r *http.Request) {
		var req timerRequest
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "Invalid timer payload", http.StatusBadRequest)
			return
		}
		t, err := buildTimerFromReq(req)
		if err != nil {
			writeBotError(w, err)
			return
		}
		created, err := s.store.CreateTimer(r.Context(), t)
		if err != nil {
			writeBotError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(created)
	})

	mux.HandleFunc("PUT /bot/timers/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req timerRequest
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "Invalid timer payload", http.StatusBadRequest)
			return
		}
		t, err := buildTimerFromReq(req)
		if err != nil {
			writeBotError(w, err)
			return
		}
		updated, err := s.store.UpdateTimer(r.Context(), r.PathValue("id"), t)
		if err != nil {
			writeBotError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(updated)
	})

	mux.HandleFunc("DELETE /bot/timers/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := s.store.DeleteTimer(r.Context(), id); err != nil {
			writeBotError(w, err)
			return
		}
		s.mu.Lock()
		delete(s.timerLastRun, id)
		delete(s.timerLastLn, id)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /bot/replies", func(w http.ResponseWriter, r *http.Request) {
		replies, err := s.store.ListReplies(r.Context())
		if err != nil {
			http.Error(w, "Could not list event replies", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"replies": replies})
	})

	mux.HandleFunc("PUT /bot/replies", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Replies []EventReply `json:"replies"`
		}
		if err := decodeJSON(w, r, &req); err != nil || req.Replies == nil {
			http.Error(w, "Invalid replies payload", http.StatusBadRequest)
			return
		}
		updated, err := s.store.UpdateReplies(r.Context(), req.Replies)
		if err != nil {
			writeBotError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"replies": updated})
	})

	mux.HandleFunc("GET /bot/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s.statusSnapshot())
	})

	mux.HandleFunc("POST /bot/status", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if err := decodeJSON(w, r, &req); err != nil || req.Enabled == nil {
			http.Error(w, "Invalid bot status payload", http.StatusBadRequest)
			return
		}
		if err := s.store.SetEnabled(r.Context(), *req.Enabled); err != nil {
			http.Error(w, "Could not save bot status", http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		s.enabled = *req.Enabled
		s.mu.Unlock()
		s.publishStatus()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s.statusSnapshot())
	})
}
