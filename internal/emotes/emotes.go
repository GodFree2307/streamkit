package emotes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/twitch"
)

const (
	ProviderTwitch = "twitch"
	Provider7TV    = "7tv"
	ProviderBTTV   = "bttv"
	ProviderFFZ    = "ffz"

	DefaultCacheTTL    = 6 * time.Hour
	offlineRetryTTL    = 60 * time.Second
	maxResponseBytes   = 4 << 20
	defaultHTTPTimeout = 5 * time.Second
	maxErrLen          = 160

	default7TVBaseURL  = "https://7tv.io/v3"
	defaultBTTVBaseURL = "https://api.betterttv.net/3"
	defaultFFZBaseURL  = "https://api.frankerfacez.com/v1"
)

var (
	allowedHosts = map[string]bool{
		"static-cdn.jtvnw.net": true,
		"cdn.7tv.app":          true,
		"cdn.betterttv.net":    true,
		"cdn.frankerfacez.com": true,
	}
	validEmoteID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
)

type Emote struct {
	ID       string `json:"id"`
	Code     string `json:"code"`
	Provider string `json:"provider"`
	Scope    string `json:"scope"`
	URL      string `json:"url"`
	Animated bool   `json:"animated,omitempty"`
}

type ProviderStatus struct {
	Provider string `json:"provider"`
	Count    int    `json:"count"`
	Error    string `json:"error,omitempty"`
}

type Catalog struct {
	ChannelID string                    `json:"channelId,omitempty"`
	UpdatedAt string                    `json:"updatedAt"`
	ExpiresAt string                    `json:"expiresAt"`
	Emotes    []Emote                   `json:"emotes"`
	Providers map[string]ProviderStatus `json:"providers"`
}

type Options struct {
	CachePath      string
	TTL            time.Duration
	HTTPClient     *http.Client
	SevenTVBaseURL string
	BTTVBaseURL    string
	FFZBaseURL     string
	Now            func() time.Time
}

type sessionSource interface {
	Session() twitch.Session
	OnChange(fn func(twitch.Session)) func()
}

type Manager struct {
	bus  *events.Bus
	auth sessionSource
	opts Options

	fetchMu sync.Mutex
	mu      sync.Mutex
	cached  *Catalog
	lastUID string
}

// ValidateEmoteURL normalizes protocol-relative URLs and enforces an HTTPS CDN host allowlist.
func ValidateEmoteURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return "", false
		}
	}
	if strings.HasPrefix(s, "//") {
		s = "https:" + s
	}
	parsed, err := url.Parse(s)
	if err != nil {
		return "", false
	}
	if parsed.Scheme != "https" || parsed.User != nil || parsed.Port() != "" {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	if !allowedHosts[host] {
		return "", false
	}
	if parsed.Path == "" || parsed.Path == "/" {
		return "", false
	}
	for _, seg := range strings.Split(parsed.Path, "/") {
		if seg == ".." {
			return "", false
		}
	}
	return parsed.String(), true
}

func newManager(bus *events.Bus, auth sessionSource, opts Options) *Manager {
	if opts.TTL <= 0 {
		opts.TTL = DefaultCacheTTL
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	if opts.SevenTVBaseURL == "" {
		opts.SevenTVBaseURL = default7TVBaseURL
	} else {
		opts.SevenTVBaseURL = strings.TrimRight(opts.SevenTVBaseURL, "/")
	}
	if opts.BTTVBaseURL == "" {
		opts.BTTVBaseURL = defaultBTTVBaseURL
	} else {
		opts.BTTVBaseURL = strings.TrimRight(opts.BTTVBaseURL, "/")
	}
	if opts.FFZBaseURL == "" {
		opts.FFZBaseURL = defaultFFZBaseURL
	} else {
		opts.FFZBaseURL = strings.TrimRight(opts.FFZBaseURL, "/")
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Manager{bus: bus, auth: auth, opts: opts}
}

// Register wires GET /emotes/catalog and POST /emotes/refresh into mux without eager network fetches.
func Register(ctx context.Context, mux *http.ServeMux, bus *events.Bus, auth *twitch.Auth, opts Options) *Manager {
	var src sessionSource
	if auth != nil {
		src = auth
	}
	return register(ctx, mux, bus, src, opts)
}

func register(ctx context.Context, mux *http.ServeMux, bus *events.Bus, auth sessionSource, opts Options) *Manager {
	m := newManager(bus, auth, opts)
	if auth != nil {
		m.lastUID = auth.Session().UserID
		unsub := auth.OnChange(func(s twitch.Session) {
			m.mu.Lock()
			changed := s.UserID != m.lastUID
			hadCache := m.cached != nil
			if changed {
				m.lastUID = s.UserID
				m.cached = nil
			}
			m.mu.Unlock()
			if changed && hadCache && s.Active && s.UserID != "" && ctx.Err() == nil {
				go func() {
					_, _ = m.Refresh(ctx)
				}()
			}
		})
		go func() {
			<-ctx.Done()
			unsub()
		}()
	}
	mux.HandleFunc("GET /emotes/catalog", func(w http.ResponseWriter, r *http.Request) {
		cat, err := m.Catalog(r.Context())
		if err != nil {
			http.Error(w, "Could not load emote catalog", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(cat)
	})
	mux.HandleFunc("POST /emotes/refresh", func(w http.ResponseWriter, r *http.Request) {
		cat, err := m.Refresh(r.Context())
		if err != nil {
			http.Error(w, "Could not refresh emote catalog", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(cat)
	})
	return m
}

func (m *Manager) currentChannelID() string {
	if m.auth == nil {
		return ""
	}
	s := m.auth.Session()
	if !s.Active {
		return ""
	}
	return strings.TrimSpace(s.UserID)
}

func isUnexpired(cat *Catalog, channelID string, now time.Time) bool {
	if cat == nil || cat.ChannelID != channelID {
		return false
	}
	exp, err := time.Parse(time.RFC3339, cat.ExpiresAt)
	if err != nil {
		return false
	}
	return now.Before(exp)
}

func cloneCatalog(cat *Catalog) Catalog {
	out := *cat
	if cat.Emotes == nil {
		out.Emotes = []Emote{}
	} else {
		out.Emotes = make([]Emote, len(cat.Emotes))
		copy(out.Emotes, cat.Emotes)
	}
	out.Providers = make(map[string]ProviderStatus, len(cat.Providers))
	for k, v := range cat.Providers {
		out.Providers[k] = v
	}
	return out
}

func (m *Manager) readDiskCache() *Catalog {
	if m.opts.CachePath == "" {
		return nil
	}
	raw, err := os.ReadFile(m.opts.CachePath)
	if err != nil {
		return nil
	}
	var cat Catalog
	if err := json.Unmarshal(raw, &cat); err != nil {
		return nil
	}
	if cat.Emotes == nil {
		cat.Emotes = []Emote{}
	}
	if cat.Providers == nil {
		cat.Providers = map[string]ProviderStatus{}
	}
	// Re-validate cached URLs defensively on load.
	filtered := make([]Emote, 0, len(cat.Emotes))
	for _, em := range cat.Emotes {
		cleanURL, ok := ValidateEmoteURL(em.URL)
		if !ok || em.Code == "" {
			continue
		}
		em.URL = cleanURL
		filtered = append(filtered, em)
	}
	cat.Emotes = filtered
	return &cat
}

func (m *Manager) writeDiskCache(cat Catalog) error {
	if m.opts.CachePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(m.opts.CachePath), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(cat)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(m.opts.CachePath), ".emotes-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, m.opts.CachePath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (m *Manager) Catalog(ctx context.Context) (Catalog, error) {
	channelID := m.currentChannelID()
	now := m.opts.Now().UTC()

	m.mu.Lock()
	if isUnexpired(m.cached, channelID, now) {
		out := cloneCatalog(m.cached)
		m.mu.Unlock()
		return out, nil
	}
	m.mu.Unlock()

	if disk := m.readDiskCache(); isUnexpired(disk, channelID, now) {
		m.mu.Lock()
		m.cached = disk
		out := cloneCatalog(disk)
		m.mu.Unlock()
		return out, nil
	}

	return m.refresh(ctx, channelID, false)
}

func (m *Manager) Refresh(ctx context.Context) (Catalog, error) {
	return m.refresh(ctx, m.currentChannelID(), true)
}

// EmoteCodes returns a copy set of currently loaded in-memory emote codes without making network calls.
func (m *Manager) EmoteCodes() map[string]struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cached == nil || len(m.cached.Emotes) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(m.cached.Emotes))
	for _, em := range m.cached.Emotes {
		if em.Code != "" {
			out[em.Code] = struct{}{}
		}
	}
	return out
}

func (m *Manager) refresh(ctx context.Context, channelID string, force bool) (Catalog, error) {
	m.fetchMu.Lock()
	defer m.fetchMu.Unlock()

	now := m.opts.Now().UTC()
	m.mu.Lock()
	var prev *Catalog
	if m.cached != nil && m.cached.ChannelID == channelID {
		cp := cloneCatalog(m.cached)
		prev = &cp
	}
	if !force && isUnexpired(m.cached, channelID, now) {
		out := cloneCatalog(m.cached)
		m.mu.Unlock()
		return out, nil
	}
	m.mu.Unlock()

	if prev == nil {
		if disk := m.readDiskCache(); disk != nil && disk.ChannelID == channelID {
			prev = disk
		}
	}

	prevByProvider := map[string][]Emote{
		Provider7TV:  {},
		ProviderBTTV: {},
		ProviderFFZ:  {},
	}
	if prev != nil {
		for _, em := range prev.Emotes {
			prevByProvider[em.Provider] = append(prevByProvider[em.Provider], em)
		}
	}

	type fetchResult struct {
		provider string
		emotes   []Emote
		err      error
	}
	providers := []string{Provider7TV, ProviderBTTV, ProviderFFZ}
	results := make([]fetchResult, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		wg.Add(1)
		go func(idx int, provider string) {
			defer wg.Done()
			var (
				list []Emote
				err  error
			)
			switch provider {
			case Provider7TV:
				list, err = m.fetch7TV(ctx, channelID)
			case ProviderBTTV:
				list, err = m.fetchBTTV(ctx, channelID)
			case ProviderFFZ:
				list, err = m.fetchFFZ(ctx, channelID)
			}
			results[idx] = fetchResult{provider: provider, emotes: list, err: err}
		}(i, p)
	}
	wg.Wait()

	merged := make([]Emote, 0)
	statuses := make(map[string]ProviderStatus, len(providers))
	failCount := 0
	for _, res := range results {
		if res.err != nil {
			failCount++
			kept := prevByProvider[res.provider]
			merged = append(merged, kept...)
			statuses[res.provider] = ProviderStatus{
				Provider: res.provider,
				Count:    len(kept),
				Error:    sanitizeError(res.err.Error()),
			}
			continue
		}
		merged = append(merged, res.emotes...)
		statuses[res.provider] = ProviderStatus{
			Provider: res.provider,
			Count:    len(res.emotes),
		}
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Provider != merged[j].Provider {
			return merged[i].Provider < merged[j].Provider
		}
		return merged[i].Code < merged[j].Code
	})

	ttl := m.opts.TTL
	if failCount == len(providers) {
		ttl = offlineRetryTTL
	}
	cat := Catalog{
		ChannelID: channelID,
		UpdatedAt: now.Format(time.RFC3339),
		ExpiresAt: now.Add(ttl).Format(time.RFC3339),
		Emotes:    merged,
		Providers: statuses,
	}

	m.mu.Lock()
	m.cached = &cat
	m.mu.Unlock()
	_ = m.writeDiskCache(cat)

	if m.bus != nil {
		payload, err := json.Marshal(map[string]any{
			"channelId": cat.ChannelID,
			"updatedAt": cat.UpdatedAt,
			"count":     len(cat.Emotes),
		})
		if err == nil {
			m.bus.Publish(events.Event{Topic: "emotes.updated", Data: string(payload)})
		}
	}
	return cloneCatalog(&cat), nil
}

func (m *Manager) getJSON(ctx context.Context, endpoint string, allowNotFound bool, dst any) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := m.opts.HTTPClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if allowNotFound && resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return false, err
	}
	if len(body) > maxResponseBytes {
		return false, errors.New("response exceeds size limit")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return false, err
	}
	return true, nil
}

func mergeProviderEmotes(globalList, channelList []Emote) []Emote {
	byCode := make(map[string]Emote, len(globalList)+len(channelList))
	for _, em := range globalList {
		if em.Code != "" {
			byCode[em.Code] = em
		}
	}
	for _, em := range channelList {
		if em.Code != "" {
			byCode[em.Code] = em
		}
	}
	out := make([]Emote, 0, len(byCode))
	for _, em := range byCode {
		out = append(out, em)
	}
	return out
}

type sevenTVEmote struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Data struct {
		Animated bool `json:"animated"`
		Host     struct {
			URL   string `json:"url"`
			Files []struct {
				Name string `json:"name"`
			} `json:"files"`
		} `json:"host"`
	} `json:"data"`
}

func pick7TVURL(em sevenTVEmote) (string, bool) {
	base := strings.TrimRight(em.Data.Host.URL, "/")
	if base == "" {
		return "", false
	}
	preferred := []string{"2x.webp", "2x.gif", "2x.png", "1x.webp", "1x.gif", "1x.png"}
	available := make(map[string]bool, len(em.Data.Host.Files))
	for _, f := range em.Data.Host.Files {
		available[strings.ToLower(f.Name)] = true
	}
	for _, name := range preferred {
		if available[name] {
			return ValidateEmoteURL(base + "/" + name)
		}
	}
	return "", false
}

func (m *Manager) fetch7TV(ctx context.Context, channelID string) ([]Emote, error) {
	var globalSet struct {
		Emotes []sevenTVEmote `json:"emotes"`
	}
	if _, err := m.getJSON(ctx, m.opts.SevenTVBaseURL+"/emote-sets/global", false, &globalSet); err != nil {
		return nil, err
	}
	convert := func(raw []sevenTVEmote, scope string) []Emote {
		out := make([]Emote, 0, len(raw))
		for _, item := range raw {
			code := strings.TrimSpace(item.Name)
			if code == "" {
				continue
			}
			u, ok := pick7TVURL(item)
			if !ok {
				continue
			}
			out = append(out, Emote{
				ID:       item.ID,
				Code:     code,
				Provider: Provider7TV,
				Scope:    scope,
				URL:      u,
				Animated: item.Data.Animated,
			})
		}
		return out
	}
	globalEmotes := convert(globalSet.Emotes, "global")
	var channelEmotes []Emote
	if channelID != "" {
		var user struct {
			EmoteSet struct {
				Emotes []sevenTVEmote `json:"emotes"`
			} `json:"emote_set"`
		}
		found, err := m.getJSON(ctx, m.opts.SevenTVBaseURL+"/users/twitch/"+url.PathEscape(channelID), true, &user)
		if err != nil {
			return nil, err
		}
		if found {
			channelEmotes = convert(user.EmoteSet.Emotes, "channel")
		}
	}
	return mergeProviderEmotes(globalEmotes, channelEmotes), nil
}

type bttvEmote struct {
	ID        string `json:"id"`
	Code      string `json:"code"`
	ImageType string `json:"imageType"`
	Animated  bool   `json:"animated"`
}

func convertBTTV(raw []bttvEmote, scope string) []Emote {
	out := make([]Emote, 0, len(raw))
	for _, item := range raw {
		code := strings.TrimSpace(item.Code)
		if code == "" || !validEmoteID.MatchString(item.ID) {
			continue
		}
		ext := "png"
		imgType := strings.ToLower(strings.TrimSpace(item.ImageType))
		animated := item.Animated || imgType == "gif"
		if animated {
			ext = "gif"
		} else if imgType == "webp" {
			ext = "webp"
		}
		u, ok := ValidateEmoteURL("https://cdn.betterttv.net/emote/" + item.ID + "/2x." + ext)
		if !ok {
			continue
		}
		out = append(out, Emote{
			ID:       item.ID,
			Code:     code,
			Provider: ProviderBTTV,
			Scope:    scope,
			URL:      u,
			Animated: animated,
		})
	}
	return out
}

func (m *Manager) fetchBTTV(ctx context.Context, channelID string) ([]Emote, error) {
	var globalRaw []bttvEmote
	if _, err := m.getJSON(ctx, m.opts.BTTVBaseURL+"/cached/emotes/global", false, &globalRaw); err != nil {
		return nil, err
	}
	globalEmotes := convertBTTV(globalRaw, "global")
	var channelEmotes []Emote
	if channelID != "" {
		var user struct {
			ChannelEmotes []bttvEmote `json:"channelEmotes"`
			SharedEmotes  []bttvEmote `json:"sharedEmotes"`
		}
		found, err := m.getJSON(ctx, m.opts.BTTVBaseURL+"/cached/users/twitch/"+url.PathEscape(channelID), true, &user)
		if err != nil {
			return nil, err
		}
		if found {
			combined := make([]bttvEmote, 0, len(user.ChannelEmotes)+len(user.SharedEmotes))
			combined = append(combined, user.ChannelEmotes...)
			combined = append(combined, user.SharedEmotes...)
			channelEmotes = convertBTTV(combined, "channel")
		}
	}
	return mergeProviderEmotes(globalEmotes, channelEmotes), nil
}

type ffzEmoticon struct {
	ID       int               `json:"id"`
	Name     string            `json:"name"`
	URLs     map[string]string `json:"urls"`
	Animated map[string]string `json:"animated"`
}

func convertFFZ(raw []ffzEmoticon, scope string) []Emote {
	out := make([]Emote, 0, len(raw))
	for _, item := range raw {
		code := strings.TrimSpace(item.Name)
		if code == "" {
			continue
		}
		var (
			rawURL   string
			animated bool
		)
		for _, k := range []string{"2", "1", "4"} {
			if v := strings.TrimSpace(item.Animated[k]); v != "" {
				rawURL = v
				animated = true
				break
			}
		}
		if rawURL == "" {
			for _, k := range []string{"2", "1", "4"} {
				if v := strings.TrimSpace(item.URLs[k]); v != "" {
					rawURL = v
					break
				}
			}
		}
		u, ok := ValidateEmoteURL(rawURL)
		if !ok {
			continue
		}
		out = append(out, Emote{
			ID:       strconv.Itoa(item.ID),
			Code:     code,
			Provider: ProviderFFZ,
			Scope:    scope,
			URL:      u,
			Animated: animated,
		})
	}
	return out
}

func (m *Manager) fetchFFZ(ctx context.Context, channelID string) ([]Emote, error) {
	var globalResp struct {
		DefaultSets []int `json:"default_sets"`
		Sets        map[string]struct {
			Emoticons []ffzEmoticon `json:"emoticons"`
		} `json:"sets"`
	}
	if _, err := m.getJSON(ctx, m.opts.FFZBaseURL+"/set/global", false, &globalResp); err != nil {
		return nil, err
	}
	var globalEmotes []Emote
	for _, setID := range globalResp.DefaultSets {
		if set, ok := globalResp.Sets[strconv.Itoa(setID)]; ok {
			globalEmotes = append(globalEmotes, convertFFZ(set.Emoticons, "global")...)
		}
	}
	var channelEmotes []Emote
	if channelID != "" {
		var roomResp struct {
			Room struct {
				Set int `json:"set"`
			} `json:"room"`
			Sets map[string]struct {
				Emoticons []ffzEmoticon `json:"emoticons"`
			} `json:"sets"`
		}
		found, err := m.getJSON(ctx, m.opts.FFZBaseURL+"/room/id/"+url.PathEscape(channelID), true, &roomResp)
		if err != nil {
			return nil, err
		}
		if found {
			if set, ok := roomResp.Sets[strconv.Itoa(roomResp.Room.Set)]; ok {
				channelEmotes = convertFFZ(set.Emoticons, "channel")
			}
		}
	}
	return mergeProviderEmotes(globalEmotes, channelEmotes), nil
}

func sanitizeError(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxErrLen {
		r := []rune(s)
		return string(r[:maxErrLen])
	}
	return s
}
