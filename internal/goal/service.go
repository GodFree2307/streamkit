package goal

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
)

const defaultSyncInterval = 15 * time.Second

type Options struct {
	HTTPClient        *http.Client
	OverlayHTML       []byte
	ThemeExists       func(string) bool
	AllowInsecureURLs bool
	SyncInterval      time.Duration
	Now               func() time.Time
}

type Service struct {
	ctx        context.Context
	store      *Store
	bus        *events.Bus
	opts       Options
	client     *http.Client
	syncWakeCh chan struct{}

	mu             sync.Mutex
	settings       Settings
	ledgerAmount   float64
	externalAmount float64
	testDelta      float64
	syncState      string
	lastSyncAt     string
	syncError      string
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
	if opts.SyncInterval <= 0 {
		opts.SyncInterval = defaultSyncInterval
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	store := NewStore(db, opts.Now)
	cfg, err := store.GetSettings(ctx)
	if err != nil {
		cfg = DefaultSettings()
	}
	if norm, err := NormalizeSettings(cfg, opts.ThemeExists, opts.AllowInsecureURLs); err == nil {
		cfg = norm
	}
	ledger, _ := store.LedgerTotal(ctx, cfg.IncludeGifts, cfg.SinceTimestamp, cfg.Currency)
	syncState := "idle"
	if cfg.SourceMode == SourceExternal && cfg.ExternalURL != "" {
		syncState = "syncing"
	}
	return &Service{
		ctx:          ctx,
		store:        store,
		bus:          bus,
		opts:         opts,
		client:       client,
		syncWakeCh:   make(chan struct{}, 1),
		settings:     cfg,
		ledgerAmount: ledger,
		syncState:    syncState,
	}
}

func (s *Service) Store() *Store { return s.store }

func (s *Service) Start() {
	if s.bus != nil {
		ch, unsub := s.bus.Subscribe()
		go s.busLoop(s.ctx, ch, unsub)
	}
	go s.syncLoop(s.ctx)
}

func (s *Service) wakeSync() {
	select {
	case s.syncWakeCh <- struct{}{}:
	default:
	}
}

func (s *Service) buildStateLocked() GoalState {
	cfg := s.settings
	baseAmount := s.ledgerAmount
	if cfg.SourceMode == SourceExternal {
		baseAmount = s.externalAmount
	}
	current := round2(cfg.StartOffset + baseAmount + s.testDelta)
	if current < 0 {
		current = 0
	}
	target := cfg.TargetAmount
	if target < 1 {
		target = DefaultTarget
	}
	remaining := round2(target - current)
	if remaining < 0 {
		remaining = 0
	}
	percent := round2((current / target) * 100)
	progress := percent
	if progress < 0 {
		progress = 0
	} else if progress > 100 {
		progress = 100
	}
	return GoalState{
		Settings:           cfg,
		LedgerAmount:       s.ledgerAmount,
		ExternalAmount:     s.externalAmount,
		TestDelta:          s.testDelta,
		CurrentAmount:      current,
		TargetAmount:       target,
		RemainingAmount:    remaining,
		Percent:            percent,
		ProgressPercent:    progress,
		FormattedCurrent:   FormatCurrency(current, cfg.Currency, cfg.CurrencyFormat),
		FormattedTarget:    FormatCurrency(target, cfg.Currency, cfg.CurrencyFormat),
		FormattedRemaining: FormatCurrency(remaining, cfg.Currency, cfg.CurrencyFormat),
		SyncState:          s.syncState,
		LastSyncAt:         s.lastSyncAt,
		SyncError:          s.syncError,
		UpdatedAt:          s.opts.Now().UTC().Format(time.RFC3339),
	}
}

func (s *Service) State() GoalState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buildStateLocked()
}

func (s *Service) publishState() {
	if s.bus == nil {
		return
	}
	st := s.State()
	if data, err := json.Marshal(st); err == nil {
		s.bus.Publish(events.Event{Topic: "goal.updated", Data: string(data)})
	}
}

func (s *Service) RefreshLedger(ctx context.Context) error {
	s.mu.Lock()
	cfg := s.settings
	s.mu.Unlock()

	total, err := s.store.LedgerTotal(ctx, cfg.IncludeGifts, cfg.SinceTimestamp, cfg.Currency)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.ledgerAmount = total
	s.mu.Unlock()
	s.publishState()
	return nil
}

func (s *Service) ApplyTest(delta float64, reset bool) GoalState {
	s.mu.Lock()
	if reset {
		s.testDelta = 0
	} else if !math.IsNaN(delta) && !math.IsInf(delta, 0) {
		s.testDelta = round2(s.testDelta + delta)
	}
	st := s.buildStateLocked()
	s.mu.Unlock()
	s.publishState()
	return st
}

func (s *Service) ResetTheme(ctx context.Context, slug string) error {
	changed, err := s.store.ResetTheme(ctx, slug)
	if err != nil || !changed {
		return err
	}
	s.mu.Lock()
	if s.settings.Theme == slug {
		s.settings.Theme = DefaultTheme
	}
	s.mu.Unlock()
	s.publishState()
	return nil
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
			case "donation":
				var d struct {
					IsTest bool `json:"isTest"`
				}
				if json.Unmarshal([]byte(ev.Data), &d) == nil && d.IsTest {
					continue
				}
				_ = s.RefreshLedger(ctx)
			case "donations.status", "donatestats.updated":
				_ = s.RefreshLedger(ctx)
			}
		}
	}
}

func (s *Service) syncOnce(ctx context.Context) {
	s.mu.Lock()
	cfg := s.settings
	s.mu.Unlock()
	if cfg.SourceMode != SourceExternal || cfg.ExternalURL == "" {
		s.mu.Lock()
		if s.syncState != "idle" || s.syncError != "" {
			s.syncState = "idle"
			s.syncError = ""
			s.mu.Unlock()
			s.publishState()
			return
		}
		s.mu.Unlock()
		return
	}

	snap, err := FetchExternalGoal(ctx, s.client, cfg.ExternalProvider, cfg.ExternalURL, s.opts.AllowInsecureURLs)
	if ctx.Err() != nil {
		return
	}
	now := s.opts.Now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	if s.settings.SourceMode != SourceExternal || s.settings.ExternalURL != cfg.ExternalURL {
		s.mu.Unlock()
		return
	}
	if err != nil {
		// Preserve last valid externalAmount on network failures.
		s.syncState = "error"
		s.syncError = err.Error()
		s.mu.Unlock()
		s.publishState()
		return
	}
	s.externalAmount = snap.Raised
	s.syncState = "ok"
	s.syncError = ""
	s.lastSyncAt = now
	s.mu.Unlock()
	s.publishState()
}

func (s *Service) syncLoop(ctx context.Context) {
	s.syncOnce(ctx)
	ticker := time.NewTicker(s.opts.SyncInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.syncWakeCh:
			s.syncOnce(ctx)
		case <-ticker.C:
			s.syncOnce(ctx)
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /overlay/goal", s.handleOverlay)
	mux.HandleFunc("GET /goal/settings", s.handleGetState)
	mux.HandleFunc("PUT /goal/settings", s.handlePutSettings)
	mux.HandleFunc("GET /goal/state", s.handleGetState)
	mux.HandleFunc("POST /goal/test", s.handleTest)
}

func (s *Service) handleOverlay(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.opts.OverlayHTML)
}

func (s *Service) handleGetState(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.State())
}

func (s *Service) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16384)
	var req Settings
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	norm, err := NormalizeSettings(req, s.opts.ThemeExists, s.opts.AllowInsecureURLs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	saved, err := s.store.SaveSettings(r.Context(), norm)
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	ledger, _ := s.store.LedgerTotal(r.Context(), saved.IncludeGifts, saved.SinceTimestamp, saved.Currency)
	s.mu.Lock()
	urlChanged := s.settings.ExternalURL != saved.ExternalURL || s.settings.ExternalProvider != saved.ExternalProvider
	s.settings = saved
	s.ledgerAmount = ledger
	if saved.SourceMode != SourceExternal || saved.ExternalURL == "" {
		s.syncState = "idle"
		s.syncError = ""
	} else if urlChanged {
		s.externalAmount = 0
		s.syncState = "syncing"
		s.syncError = ""
	}
	st := s.buildStateLocked()
	s.mu.Unlock()
	if saved.SourceMode == SourceExternal && saved.ExternalURL != "" {
		s.wakeSync()
	}
	s.publishState()
	writeJSON(w, http.StatusOK, st)
}

func (s *Service) handleTest(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var req TestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	st := s.ApplyTest(req.Delta, req.Reset)
	writeJSON(w, http.StatusOK, st)
}
