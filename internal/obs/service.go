package obs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

const (
	defaultDialTimeout      = 3 * time.Second
	defaultReconnectInitial = 2 * time.Second
	defaultReconnectMax     = 30 * time.Second
)

type Options struct {
	DefaultConfigDir string
	DialTimeout      time.Duration
	ReconnectInitial time.Duration
	ReconnectMax     time.Duration
	DisableAutoLoop  bool
	Now              func() time.Time
}

type Service struct {
	ctx   context.Context
	store *Store
	bus   *events.Bus
	opts  Options

	wakeCh chan struct{}

	mu              sync.Mutex
	client          *Client
	status          StatusSnapshot
	preferredID     string
	manualPause     bool
	activeConfigDir string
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
	if opts.DialTimeout <= 0 {
		opts.DialTimeout = defaultDialTimeout
	}
	if opts.ReconnectInitial <= 0 {
		opts.ReconnectInitial = defaultReconnectInitial
	}
	if opts.ReconnectMax <= 0 {
		opts.ReconnectMax = defaultReconnectMax
	}
	if opts.DefaultConfigDir == "" {
		opts.DefaultConfigDir = DefaultOBSConfigDir()
	}
	store := NewStore(db, opts.Now)
	_ = store.EnsureDefault(ctx)
	return &Service{
		ctx:    ctx,
		store:  store,
		bus:    bus,
		opts:   opts,
		wakeCh: make(chan struct{}, 1),
		status: StatusSnapshot{
			State:              StateDisconnected,
			WidgetBaseURL:      DefaultWidgetBaseURL,
			Scenes:             []SceneInfo{},
			SecretStorageReady: storage.SecretStorageAvailable(),
		},
	}
}

func (s *Service) Store() *Store { return s.store }

func (s *Service) Start() {
	if !s.opts.DisableAutoLoop {
		go s.runLoop(s.ctx)
	}
}

func (s *Service) wake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *Service) Status() StatusSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.status
	cp.Scenes = append([]SceneInfo{}, s.status.Scenes...)
	if cp.WidgetBaseURL == "" {
		cp.WidgetBaseURL = DefaultWidgetBaseURL
	}
	return cp
}

func (s *Service) ActiveWidgetBaseURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.WidgetBaseURL != "" {
		return s.status.WidgetBaseURL
	}
	return DefaultWidgetBaseURL
}

func (s *Service) publishStatus() {
	if s.bus == nil {
		return
	}
	snap := s.Status()
	if data, err := json.Marshal(snap); err == nil {
		s.bus.Publish(events.Event{Topic: "obs.status", Data: string(data)})
	}
}

func (s *Service) activeClient() (*Client, error) {
	s.mu.Lock()
	c := s.client
	s.mu.Unlock()
	if c == nil {
		return nil, ErrNotConnected
	}
	return c, nil
}

func (s *Service) disconnectClient() {
	s.mu.Lock()
	c := s.client
	s.client = nil
	s.status.Connected = false
	s.status.State = StateDisconnected
	s.status.Scenes = []SceneInfo{}
	s.status.CurrentScene = ""
	s.status.Streaming = false
	s.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

func (s *Service) candidateProfiles(ctx context.Context) []Profile {
	profiles, err := s.store.ListProfiles(ctx)
	if err != nil || len(profiles) == 0 {
		return nil
	}
	s.mu.Lock()
	pref := s.preferredID
	s.mu.Unlock()

	ordered := make([]Profile, 0, len(profiles))
	if pref != "" {
		for _, p := range profiles {
			if p.ID == pref {
				ordered = append(ordered, p)
				break
			}
		}
	}
	for _, p := range profiles {
		if p.ID == pref || !p.Enabled {
			continue
		}
		if pref == "" && !p.AutoConnect {
			continue
		}
		ordered = append(ordered, p)
	}
	return ordered
}

func (s *Service) connectOne(ctx context.Context, p Profile) (*Client, error) {
	pw := s.store.ProfilePassword(ctx, p.ID)
	dialCtx, cancel := context.WithTimeout(ctx, s.opts.DialTimeout)
	defer cancel()

	s.mu.Lock()
	s.status.State = StateConnecting
	s.status.ActiveProfileID = p.ID
	s.status.ActiveProfileName = p.Name
	s.status.ActiveHost = p.Host
	s.status.ActivePort = p.Port
	if p.WidgetBaseURL != "" {
		s.status.WidgetBaseURL = p.WidgetBaseURL
	} else {
		s.status.WidgetBaseURL = DefaultWidgetBaseURL
	}
	s.mu.Unlock()
	s.publishStatus()

	client, hello, err := DialAndIdentify(dialCtx, ProfileWSURL(p), pw, func(evType string, evData json.RawMessage) {
		s.handleOBSEvent(evType, evData)
	})
	if err != nil {
		state := StateError
		if errors.Is(err, ErrAuthFailed) {
			state = StateAuthError
		}
		s.mu.Lock()
		s.status.Connected = false
		s.status.State = state
		s.status.LastError = SanitizeError(err, pw)
		s.mu.Unlock()
		s.publishStatus()
		return nil, err
	}

	reqCtx, reqCancel := context.WithTimeout(ctx, s.opts.DialTimeout)
	defer reqCancel()
	ver, _ := client.GetVersion(reqCtx)
	sceneResp, _ := client.GetSceneList(reqCtx)
	streaming, _ := client.GetStreamStatus(reqCtx)

	scenes := make([]SceneInfo, 0, len(sceneResp.Scenes))
	for _, sc := range sceneResp.Scenes {
		scenes = append(scenes, SceneInfo{Name: sc.SceneName, Index: sc.SceneIndex})
	}
	baseURL := p.WidgetBaseURL
	if baseURL == "" {
		baseURL = DefaultWidgetBaseURL
	}

	s.mu.Lock()
	old := s.client
	s.client = client
	s.activeConfigDir = p.OBSConfigDir
	s.status = StatusSnapshot{
		State:              StateConnected,
		Connected:          true,
		ActiveProfileID:    p.ID,
		ActiveProfileName:  p.Name,
		ActiveHost:         p.Host,
		ActivePort:         p.Port,
		WidgetBaseURL:      baseURL,
		OBSVersion:         ver.OBSVersion,
		WSVersion:          hello.OBSWebSocketVersion,
		RPCVersion:         hello.NegotiatedRPC,
		CurrentScene:       sceneResp.CurrentProgramSceneName,
		Scenes:             scenes,
		Streaming:          streaming,
		LastError:          "",
		ReconnectCount:     s.status.ReconnectCount,
		SecretStorageReady: storage.SecretStorageAvailable(),
	}
	s.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	s.publishStatus()
	return client, nil
}

func (s *Service) ConnectProfile(ctx context.Context, profileID string) error {
	id := strings.ToLower(strings.TrimSpace(profileID))
	var p Profile
	var err error
	if id != "" {
		p, err = s.store.GetProfile(ctx, id)
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.preferredID = p.ID
		s.manualPause = false
		s.mu.Unlock()
		_, err = s.connectOne(ctx, p)
		s.wake()
		return err
	}

	s.mu.Lock()
	s.manualPause = false
	s.mu.Unlock()
	candidates := s.candidateProfiles(ctx)
	if len(candidates) == 0 {
		return ErrNotConnected
	}
	var lastErr error
	for _, cand := range candidates {
		if _, err := s.connectOne(ctx, cand); err == nil {
			s.wake()
			return nil
		} else {
			lastErr = err
		}
	}
	return lastErr
}

func (s *Service) Disconnect() {
	s.mu.Lock()
	s.manualPause = true
	s.mu.Unlock()
	s.disconnectClient()
	s.publishStatus()
}

func (s *Service) handleOBSEvent(eventType string, eventData json.RawMessage) {
	switch eventType {
	case "CurrentProgramSceneChanged":
		var payload struct {
			SceneName string `json:"sceneName"`
		}
		if json.Unmarshal(eventData, &payload) == nil && payload.SceneName != "" {
			s.mu.Lock()
			s.status.CurrentScene = payload.SceneName
			s.mu.Unlock()
			s.publishStatus()
		}
	case "SceneListChanged":
		c, err := s.activeClient()
		if err != nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
			defer cancel()
			resp, err := c.GetSceneList(ctx)
			if err != nil {
				return
			}
			scenes := make([]SceneInfo, 0, len(resp.Scenes))
			for _, sc := range resp.Scenes {
				scenes = append(scenes, SceneInfo{Name: sc.SceneName, Index: sc.SceneIndex})
			}
			s.mu.Lock()
			s.status.Scenes = scenes
			if resp.CurrentProgramSceneName != "" {
				s.status.CurrentScene = resp.CurrentProgramSceneName
			}
			s.mu.Unlock()
			s.publishStatus()
		}()
	case "StreamStateChanged":
		var payload struct {
			OutputActive bool `json:"outputActive"`
		}
		if json.Unmarshal(eventData, &payload) == nil {
			s.mu.Lock()
			s.status.Streaming = payload.OutputActive
			s.mu.Unlock()
			s.publishStatus()
		}
	case "ExitStarted":
		s.disconnectClient()
		s.publishStatus()
	}
}

func (s *Service) runLoop(ctx context.Context) {
	backoff := s.opts.ReconnectInitial
	for {
		if ctx.Err() != nil {
			s.disconnectClient()
			return
		}
		s.mu.Lock()
		paused := s.manualPause
		active := s.client
		s.mu.Unlock()

		if paused {
			select {
			case <-ctx.Done():
				return
			case <-s.wakeCh:
			}
			continue
		}

		if active != nil {
			select {
			case <-ctx.Done():
				s.disconnectClient()
				return
			case <-s.wakeCh:
				continue
			case <-active.Done():
				s.mu.Lock()
				if s.client == active {
					s.client = nil
					s.status.Connected = false
					if !s.manualPause {
						s.status.State = StateReconnecting
						s.status.ReconnectCount++
					} else {
						s.status.State = StateDisconnected
					}
				}
				s.mu.Unlock()
				s.publishStatus()
			}
		}

		connected := false
		for _, p := range s.candidateProfiles(ctx) {
			if ctx.Err() != nil {
				s.disconnectClient()
				return
			}
			if _, err := s.connectOne(ctx, p); err == nil {
				connected = true
				backoff = s.opts.ReconnectInitial
				break
			}
		}
		if connected {
			continue
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			s.disconnectClient()
			return
		case <-s.wakeCh:
			timer.Stop()
			backoff = s.opts.ReconnectInitial
		case <-timer.C:
			backoff *= 2
			if backoff > s.opts.ReconnectMax {
				backoff = s.opts.ReconnectMax
			}
		}
	}
}

// SwitchScene switches the OBS active program scene.
func (s *Service) SwitchScene(ctx context.Context, sceneName string) error {
	name := clampRunes(sceneName, maxSceneNameRunes)
	if name == "" || hasControlChar(name) {
		return fmt.Errorf("%w: sceneName is required", ErrInvalidInput)
	}
	c, err := s.activeClient()
	if err != nil {
		return err
	}
	if err := c.SetCurrentProgramScene(ctx, name); err != nil {
		return err
	}
	s.mu.Lock()
	s.status.CurrentScene = name
	s.mu.Unlock()
	s.publishStatus()
	return nil
}

// StopStream asks OBS to stop the active broadcast output.
func (s *Service) StopStream(ctx context.Context) error {
	c, err := s.activeClient()
	if err != nil {
		return err
	}
	return c.StopStream(ctx)
}

// RefreshBrowserSource triggers a cache-busting reload on an OBS Browser Source.
func (s *Service) RefreshBrowserSource(ctx context.Context, sourceName string) error {
	name := clampRunes(sourceName, maxSceneNameRunes)
	if name == "" || hasControlChar(name) {
		return fmt.Errorf("%w: sourceName is required", ErrInvalidInput)
	}
	c, err := s.activeClient()
	if err != nil {
		return err
	}
	return c.PressInputPropertiesButton(ctx, name, "refreshnocache")
}

// SetSourceVisibility toggles a scene item's enabled/visible state in OBS.
func (s *Service) SetSourceVisibility(ctx context.Context, sceneName, sourceName string, visible bool) error {
	src := clampRunes(sourceName, maxSceneNameRunes)
	if src == "" || hasControlChar(src) {
		return fmt.Errorf("%w: sourceName is required", ErrInvalidInput)
	}
	c, err := s.activeClient()
	if err != nil {
		return err
	}
	scene := strings.TrimSpace(sceneName)
	if scene == "" {
		scene = s.Status().CurrentScene
	}
	if scene == "" {
		return fmt.Errorf("%w: sceneName is required", ErrInvalidInput)
	}
	itemID, err := c.GetSceneItemID(ctx, scene, src)
	if err != nil {
		return err
	}
	return c.SetSceneItemEnabled(ctx, scene, itemID, visible)
}

// AddOrUpdateBrowserSource creates an OBS browser_source with preset dimensions
// or updates its URL and dimensions in place if it already exists.
func (s *Service) AddOrUpdateBrowserSource(ctx context.Context, req AddSourceRequest) (AddSourceResult, error) {
	sourceName := strings.TrimSpace(req.SourceName)
	targetPath := strings.TrimSpace(req.URL)
	width := req.Width
	height := req.Height

	if key := strings.ToLower(strings.TrimSpace(req.Preset)); key != "" {
		found := false
		for _, p := range BuiltInOverlayPresets() {
			if p.Key == key {
				if sourceName == "" {
					sourceName = p.Name
				}
				if targetPath == "" {
					targetPath = p.Path
				}
				if width <= 0 {
					width = p.Width
				}
				if height <= 0 {
					height = p.Height
				}
				found = true
				break
			}
		}
		if !found {
			return AddSourceResult{}, fmt.Errorf("%w: unknown preset %q", ErrInvalidInput, key)
		}
	}
	sourceName = clampRunes(sourceName, maxSceneNameRunes)
	if sourceName == "" || hasControlChar(sourceName) {
		return AddSourceResult{}, fmt.Errorf("%w: sourceName is required", ErrInvalidInput)
	}
	if width <= 0 {
		width = 1920
	}
	if height <= 0 {
		height = 1080
	}
	if width > 7680 || height > 4320 {
		return AddSourceResult{}, fmt.Errorf("%w: dimensions out of range", ErrInvalidInput)
	}
	fullURL, err := ResolveOverlayURL(s.ActiveWidgetBaseURL(), targetPath)
	if err != nil {
		return AddSourceResult{}, err
	}

	c, err := s.activeClient()
	if err != nil {
		return AddSourceResult{}, err
	}
	sceneName := strings.TrimSpace(req.SceneName)
	if sceneName == "" {
		sceneName = s.Status().CurrentScene
	}
	if sceneName == "" {
		return AddSourceResult{}, fmt.Errorf("%w: no active scene selected", ErrInvalidInput)
	}

	settings := map[string]any{
		"url":                   fullURL,
		"width":                 width,
		"height":                height,
		"shutdown":              false,
		"restart_when_active":   false,
		"reroute_audio":         false,
		"webpage_control_level": 1,
	}

	res := AddSourceResult{
		SourceName: sourceName,
		SceneName:  sceneName,
		URL:        fullURL,
		Width:      width,
		Height:     height,
	}

	if _, err := c.CreateInput(ctx, sceneName, sourceName, "browser_source", settings, true); err == nil {
		res.Created = true
		return res, nil
	} else {
		var reqErr *RequestError
		if !errors.As(err, &reqErr) || reqErr.Code != 601 {
			return res, err
		}
	}

	if err := c.SetInputSettings(ctx, sourceName, settings, true); err != nil {
		return res, err
	}
	if _, err := c.GetSceneItemID(ctx, sceneName, sourceName); err != nil {
		_, _ = c.CreateSceneItem(ctx, sceneName, sourceName, true)
	}
	if req.Refresh {
		_ = c.PressInputPropertiesButton(ctx, sourceName, "refreshnocache")
	}
	res.Updated = true
	return res, nil
}

func (s *Service) AddCustomDock(ctx context.Context, req AddDockRequest) (AddDockResult, error) {
	title := strings.TrimSpace(req.Title)
	targetPath := strings.TrimSpace(req.URL)
	if key := strings.ToLower(strings.TrimSpace(req.Preset)); key != "" {
		found := false
		for _, p := range BuiltInDockPresets() {
			if p.Key == key {
				if title == "" {
					title = p.Title
				}
				if targetPath == "" {
					targetPath = p.Path
				}
				found = true
				break
			}
		}
		if !found {
			return AddDockResult{}, fmt.Errorf("%w: unknown dock preset %q", ErrInvalidInput, key)
		}
	}
	fullURL, err := ResolveOverlayURL(s.ActiveWidgetBaseURL(), targetPath)
	if err != nil {
		return AddDockResult{}, err
	}
	configDir := strings.TrimSpace(req.ConfigDir)
	if configDir == "" {
		s.mu.Lock()
		configDir = s.activeConfigDir
		s.mu.Unlock()
	}
	if configDir == "" {
		configDir = s.opts.DefaultConfigDir
	}
	return RegisterCustomDock(configDir, title, fullURL)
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
		return errors.New("trailing data")
	}
	return nil
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrProfileNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrProfileExists):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrInvalidProfile), errors.Is(err, ErrInvalidInput), errors.Is(err, ErrCannotDeleteDefault):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrAuthFailed):
		http.Error(w, err.Error(), http.StatusUnauthorized)
	case errors.Is(err, ErrNotConnected):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		http.Error(w, SanitizeError(err), http.StatusBadGateway)
	}
}

func (s *Service) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /obs/status", s.handleStatus)
	mux.HandleFunc("GET /obs/profiles", s.handleListProfiles)
	mux.HandleFunc("POST /obs/profiles", s.handleCreateProfile)
	mux.HandleFunc("PUT /obs/profiles/{id}", s.handleUpdateProfile)
	mux.HandleFunc("DELETE /obs/profiles/{id}", s.handleDeleteProfile)
	mux.HandleFunc("POST /obs/connect", s.handleConnect)
	mux.HandleFunc("POST /obs/disconnect", s.handleDisconnect)
	mux.HandleFunc("POST /obs/add-source", s.handleAddSource)
	mux.HandleFunc("POST /obs/add-dock", s.handleAddDock)
	mux.HandleFunc("POST /obs/scene", s.handleSwitchScene)
	mux.HandleFunc("POST /obs/stop-stream", s.handleStopStream)
	mux.HandleFunc("POST /obs/source/visibility", s.handleSourceVisibility)
	mux.HandleFunc("POST /obs/source/refresh", s.handleSourceRefresh)
}

func (s *Service) handleStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Status())
}

func (s *Service) handleListProfiles(w http.ResponseWriter, r *http.Request) {
	profiles, err := s.store.ListProfiles(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"profiles":       profiles,
		"overlayPresets": BuiltInOverlayPresets(),
		"dockPresets":    BuiltInDockPresets(),
		"widgetBaseUrl":  s.ActiveWidgetBaseURL(),
	})
}

func (s *Service) handleCreateProfile(w http.ResponseWriter, r *http.Request) {
	var in ProfileInput
	if err := decodeJSON(w, r, &in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	p, err := s.store.CreateProfile(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	s.wake()
	writeJSON(w, http.StatusCreated, p)
}

func (s *Service) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in ProfileInput
	if err := decodeJSON(w, r, &in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	p, err := s.store.UpdateProfile(r.Context(), id, in)
	if err != nil {
		writeError(w, err)
		return
	}
	s.mu.Lock()
	if s.status.ActiveProfileID == p.ID {
		s.status.ActiveProfileName = p.Name
		if p.WidgetBaseURL != "" {
			s.status.WidgetBaseURL = p.WidgetBaseURL
		} else {
			s.status.WidgetBaseURL = DefaultWidgetBaseURL
		}
		s.activeConfigDir = p.OBSConfigDir
	}
	s.mu.Unlock()
	s.publishStatus()
	s.wake()
	writeJSON(w, http.StatusOK, p)
}

func (s *Service) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteProfile(r.Context(), id); err != nil {
		writeError(w, err)
		return
	}
	s.mu.Lock()
	wasActive := s.status.ActiveProfileID == id
	if s.preferredID == id {
		s.preferredID = ""
	}
	s.mu.Unlock()
	if wasActive {
		s.disconnectClient()
		s.publishStatus()
	}
	s.wake()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleConnect(w http.ResponseWriter, r *http.Request) {
	var req ConnectRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
	}
	if err := s.ConnectProfile(r.Context(), req.ProfileID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.Status())
}

func (s *Service) handleDisconnect(w http.ResponseWriter, _ *http.Request) {
	s.Disconnect()
	writeJSON(w, http.StatusOK, s.Status())
}

func (s *Service) handleAddSource(w http.ResponseWriter, r *http.Request) {
	var req AddSourceRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	res, err := s.AddOrUpdateBrowserSource(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Service) handleAddDock(w http.ResponseWriter, r *http.Request) {
	var req AddDockRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	res, err := s.AddCustomDock(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Service) handleSwitchScene(w http.ResponseWriter, r *http.Request) {
	var req SceneSwitchRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := s.SwitchScene(r.Context(), req.SceneName); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.Status())
}

func (s *Service) handleStopStream(w http.ResponseWriter, r *http.Request) {
	if err := s.StopStream(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.Status())
}

func (s *Service) handleSourceVisibility(w http.ResponseWriter, r *http.Request) {
	var req VisibilityRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := s.SetSourceVisibility(r.Context(), req.SceneName, req.SourceName, req.Visible); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) handleSourceRefresh(w http.ResponseWriter, r *http.Request) {
	var req RefreshSourceRequest
	if err := decodeJSON(w, r, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := s.RefreshBrowserSource(r.Context(), req.SourceName); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
