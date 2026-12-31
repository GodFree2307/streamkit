package polls

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/twitch"
)

type Options struct {
	OverlayHTML      []byte
	ThemeExists      func(string) bool
	WSURL            string
	SubscriptionsURL string
	HTTPClient       *http.Client
	Now              func() time.Time
	AutoHideUnit     time.Duration
}

type Service struct {
	ctx   context.Context
	store *Store
	bus   *events.Bus
	auth  AuthProvider
	opts  Options

	mu            sync.Mutex
	settings      Settings
	active        *ActiveItem
	autoHideTimer *time.Timer
	autoHideGen   uint64

	twitchStatus TwitchStatus
	twitchKey    string
	twitchGen    uint64
	twitchCancel context.CancelFunc
	twitchDone   chan struct{}

	unsubAuth func()
	simSeq    uint64
}

func Register(ctx context.Context, mux *http.ServeMux, db *sql.DB, bus *events.Bus, auth AuthProvider, opts Options) *Service {
	svc := NewService(ctx, db, bus, auth, opts)
	svc.Start()
	mux.HandleFunc("GET /overlay/polls", svc.handleOverlayHTML)
	mux.HandleFunc("GET /polls/settings", svc.handleGetSettings)
	mux.HandleFunc("PUT /polls/settings", svc.handlePutSettings)
	mux.HandleFunc("GET /polls/active", svc.handleGetActive)
	mux.HandleFunc("POST /polls/simulate", svc.handleSimulate)
	return svc
}

func NewService(ctx context.Context, db *sql.DB, bus *events.Bus, auth AuthProvider, opts Options) *Service {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.AutoHideUnit <= 0 {
		opts.AutoHideUnit = time.Second
	}
	store := NewStore(db)
	cfg, err := store.GetSettings(ctx)
	if err != nil {
		cfg = DefaultSettings()
	}
	if opts.ThemeExists != nil && !opts.ThemeExists(cfg.Theme) {
		cfg.Theme = ThemeClassic
	}
	return &Service{
		ctx:      ctx,
		store:    store,
		bus:      bus,
		auth:     auth,
		opts:     opts,
		settings: cfg,
		twitchStatus: TwitchStatus{
			State:         StateDisconnected,
			ActiveTopics:  []string{},
			GrantedScopes: []string{},
			MissingScopes: slices.Clone(pollScopes),
		},
	}
}

func (s *Service) Start() {
	if s.auth != nil {
		s.unsubAuth = s.auth.OnChange(func(twitch.Session) {
			s.reconcileTwitch()
		})
		s.reconcileTwitch()
	}
	go func() {
		<-s.ctx.Done()
		s.mu.Lock()
		unsub := s.unsubAuth
		s.unsubAuth = nil
		s.stopAutoHideLocked()
		s.mu.Unlock()
		if unsub != nil {
			unsub()
		}
		s.stopTwitch()
	}()
}

func (s *Service) ResetTheme(ctx context.Context, slug string) error {
	changed, cfg, err := s.store.ResetTheme(ctx, slug)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	s.mu.Lock()
	s.settings = cfg
	s.mu.Unlock()
	s.publishState()
	return nil
}

func cloneActive(in *ActiveItem) *ActiveItem {
	if in == nil {
		return nil
	}
	cp := *in
	if in.Options != nil {
		cp.Options = make([]Option, len(in.Options))
		copy(cp.Options, in.Options)
	}
	if in.WinnerIDs != nil {
		cp.WinnerIDs = make([]string, len(in.WinnerIDs))
		copy(cp.WinnerIDs, in.WinnerIDs)
	}
	return &cp
}

func cloneTwitchStatus(in TwitchStatus) TwitchStatus {
	cp := in
	cp.ActiveTopics = slices.Clone(in.ActiveTopics)
	cp.GrantedScopes = slices.Clone(in.GrantedScopes)
	cp.MissingScopes = slices.Clone(in.MissingScopes)
	if cp.ActiveTopics == nil {
		cp.ActiveTopics = []string{}
	}
	if cp.GrantedScopes == nil {
		cp.GrantedScopes = []string{}
	}
	if cp.MissingScopes == nil {
		cp.MissingScopes = []string{}
	}
	return cp
}

func (s *Service) Snapshot() StateSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return StateSnapshot{
		Settings:   s.settings,
		Active:     cloneActive(s.active),
		Twitch:     cloneTwitchStatus(s.twitchStatus),
		ServerTime: s.opts.Now().UTC().Format(time.RFC3339),
	}
}

func (s *Service) publishState() {
	if s.bus == nil {
		return
	}
	snap := s.Snapshot()
	data, err := json.Marshal(snap)
	if err != nil {
		return
	}
	s.bus.Publish(events.Event{Topic: "polls.state", Data: string(data)})
}

func (s *Service) stopAutoHideLocked() {
	s.autoHideGen++
	if s.autoHideTimer != nil {
		s.autoHideTimer.Stop()
		s.autoHideTimer = nil
	}
}

func (s *Service) setActiveLocked(item *ActiveItem) {
	s.stopAutoHideLocked()
	if item == nil {
		s.active = nil
		return
	}
	now := s.opts.Now().UTC()
	if (item.Status == PhaseCompleted || item.Status == PhaseCancelled) && s.settings.AutoHideSeconds > 0 {
		delay := time.Duration(s.settings.AutoHideSeconds) * s.opts.AutoHideUnit
		item.HideAt = now.Add(delay).UTC().Format(time.RFC3339)
		gen := s.autoHideGen
		s.autoHideTimer = time.AfterFunc(delay, func() {
			if s.ctx.Err() != nil {
				return
			}
			s.mu.Lock()
			if s.ctx.Err() != nil || s.autoHideGen != gen {
				s.mu.Unlock()
				return
			}
			s.active = nil
			s.autoHideTimer = nil
			s.mu.Unlock()
			s.publishState()
		})
	} else {
		item.HideAt = ""
	}
	s.active = item
}

func (s *Service) ApplyNotification(n twitch.Notification) {
	item, ok := ParseEventSubNotification(n, s.opts.Now())
	if !ok {
		return
	}
	s.mu.Lock()
	if !s.settings.Enabled {
		s.mu.Unlock()
		return
	}
	if item.Kind == KindPoll && !s.settings.ShowPolls {
		s.mu.Unlock()
		return
	}
	if item.Kind == KindPrediction && !s.settings.ShowPredictions {
		s.mu.Unlock()
		return
	}
	s.setActiveLocked(item)
	s.mu.Unlock()
	s.publishState()
}

func (s *Service) Simulate(req SimulateRequest) (StateSnapshot, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind != KindPrediction {
		kind = KindPoll
	}

	s.mu.Lock()
	now := s.opts.Now().UTC()
	ts := now.Format(time.RFC3339)

	switch action {
	case "clear":
		s.setActiveLocked(nil)

	case "begin":
		s.simSeq++
		item, err := s.buildSimulatedBegin(kind, req, now, s.simSeq)
		if err != nil {
			s.mu.Unlock()
			return StateSnapshot{}, err
		}
		s.setActiveLocked(item)

	case "progress":
		if s.active == nil {
			s.simSeq++
			item, err := s.buildSimulatedBegin(kind, req, now, s.simSeq)
			if err != nil {
				s.mu.Unlock()
				return StateSnapshot{}, err
			}
			s.active = item
		} else if s.active.Status != PhaseActive {
			s.mu.Unlock()
			return StateSnapshot{}, fmt.Errorf("%w: active item is not accepting updates", ErrInvalidInput)
		}
		item := cloneActive(s.active)
		s.simSeq++
		step := int(s.simSeq)
		if item.Kind == KindPoll {
			total := 0
			for i := range item.Options {
				add := 3 + ((step + i*2) % 5)
				item.Options[i].Votes += add
				total += item.Options[i].Votes
			}
			item.TotalVotes = total
			for i := range item.Options {
				if total > 0 {
					item.Options[i].Percent = round1(float64(item.Options[i].Votes) * 100 / float64(total))
				}
			}
		} else {
			sampleNames := []string{"AlexStream", "Mila_GG", "KiraFox", "DimaPlay", "NovaViewer"}
			totalPts := 0
			totalUsers := 0
			for i := range item.Options {
				pts := 150 + ((step+i*3)%7)*120
				users := 1 + ((step + i) % 3)
				item.Options[i].ChannelPoints += pts
				item.Options[i].Users += users
				if item.Options[i].TopPredictor == "" {
					item.Options[i].TopPredictor = sampleNames[(step+i)%len(sampleNames)]
				}
				totalPts += item.Options[i].ChannelPoints
				totalUsers += item.Options[i].Users
			}
			item.TotalPoints = totalPts
			item.TotalUsers = totalUsers
			for i := range item.Options {
				if totalPts > 0 {
					item.Options[i].Percent = round1(float64(item.Options[i].ChannelPoints) * 100 / float64(totalPts))
					if item.Options[i].ChannelPoints > 0 {
						item.Options[i].Odds = round1(float64(totalPts) / float64(item.Options[i].ChannelPoints))
					}
				}
			}
		}
		item.UpdatedAt = ts
		s.setActiveLocked(item)

	case "lock":
		if s.active == nil || s.active.Kind != KindPrediction || s.active.Status != PhaseActive {
			s.mu.Unlock()
			return StateSnapshot{}, fmt.Errorf("%w: no active prediction to lock", ErrInvalidInput)
		}
		item := cloneActive(s.active)
		item.Status = PhaseLocked
		item.EndsAt = ""
		item.UpdatedAt = ts
		s.setActiveLocked(item)

	case "end":
		if s.active == nil {
			s.mu.Unlock()
			return StateSnapshot{}, fmt.Errorf("%w: no active poll or prediction to end", ErrInvalidInput)
		}
		if s.active.Status == PhaseCompleted || s.active.Status == PhaseCancelled {
			s.mu.Unlock()
			return StateSnapshot{}, fmt.Errorf("%w: item already ended", ErrInvalidInput)
		}
		item := cloneActive(s.active)
		item.EndsAt = ""
		item.EndedAt = ts
		item.UpdatedAt = ts
		item.WinnerIDs = []string{}
		for i := range item.Options {
			item.Options[i].Winner = false
		}
		if req.Cancel {
			item.Status = PhaseCancelled
		} else {
			item.Status = PhaseCompleted
			if len(item.Options) > 0 {
				winIdx := -1
				if req.WinnerIndex != nil {
					if *req.WinnerIndex < 0 || *req.WinnerIndex >= len(item.Options) {
						s.mu.Unlock()
						return StateSnapshot{}, fmt.Errorf("%w: invalid winnerIndex", ErrInvalidInput)
					}
					winIdx = *req.WinnerIndex
				} else {
					best := -1
					for i, opt := range item.Options {
						val := opt.Votes
						if item.Kind == KindPrediction {
							val = opt.ChannelPoints
						}
						if val > best {
							best = val
							winIdx = i
						}
					}
				}
				if winIdx >= 0 {
					if item.Kind == KindPoll && item.TotalVotes == 0 {
						item.Options[winIdx].Votes = 1
						item.TotalVotes = 1
						item.Options[winIdx].Percent = 100
					} else if item.Kind == KindPrediction && item.TotalPoints == 0 {
						item.Options[winIdx].ChannelPoints = 100
						item.Options[winIdx].Users = 1
						item.TotalPoints = 100
						item.TotalUsers = 1
						item.Options[winIdx].Percent = 100
						item.Options[winIdx].Odds = 1
					}
					item.Options[winIdx].Winner = true
					item.WinnerIDs = []string{item.Options[winIdx].ID}
				}
			}
		}
		s.setActiveLocked(item)

	default:
		s.mu.Unlock()
		return StateSnapshot{}, fmt.Errorf("%w: unknown action %q", ErrInvalidInput, req.Action)
	}
	s.mu.Unlock()

	s.publishState()
	return s.Snapshot(), nil
}

func (s *Service) buildSimulatedBegin(kind string, req SimulateRequest, now time.Time, seq uint64) (*ActiveItem, error) {
	dur := req.DurationSeconds
	if dur <= 0 {
		dur = 45
	}
	if dur < 5 {
		dur = 5
	} else if dur > 600 {
		dur = 600
	}

	title := clampRunes(req.Title, maxTitleRunes)
	if hasControlChar(title) {
		return nil, fmt.Errorf("%w: control characters in title", ErrInvalidInput)
	}
	if title == "" {
		if kind == KindPrediction {
			title = "Успеет ли стример пройти босса с первой попытки?"
		} else {
			title = "Во что играем дальше?"
		}
	}

	choices := make([]string, 0, len(req.Choices))
	for _, c := range req.Choices {
		cc := clampRunes(c, maxChoiceRunes)
		if cc == "" {
			continue
		}
		if hasControlChar(cc) {
			return nil, fmt.Errorf("%w: control characters in choice", ErrInvalidInput)
		}
		choices = append(choices, cc)
		if len(choices) >= maxChoices {
			break
		}
	}
	if len(choices) < 2 {
		if kind == KindPrediction {
			choices = []string{"Да, затащит!", "Нет, будет фейл"}
		} else {
			choices = []string{"Хоррор", "Шутер", "Общение с чатом"}
		}
	}

	ts := now.Format(time.RFC3339)
	item := &ActiveItem{
		ID:        fmt.Sprintf("sim-%s-%d", kind, seq),
		Kind:      kind,
		Title:     title,
		Status:    PhaseActive,
		Options:   make([]Option, 0, len(choices)),
		WinnerIDs: []string{},
		StartedAt: ts,
		EndsAt:    now.Add(time.Duration(dur) * time.Second).Format(time.RFC3339),
		Simulated: true,
		UpdatedAt: ts,
	}
	for i, c := range choices {
		opt := Option{
			ID:    fmt.Sprintf("opt-%d", i+1),
			Title: c,
		}
		if kind == KindPrediction {
			color := "blue"
			if i == 1 {
				color = "pink"
			} else if i > 1 {
				color = ""
			}
			opt.Color = predictionColor(color, i)
		}
		item.Options = append(item.Options, opt)
	}
	return item, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing json")
	}
	return nil
}

func writeError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrInvalidInput) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Error(w, "internal server error", http.StatusInternalServerError)
}

func (s *Service) handleOverlayHTML(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.opts.OverlayHTML)
}

func (s *Service) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	snap := s.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": snap.Settings,
		"twitch":   snap.Twitch,
	})
}

func (s *Service) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var in Settings
	if err := decodeJSON(w, r, &in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	norm, err := NormalizeSettings(in, s.opts.ThemeExists)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.store.SaveSettings(r.Context(), norm); err != nil {
		writeError(w, err)
		return
	}
	s.mu.Lock()
	s.settings = norm
	s.mu.Unlock()
	s.publishState()
	snap := s.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": snap.Settings,
		"twitch":   snap.Twitch,
	})
}

func (s *Service) handleGetActive(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Snapshot())
}

func (s *Service) handleSimulate(w http.ResponseWriter, r *http.Request) {
	var req SimulateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	snap, err := s.Simulate(req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}
