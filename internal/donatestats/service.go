package donatestats

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
)

type ChatSender interface {
	SendMessage(text string) bool
}

type Options struct {
	OverlayHTML []byte
	Now         func() time.Time
}

type Service struct {
	ctx    context.Context
	store  *Store
	bus    *events.Bus
	sender ChatSender
	opts   Options

	mu        sync.Mutex
	recentLog []AnnouncementLogEntry
}

func Register(ctx context.Context, mux *http.ServeMux, db *sql.DB, bus *events.Bus, sender ChatSender, opts Options) *Service {
	svc := NewService(ctx, db, bus, sender, opts)
	svc.RegisterRoutes(mux)
	svc.Start()
	return svc
}

func NewService(ctx context.Context, db *sql.DB, bus *events.Bus, sender ChatSender, opts Options) *Service {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	store := NewStore(db, opts.Now)
	_ = store.EnsureDefault(ctx)
	return &Service{
		ctx:       ctx,
		store:     store,
		bus:       bus,
		sender:    sender,
		opts:      opts,
		recentLog: make([]AnnouncementLogEntry, 0, maxLogEntries),
	}
}

func (s *Service) Store() *Store { return s.store }

func (s *Service) Start() {
	if s.bus != nil {
		ch, unsub := s.bus.Subscribe()
		go s.busLoop(s.ctx, ch, unsub)
	}
}

func (s *Service) publishUpdated(reason string) {
	if s.bus == nil {
		return
	}
	data, err := json.Marshal(map[string]string{
		"reason":    reason,
		"updatedAt": s.opts.Now().UTC().Format(time.RFC3339),
	})
	if err == nil {
		s.bus.Publish(events.Event{Topic: "donatestats.updated", Data: string(data)})
	}
}

func (s *Service) appendLog(entry AnnouncementLogEntry) {
	s.mu.Lock()
	s.recentLog = append([]AnnouncementLogEntry{entry}, s.recentLog...)
	if len(s.recentLog) > maxLogEntries {
		s.recentLog = s.recentLog[:maxLogEntries]
	}
	s.mu.Unlock()
}

func (s *Service) getLog() []AnnouncementLogEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AnnouncementLogEntry, len(s.recentLog))
	copy(out, s.recentLog)
	return out
}

func (s *Service) emitFlash(ev FlashEvent) {
	if s.bus == nil {
		return
	}
	if data, err := json.Marshal(ev); err == nil {
		s.bus.Publish(events.Event{Topic: "donatestats.flash", Data: string(data)})
	}
}

func (s *Service) sendChat(msg string) bool {
	if s.sender == nil {
		return false
	}
	return s.sender.SendMessage(msg)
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
				var d donations.Donation
				if json.Unmarshal([]byte(ev.Data), &d) != nil || d.IsTest || d.Excluded {
					continue
				}
				s.publishUpdated("donation")
				s.handleLiveDonation(ctx, d)
			case "donations.status":
				s.publishUpdated("status")
			case "channel.event":
				var ce donations.ChannelEvent
				if json.Unmarshal([]byte(ev.Data), &ce) != nil {
					continue
				}
				switch ce.Type {
				case donations.EventStreamOnline:
					s.publishUpdated("stream_online")
				case donations.EventStreamOffline:
					s.publishUpdated("stream_offline")
					s.handleStreamOffline(ctx)
				}
			}
		}
	}
}

func (s *Service) handleLiveDonation(ctx context.Context, d donations.Donation) {
	cfg, err := s.store.GetAnnouncements(ctx)
	if err != nil {
		return
	}
	rows, err := s.store.LoadDonations(ctx)
	if err != nil {
		return
	}
	cur := s.store.LoadCuration(ctx)
	now := s.opts.Now().UTC()
	loc := ResolveLocation(cfg.Timezone)
	streamStart, streamEnd := s.store.StreamBounds(ctx)

	incoming := DonationRow{
		ID:         d.ID,
		DonorName:  d.DonorName,
		Amount:     d.Amount,
		Currency:   donations.NormalizeCurrency(d.Currency),
		AmountBase: d.AmountBase,
		Message:    d.Message,
		IsGift:     d.IsGift,
		GiftName:   d.GiftName,
		CreatedAt:  parseTimestamp(d.CreatedAt),
	}
	if incoming.CreatedAt.IsZero() {
		incoming.CreatedAt = now
	}

	// Ensure incoming is present in afterRows even if caller published directly on bus in tests.
	hasIncoming := false
	for _, r := range rows {
		if r.ID == incoming.ID {
			hasIncoming = true
			break
		}
	}
	allAfter := rows
	if !hasIncoming {
		allAfter = append(append([]DonationRow{}, rows...), incoming)
	}
	allBefore := make([]DonationRow, 0, len(allAfter))
	for _, r := range allAfter {
		if r.ID != incoming.ID {
			allBefore = append(allBefore, r)
		}
	}

	scopeRows := func(src []DonationRow, scope string) []DonationRow {
		if scope == ScopeAll {
			return FilterRows(src, cfg.IncludeGifts, time.Time{}, time.Time{})
		}
		start, end := WindowBounds(WindowStream, now, loc, streamStart, streamEnd)
		return FilterRows(src, cfg.IncludeGifts, start, end)
	}

	// Evaluate each trigger strictly within its own configured scope (stream vs all).
	evaluateSingle := func(single AnnouncementSettings, scope string) []TriggerFire {
		b := scopeRows(allBefore, scope)
		a := scopeRows(allAfter, scope)
		return EvaluateDonationTriggers(b, a, incoming, single, cur)
	}

	var fires []TriggerFire
	if cfg.Step.Enabled {
		c := cfg
		c.Target.Enabled = false
		c.Record.Enabled = false
		c.NewLeader.Enabled = false
		fires = append(fires, evaluateSingle(c, cfg.Step.Scope)...)
	}
	if cfg.Target.Enabled {
		c := cfg
		c.Step.Enabled = false
		c.Record.Enabled = false
		c.NewLeader.Enabled = false
		fires = append(fires, evaluateSingle(c, cfg.Target.Scope)...)
	}
	if cfg.Record.Enabled {
		c := cfg
		c.Step.Enabled = false
		c.Target.Enabled = false
		c.NewLeader.Enabled = false
		fires = append(fires, evaluateSingle(c, cfg.Record.Scope)...)
	}
	if cfg.NewLeader.Enabled {
		c := cfg
		c.Step.Enabled = false
		c.Target.Enabled = false
		c.Record.Enabled = false
		fires = append(fires, evaluateSingle(c, cfg.NewLeader.Scope)...)
	}

	for _, f := range fires {
		flashed := false
		sentChat := false
		if f.OverlayFlash {
			s.emitFlash(FlashEvent{
				ID:         randomID("fls"),
				Kind:       f.Kind,
				Title:      f.Title,
				Message:    f.Message,
				Sound:      f.Sound,
				DurationMs: f.DurationMs,
				CreatedAt:  now.Format(time.RFC3339),
			})
			flashed = true
		}
		if f.SendChat {
			sentChat = s.sendChat(f.Message)
		}
		s.appendLog(AnnouncementLogEntry{
			ID:        randomID("log"),
			Kind:      f.Kind,
			Message:   f.Message,
			SentChat:  sentChat,
			Flashed:   flashed,
			CreatedAt: now.Format(time.RFC3339),
		})
	}
}

func (s *Service) handleStreamOffline(ctx context.Context) {
	cfg, err := s.store.GetAnnouncements(ctx)
	if err != nil || !cfg.SummaryAutoSendOnOffline {
		return
	}
	rows, err := s.store.LoadDonations(ctx)
	if err != nil {
		return
	}
	cur := s.store.LoadCuration(ctx)
	streamStart, streamEnd := s.store.StreamBounds(ctx)
	now := s.opts.Now().UTC()
	sum := BuildSummary(rows, cfg, cfg.SummaryWindow, cur, now, streamStart, streamEnd)
	if sum.Stats.DonationCount == 0 && !cfg.SummarySendWhenEmpty {
		return
	}
	sentChat := s.sendChat(sum.Message)
	flashed := false
	if cfg.SummaryOverlayFlash {
		s.emitFlash(FlashEvent{
			ID:         randomID("fls"),
			Kind:       FlashSummary,
			Title:      "Итоги стрима",
			Message:    sum.Message,
			Sound:      "chime",
			DurationMs: cfg.FlashDurationMs,
			CreatedAt:  now.Format(time.RFC3339),
		})
		flashed = true
	}
	s.appendLog(AnnouncementLogEntry{
		ID:        randomID("log"),
		Kind:      FlashSummary,
		Message:   sum.Message,
		SentChat:  sentChat,
		Flashed:   flashed,
		CreatedAt: now.Format(time.RFC3339),
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrWidgetNotFound), errors.Is(err, ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrWidgetExists):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrCannotDeleteDefault):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrInvalidWidget), errors.Is(err, ErrInvalidAnnouncements), errors.Is(err, ErrInvalidInput):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, "storage error", http.StatusInternalServerError)
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}

func (s *Service) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /overlay/donate/stats/{id}", s.handleOverlay)
	mux.HandleFunc("GET /donate/stats/widgets", s.handleListWidgets)
	mux.HandleFunc("POST /donate/stats/widgets", s.handleCreateWidget)
	mux.HandleFunc("PUT /donate/stats/widgets/{id}", s.handleUpdateWidget)
	mux.HandleFunc("DELETE /donate/stats/widgets/{id}", s.handleDeleteWidget)
	mux.HandleFunc("GET /donate/stats/data/{id}", s.handleGetWidgetData)
	mux.HandleFunc("GET /donate/stats/announcements", s.handleGetAnnouncements)
	mux.HandleFunc("PUT /donate/stats/announcements", s.handlePutAnnouncements)
	mux.HandleFunc("POST /donate/stats/announcements/test", s.handleTestFlash)
	mux.HandleFunc("GET /donate/stats/summary", s.handleGetSummary)
	mux.HandleFunc("POST /donate/stats/summary/send", s.handleSendSummary)

	mux.HandleFunc("GET /donate/history", s.handleGetHistory)
	mux.HandleFunc("POST /donate/manual", s.handleManualDonation)
	mux.HandleFunc("PATCH /donate/{id}", s.handlePatchDonation)
	mux.HandleFunc("GET /donate/aliases", s.handleListAliases)
	mux.HandleFunc("POST /donate/aliases", s.handleUpsertAliases)
	mux.HandleFunc("DELETE /donate/aliases/{alias}", s.handleDeleteAlias)
	mux.HandleFunc("GET /donate/flags", s.handleListFlags)
	mux.HandleFunc("POST /donate/flags", s.handleSetFlag)
	mux.HandleFunc("GET /donate/streams", s.handleListStreams)
	mux.HandleFunc("POST /donate/streams/start", s.handleStartStream)
	mux.HandleFunc("POST /donate/streams/end", s.handleEndStream)
	mux.HandleFunc("GET /donate/export.csv", s.handleExportCSV)
}

func (s *Service) handleOverlay(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if !validWidgetIDRE.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.opts.OverlayHTML)
}

func (s *Service) handleListWidgets(w http.ResponseWriter, r *http.Request) {
	widgets, err := s.store.ListWidgets(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"widgets": widgets,
		"presets": BuiltInPresets(),
	})
}

func (s *Service) handleCreateWidget(w http.ResponseWriter, r *http.Request) {
	var req Widget
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	created, err := s.store.CreateWidget(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	s.publishUpdated("widget_created")
	writeJSON(w, http.StatusCreated, created)
}

func (s *Service) handleUpdateWidget(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req Widget
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	updated, err := s.store.UpdateWidget(r.Context(), id, req)
	if err != nil {
		writeError(w, err)
		return
	}
	s.publishUpdated("widget_updated")
	writeJSON(w, http.StatusOK, updated)
}

func (s *Service) handleDeleteWidget(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteWidget(r.Context(), id); err != nil {
		writeError(w, err)
		return
	}
	s.publishUpdated("widget_deleted")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleGetWidgetData(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	widget, err := s.store.GetWidget(r.Context(), id)
	if err != nil {
		writeError(w, err)
		return
	}
	rows, err := s.store.LoadDonations(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	cur := s.store.LoadCuration(r.Context())
	streamStart, streamEnd := s.store.StreamBounds(r.Context())
	data := Aggregate(rows, widget, cur, s.opts.Now().UTC(), streamStart, streamEnd)
	writeJSON(w, http.StatusOK, data)
}

func (s *Service) handleGetAnnouncements(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.store.GetAnnouncements(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": cfg,
		"log":      s.getLog(),
	})
}

func (s *Service) handlePutAnnouncements(w http.ResponseWriter, r *http.Request) {
	var req AnnouncementSettings
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	saved, err := s.store.SaveAnnouncements(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": saved,
		"log":      s.getLog(),
	})
}

func (s *Service) handleTestFlash(w http.ResponseWriter, r *http.Request) {
	var req TestFlashRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	cfg, err := s.store.GetAnnouncements(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	flash := BuildTestFlash(strings.ToLower(strings.TrimSpace(req.Kind)), cfg, s.opts.Now().UTC())
	s.emitFlash(flash)
	s.appendLog(AnnouncementLogEntry{
		ID:        randomID("log"),
		Kind:      flash.Kind,
		Message:   "[ТЕСТ] " + flash.Message,
		SentChat:  false,
		Flashed:   true,
		CreatedAt: flash.CreatedAt,
	})
	writeJSON(w, http.StatusOK, flash)
}

func (s *Service) handleGetSummary(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.store.GetAnnouncements(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	rows, err := s.store.LoadDonations(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	cur := s.store.LoadCuration(r.Context())
	streamStart, streamEnd := s.store.StreamBounds(r.Context())
	window := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("window")))
	if window == "" {
		window = cfg.SummaryWindow
	}
	res := BuildSummary(rows, cfg, window, cur, s.opts.Now().UTC(), streamStart, streamEnd)
	writeJSON(w, http.StatusOK, res)
}

func (s *Service) handleSendSummary(w http.ResponseWriter, r *http.Request) {
	var req SummarySendRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
	}
	cfg, err := s.store.GetAnnouncements(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	rows, err := s.store.LoadDonations(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	cur := s.store.LoadCuration(ctxWithFallback(r.Context()))
	streamStart, streamEnd := s.store.StreamBounds(r.Context())
	now := s.opts.Now().UTC()
	window := strings.ToLower(strings.TrimSpace(req.Window))
	if window == "" {
		window = cfg.SummaryWindow
	}
	sum := BuildSummary(rows, cfg, window, cur, now, streamStart, streamEnd)

	wantChat := true
	if req.Chat != nil {
		wantChat = *req.Chat
	}
	wantFlash := cfg.SummaryOverlayFlash
	if req.Flash != nil {
		wantFlash = *req.Flash
	}

	sent := false
	if wantChat {
		sent = s.sendChat(sum.Message)
	}
	flashed := false
	if wantFlash {
		s.emitFlash(FlashEvent{
			ID:         randomID("fls"),
			Kind:       FlashSummary,
			Title:      "Итоги стрима",
			Message:    sum.Message,
			Sound:      "chime",
			DurationMs: cfg.FlashDurationMs,
			CreatedAt:  now.Format(time.RFC3339),
		})
		flashed = true
	}
	s.appendLog(AnnouncementLogEntry{
		ID:        randomID("log"),
		Kind:      FlashSummary,
		Message:   sum.Message,
		SentChat:  sent,
		Flashed:   flashed,
		CreatedAt: now.Format(time.RFC3339),
	})
	writeJSON(w, http.StatusOK, SummarySendResponse{
		Stats:   sum.Stats,
		Message: sum.Message,
		Sent:    sent,
		Flashed: flashed,
	})
}

func ctxWithFallback(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
