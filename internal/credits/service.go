package credits

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/bot"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/chat"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
)

const maxBodyBytes = 65536

type Options struct {
	DataDir          string
	OverlayHTML      []byte
	Bots             BotChecker
	BroadcasterLogin func() string
	Extras           []ExtraSectionProvider
	Now              func() time.Time
}

type Service struct {
	ctx   context.Context
	db    *sql.DB
	store *Store
	media *MediaStore
	bus   *events.Bus
	opts  Options

	mu           sync.Mutex
	cfg          Settings
	extras       []ExtraSectionProvider
	lastOBSScene string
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
	mediaDir := ""
	if opts.DataDir != "" {
		mediaDir = filepath.Join(opts.DataDir, "media", "credits")
	}
	store := NewStore(db, opts.Now)
	cfg, _ := store.GetSettings(ctx)
	return &Service{
		ctx:    ctx,
		db:     db,
		store:  store,
		media:  NewMediaStore(mediaDir),
		bus:    bus,
		opts:   opts,
		cfg:    cfg,
		extras: append([]ExtraSectionProvider{}, opts.Extras...),
	}
}

func (s *Service) AddExtraProvider(p ExtraSectionProvider) {
	if p == nil {
		return
	}
	s.mu.Lock()
	s.extras = append(s.extras, p)
	s.mu.Unlock()
}

func (s *Service) Start() {
	if s.bus != nil {
		ch, unsub := s.bus.Subscribe()
		go s.busLoop(s.ctx, ch, unsub)
	}
}

func (s *Service) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *Service) CompileData(ctx context.Context, windowOverride string) CreditsData {
	s.mu.Lock()
	cfg := s.cfg
	extras := append([]ExtraSectionProvider{}, s.extras...)
	s.mu.Unlock()
	return Compile(ctx, s.db, cfg, s.opts.Bots, extras, windowOverride, s.opts.Now())
}

func (s *Service) TriggerPlay(ctx context.Context, trigger, windowOverride string) PlayEvent {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	data := s.CompileData(ctx, windowOverride)
	ev := PlayEvent{
		Settings: cfg,
		Data:     data,
		Trigger:  trigger,
		FiredAt:  s.opts.Now().UTC().Format(time.RFC3339),
	}
	if s.bus != nil {
		if b, err := json.Marshal(ev); err == nil {
			s.bus.Publish(events.Event{Topic: "credits.play", Data: string(b)})
		}
	}
	return ev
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
	return unicode.IsSpace(rune(low[len(trig)]))
}

func (s *Service) HandleChatMessage(ctx context.Context, msg chat.Message) {
	if msg.IsBot {
		return
	}
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	if cfg.TriggerCommand == "" || !matchesCommand(msg.Text, cfg.TriggerCommand) {
		return
	}
	role := bot.RoleFromBadges(msg.Badges)
	if s.opts.BroadcasterLogin != nil {
		if bLogin := strings.ToLower(strings.TrimSpace(s.opts.BroadcasterLogin())); bLogin != "" && strings.EqualFold(msg.Login, bLogin) {
			role = bot.RoleBroadcaster
		}
	}
	if !bot.RoleAllows(role, bot.Role(cfg.TriggerRole)) {
		return
	}
	s.TriggerPlay(ctx, "chat", "")
}

func (s *Service) HandleOBSStatus(ctx context.Context, connected bool, scene string) {
	scene = strings.TrimSpace(scene)
	s.mu.Lock()
	prev := s.lastOBSScene
	if connected && scene != "" {
		s.lastOBSScene = scene
	} else if !connected {
		s.lastOBSScene = ""
	}
	target := strings.TrimSpace(s.cfg.TriggerOBSScene)
	s.mu.Unlock()

	if connected && target != "" && scene != "" && !strings.EqualFold(prev, scene) && strings.EqualFold(scene, target) {
		s.TriggerPlay(ctx, "obs_scene", "")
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
			case "obs.status":
				var st struct {
					Connected    bool   `json:"connected"`
					CurrentScene string `json:"currentScene"`
				}
				if json.Unmarshal([]byte(ev.Data), &st) == nil {
					s.HandleOBSStatus(ctx, st.Connected, st.CurrentScene)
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
	mux.HandleFunc("GET /overlay/credits", s.handleOverlayHTML)
	mux.HandleFunc("GET /credits/settings", s.handleGetSettings)
	mux.HandleFunc("PUT /credits/settings", s.handlePutSettings)
	mux.HandleFunc("GET /credits/data", s.handleData)
	mux.HandleFunc("POST /credits/play", s.handlePlay)
	mux.HandleFunc("POST /credits/stop", s.handleStop)
	mux.HandleFunc("POST /credits/export", s.handleExport)
	mux.HandleFunc("GET /credits/media", s.handleListMedia)
	mux.HandleFunc("POST /credits/media", s.handleUploadMedia)
	mux.HandleFunc("GET /credits/media/{name}", s.handleServeMedia)
	mux.HandleFunc("DELETE /credits/media/{name}", s.handleDeleteMedia)
}

func (s *Service) handleOverlayHTML(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(s.opts.OverlayHTML)
}

func (s *Service) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	media, _ := s.media.List()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": s.Settings(),
		"media":    media,
	})
}

func (s *Service) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var in Settings
	if err := decodeJSON(w, r, &in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	saved, err := s.store.SaveSettings(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	s.mu.Lock()
	s.cfg = saved
	s.mu.Unlock()
	if s.bus != nil {
		if b, err := json.Marshal(saved); err == nil {
			s.bus.Publish(events.Event{Topic: "credits.settings", Data: string(b)})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": saved})
}

func (s *Service) handleData(w http.ResponseWriter, r *http.Request) {
	data := s.CompileData(r.Context(), r.URL.Query().Get("window"))
	writeJSON(w, http.StatusOK, data)
}

func (s *Service) handlePlay(w http.ResponseWriter, r *http.Request) {
	ev := s.TriggerPlay(r.Context(), "manual", r.URL.Query().Get("window"))
	writeJSON(w, http.StatusOK, ev)
}

func (s *Service) handleStop(w http.ResponseWriter, _ *http.Request) {
	if s.bus != nil {
		s.bus.Publish(events.Event{Topic: "credits.stop", Data: `{}`})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleExport(w http.ResponseWriter, r *http.Request) {
	var req ExportRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	cfg := s.Settings()
	data := s.CompileData(r.Context(), req.Window)
	bgImg := s.media.DecodeImage(cfg.BgMedia)
	pngBytes, filename, err := RenderRecapPNG(req.Ratio, cfg, data, bgImg)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pngBytes)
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
