package overlays

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/bot"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/chat"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
)

const maxBodyBytes = 16384

type Options struct {
	DataDir          string
	EndStreamHTML    []byte
	RaidHTML         []byte
	OBS              OBSController
	Chat             ChatSender
	BroadcasterLogin func() string
	TimeUnit         time.Duration
	Now              func() time.Time
}

type Service struct {
	ctx   context.Context
	store *Store
	media *MediaStore
	bus   *events.Bus
	opts  Options

	mu              sync.Mutex
	endCfg          EndStreamSettings
	raidCfg         RaidSettings
	endState        EndStreamState
	lastRaid        *RaidPayload
	gen             uint64
	cancelFn        context.CancelFunc
	cumulativeFired bool
	memCumulative   float64
	seenDonations   map[string]struct{}
}

func randomID(prefix string) string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return prefix + "-" + hex.EncodeToString(buf[:])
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
	if opts.TimeUnit <= 0 {
		opts.TimeUnit = time.Second
	}
	mediaDir := ""
	if opts.DataDir != "" {
		mediaDir = filepath.Join(opts.DataDir, "media", "overlays")
	}
	store := NewStore(db, opts.Now)
	endCfg, _ := store.GetEndStream(ctx)
	raidCfg, _ := store.GetRaid(ctx)
	cum := store.StreamCumulativeTotal(ctx, endCfg.IncludeGifts, endCfg.CumulativeSince)

	return &Service{
		ctx:           ctx,
		store:         store,
		media:         NewMediaStore(mediaDir),
		bus:           bus,
		opts:          opts,
		endCfg:        endCfg,
		raidCfg:       raidCfg,
		memCumulative: cum,
		seenDonations: make(map[string]struct{}),
		endState: EndStreamState{
			State:           StateIdle,
			Title:           endCfg.Title,
			Subtitle:        endCfg.Subtitle,
			FinalText:       endCfg.FinalText,
			Sound:           endCfg.Sound,
			SoundURL:        SoundURLFor(endCfg.Sound),
			AccentColor:     endCfg.AccentColor,
			TextColor:       endCfg.TextColor,
			BgColor:         endCfg.BgColor,
			OBSAction:       endCfg.OBSAction,
			OBSScene:        endCfg.OBSScene,
			Currency:        endCfg.Currency,
			CumulativeTotal: cum,
		},
	}
}

func (s *Service) Start() {
	if s.bus != nil {
		ch, unsub := s.bus.Subscribe()
		go s.busLoop(s.ctx, ch, unsub)
	}
}

func (s *Service) EndStreamState() EndStreamState {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.endState
	if cp.Active && cp.CountdownEndsAt != "" {
		if ends, err := time.Parse(time.RFC3339Nano, cp.CountdownEndsAt); err == nil {
			rem := ends.Sub(s.opts.Now().UTC()).Seconds()
			if rem < 0 {
				rem = 0
			}
			cp.RemainingSeconds = math.Round(rem*10) / 10
		}
	}
	return cp
}

func (s *Service) publishEndStream(st EndStreamState) {
	if s.bus == nil {
		return
	}
	if data, err := json.Marshal(st); err == nil {
		s.bus.Publish(events.Event{Topic: "overlay.endstream", Data: string(data)})
	}
}

func (s *Service) publishRaid(p RaidPayload) {
	if s.bus == nil {
		return
	}
	if data, err := json.Marshal(p); err == nil {
		s.bus.Publish(events.Event{Topic: "overlay.raid", Data: string(data)})
	}
}

func formatAmount(v float64) string {
	if math.Abs(v-math.Round(v)) < 1e-6 {
		return strconv.FormatInt(int64(math.Round(v)), 10)
	}
	return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(v, 'f', 2, 64), "0"), ".")
}

func (s *Service) startCountdown(cfg EndStreamSettings, reason, donor string, amount float64, cumTotal float64, countdownUnits int, isTest, executeOBS bool) EndStreamState {
	now := s.opts.Now().UTC()
	countdownDur := time.Duration(countdownUnits) * s.opts.TimeUnit
	finalDur := time.Duration(cfg.FinalScreenSeconds) * s.opts.TimeUnit
	endsAt := now.Add(countdownDur)
	actionAt := endsAt.Add(finalDur)

	vars := map[string]string{
		"donor":    donor,
		"amount":   formatAmount(amount),
		"currency": cfg.Currency,
		"total":    formatAmount(cumTotal),
	}
	subtitle := bot.ExpandTemplate(cfg.Subtitle, vars)
	chatMsg := bot.ExpandTemplate(cfg.ChatOnTrigger, vars)

	s.mu.Lock()
	if s.cancelFn != nil {
		s.cancelFn()
	}
	s.gen++
	myGen := s.gen
	childCtx, cancel := context.WithCancel(s.ctx)
	s.cancelFn = cancel

	st := EndStreamState{
		State:            StateCountdown,
		Active:           true,
		IsTest:           isTest,
		ExecuteOBS:       executeOBS,
		TriggerReason:    reason,
		DonorName:        donor,
		Amount:           amount,
		Currency:         cfg.Currency,
		CumulativeTotal:  cumTotal,
		Title:            cfg.Title,
		Subtitle:         subtitle,
		FinalText:        cfg.FinalText,
		Sound:            cfg.Sound,
		SoundURL:         SoundURLFor(cfg.Sound),
		AccentColor:      cfg.AccentColor,
		TextColor:        cfg.TextColor,
		BgColor:          cfg.BgColor,
		OBSAction:        cfg.OBSAction,
		OBSScene:         cfg.OBSScene,
		StartedAt:        now.Format(time.RFC3339Nano),
		CountdownEndsAt:  endsAt.Format(time.RFC3339Nano),
		ActionAt:         actionAt.Format(time.RFC3339Nano),
		RemainingSeconds: float64(countdownUnits),
	}
	s.endState = st
	s.mu.Unlock()

	s.publishEndStream(st)
	if !isTest && s.opts.Chat != nil && strings.TrimSpace(chatMsg) != "" {
		s.opts.Chat.SendMessage(chatMsg)
	}

	go s.runCountdown(childCtx, myGen, cfg, countdownDur, finalDur, executeOBS)
	return st
}

func (s *Service) runCountdown(ctx context.Context, myGen uint64, cfg EndStreamSettings, countdownDur, finalDur time.Duration, executeOBS bool) {
	if !sleepCtx(ctx, countdownDur) {
		return
	}
	s.mu.Lock()
	if s.gen != myGen || !s.endState.Active {
		s.mu.Unlock()
		return
	}
	s.endState.State = StateFinal
	s.endState.RemainingSeconds = 0
	finalSnap := s.endState
	s.mu.Unlock()
	s.publishEndStream(finalSnap)

	if finalDur > 0 && !sleepCtx(ctx, finalDur) {
		return
	}

	s.mu.Lock()
	if s.gen != myGen || !s.endState.Active {
		s.mu.Unlock()
		return
	}
	s.endState.State = StateExecuted
	s.endState.Active = false
	s.cancelFn = nil
	execAction := OBSActionNone
	if executeOBS {
		execAction = cfg.OBSAction
	}
	s.endState.ExecutedAction = execAction
	snap := s.endState
	s.mu.Unlock()

	// Execute OBS side effect strictly outside mutex.
	var execErr error
	if executeOBS && s.opts.OBS != nil {
		obsCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
		switch cfg.OBSAction {
		case OBSActionStopStream:
			execErr = s.opts.OBS.StopStream(obsCtx)
		case OBSActionSwitchScene:
			if strings.TrimSpace(cfg.OBSScene) != "" {
				execErr = s.opts.OBS.SwitchScene(obsCtx, cfg.OBSScene)
			}
		}
		cancel()
	}
	if execErr != nil {
		s.mu.Lock()
		if s.gen == myGen {
			s.endState.LastError = execErr.Error()
			snap = s.endState
		}
		s.mu.Unlock()
	}
	s.publishEndStream(snap)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (s *Service) CancelEndStream(_ context.Context, actor string) (EndStreamState, bool) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "Стример"
	}
	s.mu.Lock()
	wasActive := s.endState.Active
	cfg := s.endCfg
	isTest := s.endState.IsTest
	s.gen++
	cancel := s.cancelFn
	s.cancelFn = nil
	s.endState.State = StateCancelled
	s.endState.Active = false
	s.endState.RemainingSeconds = 0
	s.endState.CancelledBy = actor
	snap := s.endState
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.publishEndStream(snap)
	if wasActive && !isTest && s.opts.Chat != nil && strings.TrimSpace(cfg.ChatOnCancel) != "" {
		msg := bot.ExpandTemplate(cfg.ChatOnCancel, map[string]string{"user": actor})
		s.opts.Chat.SendMessage(msg)
	}
	return snap, wasActive
}

func (s *Service) HandleDonation(ctx context.Context, d donations.Donation) {
	if d.IsTest {
		return
	}
	s.mu.Lock()
	cfg := s.endCfg
	s.mu.Unlock()
	if !cfg.IncludeGifts && d.IsGift {
		return
	}
	amt := d.AmountBase
	if amt <= 0 {
		amt = d.Amount
	}
	if amt <= 0 || !isFinite(amt) {
		return
	}

	dbTotal := s.store.StreamCumulativeTotal(ctx, cfg.IncludeGifts, cfg.CumulativeSince)

	s.mu.Lock()
	idKey := d.ID
	if idKey == "" {
		idKey = d.Provider + ":" + d.ExternalID
	}
	alreadySeen := false
	if idKey != "" && idKey != ":" {
		if _, ok := s.seenDonations[idKey]; ok {
			alreadySeen = true
		} else {
			if len(s.seenDonations) > 2000 {
				s.seenDonations = make(map[string]struct{})
			}
			s.seenDonations[idKey] = struct{}{}
		}
	}
	prevMem := s.memCumulative
	if !alreadySeen {
		s.memCumulative = math.Round((s.memCumulative+amt)*100) / 100
	}
	total := math.Max(dbTotal, s.memCumulative)
	prevTotal := math.Max(0, math.Round((total-amt)*100)/100)
	if !alreadySeen && dbTotal < s.memCumulative {
		prevTotal = prevMem
	}
	s.endState.CumulativeTotal = total
	activeReal := s.endState.Active && !s.endState.IsTest
	cumFired := s.cumulativeFired
	s.mu.Unlock()

	if !cfg.Enabled || activeReal {
		return
	}

	singleHit := (cfg.TriggerMode == TriggerSingle || cfg.TriggerMode == TriggerEither) &&
		cfg.SingleThreshold > 0 && amt >= cfg.SingleThreshold
	cumHit := (cfg.TriggerMode == TriggerCumulative || cfg.TriggerMode == TriggerEither) &&
		cfg.CumulativeThreshold > 0 && !cumFired && prevTotal < cfg.CumulativeThreshold && total >= cfg.CumulativeThreshold

	if !singleHit && !cumHit {
		return
	}
	reason := TriggerSingle
	if cumHit && !singleHit {
		reason = TriggerCumulative
	}
	if cumHit {
		s.mu.Lock()
		s.cumulativeFired = true
		s.mu.Unlock()
	}
	donor := strings.TrimSpace(d.DonorName)
	if donor == "" {
		donor = "Аноним"
	}
	s.startCountdown(cfg, reason, donor, amt, total, cfg.CountdownSeconds, false, true)
}

func matchesCommand(text, trigger string) bool {
	trig := strings.ToLower(strings.TrimSpace(trigger))
	if trig == "" || !strings.HasPrefix(trig, "!") {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(text))
	if !strings.HasPrefix(low, trig) {
		return false
	}
	if len(low) == len(trig) {
		return true
	}
	r := rune(low[len(trig)])
	return unicode.IsSpace(r)
}

func (s *Service) HandleChatMessage(ctx context.Context, msg chat.Message) {
	if msg.IsBot {
		return
	}
	s.mu.Lock()
	cfg := s.endCfg
	active := s.endState.Active
	s.mu.Unlock()
	if !active || cfg.CancelCommand == "" {
		return
	}
	if !matchesCommand(msg.Text, cfg.CancelCommand) {
		return
	}
	role := bot.RoleFromBadges(msg.Badges)
	if s.opts.BroadcasterLogin != nil {
		if bLogin := strings.ToLower(strings.TrimSpace(s.opts.BroadcasterLogin())); bLogin != "" && strings.EqualFold(msg.Login, bLogin) {
			role = bot.RoleBroadcaster
		}
	}
	if !bot.RoleAllows(role, bot.Role(cfg.CancelRole)) {
		return
	}
	actor := msg.Author
	if actor == "" {
		actor = msg.Login
	}
	s.CancelEndStream(ctx, actor)
}

func (s *Service) HandleRaid(user string, viewers int, isTest bool) *RaidPayload {
	s.mu.Lock()
	cfg := s.raidCfg
	s.mu.Unlock()
	if !isTest && (!cfg.Enabled || viewers < cfg.MinViewers) {
		return nil
	}
	cleanUser := strings.TrimSpace(user)
	if cleanUser == "" {
		cleanUser = "Гость"
	}
	if viewers < 0 {
		viewers = 0
	}
	vars := map[string]string{
		"user":    cleanUser,
		"viewers": strconv.Itoa(viewers),
	}
	mediaURL, mediaKind := MediaURLFor(cfg.MediaFile)
	payload := RaidPayload{
		ID:              randomID("raid"),
		User:            cleanUser,
		Viewers:         viewers,
		Title:           bot.ExpandTemplate(cfg.TitleTemplate, vars),
		Subtitle:        bot.ExpandTemplate(cfg.SubtitleTemplate, vars),
		DurationSeconds: cfg.DurationSeconds,
		Animation:       cfg.Animation,
		Sound:           cfg.Sound,
		SoundURL:        SoundURLFor(cfg.Sound),
		MediaURL:        mediaURL,
		MediaKind:       mediaKind,
		Volume:          cfg.Volume,
		AccentColor:     cfg.AccentColor,
		TextColor:       cfg.TextColor,
		BgColor:         cfg.BgColor,
		IsTest:          isTest,
		FiredAt:         s.opts.Now().UTC().Format(time.RFC3339),
	}
	s.mu.Lock()
	cp := payload
	s.lastRaid = &cp
	s.mu.Unlock()
	s.publishRaid(payload)
	return &payload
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
				if json.Unmarshal([]byte(ev.Data), &d) == nil {
					s.HandleDonation(ctx, d)
				}
			case "chat":
				var msg chat.Message
				if json.Unmarshal([]byte(ev.Data), &msg) == nil && msg.Source == "twitch" {
					s.HandleChatMessage(ctx, msg)
				}
			case "channel.event":
				var cev donations.ChannelEvent
				if json.Unmarshal([]byte(ev.Data), &cev) != nil {
					continue
				}
				switch cev.Type {
				case donations.EventStreamOnline:
					s.mu.Lock()
					s.cumulativeFired = false
					s.memCumulative = 0
					s.seenDonations = make(map[string]struct{})
					s.mu.Unlock()
				case donations.EventRaid:
					s.HandleRaid(cev.User, cev.Viewers, false)
				}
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
	case errors.Is(err, ErrMediaNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrInvalidInput), errors.Is(err, ErrInvalidMedia):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrMediaTooLarge):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	default:
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func (s *Service) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /overlay/end-stream", s.handleEndStreamHTML)
	mux.HandleFunc("GET /overlay/raid", s.handleRaidHTML)

	mux.HandleFunc("GET /overlays/end-stream", s.handleGetEndStream)
	mux.HandleFunc("PUT /overlays/end-stream", s.handlePutEndStream)
	mux.HandleFunc("POST /overlays/end-stream/cancel", s.handleCancelEndStream)
	mux.HandleFunc("POST /overlays/end-stream/test", s.handleTestEndStream)
	mux.HandleFunc("POST /overlays/end-stream/reset-cumulative", s.handleResetCumulative)

	mux.HandleFunc("GET /overlays/raid", s.handleGetRaid)
	mux.HandleFunc("PUT /overlays/raid", s.handlePutRaid)
	mux.HandleFunc("POST /overlays/raid/test", s.handleTestRaid)

	mux.HandleFunc("GET /overlays/media", s.handleListMedia)
	mux.HandleFunc("POST /overlays/media", s.handleUploadMedia)
	mux.HandleFunc("GET /overlays/media/{name}", s.handleServeMedia)
	mux.HandleFunc("DELETE /overlays/media/{name}", s.handleDeleteMedia)
}

func (s *Service) handleEndStreamHTML(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.opts.EndStreamHTML)
}

func (s *Service) handleRaidHTML(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.opts.RaidHTML)
}

func (s *Service) handleGetEndStream(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	cfg := s.endCfg
	s.mu.Unlock()
	cum := s.store.StreamCumulativeTotal(r.Context(), cfg.IncludeGifts, cfg.CumulativeSince)
	s.mu.Lock()
	if cum > s.endState.CumulativeTotal {
		s.endState.CumulativeTotal = cum
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": cfg,
		"state":    s.EndStreamState(),
		"sounds":   BuiltInSounds(),
	})
}

func (s *Service) handlePutEndStream(w http.ResponseWriter, r *http.Request) {
	var in EndStreamSettings
	if err := decodeJSON(w, r, &in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	if in.CumulativeSince == "" {
		in.CumulativeSince = s.endCfg.CumulativeSince
	}
	s.mu.Unlock()
	saved, err := s.store.SaveEndStream(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	cum := s.store.StreamCumulativeTotal(r.Context(), saved.IncludeGifts, saved.CumulativeSince)
	s.mu.Lock()
	s.endCfg = saved
	s.endState.CumulativeTotal = math.Max(cum, s.memCumulative)
	if !s.endState.Active {
		s.endState.Title = saved.Title
		s.endState.Subtitle = saved.Subtitle
		s.endState.FinalText = saved.FinalText
		s.endState.Sound = saved.Sound
		s.endState.SoundURL = SoundURLFor(saved.Sound)
		s.endState.AccentColor = saved.AccentColor
		s.endState.TextColor = saved.TextColor
		s.endState.BgColor = saved.BgColor
		s.endState.OBSAction = saved.OBSAction
		s.endState.OBSScene = saved.OBSScene
		s.endState.Currency = saved.Currency
	}
	st := s.endState
	s.mu.Unlock()
	s.publishEndStream(st)
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": saved,
		"state":    st,
	})
}

func (s *Service) handleCancelEndStream(w http.ResponseWriter, r *http.Request) {
	st, cancelled := s.CancelEndStream(r.Context(), "Панель / Док")
	writeJSON(w, http.StatusOK, map[string]any{
		"cancelled": cancelled,
		"state":     st,
	})
}

func (s *Service) handleTestEndStream(w http.ResponseWriter, r *http.Request) {
	var req TestEndStreamRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
	}
	sec := req.CountdownSeconds
	if sec <= 0 {
		sec = 10
	}
	if sec > 120 {
		sec = 120
	}
	donor := strings.TrimSpace(req.DonorName)
	if donor == "" {
		donor = "Тестер"
	}
	amt := req.Amount
	if amt <= 0 {
		amt = 5000
	}
	s.mu.Lock()
	cfg := s.endCfg
	cum := s.endState.CumulativeTotal
	s.mu.Unlock()
	st := s.startCountdown(cfg, "test", donor, amt, cum, sec, true, req.ExecuteOBS)
	writeJSON(w, http.StatusOK, map[string]any{"state": st})
}

func (s *Service) handleResetCumulative(w http.ResponseWriter, r *http.Request) {
	now := s.opts.Now().UTC().Format(time.RFC3339Nano)
	s.mu.Lock()
	cfg := s.endCfg
	cfg.CumulativeSince = now
	s.mu.Unlock()
	saved, err := s.store.SaveEndStream(r.Context(), cfg)
	if err != nil {
		writeError(w, err)
		return
	}
	s.mu.Lock()
	s.endCfg = saved
	s.cumulativeFired = false
	s.memCumulative = 0
	s.seenDonations = make(map[string]struct{})
	s.endState.CumulativeTotal = 0
	st := s.endState
	s.mu.Unlock()
	s.publishEndStream(st)
	writeJSON(w, http.StatusOK, map[string]any{"settings": saved, "state": st})
}

func (s *Service) handleGetRaid(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	cfg := s.raidCfg
	last := s.lastRaid
	s.mu.Unlock()
	media, _ := s.media.List()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": cfg,
		"lastRaid": last,
		"sounds":   BuiltInSounds(),
		"media":    media,
	})
}

func (s *Service) handlePutRaid(w http.ResponseWriter, r *http.Request) {
	var in RaidSettings
	if err := decodeJSON(w, r, &in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	saved, err := s.store.SaveRaid(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	s.mu.Lock()
	s.raidCfg = saved
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"settings": saved})
}

func (s *Service) handleTestRaid(w http.ResponseWriter, r *http.Request) {
	var req TestRaidRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
	}
	if strings.TrimSpace(req.User) == "" {
		req.User = "CoolRaider"
	}
	if req.Viewers <= 0 {
		req.Viewers = 42
	}
	payload := s.HandleRaid(req.User, req.Viewers, true)
	writeJSON(w, http.StatusOK, map[string]any{"raid": payload})
}

func (s *Service) handleListMedia(w http.ResponseWriter, _ *http.Request) {
	list, err := s.media.List()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"media": list})
}

func (s *Service) handleUploadMedia(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxMediaFileBytes+(1<<20))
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
	saved, err := s.media.SaveUpload(header.Filename, file)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Service) handleServeMedia(w http.ResponseWriter, r *http.Request) {
	s.media.ServeFile(w, r, r.PathValue("name"))
}

func (s *Service) handleDeleteMedia(w http.ResponseWriter, r *http.Request) {
	if err := s.media.Delete(r.PathValue("name")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
