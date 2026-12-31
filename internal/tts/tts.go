package tts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/bot"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/chat"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/twitch"
)

const (
	maxQueueSize           = 64
	audioRingSize          = 16
	maxTTSBodyBytes        = 16384
	defaultWatchdogPadding = 3 * time.Second
	maxWatchdogWait        = 35 * time.Second
	defaultUnknownWait     = 6 * time.Second
)

type sessionSource interface {
	Session() twitch.Session
	AccessToken(ctx context.Context) (string, error)
	RefreshToken(ctx context.Context) (string, error)
	OnChange(fn func(twitch.Session)) func()
}

type Options struct {
	DataDir                   string
	OverlayHTML               []byte
	HTTPClient                *http.Client
	YandexURL                 string
	VoicesBaseURL             string
	PiperArchiveURL           string
	WSURL                     string
	SubscriptionsURL          string
	AllowInsecureDownloadURLs bool
	DisableRedemptionEventSub bool
	Engines                   map[string]Engine
	WatchdogPadding           time.Duration
	Now                       func() time.Time
}

type QueueItem struct {
	ID        string `json:"id"`
	Author    string `json:"author"`
	Login     string `json:"login,omitempty"`
	Text      string `json:"text"`
	Engine    string `json:"engine"`
	Source    string `json:"source"`
	CreatedAt string `json:"createdAt"`
}

type PlayEvent struct {
	ID         string  `json:"id"`
	Author     string  `json:"author"`
	Text       string  `json:"text"`
	Engine     string  `json:"engine"`
	Mode       string  `json:"mode"`
	AudioURL   string  `json:"audioUrl,omitempty"`
	Volume     float64 `json:"volume"`
	Rate       float64 `json:"rate"`
	DurationMs int64   `json:"durationMs"`
}

type Status struct {
	Enabled         bool       `json:"enabled"`
	Paused          bool       `json:"paused"`
	Engine          string     `json:"engine"`
	TriggerMode     string     `json:"triggerMode"`
	Volume          float64    `json:"volume"`
	SpeechRate      float64    `json:"speechRate"`
	QueueDepth      int        `json:"queueDepth"`
	Current         *QueueItem `json:"current,omitempty"`
	PlayedCount     int        `json:"playedCount"`
	SkippedCount    int        `json:"skippedCount"`
	LastError       string     `json:"lastError,omitempty"`
	PiperInstalled  bool       `json:"piperInstalled"`
	RewardConnected bool       `json:"rewardConnected"`
	RewardState     string     `json:"rewardState"`
}

type audioEntry struct {
	data        []byte
	contentType string
}

type Service struct {
	ctx       context.Context
	store     *Store
	bus       *events.Bus
	auth      sessionSource
	emotes    EmoteLookup
	piper     *PiperEngine
	engines   map[string]Engine
	cooldowns *bot.CooldownTracker
	opts      Options

	wakeCh chan struct{}

	mu              sync.Mutex
	settings        Settings
	queue           []QueueItem
	current         *QueueItem
	currentCancel   context.CancelFunc
	skipCh          chan struct{}
	completeCh      chan string
	playedCount     int
	skippedCount    int
	lastError       string
	audioRing       [audioRingSize]string
	audioPos        int
	audioMap        map[string]audioEntry
	rewardKey       string
	rewardGen       uint64
	rewardCancel    context.CancelFunc
	rewardDone      chan struct{}
	rewardConnected bool
	rewardState     string
}

// Register wires TTS routes, !ttsskip command, event listeners, Channel Point EventSub, and serial playback worker.
func Register(
	ctx context.Context,
	mux *http.ServeMux,
	db *sql.DB,
	bus *events.Bus,
	auth *twitch.Auth,
	botSvc *bot.Service,
	emotes EmoteLookup,
	opts Options,
) *Service {
	var src sessionSource
	if auth != nil {
		src = auth
	}
	return register(ctx, mux, db, bus, src, botSvc, emotes, opts)
}

func register(
	ctx context.Context,
	mux *http.ServeMux,
	db *sql.DB,
	bus *events.Bus,
	auth sessionSource,
	botSvc *bot.Service,
	emotes EmoteLookup,
	opts Options,
) *Service {
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	if opts.WatchdogPadding <= 0 {
		opts.WatchdogPadding = defaultWatchdogPadding
	}
	store := NewStore(db)
	initial, err := store.GetSettings(ctx)
	if err != nil {
		initial = DefaultSettings()
	}
	piper := newPiperEngine(opts)
	engines := map[string]Engine{
		EnginePiper:   piper,
		EngineVosk:    &VoskEngine{},
		EngineYandex:  newYandexEngine(opts),
		EngineBrowser: &BrowserEngine{},
	}
	for id, eng := range opts.Engines {
		if eng != nil {
			engines[id] = eng
		}
	}

	svc := &Service{
		ctx:         ctx,
		store:       store,
		bus:         bus,
		auth:        auth,
		emotes:      emotes,
		piper:       piper,
		engines:     engines,
		cooldowns:   bot.NewCooldownTracker(),
		opts:        opts,
		wakeCh:      make(chan struct{}, 1),
		settings:    initial,
		audioMap:    make(map[string]audioEntry, audioRingSize),
		rewardState: string(twitch.StateDisconnected),
	}

	if botSvc != nil {
		_ = botSvc.RegisterBuiltin(bot.BuiltinCommand{
			Trigger:        "!ttsskip",
			Description:    "Пропустить текущее TTS-сообщение",
			Group:          "tts",
			Permission:     bot.RoleModerator,
			CooldownGlobal: 1,
			CooldownUser:   1,
			Handler: func(context.Context, bot.Invocation) (string, error) {
				if svc.SkipCurrent() {
					return "Текущая озвучка пропущена.", nil
				}
				return "Сейчас ничего не озвучивается.", nil
			},
		})
	}

	svc.registerRoutes(mux)

	if bus != nil {
		go svc.busLoop(ctx)
	}
	go svc.playLoop(ctx)

	if auth != nil {
		unsub := auth.OnChange(func(twitch.Session) {
			svc.reconcileRedemptions()
		})
		svc.reconcileRedemptions()
		go func() {
			<-ctx.Done()
			unsub()
			svc.stopRedemptions()
		}()
	}
	return svc
}

func (s *Service) Store() *Store { return s.store }

func (s *Service) currentSettings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

func (s *Service) wake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *Service) storeAudio(id string, data []byte, contentType string) {
	s.mu.Lock()
	if old := s.audioRing[s.audioPos]; old != "" {
		delete(s.audioMap, old)
	}
	s.audioRing[s.audioPos] = id
	s.audioMap[id] = audioEntry{data: data, contentType: contentType}
	s.audioPos = (s.audioPos + 1) % audioRingSize
	s.mu.Unlock()
}

func (s *Service) loadAudio(id string) (audioEntry, bool) {
	s.mu.Lock()
	entry, ok := s.audioMap[id]
	s.mu.Unlock()
	return entry, ok
}

// SynthesizeForAlert synthesizes text for an alert overlay using the requested engine
// regardless of whether live chat TTS is enabled.
func (s *Service) SynthesizeForAlert(ctx context.Context, engineID, text string) (PlayEvent, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return PlayEvent{}, errors.New("empty alert TTS text")
	}
	if utf8.RuneCountInString(text) > 500 {
		text = string([]rune(text)[:500])
	}
	cfg := s.currentSettings()
	engineID = strings.ToLower(strings.TrimSpace(engineID))
	if engineID == "" {
		engineID = cfg.Engine
	}
	engine, ok := s.engines[engineID]
	if !ok {
		engine = s.engines[EngineBrowser]
		engineID = EngineBrowser
	}
	var yandexKey string
	if engineID == EngineYandex {
		yandexKey, _ = s.store.YandexAPIKey(ctx)
	}
	res, err := engine.Synthesize(ctx, SynthesizeRequest{
		Text:      text,
		Settings:  cfg,
		YandexKey: yandexKey,
	})
	if err != nil {
		return PlayEvent{}, err
	}
	id := "alert-tts-" + strings.ToLower(rand.Text())[:10]
	ev := PlayEvent{
		ID:         id,
		Text:       text,
		Engine:     engineID,
		Mode:       "browser",
		Volume:     cfg.Volume,
		Rate:       cfg.SpeechRate,
		DurationMs: res.Duration.Milliseconds(),
	}
	if len(res.Audio) > 0 && res.ContentType != "" {
		s.storeAudio(id, res.Audio, res.ContentType)
		ev.Mode = "audio"
		ev.AudioURL = "/tts/audio/" + id
	}
	return ev, nil
}

func (s *Service) Enqueue(item QueueItem) bool {
	if strings.TrimSpace(item.Text) == "" {
		return false
	}
	if item.ID == "" {
		item.ID = "tts-" + strings.ToLower(rand.Text())[:12]
	}
	if item.CreatedAt == "" {
		item.CreatedAt = s.opts.Now().UTC().Format(time.RFC3339)
	}
	s.mu.Lock()
	if len(s.queue) >= maxQueueSize {
		s.mu.Unlock()
		return false
	}
	if item.Engine == "" {
		item.Engine = s.settings.Engine
	}
	s.queue = append(s.queue, item)
	s.mu.Unlock()
	s.wake()
	s.publishStatus()
	return true
}

func (s *Service) EnqueueTest(text, author string) (QueueItem, bool) {
	clean := normalizeSpeechText(text)
	if clean == "" {
		clean = "Привет! Проверка озвучки чата работает."
	}
	if utf8.RuneCountInString(clean) > 300 {
		r := []rune(clean)
		clean = string(r[:300])
	}
	if strings.TrimSpace(author) == "" {
		author = "Тест"
	}
	item := QueueItem{
		ID:        "tts-" + strings.ToLower(rand.Text())[:12],
		Author:    strings.TrimSpace(author),
		Text:      clean,
		Engine:    s.currentSettings().Engine,
		Source:    "test",
		CreatedAt: s.opts.Now().UTC().Format(time.RFC3339),
	}
	if !s.Enqueue(item) {
		return QueueItem{}, false
	}
	return item, true
}

func (s *Service) SkipCurrent() bool {
	s.mu.Lock()
	if s.current == nil {
		s.mu.Unlock()
		return false
	}
	id := s.current.ID
	cancel := s.currentCancel
	skipCh := s.skipCh
	s.skippedCount++
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if skipCh != nil {
		select {
		case skipCh <- struct{}{}:
		default:
		}
	}
	if s.bus != nil {
		data, _ := json.Marshal(map[string]string{"id": id})
		s.bus.Publish(events.Event{Topic: "tts.skip", Data: string(data)})
	}
	s.publishStatus()
	return true
}

func (s *Service) ClearQueue() int {
	s.mu.Lock()
	removed := len(s.queue)
	s.queue = nil
	hasCurrent := s.current != nil
	var id string
	if hasCurrent {
		id = s.current.ID
	}
	cancel := s.currentCancel
	skipCh := s.skipCh
	s.mu.Unlock()

	if hasCurrent {
		if cancel != nil {
			cancel()
		}
		if skipCh != nil {
			select {
			case skipCh <- struct{}{}:
			default:
			}
		}
		if s.bus != nil {
			data, _ := json.Marshal(map[string]string{"id": id, "clear": "true"})
			s.bus.Publish(events.Event{Topic: "tts.skip", Data: string(data)})
		}
	}
	s.publishStatus()
	return removed
}

func (s *Service) MarkComplete(id string) bool {
	s.mu.Lock()
	if s.current == nil || (id != "" && s.current.ID != id) {
		s.mu.Unlock()
		return false
	}
	ch := s.completeCh
	s.mu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- id:
		return true
	default:
		return false
	}
}

func (s *Service) statusSnapshot() Status {
	s.mu.Lock()
	cfg := s.settings
	var cur *QueueItem
	if s.current != nil {
		cp := *s.current
		cur = &cp
	}
	st := Status{
		Enabled:         cfg.Enabled,
		Paused:          cfg.Paused,
		Engine:          cfg.Engine,
		TriggerMode:     cfg.TriggerMode,
		Volume:          cfg.Volume,
		SpeechRate:      cfg.SpeechRate,
		QueueDepth:      len(s.queue),
		Current:         cur,
		PlayedCount:     s.playedCount,
		SkippedCount:    s.skippedCount,
		LastError:       s.lastError,
		RewardConnected: s.rewardConnected,
		RewardState:     s.rewardState,
	}
	s.mu.Unlock()
	_, ok := s.piper.ResolveBinary(cfg.PiperBinPath)
	st.PiperInstalled = ok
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
	s.bus.Publish(events.Event{Topic: "tts.state", Data: string(data)})
}

func (s *Service) publishSettings(cfg Settings) {
	if s.bus == nil {
		return
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return
	}
	s.bus.Publish(events.Event{Topic: "tts.settings", Data: string(data)})
}

func (s *Service) playLoop(ctx context.Context) {
	for {
		s.mu.Lock()
		if s.settings.Paused || len(s.queue) == 0 {
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-s.wakeCh:
			}
			continue
		}
		item := s.queue[0]
		s.queue = s.queue[1:]
		cfg := s.settings
		engineID := item.Engine
		if engineID == "" {
			engineID = cfg.Engine
		}
		engine, ok := s.engines[engineID]
		if !ok {
			engine = s.engines[EngineBrowser]
			engineID = EngineBrowser
		}
		synthCtx, synthCancel := context.WithCancel(ctx)
		skipCh := make(chan struct{}, 1)
		completeCh := make(chan string, 1)
		curCopy := item
		curCopy.Engine = engineID
		s.current = &curCopy
		s.currentCancel = synthCancel
		s.skipCh = skipCh
		s.completeCh = completeCh
		s.mu.Unlock()
		s.publishStatus()

		var yandexKey string
		if engineID == EngineYandex {
			yandexKey, _ = s.store.YandexAPIKey(synthCtx)
		}
		res, err := engine.Synthesize(synthCtx, SynthesizeRequest{
			Text:      item.Text,
			Settings:  cfg,
			YandexKey: yandexKey,
		})
		synthCancel()

		if ctx.Err() != nil {
			s.clearCurrent()
			return
		}
		if err != nil {
			// Skip cancelled synthesis silently; record real engine errors.
			if !errors.Is(err, context.Canceled) {
				s.mu.Lock()
				s.lastError = sanitizeTTSError(err.Error())
				s.mu.Unlock()
			}
			s.clearCurrent()
			s.publishStatus()
			continue
		}

		select {
		case <-skipCh:
			s.clearCurrent()
			s.publishStatus()
			continue
		default:
		}

		ev := PlayEvent{
			ID:         item.ID,
			Author:     item.Author,
			Text:       item.Text,
			Engine:     engineID,
			Mode:       "browser",
			Volume:     cfg.Volume,
			Rate:       cfg.SpeechRate,
			DurationMs: res.Duration.Milliseconds(),
		}
		if len(res.Audio) > 0 && res.ContentType != "" {
			s.storeAudio(item.ID, res.Audio, res.ContentType)
			ev.Mode = "audio"
			ev.AudioURL = "/tts/audio/" + item.ID
		}

		s.mu.Lock()
		s.lastError = ""
		s.playedCount++
		s.mu.Unlock()

		if s.bus != nil {
			payload, _ := json.Marshal(ev)
			s.bus.Publish(events.Event{Topic: "tts.play", Data: string(payload)})
		}
		s.publishStatus()

		waitDur := res.Duration
		if waitDur <= 0 {
			waitDur = defaultUnknownWait
		}
		waitDur += s.opts.WatchdogPadding
		if waitDur > maxWatchdogWait {
			waitDur = maxWatchdogWait
		}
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
	s.currentCancel = nil
	s.skipCh = nil
	s.completeCh = nil
	s.mu.Unlock()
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
				s.HandleChatMessage(ctx, msg)
			case "channel.redemption":
				var rev RedemptionEvent
				if err := json.Unmarshal([]byte(ev.Data), &rev); err != nil {
					continue
				}
				s.HandleRedemption(ctx, rev)
			}
		}
	}
}

func (s *Service) emoteCodes() map[string]struct{} {
	if s.emotes == nil {
		return nil
	}
	return s.emotes.EmoteCodes()
}

func (s *Service) HandleChatMessage(ctx context.Context, msg chat.Message) FilterResult {
	cfg := s.currentSettings()
	role := bot.RoleFromBadges(msg.Badges)
	if s.auth != nil {
		sess := s.auth.Session()
		if sess.Active && sess.Login != "" && strings.EqualFold(msg.Login, sess.Login) {
			role = bot.RoleBroadcaster
		}
	}
	banned := s.store.IsBanned(ctx, msg.Login)
	res := FilterChatMessage(msg, cfg, role, banned, s.emoteCodes(), s.opts.Now().UTC(), s.cooldowns)
	if !res.Accepted {
		return res
	}
	author := msg.Author
	if author == "" {
		author = msg.Login
	}
	s.Enqueue(QueueItem{
		Author: author,
		Login:  msg.Login,
		Text:   res.Text,
		Engine: cfg.Engine,
		Source: "chat",
	})
	return res
}

func (s *Service) HandleRedemption(ctx context.Context, rev RedemptionEvent) FilterResult {
	cfg := s.currentSettings()
	banned := s.store.IsBanned(ctx, rev.UserLogin)
	res := FilterRedemption(rev, cfg, banned, s.emoteCodes(), s.opts.Now().UTC(), s.cooldowns)
	if !res.Accepted {
		return res
	}
	author := rev.UserName
	if author == "" {
		author = rev.UserLogin
	}
	s.Enqueue(QueueItem{
		Author: author,
		Login:  rev.UserLogin,
		Text:   res.Text,
		Engine: cfg.Engine,
		Source: "reward",
	})
	return res
}

func (s *Service) stopRedemptions() {
	s.mu.Lock()
	cancel := s.rewardCancel
	done := s.rewardDone
	s.rewardKey = ""
	s.rewardGen++
	s.rewardCancel = nil
	s.rewardDone = nil
	s.rewardConnected = false
	s.rewardState = string(twitch.StateDisconnected)
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (s *Service) reconcileRedemptions() {
	if s.opts.DisableRedemptionEventSub || s.auth == nil || s.ctx.Err() != nil {
		s.stopRedemptions()
		return
	}
	sess := s.auth.Session()
	cfg := s.currentSettings()
	shouldRun := sess.Active && sess.UserID != "" && sess.HasScope(twitch.ScopeReadRedemptions) && cfg.Enabled && cfg.TriggerMode == TriggerReward
	if !shouldRun {
		s.stopRedemptions()
		s.publishStatus()
		return
	}
	key := sess.ClientID + ":" + sess.UserID
	s.mu.Lock()
	if s.rewardKey == key && s.rewardCancel != nil {
		s.mu.Unlock()
		return
	}
	oldCancel := s.rewardCancel
	oldDone := s.rewardDone
	s.rewardGen++
	gen := s.rewardGen
	s.rewardKey = key
	runCtx, cancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	s.rewardCancel = cancel
	s.rewardDone = done
	s.rewardState = string(twitch.StateConnecting)
	s.rewardConnected = false
	s.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldDone != nil {
		<-oldDone
	}
	s.publishStatus()

	subs := []twitch.SubscriptionSpec{
		{
			Type:      "channel.channel_points_custom_reward_redemption.add",
			Version:   "1",
			Condition: map[string]string{"broadcaster_user_id": sess.UserID},
		},
	}

	go func() {
		defer close(done)
		twitch.RunEventSub(runCtx, twitch.EventSubConfig{
			WSURL:            s.opts.WSURL,
			SubscriptionsURL: s.opts.SubscriptionsURL,
			ClientID:         sess.ClientID,
			HTTPClient:       s.opts.HTTPClient,
			Subscriptions:    subs,
			Token: func(ctx context.Context, forceRefresh bool) (string, error) {
				if forceRefresh {
					return s.auth.RefreshToken(ctx)
				}
				return s.auth.AccessToken(ctx)
			},
			OnNotification: func(n twitch.Notification) {
				if n.SubscriptionType != "channel.channel_points_custom_reward_redemption.add" {
					return
				}
				var payload struct {
					ID        string `json:"id"`
					UserLogin string `json:"user_login"`
					UserName  string `json:"user_name"`
					UserInput string `json:"user_input"`
					Reward    struct {
						ID    string `json:"id"`
						Title string `json:"title"`
					} `json:"reward"`
				}
				if json.Unmarshal(n.Event, &payload) != nil {
					return
				}
				s.HandleRedemption(s.ctx, RedemptionEvent{
					ID:          payload.ID,
					RewardID:    payload.Reward.ID,
					RewardTitle: payload.Reward.Title,
					UserLogin:   payload.UserLogin,
					UserName:    payload.UserName,
					UserInput:   payload.UserInput,
				})
			},
			OnStatus: func(cs twitch.ConnectionStatus) {
				s.mu.Lock()
				if s.rewardGen != gen {
					s.mu.Unlock()
					return
				}
				s.rewardState = string(cs.State)
				s.rewardConnected = cs.State == twitch.StateConnected
				s.mu.Unlock()
				s.publishStatus()
			},
		})
	}()
}

func sanitizeTTSError(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ")
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > 160 {
		r := []rune(s)
		return string(r[:160])
	}
	return s
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTTSBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}

func writeTTSError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, sanitizeTTSError(err.Error()), http.StatusInternalServerError)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /overlay/tts", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(s.opts.OverlayHTML)
	})

	mux.HandleFunc("GET /tts/settings", func(w http.ResponseWriter, r *http.Request) {
		cfg, err := s.store.GetSettings(r.Context())
		if err != nil {
			http.Error(w, "Could not load TTS settings", http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		s.settings = cfg
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, cfg)
	})

	mux.HandleFunc("PUT /tts/settings", func(w http.ResponseWriter, r *http.Request) {
		var upd SettingsUpdate
		if err := decodeJSON(w, r, &upd); err != nil {
			http.Error(w, "Invalid TTS settings payload", http.StatusBadRequest)
			return
		}
		saved, err := s.store.SaveSettings(r.Context(), upd)
		if err != nil {
			writeTTSError(w, err)
			return
		}
		s.mu.Lock()
		s.settings = saved
		s.mu.Unlock()
		s.publishSettings(saved)
		s.publishStatus()
		if !saved.Paused {
			s.wake()
		}
		s.reconcileRedemptions()
		writeJSON(w, http.StatusOK, saved)
	})

	mux.HandleFunc("GET /tts/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.statusSnapshot())
	})

	mux.HandleFunc("POST /tts/pause", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Paused *bool `json:"paused"`
		}
		if err := decodeJSON(w, r, &req); err != nil || req.Paused == nil {
			http.Error(w, "Invalid pause payload", http.StatusBadRequest)
			return
		}
		saved, err := s.store.SetPaused(r.Context(), *req.Paused)
		if err != nil {
			http.Error(w, "Could not update TTS pause state", http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		s.settings = saved
		s.mu.Unlock()
		if !saved.Paused {
			s.wake()
		}
		s.publishSettings(saved)
		s.publishStatus()
		writeJSON(w, http.StatusOK, s.statusSnapshot())
	})

	mux.HandleFunc("POST /tts/skip", func(w http.ResponseWriter, r *http.Request) {
		skipped := s.SkipCurrent()
		writeJSON(w, http.StatusOK, map[string]any{"skipped": skipped, "status": s.statusSnapshot()})
	})

	mux.HandleFunc("POST /tts/clear", func(w http.ResponseWriter, r *http.Request) {
		removed := s.ClearQueue()
		writeJSON(w, http.StatusOK, map[string]any{"removed": removed, "status": s.statusSnapshot()})
	})

	mux.HandleFunc("POST /tts/test", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text   string `json:"text"`
			Author string `json:"author"`
		}
		if r.Body != nil && r.ContentLength != 0 {
			if err := decodeJSON(w, r, &req); err != nil {
				http.Error(w, "Invalid test payload", http.StatusBadRequest)
				return
			}
		}
		item, ok := s.EnqueueTest(req.Text, req.Author)
		if !ok {
			http.Error(w, "TTS queue is full", http.StatusTooManyRequests)
			return
		}
		writeJSON(w, http.StatusAccepted, item)
	})

	mux.HandleFunc("POST /tts/complete", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "Invalid completion payload", http.StatusBadRequest)
			return
		}
		ok := s.MarkComplete(req.ID)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": ok})
	})

	mux.HandleFunc("GET /tts/audio/{id}", func(w http.ResponseWriter, r *http.Request) {
		entry, ok := s.loadAudio(r.PathValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", entry.contentType)
		_, _ = w.Write(entry.data)
	})

	mux.HandleFunc("GET /tts/bans", func(w http.ResponseWriter, r *http.Request) {
		bans, err := s.store.ListBans(r.Context())
		if err != nil {
			http.Error(w, "Could not list TTS bans", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"bans": bans})
	})

	mux.HandleFunc("POST /tts/bans", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Login  string `json:"login"`
			Reason string `json:"reason"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "Invalid ban payload", http.StatusBadRequest)
			return
		}
		entry, err := s.store.AddBan(r.Context(), req.Login, req.Reason)
		if err != nil {
			writeTTSError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, entry)
	})

	mux.HandleFunc("DELETE /tts/bans/{login}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.store.DeleteBan(r.Context(), r.PathValue("login")); err != nil {
			writeTTSError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /tts/voices", func(w http.ResponseWriter, r *http.Request) {
		cfg := s.currentSettings()
		binPath, installed := s.piper.ResolveBinary(cfg.PiperBinPath)
		writeJSON(w, http.StatusOK, map[string]any{
			"piperInstalled":  installed,
			"piperBinaryPath": binPath,
			"piperVoices":     s.piper.ListVoices(),
			"yandexVoices":    yandexVoices,
		})
	})

	mux.HandleFunc("POST /tts/voices/install", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			VoiceID string `json:"voiceId"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "Invalid voice install payload", http.StatusBadRequest)
			return
		}
		voice, err := s.piper.InstallVoice(r.Context(), req.VoiceID)
		if err != nil {
			writeTTSError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, voice)
	})

	mux.HandleFunc("POST /tts/piper/install", func(w http.ResponseWriter, r *http.Request) {
		binPath, err := s.piper.InstallBinary(r.Context())
		if err != nil {
			writeTTSError(w, err)
			return
		}
		s.publishStatus()
		writeJSON(w, http.StatusOK, map[string]any{
			"piperInstalled":  true,
			"piperBinaryPath": binPath,
		})
	})
}
