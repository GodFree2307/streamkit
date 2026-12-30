package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

const (
	BotFilterSettingKey = "bot_filter"
	maxCustomBots       = 200
	maxBotBodyBytes     = 8192
)

var (
	ErrInvalidBotFilter = errors.New("invalid bot filter")
	defaultBots         = []string{
		"nightbot",
		"streamelements",
		"moobot",
		"fossabot",
		"wizebot",
		"streamlabs",
		"sery_bot",
	}
	defaultBotSet = func() map[string]struct{} {
		m := make(map[string]struct{}, len(defaultBots))
		for _, login := range defaultBots {
			m[login] = struct{}{}
		}
		return m
	}()
	validBotLogin = regexp.MustCompile(`^[a-z0-9_-]{1,40}$`)
)

type BotFilterConfig struct {
	UseDefaults      bool     `json:"useDefaults"`
	DisabledDefaults []string `json:"disabledDefaults"`
	Custom           []string `json:"custom"`
}

type BotFilterState struct {
	UseDefaults      bool     `json:"useDefaults"`
	Defaults         []string `json:"defaults"`
	DisabledDefaults []string `json:"disabledDefaults"`
	Custom           []string `json:"custom"`
	Effective        []string `json:"effective"`
}

type BotFilter struct {
	db      *sql.DB
	writeMu sync.Mutex

	mu              sync.RWMutex
	cfg             BotFilterConfig
	effective       map[string]struct{}
	sortedEffective []string
	loadErr         error
}

// DefaultBots returns a copy of the curated built-in bot login list.
func DefaultBots() []string {
	return slices.Clone(defaultBots)
}

// NormalizeBotLogin trims whitespace and a leading '@', lowercases the login, and validates allowed characters.
func NormalizeBotLogin(raw string) (string, bool) {
	login := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
	if !validBotLogin.MatchString(login) {
		return "", false
	}
	return login, true
}

// NewBotFilter loads persisted bot filter settings from SQLite or initializes default settings.
func NewBotFilter(ctx context.Context, db *sql.DB) (*BotFilter, error) {
	cfg := BotFilterConfig{
		UseDefaults:      true,
		DisabledDefaults: []string{},
		Custom:           []string{},
	}
	f := &BotFilter{db: db}
	f.applyLocked(cfg)
	if db == nil {
		return f, nil
	}
	raw, err := storage.Get(ctx, db, BotFilterSettingKey)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return f, nil
		}
		f.loadErr = err
		return f, err
	}
	var stored BotFilterConfig
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		f.loadErr = err
		return f, err
	}
	normalized, err := normalizeBotConfig(stored)
	if err != nil {
		f.loadErr = err
		return f, err
	}
	f.applyLocked(normalized)
	return f, nil
}

func normalizeBotConfig(cfg BotFilterConfig) (BotFilterConfig, error) {
	if len(cfg.Custom) > maxCustomBots {
		return BotFilterConfig{}, ErrInvalidBotFilter
	}
	disabledSeen := make(map[string]struct{}, len(cfg.DisabledDefaults))
	disabled := make([]string, 0, len(cfg.DisabledDefaults))
	for _, entry := range cfg.DisabledDefaults {
		login, ok := NormalizeBotLogin(entry)
		if !ok {
			return BotFilterConfig{}, ErrInvalidBotFilter
		}
		if _, exists := defaultBotSet[login]; !exists {
			return BotFilterConfig{}, ErrInvalidBotFilter
		}
		if _, dup := disabledSeen[login]; dup {
			continue
		}
		disabledSeen[login] = struct{}{}
		disabled = append(disabled, login)
	}
	sort.Strings(disabled)

	customSeen := make(map[string]struct{}, len(cfg.Custom))
	custom := make([]string, 0, len(cfg.Custom))
	for _, entry := range cfg.Custom {
		login, ok := NormalizeBotLogin(entry)
		if !ok {
			return BotFilterConfig{}, ErrInvalidBotFilter
		}
		if _, dup := customSeen[login]; dup {
			continue
		}
		customSeen[login] = struct{}{}
		custom = append(custom, login)
	}
	sort.Strings(custom)

	return BotFilterConfig{
		UseDefaults:      cfg.UseDefaults,
		DisabledDefaults: disabled,
		Custom:           custom,
	}, nil
}

func (f *BotFilter) applyLocked(cfg BotFilterConfig) {
	disabled := make(map[string]struct{}, len(cfg.DisabledDefaults))
	for _, login := range cfg.DisabledDefaults {
		disabled[login] = struct{}{}
	}
	eff := make(map[string]struct{}, len(defaultBots)+len(cfg.Custom))
	if cfg.UseDefaults {
		for _, login := range defaultBots {
			if _, off := disabled[login]; !off {
				eff[login] = struct{}{}
			}
		}
	}
	for _, login := range cfg.Custom {
		eff[login] = struct{}{}
	}
	sorted := make([]string, 0, len(eff))
	for login := range eff {
		sorted = append(sorted, login)
	}
	sort.Strings(sorted)
	f.cfg = cfg
	f.effective = eff
	f.sortedEffective = sorted
}

func (f *BotFilter) IsBot(login string) bool {
	if f == nil {
		return false
	}
	key := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(login), "@"))
	if key == "" {
		return false
	}
	f.mu.RLock()
	_, ok := f.effective[key]
	f.mu.RUnlock()
	return ok
}

func (f *BotFilter) IsBotMessage(msg Message) bool {
	if f == nil {
		return false
	}
	if msg.Login != "" {
		return f.IsBot(msg.Login)
	}
	return f.IsBot(msg.Author)
}

func (f *BotFilter) Effective() []string {
	if f == nil {
		return []string{}
	}
	f.mu.RLock()
	out := slices.Clone(f.sortedEffective)
	f.mu.RUnlock()
	if out == nil {
		return []string{}
	}
	return out
}

func (f *BotFilter) State() BotFilterState {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.stateLocked()
}

func (f *BotFilter) stateLocked() BotFilterState {
	return BotFilterState{
		UseDefaults:      f.cfg.UseDefaults,
		Defaults:         DefaultBots(),
		DisabledDefaults: slices.Clone(f.cfg.DisabledDefaults),
		Custom:           slices.Clone(f.cfg.Custom),
		Effective:        slices.Clone(f.sortedEffective),
	}
}

func (f *BotFilter) loadError() error {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.loadErr
}

// Save validates, persists, and activates a new bot filter configuration.
func (f *BotFilter) Save(ctx context.Context, cfg BotFilterConfig) (BotFilterState, error) {
	normalized, err := normalizeBotConfig(cfg)
	if err != nil {
		return BotFilterState{}, err
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return BotFilterState{}, err
	}
	// Persist before mutating in-memory state so callers never see uncommitted config.
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	if f.db != nil {
		if err := storage.Set(ctx, f.db, BotFilterSettingKey, string(raw)); err != nil {
			return BotFilterState{}, err
		}
	}
	f.mu.Lock()
	f.applyLocked(normalized)
	f.loadErr = nil
	state := f.stateLocked()
	f.mu.Unlock()
	return state, nil
}

type botFilterRequest struct {
	UseDefaults      *bool    `json:"useDefaults"`
	DisabledDefaults []string `json:"disabledDefaults"`
	Custom           []string `json:"custom"`
}

func registerBotRoutes(mux *http.ServeMux, filter *BotFilter) {
	mux.HandleFunc("GET /settings/bots", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if filter == nil || filter.loadError() != nil {
			http.Error(w, "Could not read bot filter settings", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(filter.State())
	})
	mux.HandleFunc("PUT /settings/bots", func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBotBodyBytes))
		decoder.DisallowUnknownFields()
		var req botFilterRequest
		if err := decoder.Decode(&req); err != nil {
			http.Error(w, "Invalid bot filter settings", http.StatusBadRequest)
			return
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) || req.UseDefaults == nil {
			http.Error(w, "Invalid bot filter settings", http.StatusBadRequest)
			return
		}
		if filter == nil {
			http.Error(w, "Bot filter unavailable", http.StatusInternalServerError)
			return
		}
		state, err := filter.Save(r.Context(), BotFilterConfig{
			UseDefaults:      *req.UseDefaults,
			DisabledDefaults: req.DisabledDefaults,
			Custom:           req.Custom,
		})
		if err != nil {
			if errors.Is(err, ErrInvalidBotFilter) {
				http.Error(w, "Invalid bot filter settings", http.StatusBadRequest)
				return
			}
			http.Error(w, "Could not save bot filter settings", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(state)
	})
}
