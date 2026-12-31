package obs

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	DefaultProfileID     = "local"
	DefaultProfileName   = "Локальный OBS"
	DefaultHost          = "127.0.0.1"
	DefaultPort          = 4455
	DefaultWidgetBaseURL = "http://127.0.0.1:8787"
	MaxProfiles          = 20

	StateDisconnected = "disconnected"
	StateConnecting   = "connecting"
	StateConnected    = "connected"
	StateReconnecting = "reconnecting"
	StateAuthError    = "auth_error"
	StateError        = "error"

	maxNameRunes      = 60
	maxHostLen        = 128
	maxWidgetURLLen   = 256
	maxConfigDirLen   = 512
	maxSceneNameRunes = 120
	maxTitleRunes     = 80
	maxErrorRunes     = 160
)

var (
	ErrInvalidProfile      = errors.New("invalid obs profile")
	ErrProfileNotFound     = errors.New("obs profile not found")
	ErrProfileExists       = errors.New("obs profile already exists")
	ErrCannotDeleteDefault = errors.New("cannot delete default obs profile")
	ErrNotConnected        = errors.New("obs is not connected")
	ErrAuthFailed          = errors.New("obs authentication failed")
	ErrInvalidInput        = errors.New("invalid input")

	validProfileIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	validHostRE      = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
)

type Profile struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Host               string `json:"host"`
	Port               int    `json:"port"`
	UseTLS             bool   `json:"useTls"`
	PasswordConfigured bool   `json:"passwordConfigured"`
	SecretStorageReady bool   `json:"secretStorageReady"`
	WidgetBaseURL      string `json:"widgetBaseUrl,omitempty"`
	OBSConfigDir       string `json:"obsConfigDir,omitempty"`
	Priority           int    `json:"priority"`
	Enabled            bool   `json:"enabled"`
	AutoConnect        bool   `json:"autoConnect"`
	CreatedAt          string `json:"createdAt,omitempty"`
	UpdatedAt          string `json:"updatedAt,omitempty"`
}

type ProfileInput struct {
	ID            string  `json:"id,omitempty"`
	Name          string  `json:"name"`
	Host          string  `json:"host"`
	Port          int     `json:"port"`
	UseTLS        bool    `json:"useTls"`
	Password      *string `json:"password,omitempty"`
	ClearPassword bool    `json:"clearPassword,omitempty"`
	WidgetBaseURL string  `json:"widgetBaseUrl,omitempty"`
	OBSConfigDir  string  `json:"obsConfigDir,omitempty"`
	Priority      int     `json:"priority"`
	Enabled       *bool   `json:"enabled,omitempty"`
	AutoConnect   *bool   `json:"autoConnect,omitempty"`
}

type SceneInfo struct {
	Name  string `json:"name"`
	Index int    `json:"index"`
}

type StatusSnapshot struct {
	State              string      `json:"state"`
	Connected          bool        `json:"connected"`
	ActiveProfileID    string      `json:"activeProfileId,omitempty"`
	ActiveProfileName  string      `json:"activeProfileName,omitempty"`
	ActiveHost         string      `json:"activeHost,omitempty"`
	ActivePort         int         `json:"activePort,omitempty"`
	WidgetBaseURL      string      `json:"widgetBaseUrl"`
	OBSVersion         string      `json:"obsVersion,omitempty"`
	WSVersion          string      `json:"wsVersion,omitempty"`
	RPCVersion         int         `json:"rpcVersion,omitempty"`
	CurrentScene       string      `json:"currentScene,omitempty"`
	Scenes             []SceneInfo `json:"scenes"`
	Streaming          bool        `json:"streaming"`
	LastError          string      `json:"lastError,omitempty"`
	ReconnectCount     int         `json:"reconnectCount"`
	SecretStorageReady bool        `json:"secretStorageReady"`
}

type OverlayPreset struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type DockPreset struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Path  string `json:"path"`
}

type AddSourceRequest struct {
	Preset     string `json:"preset,omitempty"`
	SourceName string `json:"sourceName,omitempty"`
	SceneName  string `json:"sceneName,omitempty"`
	URL        string `json:"url,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	Refresh    bool   `json:"refresh,omitempty"`
}

type AddSourceResult struct {
	SourceName string `json:"sourceName"`
	SceneName  string `json:"sceneName"`
	URL        string `json:"url"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Created    bool   `json:"created"`
	Updated    bool   `json:"updated"`
}

type AddDockRequest struct {
	Preset    string `json:"preset,omitempty"`
	Title     string `json:"title,omitempty"`
	URL       string `json:"url,omitempty"`
	ConfigDir string `json:"configDir,omitempty"`
}

type AddDockResult struct {
	AppliedToConfig bool   `json:"appliedToConfig"`
	Title           string `json:"title"`
	URL             string `json:"url"`
	ConfigPath      string `json:"configPath,omitempty"`
	RequiresRestart bool   `json:"requiresRestart"`
	Instructions    string `json:"instructions,omitempty"`
}

type SceneSwitchRequest struct {
	SceneName string `json:"sceneName"`
}

type VisibilityRequest struct {
	SceneName  string `json:"sceneName,omitempty"`
	SourceName string `json:"sourceName"`
	Visible    bool   `json:"visible"`
}

type RefreshSourceRequest struct {
	SourceName string `json:"sourceName"`
}

type ConnectRequest struct {
	ProfileID string `json:"profileId,omitempty"`
}

func BuiltInOverlayPresets() []OverlayPreset {
	return []OverlayPreset{
		{Key: "chat", Name: "OSD — Чат", Path: "/overlay/chat/default", Width: 400, Height: 720},
		{Key: "tts", Name: "OSD — Озвучка (TTS)", Path: "/overlay/tts", Width: 320, Height: 120},
		{Key: "alerts", Name: "OSD — Оповещения", Path: "/overlay/donate/alerts", Width: 1920, Height: 1080},
		{Key: "goal", Name: "OSD — Сбор средств", Path: "/overlay/goal", Width: 800, Height: 180},
		{Key: "donatestats", Name: "OSD — Топы донатов", Path: "/overlay/donate/stats/default", Width: 520, Height: 340},
	}
}

func BuiltInDockPresets() []DockPreset {
	return []DockPreset{
		{Key: "dashboard", Title: "OSD — Панель", Path: "/"},
		{Key: "alerts", Title: "OSD — Оповещения", Path: "/overlay/donate/alerts?preview=1"},
		{Key: "counters", Title: "OSD — Счётчики", Path: "/dock/counters"},
		{Key: "media", Title: "OSD — Медиа-очередь", Path: "/dock/media"},
		{Key: "ai", Title: "OSD — AI-модерация", Path: "/dock/ai"},
		{Key: "vtube", Title: "OSD — VTube очередь", Path: "/dock/vtube"},
	}
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func clampRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func ValidateHost(raw string) (string, error) {
	h := strings.TrimSpace(raw)
	if h == "" {
		return DefaultHost, nil
	}
	if len(h) > maxHostLen || hasControlChar(h) || strings.ContainsAny(h, "/\\?#@ ") {
		return "", fmt.Errorf("%w: invalid host", ErrInvalidProfile)
	}
	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
		return strings.Trim(h, "[]"), nil
	}
	if !validHostRE.MatchString(h) {
		return "", fmt.Errorf("%w: invalid hostname", ErrInvalidProfile)
	}
	return strings.ToLower(h), nil
}

func ValidateWidgetBaseURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if len(s) > maxWidgetURLLen || hasControlChar(s) {
		return "", fmt.Errorf("%w: invalid widgetBaseUrl", ErrInvalidProfile)
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%w: malformed widgetBaseUrl", ErrInvalidProfile)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("%w: widgetBaseUrl must use http or https", ErrInvalidProfile)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func ResolveOverlayURL(baseURL, pathOrURL string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = DefaultWidgetBaseURL
	}
	raw := strings.TrimSpace(pathOrURL)
	if raw == "" || hasControlChar(raw) {
		return "", fmt.Errorf("%w: invalid overlay URL", ErrInvalidInput)
	}
	if strings.HasPrefix(raw, "/") {
		return base + raw, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%w: malformed overlay URL", ErrInvalidInput)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("%w: overlay URL must use http or https", ErrInvalidInput)
	}
	return u.String(), nil
}

func ProfileWSURL(p Profile) string {
	scheme := "ws"
	if p.UseTLS {
		scheme = "wss"
	}
	host := p.Host
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("%s://%s:%d", scheme, host, p.Port)
}

func NormalizeProfile(id string, in ProfileInput, existing *Profile) (Profile, error) {
	out := Profile{
		ID:            strings.ToLower(strings.TrimSpace(id)),
		Name:          DefaultProfileName,
		Host:          DefaultHost,
		Port:          DefaultPort,
		Enabled:       true,
		AutoConnect:   true,
		WidgetBaseURL: "",
	}
	if existing != nil {
		out = *existing
		if out.ID == "" {
			out.ID = strings.ToLower(strings.TrimSpace(id))
		}
	}
	if out.ID != "" && !validProfileIDRE.MatchString(out.ID) {
		return Profile{}, fmt.Errorf("%w: invalid profile id", ErrInvalidProfile)
	}
	if name := clampRunes(in.Name, maxNameRunes); name != "" {
		if hasControlChar(name) {
			return Profile{}, fmt.Errorf("%w: invalid name", ErrInvalidProfile)
		}
		out.Name = name
	}
	host, err := ValidateHost(in.Host)
	if err != nil {
		return Profile{}, err
	}
	out.Host = host
	port := in.Port
	if port == 0 {
		if existing != nil && existing.Port > 0 {
			port = existing.Port
		} else {
			port = DefaultPort
		}
	}
	if port < 1 || port > 65535 {
		return Profile{}, fmt.Errorf("%w: port must be 1..65535", ErrInvalidProfile)
	}
	out.Port = port
	out.UseTLS = in.UseTLS
	wURL, err := ValidateWidgetBaseURL(in.WidgetBaseURL)
	if err != nil {
		return Profile{}, err
	}
	out.WidgetBaseURL = wURL
	dir := strings.TrimSpace(in.OBSConfigDir)
	if len(dir) > maxConfigDirLen || hasControlChar(dir) {
		return Profile{}, fmt.Errorf("%w: invalid obsConfigDir", ErrInvalidProfile)
	}
	out.OBSConfigDir = dir
	if in.Priority < -1000 || in.Priority > 1000 {
		out.Priority = 0
	} else {
		out.Priority = in.Priority
	}
	if in.Enabled != nil {
		out.Enabled = *in.Enabled
	}
	if in.AutoConnect != nil {
		out.AutoConnect = *in.AutoConnect
	}
	return out, nil
}

func SanitizeError(err error, secrets ...string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "[redacted]")
		}
	}
	var b strings.Builder
	b.Grow(len(msg))
	for _, r := range msg {
		if unicode.IsControl(r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if utf8.RuneCountInString(out) > maxErrorRunes {
		rs := []rune(out)
		out = string(rs[:maxErrorRunes])
	}
	return out
}
