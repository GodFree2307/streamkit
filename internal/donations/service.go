package donations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/twitch"
)

const (
	defaultFallbackPollInterval = 5 * time.Second
	defaultStreamRetryInterval  = 30 * time.Second
	defaultImportMaxPages       = 10
	maxBodyBytes                = 32768
)

type sessionSource interface {
	Session() twitch.Session
	AccessToken(ctx context.Context) (string, error)
	RefreshToken(ctx context.Context) (string, error)
	OnChange(fn func(twitch.Session)) func()
}

type Options struct {
	HTTPClient           *http.Client
	WSURL                string
	SubscriptionsURL     string
	Connectors           map[string]Connector
	AllowInsecureURLs    bool
	FallbackPollInterval time.Duration
	StreamRetryInterval  time.Duration
	Now                  func() time.Time
}

type providerWorker struct {
	key    string
	cancel context.CancelFunc
	done   chan struct{}
	gen    uint64
}

type Service struct {
	ctx        context.Context
	store      *Store
	bus        *events.Bus
	auth       sessionSource
	opts       Options
	client     *http.Client
	connectors map[string]Connector

	mu           sync.Mutex
	workers      map[string]*providerWorker
	providerStat map[string]ProviderRuntimeStatus
	twitchStatus TwitchEventsStatus
	twitchKey    string
	twitchGen    uint64
	twitchCancel context.CancelFunc
	twitchDone   chan struct{}
	nextGen      uint64
}

func Register(ctx context.Context, mux *http.ServeMux, db *sql.DB, bus *events.Bus, auth sessionSource, opts Options) *Service {
	svc := NewService(ctx, db, bus, auth, opts)
	svc.RegisterRoutes(mux)
	svc.Start()
	return svc
}

func NewService(ctx context.Context, db *sql.DB, bus *events.Bus, auth sessionSource, opts Options) *Service {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.FallbackPollInterval <= 0 {
		opts.FallbackPollInterval = defaultFallbackPollInterval
	}
	if opts.StreamRetryInterval <= 0 {
		opts.StreamRetryInterval = defaultStreamRetryInterval
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	connectors := opts.Connectors
	if len(connectors) == 0 {
		connectors = DefaultConnectors()
	}
	stats := make(map[string]ProviderRuntimeStatus, len(AllProviders))
	for _, id := range AllProviders {
		meta := providerMetaMap[id]
		stats[id] = ProviderRuntimeStatus{
			Provider: id,
			Label:    meta.Label,
			State:    StateDisconnected,
		}
	}
	return &Service{
		ctx:          ctx,
		store:        NewStore(db, opts.Now, opts.AllowInsecureURLs),
		bus:          bus,
		auth:         auth,
		opts:         opts,
		client:       client,
		connectors:   connectors,
		workers:      make(map[string]*providerWorker),
		providerStat: stats,
		twitchStatus: TwitchEventsStatus{
			State:         StateDisconnected,
			ActiveTopics:  []string{},
			GrantedScopes: []string{},
			MissingScopes: append([]string{}, eventScopes...),
		},
	}
}

func (s *Service) Store() *Store { return s.store }

func (s *Service) Start() {
	if s.auth != nil {
		unsub := s.auth.OnChange(func(twitch.Session) {
			s.reconcileTwitchEvents()
		})
		go func() {
			<-s.ctx.Done()
			unsub()
			s.stopAll()
		}()
	} else {
		go func() {
			<-s.ctx.Done()
			s.stopAll()
		}()
	}
	s.reconcileTwitchEvents()
	s.reconcileAllProviders()
}

func (s *Service) stopAll() {
	s.stopTwitchEvents()
	for _, id := range AllProviders {
		s.stopProvider(id)
	}
}

func (s *Service) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /donations/providers", s.handleGetProviders)
	mux.HandleFunc("PUT /donations/providers", s.handlePutProviders)
	mux.HandleFunc("GET /donations/status", s.handleGetStatus)
	mux.HandleFunc("GET /donations/recent", s.handleGetRecent)
	mux.HandleFunc("POST /donations/import", s.handleImport)
	mux.HandleFunc("POST /donations/test", s.handleTest)
}

func (s *Service) Status(ctx context.Context) StatusSnapshot {
	base, err := s.store.GetBaseCurrency(ctx)
	if err != nil {
		base = DefaultBaseCurrency
	}
	dc, ec, _ := s.store.Counts(ctx)

	s.mu.Lock()
	tw := s.twitchStatus
	tw.ActiveTopics = append([]string{}, tw.ActiveTopics...)
	tw.GrantedScopes = append([]string{}, tw.GrantedScopes...)
	tw.MissingScopes = append([]string{}, tw.MissingScopes...)
	provs := make([]ProviderRuntimeStatus, 0, len(AllProviders))
	for _, id := range AllProviders {
		provs = append(provs, s.providerStat[id])
	}
	s.mu.Unlock()

	return StatusSnapshot{
		BaseCurrency:       base,
		SecretStorageReady: storage.SecretStorageAvailable(),
		Twitch:             tw,
		Providers:          provs,
		DonationCount:      dc,
		ChannelEventCount:  ec,
	}
}

func (s *Service) publishStatus() {
	if s.bus == nil {
		return
	}
	snap := s.Status(s.ctx)
	data, err := json.Marshal(snap)
	if err != nil {
		return
	}
	s.bus.Publish(events.Event{Topic: "donations.status", Data: string(data)})
}

func (s *Service) publishDonation(d Donation) {
	if s.bus == nil {
		return
	}
	if data, err := json.Marshal(d); err == nil {
		s.bus.Publish(events.Event{Topic: "donation", Data: string(data)})
	}
	ce := ChannelEvent{
		Type:     EventDonation,
		User:     d.DonorName,
		Amount:   formatAmount(d.Amount),
		Currency: d.Currency,
		Title:    d.GiftName,
		Message:  d.Message,
	}
	if data, err := json.Marshal(ce); err == nil {
		s.bus.Publish(events.Event{Topic: "channel.event", Data: string(data)})
	}
}

func (s *Service) recordDonation(ctx context.Context, d Donation, publishLive bool, updateCursor bool) (Donation, bool, error) {
	base, _ := s.store.GetBaseCurrency(ctx)
	if d.AmountBase == 0 && d.Amount != 0 {
		d.AmountBase = ConvertToBase(d.Amount, d.Currency, base)
	}
	saved, inserted, err := s.store.InsertDonation(ctx, d)
	if err != nil || !inserted {
		return saved, inserted, err
	}
	if updateCursor && IsSupportedProvider(saved.Provider) {
		_ = s.store.UpdateCursor(ctx, saved.Provider, saved.ExternalID)
		s.updateProviderStatus(saved.Provider, func(st *ProviderRuntimeStatus) {
			st.LastEventAt = s.opts.Now().UTC().Format(time.RFC3339)
		})
	}
	if publishLive {
		s.publishDonation(saved)
	}
	return saved, true, nil
}

func (s *Service) updateProviderStatus(id string, fn func(*ProviderRuntimeStatus)) {
	s.mu.Lock()
	st, ok := s.providerStat[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	fn(&st)
	s.providerStat[id] = st
	s.mu.Unlock()
}

func workerKey(cfg ProviderConfig, token string) string {
	sum := sha256.Sum256([]byte(token))
	enabled := "0"
	if cfg.Enabled {
		enabled = "1"
	}
	return enabled + "|" + hex.EncodeToString(sum[:8]) + "|" + cfg.APIBaseURL + "|" + cfg.StreamURL
}

func (s *Service) reconcileAllProviders() {
	for _, id := range AllProviders {
		s.reconcileProvider(id)
	}
}

func (s *Service) reconcileProvider(id string) {
	if s.ctx.Err() != nil {
		s.stopProvider(id)
		return
	}
	cfg, err := s.store.GetProvider(s.ctx, id)
	if err != nil {
		return
	}
	token := s.store.ProviderToken(s.ctx, id)
	conn := s.connectors[id]
	if !cfg.Enabled || token == "" || conn == nil {
		s.stopProvider(id)
		s.updateProviderStatus(id, func(st *ProviderRuntimeStatus) {
			st.Enabled = cfg.Enabled
			st.State = StateDisconnected
			if cfg.Enabled && token == "" {
				st.State = StateError
				st.LastError = "Не задан токен API"
			} else {
				st.LastError = ""
			}
		})
		s.publishStatus()
		return
	}

	key := workerKey(cfg, token)
	s.mu.Lock()
	if cur := s.workers[id]; cur != nil && cur.key == key {
		s.mu.Unlock()
		return
	}
	old := s.workers[id]
	s.nextGen++
	gen := s.nextGen
	runCtx, cancel := context.WithCancel(s.ctx)
	w := &providerWorker{
		key:    key,
		cancel: cancel,
		done:   make(chan struct{}),
		gen:    gen,
	}
	s.workers[id] = w
	st := s.providerStat[id]
	st.Enabled = true
	st.State = StateConnecting
	st.LastError = ""
	s.providerStat[id] = st
	s.mu.Unlock()

	if old != nil {
		old.cancel()
		<-old.done
	}
	s.publishStatus()

	go s.runProviderLoop(runCtx, w, conn, cfg, token)
}

func (s *Service) stopProvider(id string) {
	s.mu.Lock()
	old := s.workers[id]
	delete(s.workers, id)
	s.mu.Unlock()
	if old != nil {
		old.cancel()
		<-old.done
	}
}

func (s *Service) isCurrentWorker(id string, gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.workers[id]
	return cur != nil && cur.gen == gen
}

func (s *Service) runProviderLoop(ctx context.Context, w *providerWorker, conn Connector, cfg ProviderConfig, token string) {
	defer close(w.done)
	id := conn.ID()

	// Startup missed-donation backfill: insert silently to prevent alert floods on restart.
	if items, _, err := conn.FetchRecent(ctx, s.client, cfg, token, 1); err == nil {
		insertedAny := false
		for i := len(items) - 1; i >= 0; i-- {
			if _, inserted, err := s.recordDonation(ctx, items[i], false, true); err == nil && inserted {
				insertedAny = true
			}
		}
		if s.isCurrentWorker(id, w.gen) {
			s.updateProviderStatus(id, func(st *ProviderRuntimeStatus) {
				st.LastPollAt = s.opts.Now().UTC().Format(time.RFC3339)
			})
			if insertedAny {
				s.publishStatus()
			}
		}
	} else if ctx.Err() == nil && s.isCurrentWorker(id, w.gen) {
		s.updateProviderStatus(id, func(st *ProviderRuntimeStatus) {
			st.LastError = SanitizeError(err, token)
		})
		s.publishStatus()
	}

	for ctx.Err() == nil {
		if s.isCurrentWorker(id, w.gen) {
			s.updateProviderStatus(id, func(st *ProviderRuntimeStatus) {
				st.State = StateConnecting
			})
			s.publishStatus()
		}

		streamErr := conn.Stream(
			ctx,
			s.client,
			cfg,
			token,
			func() {
				if !s.isCurrentWorker(id, w.gen) {
					return
				}
				s.updateProviderStatus(id, func(st *ProviderRuntimeStatus) {
					st.State = StateConnected
					st.LastError = ""
				})
				s.publishStatus()
			},
			func(d Donation) {
				if ctx.Err() != nil {
					return
				}
				if _, inserted, err := s.recordDonation(ctx, d, true, true); err == nil && inserted {
					s.publishStatus()
				}
			},
		)
		if ctx.Err() != nil {
			return
		}

		if s.isCurrentWorker(id, w.gen) {
			s.updateProviderStatus(id, func(st *ProviderRuntimeStatus) {
				st.State = StatePolling
				if streamErr != nil {
					st.LastError = SanitizeError(streamErr, token)
				}
			})
			s.publishStatus()
		}

		// Stream dropped: run immediate + periodic fallback polling before retrying the stream.
		s.pollOnce(ctx, w, conn, cfg, token)
		retryTimer := time.NewTimer(s.opts.StreamRetryInterval)
		pollTicker := time.NewTicker(s.opts.FallbackPollInterval)
	pollWait:
		for {
			select {
			case <-ctx.Done():
				retryTimer.Stop()
				pollTicker.Stop()
				return
			case <-retryTimer.C:
				pollTicker.Stop()
				break pollWait
			case <-pollTicker.C:
				s.pollOnce(ctx, w, conn, cfg, token)
			}
		}
	}
}

func (s *Service) pollOnce(ctx context.Context, w *providerWorker, conn Connector, cfg ProviderConfig, token string) {
	id := conn.ID()
	items, _, err := conn.FetchRecent(ctx, s.client, cfg, token, 1)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		if s.isCurrentWorker(id, w.gen) {
			s.updateProviderStatus(id, func(st *ProviderRuntimeStatus) {
				st.State = StatePolling
				st.LastError = SanitizeError(err, token)
			})
			s.publishStatus()
		}
		return
	}
	insertedAny := false
	for i := len(items) - 1; i >= 0; i-- {
		if _, inserted, err := s.recordDonation(ctx, items[i], true, true); err == nil && inserted {
			insertedAny = true
		}
	}
	if s.isCurrentWorker(id, w.gen) {
		s.updateProviderStatus(id, func(st *ProviderRuntimeStatus) {
			st.State = StatePolling
			st.LastPollAt = s.opts.Now().UTC().Format(time.RFC3339)
		})
		if insertedAny || err == nil {
			s.publishStatus()
		}
	}
}

func (s *Service) ImportHistory(ctx context.Context, providerID string, maxPages int) (ImportResult, error) {
	res := ImportResult{Provider: providerID}
	conn, ok := s.connectors[providerID]
	if !ok || !IsSupportedProvider(providerID) {
		return res, ErrUnknownProvider
	}
	cfg, err := s.store.GetProvider(ctx, providerID)
	if err != nil {
		return res, err
	}
	token := s.store.ProviderToken(ctx, providerID)
	if token == "" {
		res.Error = "Не задан токен API"
		return res, errors.New(res.Error)
	}
	if maxPages <= 0 || maxPages > defaultImportMaxPages {
		maxPages = defaultImportMaxPages
	}
	for page := 1; page <= maxPages; page++ {
		items, hasMore, err := conn.FetchRecent(ctx, s.client, cfg, token, page)
		if err != nil {
			res.Error = SanitizeError(err, token)
			if page == 1 {
				return res, errors.New(res.Error)
			}
			break
		}
		res.Pages++
		res.Fetched += len(items)
		for _, item := range items {
			// Historical import skips live bus broadcasts to prevent alert floods.
			_, inserted, err := s.recordDonation(ctx, item, false, false)
			if err != nil {
				continue
			}
			if inserted {
				res.Inserted++
			} else {
				res.Skipped++
			}
		}
		if !hasMore || len(items) == 0 {
			break
		}
	}
	s.publishStatus()
	return res, nil
}

func (s *Service) TriggerTest(ctx context.Context, req TestEventRequest) (any, error) {
	eventType := strings.ToLower(strings.TrimSpace(req.Type))
	if eventType == "" {
		eventType = EventDonation
	}
	user := clampRunes(req.User, maxDonorNameRunes)
	if user == "" {
		user = "Тестовый зритель"
	}
	nowStr := s.opts.Now().UTC().Format(time.RFC3339)

	if eventType == EventDonation {
		amount := req.Amount
		if amount <= 0 {
			amount = 500
		}
		currency := NormalizeCurrency(req.Currency)
		if !IsSupportedCurrency(currency) {
			currency = DefaultBaseCurrency
		}
		base, _ := s.store.GetBaseCurrency(ctx)
		message := req.Message
		if strings.TrimSpace(message) == "" {
			if req.IsGift {
				message = "Тестовый подарок для проверки оповещений!"
			} else {
				message = "Тестовый донат для проверки системы!"
			}
		}
		giftName := req.GiftName
		giftPrice := req.GiftPrice
		if req.IsGift && strings.TrimSpace(giftName) == "" {
			giftName = "Крутой стикер"
		}
		if req.IsGift && giftPrice <= 0 {
			giftPrice = amount
		}
		d := Donation{
			ID:           randomID("don-test"),
			Provider:     ProviderTest,
			ExternalID:   randomID("test"),
			DonorName:    user,
			Amount:       amount,
			Currency:     currency,
			AmountBase:   ConvertToBase(amount, currency, base),
			Message:      message,
			IsGift:       req.IsGift,
			GiftName:     giftName,
			GiftImageURL: ValidateGiftImageURL(req.GiftImageURL),
			GiftPrice:    giftPrice,
			IsTest:       true,
			CreatedAt:    nowStr,
		}
		saved, _, err := s.store.InsertDonation(ctx, d)
		if err != nil {
			return nil, err
		}
		s.publishDonation(saved)
		s.publishStatus()
		return saved, nil
	}

	var redemption *RedemptionEvent
	rec := ChannelEventRecord{
		ID:         randomID("evt-test"),
		Provider:   ProviderTest,
		ExternalID: randomID("test"),
		EventType:  eventType,
		UserLogin:  strings.ToLower(strings.ReplaceAll(user, " ", "_")),
		UserName:   user,
		IsTest:     true,
		CreatedAt:  nowStr,
	}

	switch eventType {
	case EventStreamOnline:
		rec.Title = defaultStr(req.Title, "Тестовый старт эфира")
	case EventStreamOffline:
		rec.Title = defaultStr(req.Title, "Тестовое завершение эфира")
	case EventFollow:
		// Name and login already filled.
	case EventSub:
		rec.Months = maxInt(req.Months, 1)
		rec.Title = defaultStr(req.Title, "Tier 1")
	case EventResub:
		rec.Months = maxInt(req.Months, 6)
		rec.Title = defaultStr(req.Title, "Tier 1")
		rec.Message = defaultStr(req.Message, "С тобой уже полгода!")
	case EventGiftSub:
		count := maxInt(int(req.Amount), 5)
		rec.Amount = strconv.Itoa(count)
		rec.Title = defaultStr(req.Title, "Tier 1")
	case EventRaid:
		rec.Viewers = maxInt(req.Viewers, 42)
	case EventBits:
		bits := maxInt(int(req.Amount), 250)
		rec.Amount = strconv.Itoa(bits)
		rec.Currency = "BITS"
		rec.Message = defaultStr(req.Message, "Держи битсы!")
	case EventRedemption:
		rec.Title = defaultStr(req.Title, "Озвучка сообщения")
		rec.Message = defaultStr(req.Message, "Привет! Проверка награды за баллы канала.")
		redemption = &RedemptionEvent{
			ID:          rec.ExternalID,
			RewardID:    "test-reward",
			RewardTitle: rec.Title,
			UserLogin:   rec.UserLogin,
			UserName:    rec.UserName,
			UserInput:   rec.Message,
		}
	default:
		return nil, ErrInvalidInput
	}

	saved, _, err := s.store.InsertChannelEvent(ctx, rec)
	if err != nil {
		return nil, err
	}
	s.publishChannelEventRecord(saved, redemption)
	s.publishStatus()
	return saved, nil
}

func defaultStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func maxInt(v, fallback int) int {
	if v <= 0 {
		return fallback
	}
	return v
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) handleGetProviders(w http.ResponseWriter, r *http.Request) {
	base, err := s.store.GetBaseCurrency(r.Context())
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	list, err := s.store.ListProviders(r.Context())
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, ProvidersResponse{
		BaseCurrency:        base,
		SupportedCurrencies: SupportedCurrencies,
		SecretStorageReady:  storage.SecretStorageAvailable(),
		Providers:           list,
	})
}

func (s *Service) handlePutProviders(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	var payload ProvidersUpdatePayload
	var single ProviderUpdateRequest
	if err := json.Unmarshal(body, &payload); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if payload.BaseCurrency == "" && len(payload.Providers) == 0 {
		if err := json.Unmarshal(body, &single); err != nil || single.Provider == "" {
			http.Error(w, "invalid payload", http.StatusBadRequest)
			return
		}
		payload.Providers = []ProviderUpdateRequest{single}
	}

	if payload.BaseCurrency != "" {
		if _, err := s.store.SetBaseCurrency(r.Context(), payload.BaseCurrency); err != nil {
			http.Error(w, "unsupported currency", http.StatusBadRequest)
			return
		}
	}
	updatedIDs := make([]string, 0, len(payload.Providers))
	for _, req := range payload.Providers {
		if _, err := s.store.SaveProvider(r.Context(), req); err != nil {
			if errors.Is(err, ErrUnknownProvider) || errors.Is(err, ErrInvalidInput) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		}
		updatedIDs = append(updatedIDs, req.Provider)
	}
	for _, id := range updatedIDs {
		s.reconcileProvider(id)
	}
	if payload.BaseCurrency != "" && len(updatedIDs) == 0 {
		s.publishStatus()
	}
	s.handleGetProviders(w, r)
}

func (s *Service) handleGetStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Status(r.Context()))
}

func (s *Service) handleGetRecent(w http.ResponseWriter, r *http.Request) {
	limit := 25
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	donations, err := s.store.RecentDonations(r.Context(), limit)
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	eventsList, err := s.store.RecentChannelEvents(r.Context(), limit)
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, RecentResponse{
		Donations:     donations,
		ChannelEvents: eventsList,
	})
}

func (s *Service) handleImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var req ImportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	res, err := s.ImportHistory(r.Context(), strings.TrimSpace(req.Provider), req.MaxPages)
	if err != nil {
		if errors.Is(err, ErrUnknownProvider) {
			http.Error(w, "unknown provider", http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusBadGateway, res)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Service) handleTest(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var req TestEventRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	rec, err := s.TriggerTest(r.Context(), req)
	if err != nil {
		if errors.Is(err, ErrInvalidInput) {
			http.Error(w, "unsupported event type", http.StatusBadRequest)
			return
		}
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusAccepted, rec)
}
