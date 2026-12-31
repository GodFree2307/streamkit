package alerts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/tts"
)

const (
	defaultWatchdogPadding = 3 * time.Second
	maxQueueSize           = 64
	maxJSONBodyBytes       = 128 << 10
)

type SpeechSynthesizer interface {
	SynthesizeForAlert(ctx context.Context, engineID, text string) (tts.PlayEvent, error)
}

type Options struct {
	DataDir         string
	OverlayHTML     []byte
	WatchdogPadding time.Duration
	Now             func() time.Time
}

type pendingAlert struct {
	play    AlertPlayEvent
	rule    Rule
	ttsText string
}

type Service struct {
	ctx   context.Context
	store *Store
	media *MediaStore
	bus   *events.Bus
	synth SpeechSynthesizer
	opts  Options

	wakeCh chan struct{}

	mu           sync.Mutex
	settings     GlobalSettings
	paused       bool
	queue        []pendingAlert
	current      *QueueItem
	currentID    string
	lastPlayed   *pendingAlert
	skipCh       chan struct{}
	completeCh   chan string
	playedCount  int
	skippedCount int
	lastError    string
}

func Register(
	ctx context.Context,
	mux *http.ServeMux,
	db *sql.DB,
	bus *events.Bus,
	synth SpeechSynthesizer,
	opts Options,
) *Service {
	svc := NewService(ctx, db, bus, synth, opts)
	svc.RegisterRoutes(mux)
	svc.Start()
	return svc
}

func NewService(
	ctx context.Context,
	db *sql.DB,
	bus *events.Bus,
	synth SpeechSynthesizer,
	opts Options,
) *Service {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.WatchdogPadding <= 0 {
		opts.WatchdogPadding = defaultWatchdogPadding
	}
	dataDir := opts.DataDir
	if strings.TrimSpace(dataDir) == "" {
		dataDir = filepath.Join(os.TempDir(), "osd-alerts-data")
	}
	store := NewStore(db, opts.Now)
	_ = store.SeedDefaultsIfEmpty(ctx)
	cfg, err := store.GetSettings(ctx)
	if err != nil {
		cfg = DefaultSettings()
	}
	return &Service{
		ctx:      ctx,
		store:    store,
		media:    NewMediaStore(filepath.Join(dataDir, "media", "alerts")),
		bus:      bus,
		synth:    synth,
		opts:     opts,
		wakeCh:   make(chan struct{}, 1),
		settings: cfg,
	}
}

func (s *Service) Store() *Store      { return s.store }
func (s *Service) Media() *MediaStore { return s.media }

func (s *Service) Start() {
	if s.bus != nil {
		ch, unsub := s.bus.Subscribe()
		go s.busLoop(s.ctx, ch, unsub)
	}
	go s.playLoop(s.ctx)
}

func (s *Service) wake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *Service) currentSettings() GlobalSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

func (s *Service) Status() StatusSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	var curCopy *QueueItem
	if s.current != nil {
		c := *s.current
		curCopy = &c
	}
	return StatusSnapshot{
		Enabled:      s.settings.Enabled,
		Paused:       s.paused,
		QueueDepth:   len(s.queue),
		Current:      curCopy,
		HasReplay:    s.lastPlayed != nil,
		PlayedCount:  s.playedCount,
		SkippedCount: s.skippedCount,
		LastError:    s.lastError,
	}
}

func (s *Service) publishStatus() {
	if s.bus == nil {
		return
	}
	data, err := json.Marshal(s.Status())
	if err != nil {
		return
	}
	s.bus.Publish(events.Event{Topic: "alert.status", Data: string(data)})
}

func (s *Service) buildPending(rule Rule, ev IncomingEvent) pendingAlert {
	headline := ExpandTemplate(rule.TextTemplate, ev)
	user := strings.TrimSpace(ev.User)
	if user == "" {
		user = strings.TrimSpace(ev.UserLogin)
	}
	if user == "" {
		user = "Аноним"
	}
	eventType := ev.EventType
	if ev.IsGift && (eventType == "" || eventType == EventDonation) {
		eventType = EventGift
	}
	giftImg := ""
	if ev.IsGift && !rule.GiftHidePhoto {
		giftImg = ValidateGiftImageURL(ev.GiftImageURL)
	}
	giftPrice := ev.GiftPrice
	if ev.IsGift && giftPrice <= 0 {
		giftPrice = ev.Amount
	}
	if rule.GiftHidePrice {
		giftPrice = 0
	}
	play := AlertPlayEvent{
		ID:            randomID("alt"),
		RuleID:        rule.ID,
		RuleName:      rule.Name,
		EventType:     eventType,
		Headline:      headline,
		Message:       strings.TrimSpace(ev.Message),
		User:          user,
		Amount:        ev.Amount,
		Currency:      ev.Currency,
		IsGift:        ev.IsGift,
		GiftName:      ev.GiftName,
		GiftImageURL:  giftImg,
		GiftPrice:     giftPrice,
		HideGiftPhoto: rule.GiftHidePhoto,
		HideGiftPrice: rule.GiftHidePrice,
		MediaURL:      rule.MediaURL,
		MediaKind:     rule.MediaKind,
		MediaSize:     rule.MediaSize,
		SoundURL:      rule.SoundURL,
		Volume:        rule.Volume,
		FontFamily:    rule.FontFamily,
		TextSize:      rule.TextSize,
		TextColor:     rule.TextColor,
		AccentColor:   rule.AccentColor,
		BgColor:       rule.BgColor,
		EnterAnim:     rule.EnterAnim,
		ExitAnim:      rule.ExitAnim,
		DurationMs:    rule.DurationMs,
		IsTest:        ev.IsTest,
		CreatedAt:     s.opts.Now().UTC().Format(time.RFC3339),
	}
	ttsText := ""
	if rule.TTSEngine != TTSOff && metricAmount(ev) >= rule.TTSMinAmount {
		ttsText = BuildTTSText(rule, ev, headline)
	}
	return pendingAlert{
		play:    play,
		rule:    rule,
		ttsText: ttsText,
	}
}

func (s *Service) enqueue(item pendingAlert, front bool) bool {
	s.mu.Lock()
	if len(s.queue) >= maxQueueSize {
		s.mu.Unlock()
		return false
	}
	if front {
		s.queue = append([]pendingAlert{item}, s.queue...)
	} else {
		s.queue = append(s.queue, item)
	}
	s.mu.Unlock()
	s.wake()
	s.publishStatus()
	return true
}

func (s *Service) HandleIncomingEvent(ctx context.Context, ev IncomingEvent) (AlertPlayEvent, bool) {
	cfg := s.currentSettings()
	if !cfg.Enabled && !ev.IsTest {
		return AlertPlayEvent{}, false
	}
	if !ev.IsTest && (ev.EventType == EventDonation || ev.EventType == EventGift || ev.IsGift) {
		if cfg.MinDonationAmount > 0 && metricAmount(ev) < cfg.MinDonationAmount {
			return AlertPlayEvent{}, false
		}
	}
	rules, err := s.store.ListRules(ctx)
	if err != nil {
		return AlertPlayEvent{}, false
	}
	rule, ok := MatchRule(rules, ev)
	if !ok {
		return AlertPlayEvent{}, false
	}
	p := s.buildPending(rule, ev)
	if !s.enqueue(p, false) {
		return AlertPlayEvent{}, false
	}
	return p.play, true
}

func (s *Service) TriggerTest(ctx context.Context, req TestAlertRequest) (AlertPlayEvent, error) {
	eventType := strings.ToLower(strings.TrimSpace(req.EventType))
	if req.IsGift && (eventType == "" || eventType == EventDonation) {
		eventType = EventGift
	}
	if eventType == "" {
		eventType = EventDonation
	}
	user := strings.TrimSpace(req.User)
	if user == "" {
		user = "Тестовый зритель"
	}
	amount := req.Amount
	if amount <= 0 && (eventType == EventDonation || eventType == EventGift) {
		amount = 500
	}
	if amount <= 0 && eventType == EventBits {
		amount = 250
	}
	if amount <= 0 && eventType == EventGiftSub {
		amount = 5
	}
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency == "" {
		if eventType == EventBits {
			currency = "BITS"
		} else if eventType == EventDonation || eventType == EventGift {
			currency = "RUB"
		}
	}
	months := req.Months
	if months <= 0 && eventType == EventResub {
		months = 6
	}
	viewers := req.Viewers
	if viewers <= 0 && eventType == EventRaid {
		viewers = 42
	}
	title := strings.TrimSpace(req.Title)
	if title == "" && (eventType == EventSub || eventType == EventResub || eventType == EventGiftSub) {
		title = "Tier 1"
	}
	if title == "" && eventType == EventRedemption {
		title = "Озвучка сообщения"
	}
	giftName := strings.TrimSpace(req.GiftName)
	if (req.IsGift || eventType == EventGift) && giftName == "" {
		giftName = "Золотой кот"
	}
	giftPrice := req.GiftPrice
	if (req.IsGift || eventType == EventGift) && giftPrice <= 0 {
		giftPrice = amount
	}
	msg := req.Message
	if strings.TrimSpace(msg) == "" {
		switch eventType {
		case EventGift:
			msg = "Тестовый подарок без реального доната!"
		case EventDonation:
			msg = "Тестовое оповещение без реального доната!"
		case EventResub:
			msg = "С тобой уже полгода!"
		case EventBits:
			msg = "Держи битсы!"
		case EventRedemption:
			msg = "Проверка награды за баллы канала."
		}
	}

	ev := IncomingEvent{
		EventType:    eventType,
		User:         user,
		UserLogin:    strings.ToLower(strings.ReplaceAll(user, " ", "_")),
		Amount:       amount,
		AmountBase:   amount,
		Currency:     currency,
		Message:      msg,
		Months:       months,
		Viewers:      viewers,
		Title:        title,
		IsGift:       req.IsGift || eventType == EventGift,
		GiftName:     giftName,
		GiftImageURL: req.GiftImageURL,
		GiftPrice:    giftPrice,
		IsTest:       true,
	}

	var rule Rule
	if strings.TrimSpace(req.RuleID) != "" {
		r, err := s.store.GetRule(ctx, strings.TrimSpace(req.RuleID))
		if err != nil {
			return AlertPlayEvent{}, err
		}
		rule = r
		if ev.EventType == EventDonation && r.EventType != EventDonation {
			ev.EventType = r.EventType
			ev.IsGift = r.EventType == EventGift
		}
	} else {
		rules, err := s.store.ListRules(ctx)
		if err != nil {
			return AlertPlayEvent{}, err
		}
		var ok bool
		rule, ok = MatchRule(rules, ev)
		if !ok {
			return AlertPlayEvent{}, ErrRuleNotFound
		}
	}
	p := s.buildPending(rule, ev)
	if !s.enqueue(p, false) {
		return AlertPlayEvent{}, errors.New("alert queue is full")
	}
	return p.play, nil
}

func (s *Service) SetPaused(paused bool) StatusSnapshot {
	s.mu.Lock()
	s.paused = paused
	s.mu.Unlock()
	if !paused {
		s.wake()
	}
	s.publishStatus()
	return s.Status()
}

func (s *Service) TogglePaused() StatusSnapshot {
	s.mu.Lock()
	s.paused = !s.paused
	paused := s.paused
	s.mu.Unlock()
	if !paused {
		s.wake()
	}
	s.publishStatus()
	return s.Status()
}

func (s *Service) SkipCurrent() bool {
	s.mu.Lock()
	skipCh := s.skipCh
	id := s.currentID
	if skipCh == nil {
		s.mu.Unlock()
		return false
	}
	s.skippedCount++
	s.mu.Unlock()
	select {
	case skipCh <- struct{}{}:
	default:
	}
	if s.bus != nil {
		data, _ := json.Marshal(map[string]string{"id": id})
		s.bus.Publish(events.Event{Topic: "alert.skip", Data: string(data)})
	}
	s.publishStatus()
	return true
}

func (s *Service) ClearQueue() {
	s.mu.Lock()
	s.queue = nil
	skipCh := s.skipCh
	s.mu.Unlock()
	if skipCh != nil {
		select {
		case skipCh <- struct{}{}:
		default:
		}
	}
	if s.bus != nil {
		data, _ := json.Marshal(map[string]string{"clear": "true"})
		s.bus.Publish(events.Event{Topic: "alert.skip", Data: string(data)})
	}
	s.publishStatus()
}

func (s *Service) ReplayLast() (AlertPlayEvent, error) {
	s.mu.Lock()
	last := s.lastPlayed
	s.mu.Unlock()
	if last == nil {
		return AlertPlayEvent{}, ErrNothingReplay
	}
	cp := *last
	cp.play.ID = randomID("alt")
	cp.play.CreatedAt = s.opts.Now().UTC().Format(time.RFC3339)
	if !s.enqueue(cp, true) {
		return AlertPlayEvent{}, errors.New("alert queue is full")
	}
	return cp.play, nil
}

func (s *Service) Complete(id string) {
	s.mu.Lock()
	ch := s.completeCh
	curID := s.currentID
	s.mu.Unlock()
	if ch == nil || (id != "" && curID != id) {
		return
	}
	select {
	case ch <- id:
	default:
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
			case "donation":
				var d struct {
					DonorName    string  `json:"donorName"`
					Amount       float64 `json:"amount"`
					Currency     string  `json:"currency"`
					AmountBase   float64 `json:"amountBase"`
					Message      string  `json:"message"`
					IsGift       bool    `json:"isGift"`
					GiftName     string  `json:"giftName"`
					GiftImageURL string  `json:"giftImageUrl"`
					GiftPrice    float64 `json:"giftPrice"`
					IsTest       bool    `json:"isTest"`
				}
				if json.Unmarshal([]byte(ev.Data), &d) != nil {
					continue
				}
				evType := EventDonation
				if d.IsGift {
					evType = EventGift
				}
				s.HandleIncomingEvent(ctx, IncomingEvent{
					EventType:    evType,
					User:         d.DonorName,
					Amount:       d.Amount,
					AmountBase:   d.AmountBase,
					Currency:     d.Currency,
					Message:      d.Message,
					IsGift:       d.IsGift,
					GiftName:     d.GiftName,
					GiftImageURL: d.GiftImageURL,
					GiftPrice:    d.GiftPrice,
					IsTest:       d.IsTest,
				})
			case "channel.event":
				var ce struct {
					Type     string `json:"type"`
					User     string `json:"user"`
					Amount   string `json:"amount"`
					Currency string `json:"currency"`
					Months   int    `json:"months"`
					Viewers  int    `json:"viewers"`
					Title    string `json:"title"`
					Message  string `json:"message"`
				}
				if json.Unmarshal([]byte(ev.Data), &ce) != nil {
					continue
				}
				// Skip donation channel.event because the canonical "donation" topic already triggers alerts.
				if ce.Type == EventDonation || ce.Type == "stream_online" || ce.Type == "stream_offline" {
					continue
				}
				amt, _ := strconv.ParseFloat(strings.TrimSpace(ce.Amount), 64)
				s.HandleIncomingEvent(ctx, IncomingEvent{
					EventType: ce.Type,
					User:      ce.User,
					Amount:    amt,
					Currency:  ce.Currency,
					Months:    ce.Months,
					Viewers:   ce.Viewers,
					Title:     ce.Title,
					Message:   ce.Message,
				})
			}
		}
	}
}

func (s *Service) playLoop(ctx context.Context) {
	for {
		s.mu.Lock()
		if s.paused || len(s.queue) == 0 {
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-s.wakeCh:
				continue
			}
		}
		item := s.queue[0]
		s.queue = s.queue[1:]
		skipCh := make(chan struct{}, 1)
		completeCh := make(chan string, 1)
		s.currentID = item.play.ID
		s.current = &QueueItem{
			ID:        item.play.ID,
			RuleID:    item.play.RuleID,
			RuleName:  item.play.RuleName,
			EventType: item.play.EventType,
			Headline:  item.play.Headline,
			User:      item.play.User,
			IsTest:    item.play.IsTest,
		}
		lastCopy := item
		s.lastPlayed = &lastCopy
		s.skipCh = skipCh
		s.completeCh = completeCh
		s.mu.Unlock()

		// Optional alert TTS synthesis runs without holding s.mu.
		if item.ttsText != "" && item.rule.TTSEngine != TTSOff {
			if s.synth != nil {
				engineID := item.rule.TTSEngine
				if engineID == TTSProvider {
					engineID = ""
				}
				synthCtx, synthCancel := context.WithTimeout(ctx, 12*time.Second)
				tev, err := s.synth.SynthesizeForAlert(synthCtx, engineID, item.ttsText)
				synthCancel()
				if err == nil {
					item.play.TTSMode = tev.Mode
					item.play.TTSAudioURL = tev.AudioURL
					item.play.TTSText = tev.Text
					item.play.TTSVolume = tev.Volume
					item.play.TTSRate = tev.Rate
				} else {
					s.mu.Lock()
					s.lastError = "Ошибка TTS алерта: " + clampRunes(err.Error(), 120)
					s.mu.Unlock()
				}
			} else {
				item.play.TTSMode = "browser"
				item.play.TTSText = item.ttsText
				item.play.TTSVolume = item.rule.Volume
				item.play.TTSRate = 1
			}
		}

		select {
		case <-skipCh:
			s.clearCurrent()
			s.publishStatus()
			continue
		default:
		}

		s.mu.Lock()
		s.playedCount++
		s.mu.Unlock()

		if s.bus != nil {
			if data, err := json.Marshal(item.play); err == nil {
				s.bus.Publish(events.Event{Topic: "alert.play", Data: string(data)})
			}
		}
		s.publishStatus()

		waitDur := time.Duration(item.play.DurationMs)*time.Millisecond + s.opts.WatchdogPadding
		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			s.clearCurrent()
			return
		case <-skipCh:
			timer.Stop()
		case <-completeCh:
			timer.Stop()
		case <-timer.C:
		}
		s.clearCurrent()
		s.publishStatus()
	}
}

func (s *Service) clearCurrent() {
	s.mu.Lock()
	s.current = nil
	s.currentID = ""
	s.skipCh = nil
	s.completeCh = nil
	s.mu.Unlock()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /overlay/donate/alerts", s.handleOverlay)
	mux.HandleFunc("GET /alerts/rules", s.handleGetRules)
	mux.HandleFunc("PUT /alerts/rules", s.handlePutRules)
	mux.HandleFunc("POST /alerts/rules", s.handleCreateRule)
	mux.HandleFunc("PUT /alerts/rules/{id}", s.handleUpdateRule)
	mux.HandleFunc("DELETE /alerts/rules/{id}", s.handleDeleteRule)
	mux.HandleFunc("GET /alerts/status", s.handleGetStatus)
	mux.HandleFunc("POST /alerts/test", s.handleTest)
	mux.HandleFunc("POST /alerts/queue/pause", s.handlePause)
	mux.HandleFunc("POST /alerts/queue/skip", s.handleSkip)
	mux.HandleFunc("POST /alerts/queue/replay", s.handleReplay)
	mux.HandleFunc("POST /alerts/queue/clear", s.handleClear)
	mux.HandleFunc("POST /alerts/complete", s.handleComplete)
	mux.HandleFunc("POST /alerts/import", s.handleImport)
	mux.HandleFunc("GET /alerts/media", s.handleListMedia)
	mux.HandleFunc("POST /alerts/media", s.handleUploadMedia)
	mux.HandleFunc("DELETE /alerts/media/{name}", s.handleDeleteMedia)
	mux.HandleFunc("GET /alerts/media/{name}", s.handleServeMedia)
}

func (s *Service) handleOverlay(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.opts.OverlayHTML)
}

func (s *Service) handleGetRules(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.store.GetSettings(r.Context())
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	rules, err := s.store.ListRules(r.Context())
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, RulesResponse{Settings: cfg, Rules: rules})
}

func (s *Service) handlePutRules(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	var payload RulesUpdatePayload
	if err := json.Unmarshal(body, &payload); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if payload.Settings == nil && len(payload.Rules) == 0 {
		var single Rule
		if err := json.Unmarshal(body, &single); err != nil || single.EventType == "" {
			http.Error(w, "invalid payload", http.StatusBadRequest)
			return
		}
		if _, err := s.store.UpsertRule(r.Context(), single); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.publishStatus()
		s.handleGetRules(w, r)
		return
	}
	if payload.Settings != nil {
		saved, err := s.store.SaveSettings(r.Context(), *payload.Settings)
		if err != nil {
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		s.settings = saved
		s.mu.Unlock()
	}
	if payload.Rules != nil {
		if _, err := s.store.ReplaceRules(r.Context(), payload.Rules); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	s.publishStatus()
	s.handleGetRules(w, r)
}

func (s *Service) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	var rule Rule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	saved, err := s.store.UpsertRule(r.Context(), rule)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.publishStatus()
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Service) handleUpdateRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !IsValidRuleID(id) {
		http.Error(w, "invalid rule id", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	var rule Rule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	rule.ID = id
	saved, err := s.store.UpsertRule(r.Context(), rule)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.publishStatus()
	writeJSON(w, http.StatusOK, saved)
}

func (s *Service) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteRule(r.Context(), r.PathValue("id")); err != nil {
		if errors.Is(err, ErrRuleNotFound) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	s.publishStatus()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleGetStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Status())
}

func (s *Service) handleTest(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	var req TestAlertRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	play, err := s.TriggerTest(r.Context(), req)
	if err != nil {
		if errors.Is(err, ErrRuleNotFound) {
			http.Error(w, "no matching rule", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusAccepted, play)
}

func (s *Service) handlePause(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var body struct {
		Paused *bool `json:"paused"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	var st StatusSnapshot
	if body.Paused != nil {
		st = s.SetPaused(*body.Paused)
	} else {
		st = s.TogglePaused()
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Service) handleSkip(w http.ResponseWriter, _ *http.Request) {
	skipped := s.SkipCurrent()
	writeJSON(w, http.StatusOK, map[string]any{"skipped": skipped, "status": s.Status()})
}

func (s *Service) handleReplay(w http.ResponseWriter, _ *http.Request) {
	play, err := s.ReplayLast()
	if err != nil {
		if errors.Is(err, ErrNothingReplay) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusAccepted, play)
}

func (s *Service) handleClear(w http.ResponseWriter, _ *http.Request) {
	s.ClearQueue()
	writeJSON(w, http.StatusOK, s.Status())
}

func (s *Service) handleComplete(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var body struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.Complete(strings.TrimSpace(body.ID))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req ImportRulesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	raw, err := json.Marshal(req.Payload)
	if err != nil {
		http.Error(w, "invalid payload", http.StatusBadRequest)
		return
	}
	if str, ok := req.Payload.(string); ok {
		raw = []byte(str)
	}
	src, imported, err := ImportRules(req.Source, raw)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Replace {
		saved, err := s.store.ReplaceRules(r.Context(), imported)
		if err != nil {
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		}
		s.publishStatus()
		writeJSON(w, http.StatusOK, ImportRulesResult{Source: src, Imported: len(imported), Rules: saved})
		return
	}
	for _, rule := range imported {
		if _, err := s.store.UpsertRule(r.Context(), rule); err != nil {
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		}
	}
	all, _ := s.store.ListRules(r.Context())
	s.publishStatus()
	writeJSON(w, http.StatusOK, ImportRulesResult{Source: src, Imported: len(imported), Rules: all})
}

func (s *Service) handleListMedia(w http.ResponseWriter, _ *http.Request) {
	files, err := s.media.List()
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

func (s *Service) handleUploadMedia(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, MaxMediaFileBytes+128*1024)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, ErrMediaTooLarge.Error(), http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid multipart upload", http.StatusBadRequest)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing file field", http.StatusBadRequest)
		return
	}
	defer file.Close()
	saved, err := s.media.SaveUpload(header.Filename, file)
	if err != nil {
		switch {
		case errors.Is(err, ErrMediaTooLarge):
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		default:
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
		return
	}
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Service) handleDeleteMedia(w http.ResponseWriter, r *http.Request) {
	if err := s.media.Delete(r.PathValue("name")); err != nil {
		if errors.Is(err, ErrMediaNotFound) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleServeMedia(w http.ResponseWriter, r *http.Request) {
	s.media.ServeHTTPFile(w, r, r.PathValue("name"))
}
