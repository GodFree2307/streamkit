package chat

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

const (
	DefaultScreenID    = "default"
	defaultScreenName  = "Основной чат"
	defaultTheme       = "classic"
	maxScreens         = 50
	maxScreenBodyBytes = 4096
	maxScreenNameRunes = 60
)

var (
	ErrInvalidScreen  = errors.New("invalid chat screen")
	ErrScreenExists   = errors.New("chat screen already exists")
	ErrScreenNotFound = errors.New("chat screen not found")

	validScreenID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
)

type Screen struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Theme             string  `json:"theme"`
	FontSize          int     `json:"fontSize"`
	LineHeight        float64 `json:"lineHeight"`
	MaxMessages       int     `json:"maxMessages"`
	FadeSeconds       int     `json:"fadeSeconds"`
	HighlightRoles    bool    `json:"highlightRoles"`
	ShowBadges        bool    `json:"showBadges"`
	ShowTimestamps    bool    `json:"showTimestamps"`
	ShowChannelEvents bool    `json:"showChannelEvents"`
	HideBots          bool    `json:"hideBots"`
	ShowTwitchEmotes  bool    `json:"showTwitchEmotes"`
	Show7TVEmotes     bool    `json:"show7tvEmotes"`
	ShowBTTVEmotes    bool    `json:"showBttvEmotes"`
	ShowFFZEmotes     bool    `json:"showFfzEmotes"`
	EmoteScale        float64 `json:"emoteScale"`
	CreatedAt         string  `json:"createdAt"`
	UpdatedAt         string  `json:"updatedAt"`
}

type ScreenInput struct {
	ID                string
	Name              string
	Theme             string
	FontSize          int
	LineHeight        float64
	MaxMessages       int
	FadeSeconds       int
	HighlightRoles    bool
	ShowBadges        bool
	ShowTimestamps    bool
	ShowChannelEvents bool
	HideBots          bool
	ShowTwitchEmotes  bool
	Show7TVEmotes     bool
	ShowBTTVEmotes    bool
	ShowFFZEmotes     bool
	EmoteScale        float64
}

type ScreenEvent struct {
	Action string  `json:"action"`
	ID     string  `json:"id,omitempty"`
	Screen *Screen `json:"screen,omitempty"`
}

type ScreenStore struct {
	db          *sql.DB
	bus         *events.Bus
	themeExists func(string) bool
	mu          sync.Mutex
}

// NewScreenStore manages persisted chat overlay screens and broadcasts updates on events.Bus.
func NewScreenStore(db *sql.DB, bus *events.Bus, themeExists func(string) bool) *ScreenStore {
	if themeExists == nil {
		themeExists = func(id string) bool {
			return id == "classic" || id == "compact" || id == "bubbles" || id == "ticker"
		}
	}
	return &ScreenStore{db: db, bus: bus, themeExists: themeExists}
}

func (s *ScreenStore) ensureDefaultLocked(ctx context.Context) error {
	fontSize := 20
	if raw, err := storage.Get(ctx, s.db, "fontSize"); err == nil {
		if v, err := strconv.Atoi(raw); err == nil && v >= 12 && v <= 64 {
			fontSize = v
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO chat_screens
			(id, name, theme, font_size, line_height, max_messages, fade_seconds,
			 highlight_roles, show_badges, show_timestamps, show_channel_events, hide_bots,
			 show_twitch_emotes, show_7tv_emotes, show_bttv_emotes, show_ffz_emotes, emote_scale,
			 created_at, updated_at)
		VALUES (?, ?, ?, ?, 1.4, 20, 0, 1, 1, 0, 1, 1, 1, 1, 1, 1, 1.0, ?, ?)
	`, DefaultScreenID, defaultScreenName, defaultTheme, fontSize, now, now)
	return err
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func scanScreen(scanner interface{ Scan(...any) error }) (Screen, error) {
	var (
		sc                                                               Screen
		highlightRoles, showBadges, showTimestamps, showEvents, hideBots int
		showTwitch, show7TV, showBTTV, showFFZ                           int
	)
	if err := scanner.Scan(
		&sc.ID, &sc.Name, &sc.Theme, &sc.FontSize, &sc.LineHeight,
		&sc.MaxMessages, &sc.FadeSeconds,
		&highlightRoles, &showBadges, &showTimestamps, &showEvents, &hideBots,
		&showTwitch, &show7TV, &showBTTV, &showFFZ, &sc.EmoteScale,
		&sc.CreatedAt, &sc.UpdatedAt,
	); err != nil {
		return Screen{}, err
	}
	sc.HighlightRoles = highlightRoles != 0
	sc.ShowBadges = showBadges != 0
	sc.ShowTimestamps = showTimestamps != 0
	sc.ShowChannelEvents = showEvents != 0
	sc.HideBots = hideBots != 0
	sc.ShowTwitchEmotes = showTwitch != 0
	sc.Show7TVEmotes = show7TV != 0
	sc.ShowBTTVEmotes = showBTTV != 0
	sc.ShowFFZEmotes = showFFZ != 0
	return sc, nil
}

const selectScreenCols = `id, name, theme, font_size, line_height, max_messages, fade_seconds, highlight_roles, show_badges, show_timestamps, show_channel_events, hide_bots, show_twitch_emotes, show_7tv_emotes, show_bttv_emotes, show_ffz_emotes, emote_scale, created_at, updated_at`

func (s *ScreenStore) validateInput(in ScreenInput, requireID bool) (ScreenInput, error) {
	if requireID || in.ID != "" {
		if !validScreenID.MatchString(in.ID) {
			return ScreenInput{}, fmt.Errorf("%w: invalid screen id", ErrInvalidScreen)
		}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxScreenNameRunes || hasControlChar(name) {
		return ScreenInput{}, fmt.Errorf("%w: invalid screen name", ErrInvalidScreen)
	}
	theme := strings.TrimSpace(in.Theme)
	if theme == "" {
		theme = defaultTheme
	}
	if !s.themeExists(theme) {
		return ScreenInput{}, fmt.Errorf("%w: unknown theme %q", ErrInvalidScreen, theme)
	}
	if in.FontSize < 12 || in.FontSize > 64 {
		return ScreenInput{}, fmt.Errorf("%w: fontSize must be 12..64", ErrInvalidScreen)
	}
	if math.IsNaN(in.LineHeight) || math.IsInf(in.LineHeight, 0) || in.LineHeight < 1.0 || in.LineHeight > 2.5 {
		return ScreenInput{}, fmt.Errorf("%w: lineHeight must be 1.0..2.5", ErrInvalidScreen)
	}
	if in.MaxMessages < 1 || in.MaxMessages > 100 {
		return ScreenInput{}, fmt.Errorf("%w: maxMessages must be 1..100", ErrInvalidScreen)
	}
	if in.FadeSeconds < 0 || in.FadeSeconds > 3600 {
		return ScreenInput{}, fmt.Errorf("%w: fadeSeconds must be 0..3600", ErrInvalidScreen)
	}
	if math.IsNaN(in.EmoteScale) || math.IsInf(in.EmoteScale, 0) || in.EmoteScale < 0.5 || in.EmoteScale > 3.0 {
		return ScreenInput{}, fmt.Errorf("%w: emoteScale must be 0.5..3.0", ErrInvalidScreen)
	}
	in.Name = name
	in.Theme = theme
	return in, nil
}

func (s *ScreenStore) publishScreen(ev ScreenEvent) {
	if s.bus == nil {
		return
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	s.bus.Publish(events.Event{Topic: "chat.screen", Data: string(data)})
}

func (s *ScreenStore) List(ctx context.Context) ([]Screen, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDefaultLocked(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+selectScreenCols+` FROM chat_screens ORDER BY CASE WHEN id = 'default' THEN 0 ELSE 1 END, created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Screen, 0)
	for rows.Next() {
		sc, err := scanScreen(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

func (s *ScreenStore) Get(ctx context.Context, id string) (Screen, error) {
	if !validScreenID.MatchString(id) {
		return Screen{}, ErrInvalidScreen
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDefaultLocked(ctx); err != nil {
		return Screen{}, err
	}
	sc, err := scanScreen(s.db.QueryRowContext(ctx, `SELECT `+selectScreenCols+` FROM chat_screens WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Screen{}, ErrScreenNotFound
	}
	return sc, err
}

func generateScreenID() string {
	return "screen-" + strings.ToLower(rand.Text())[:12]
}

func (s *ScreenStore) Create(ctx context.Context, in ScreenInput) (Screen, error) {
	in.ID = strings.TrimSpace(in.ID)
	if in.ID == "" {
		in.ID = generateScreenID()
	}
	in, err := s.validateInput(in, true)
	if err != nil {
		return Screen{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDefaultLocked(ctx); err != nil {
		return Screen{}, err
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_screens`).Scan(&count); err != nil {
		return Screen{}, err
	}
	if count >= maxScreens {
		return Screen{}, fmt.Errorf("%w: screen limit reached", ErrInvalidScreen)
	}
	var existing int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_screens WHERE id = ?`, in.ID).Scan(&existing); err != nil {
		return Screen{}, err
	}
	if existing > 0 {
		return Screen{}, ErrScreenExists
	}

	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO chat_screens
			(id, name, theme, font_size, line_height, max_messages, fade_seconds,
			 highlight_roles, show_badges, show_timestamps, show_channel_events, hide_bots,
			 show_twitch_emotes, show_7tv_emotes, show_bttv_emotes, show_ffz_emotes, emote_scale,
			 created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, in.ID, in.Name, in.Theme, in.FontSize, in.LineHeight, in.MaxMessages, in.FadeSeconds,
		boolToInt(in.HighlightRoles), boolToInt(in.ShowBadges), boolToInt(in.ShowTimestamps),
		boolToInt(in.ShowChannelEvents), boolToInt(in.HideBots),
		boolToInt(in.ShowTwitchEmotes), boolToInt(in.Show7TVEmotes), boolToInt(in.ShowBTTVEmotes),
		boolToInt(in.ShowFFZEmotes), in.EmoteScale, now, now); err != nil {
		return Screen{}, err
	}
	sc := Screen{
		ID:                in.ID,
		Name:              in.Name,
		Theme:             in.Theme,
		FontSize:          in.FontSize,
		LineHeight:        in.LineHeight,
		MaxMessages:       in.MaxMessages,
		FadeSeconds:       in.FadeSeconds,
		HighlightRoles:    in.HighlightRoles,
		ShowBadges:        in.ShowBadges,
		ShowTimestamps:    in.ShowTimestamps,
		ShowChannelEvents: in.ShowChannelEvents,
		HideBots:          in.HideBots,
		ShowTwitchEmotes:  in.ShowTwitchEmotes,
		Show7TVEmotes:     in.Show7TVEmotes,
		ShowBTTVEmotes:    in.ShowBTTVEmotes,
		ShowFFZEmotes:     in.ShowFFZEmotes,
		EmoteScale:        in.EmoteScale,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	s.publishScreen(ScreenEvent{Action: "upsert", ID: sc.ID, Screen: &sc})
	return sc, nil
}

func (s *ScreenStore) Update(ctx context.Context, id string, in ScreenInput) (Screen, error) {
	if !validScreenID.MatchString(id) {
		return Screen{}, ErrInvalidScreen
	}
	in.ID = id
	in, err := s.validateInput(in, true)
	if err != nil {
		return Screen{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDefaultLocked(ctx); err != nil {
		return Screen{}, err
	}
	cur, err := scanScreen(s.db.QueryRowContext(ctx, `SELECT `+selectScreenCols+` FROM chat_screens WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Screen{}, ErrScreenNotFound
	} else if err != nil {
		return Screen{}, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Screen{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE chat_screens SET
			name = ?, theme = ?, font_size = ?, line_height = ?, max_messages = ?, fade_seconds = ?,
			highlight_roles = ?, show_badges = ?, show_timestamps = ?, show_channel_events = ?, hide_bots = ?,
			show_twitch_emotes = ?, show_7tv_emotes = ?, show_bttv_emotes = ?, show_ffz_emotes = ?, emote_scale = ?,
			updated_at = ?
		WHERE id = ?
	`, in.Name, in.Theme, in.FontSize, in.LineHeight, in.MaxMessages, in.FadeSeconds,
		boolToInt(in.HighlightRoles), boolToInt(in.ShowBadges), boolToInt(in.ShowTimestamps),
		boolToInt(in.ShowChannelEvents), boolToInt(in.HideBots),
		boolToInt(in.ShowTwitchEmotes), boolToInt(in.Show7TVEmotes), boolToInt(in.ShowBTTVEmotes),
		boolToInt(in.ShowFFZEmotes), in.EmoteScale, now, id); err != nil {
		_ = tx.Rollback()
		return Screen{}, err
	}
	// Keep legacy /settings fontSize aligned with the default screen.
	if id == DefaultScreenID {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('fontSize', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, strconv.Itoa(in.FontSize)); err != nil {
			_ = tx.Rollback()
			return Screen{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Screen{}, err
	}

	sc := Screen{
		ID:                id,
		Name:              in.Name,
		Theme:             in.Theme,
		FontSize:          in.FontSize,
		LineHeight:        in.LineHeight,
		MaxMessages:       in.MaxMessages,
		FadeSeconds:       in.FadeSeconds,
		HighlightRoles:    in.HighlightRoles,
		ShowBadges:        in.ShowBadges,
		ShowTimestamps:    in.ShowTimestamps,
		ShowChannelEvents: in.ShowChannelEvents,
		HideBots:          in.HideBots,
		ShowTwitchEmotes:  in.ShowTwitchEmotes,
		Show7TVEmotes:     in.Show7TVEmotes,
		ShowBTTVEmotes:    in.ShowBTTVEmotes,
		ShowFFZEmotes:     in.ShowFFZEmotes,
		EmoteScale:        in.EmoteScale,
		CreatedAt:         cur.CreatedAt,
		UpdatedAt:         now,
	}
	s.publishScreen(ScreenEvent{Action: "upsert", ID: sc.ID, Screen: &sc})
	if id == DefaultScreenID && s.bus != nil {
		data, _ := json.Marshal(map[string]int{"fontSize": sc.FontSize})
		s.bus.Publish(events.Event{Topic: "settings", Data: string(data)})
	}
	return sc, nil
}

func (s *ScreenStore) Delete(ctx context.Context, id string) error {
	if !validScreenID.MatchString(id) {
		return ErrInvalidScreen
	}
	if id == DefaultScreenID {
		return fmt.Errorf("%w: default screen cannot be deleted", ErrInvalidScreen)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM chat_screens WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrScreenNotFound
	}
	s.publishScreen(ScreenEvent{Action: "delete", ID: id})
	return nil
}

// ResetTheme falls back any screens using slug to the classic theme after custom theme deletion.
func (s *ScreenStore) ResetTheme(ctx context.Context, slug string) error {
	if slug == "" || slug == defaultTheme {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+selectScreenCols+` FROM chat_screens WHERE theme = ?`, slug)
	if err != nil {
		return err
	}
	var updated []Screen
	now := time.Now().UTC().Format(time.RFC3339)
	for rows.Next() {
		sc, err := scanScreen(rows)
		if err != nil {
			rows.Close()
			return err
		}
		sc.Theme = defaultTheme
		sc.UpdatedAt = now
		updated = append(updated, sc)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(updated) == 0 {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE chat_screens SET theme = ?, updated_at = ? WHERE theme = ?`, defaultTheme, now, slug); err != nil {
		return err
	}
	for i := range updated {
		sc := updated[i]
		s.publishScreen(ScreenEvent{Action: "upsert", ID: sc.ID, Screen: &sc})
	}
	return nil
}

type screenRequest struct {
	ID                *string  `json:"id"`
	Name              *string  `json:"name"`
	Theme             *string  `json:"theme"`
	FontSize          *int     `json:"fontSize"`
	LineHeight        *float64 `json:"lineHeight"`
	MaxMessages       *int     `json:"maxMessages"`
	FadeSeconds       *int     `json:"fadeSeconds"`
	HighlightRoles    *bool    `json:"highlightRoles"`
	ShowBadges        *bool    `json:"showBadges"`
	ShowTimestamps    *bool    `json:"showTimestamps"`
	ShowChannelEvents *bool    `json:"showChannelEvents"`
	HideBots          *bool    `json:"hideBots"`
	ShowTwitchEmotes  *bool    `json:"showTwitchEmotes"`
	Show7TVEmotes     *bool    `json:"show7tvEmotes"`
	ShowBTTVEmotes    *bool    `json:"showBttvEmotes"`
	ShowFFZEmotes     *bool    `json:"showFfzEmotes"`
	EmoteScale        *float64 `json:"emoteScale"`
}

func decodeScreenRequest(w http.ResponseWriter, r *http.Request) (screenRequest, error) {
	defer r.Body.Close()
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxScreenBodyBytes))
	decoder.DisallowUnknownFields()
	var req screenRequest
	if err := decoder.Decode(&req); err != nil {
		return screenRequest{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return screenRequest{}, errors.New("trailing data")
	}
	return req, nil
}

func buildCreateInput(req screenRequest) (ScreenInput, error) {
	if req.Name == nil {
		return ScreenInput{}, fmt.Errorf("%w: name is required", ErrInvalidScreen)
	}
	in := ScreenInput{
		Name:              *req.Name,
		Theme:             defaultTheme,
		FontSize:          20,
		LineHeight:        1.4,
		MaxMessages:       20,
		FadeSeconds:       0,
		HighlightRoles:    true,
		ShowBadges:        true,
		ShowTimestamps:    false,
		ShowChannelEvents: true,
		HideBots:          true,
		ShowTwitchEmotes:  true,
		Show7TVEmotes:     true,
		ShowBTTVEmotes:    true,
		ShowFFZEmotes:     true,
		EmoteScale:        1.0,
	}
	if req.ID != nil {
		in.ID = *req.ID
	}
	if req.Theme != nil {
		in.Theme = *req.Theme
	}
	if req.FontSize != nil {
		in.FontSize = *req.FontSize
	}
	if req.LineHeight != nil {
		in.LineHeight = *req.LineHeight
	}
	if req.MaxMessages != nil {
		in.MaxMessages = *req.MaxMessages
	}
	if req.FadeSeconds != nil {
		in.FadeSeconds = *req.FadeSeconds
	}
	if req.HighlightRoles != nil {
		in.HighlightRoles = *req.HighlightRoles
	}
	if req.ShowBadges != nil {
		in.ShowBadges = *req.ShowBadges
	}
	if req.ShowTimestamps != nil {
		in.ShowTimestamps = *req.ShowTimestamps
	}
	if req.ShowChannelEvents != nil {
		in.ShowChannelEvents = *req.ShowChannelEvents
	}
	if req.HideBots != nil {
		in.HideBots = *req.HideBots
	}
	if req.ShowTwitchEmotes != nil {
		in.ShowTwitchEmotes = *req.ShowTwitchEmotes
	}
	if req.Show7TVEmotes != nil {
		in.Show7TVEmotes = *req.Show7TVEmotes
	}
	if req.ShowBTTVEmotes != nil {
		in.ShowBTTVEmotes = *req.ShowBTTVEmotes
	}
	if req.ShowFFZEmotes != nil {
		in.ShowFFZEmotes = *req.ShowFFZEmotes
	}
	if req.EmoteScale != nil {
		in.EmoteScale = *req.EmoteScale
	}
	return in, nil
}

func buildUpdateInput(req screenRequest, existing Screen) (ScreenInput, error) {
	if req.Name == nil || req.Theme == nil || req.FontSize == nil || req.LineHeight == nil ||
		req.MaxMessages == nil || req.FadeSeconds == nil || req.HighlightRoles == nil ||
		req.ShowBadges == nil || req.ShowTimestamps == nil || req.ShowChannelEvents == nil || req.HideBots == nil {
		return ScreenInput{}, fmt.Errorf("%w: missing required screen fields", ErrInvalidScreen)
	}
	in := ScreenInput{
		Name:              *req.Name,
		Theme:             *req.Theme,
		FontSize:          *req.FontSize,
		LineHeight:        *req.LineHeight,
		MaxMessages:       *req.MaxMessages,
		FadeSeconds:       *req.FadeSeconds,
		HighlightRoles:    *req.HighlightRoles,
		ShowBadges:        *req.ShowBadges,
		ShowTimestamps:    *req.ShowTimestamps,
		ShowChannelEvents: *req.ShowChannelEvents,
		HideBots:          *req.HideBots,
		ShowTwitchEmotes:  existing.ShowTwitchEmotes,
		Show7TVEmotes:     existing.Show7TVEmotes,
		ShowBTTVEmotes:    existing.ShowBTTVEmotes,
		ShowFFZEmotes:     existing.ShowFFZEmotes,
		EmoteScale:        existing.EmoteScale,
	}
	if req.ShowTwitchEmotes != nil {
		in.ShowTwitchEmotes = *req.ShowTwitchEmotes
	}
	if req.Show7TVEmotes != nil {
		in.Show7TVEmotes = *req.Show7TVEmotes
	}
	if req.ShowBTTVEmotes != nil {
		in.ShowBTTVEmotes = *req.ShowBTTVEmotes
	}
	if req.ShowFFZEmotes != nil {
		in.ShowFFZEmotes = *req.ShowFFZEmotes
	}
	if req.EmoteScale != nil {
		in.EmoteScale = *req.EmoteScale
	}
	return in, nil
}

func writeScreenError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrScreenExists):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrScreenNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrInvalidScreen):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, "Chat screen error", http.StatusInternalServerError)
	}
}

func registerScreenRoutes(mux *http.ServeMux, store *ScreenStore, overlayHTML []byte) {
	mux.HandleFunc("GET /chat/screens", func(w http.ResponseWriter, r *http.Request) {
		list, err := store.List(r.Context())
		if err != nil {
			http.Error(w, "Could not list chat screens", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"screens": list})
	})

	mux.HandleFunc("GET /chat/screens/{id}", func(w http.ResponseWriter, r *http.Request) {
		sc, err := store.Get(r.Context(), r.PathValue("id"))
		if err != nil {
			writeScreenError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(sc)
	})

	mux.HandleFunc("POST /chat/screens", func(w http.ResponseWriter, r *http.Request) {
		req, err := decodeScreenRequest(w, r)
		if err != nil {
			http.Error(w, "Invalid chat screen", http.StatusBadRequest)
			return
		}
		in, err := buildCreateInput(req)
		if err != nil {
			writeScreenError(w, err)
			return
		}
		sc, err := store.Create(r.Context(), in)
		if err != nil {
			writeScreenError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(sc)
	})

	mux.HandleFunc("PUT /chat/screens/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		req, err := decodeScreenRequest(w, r)
		if err != nil {
			http.Error(w, "Invalid chat screen", http.StatusBadRequest)
			return
		}
		if req.ID != nil && *req.ID != id {
			http.Error(w, "Screen id mismatch", http.StatusBadRequest)
			return
		}
		existing, err := store.Get(r.Context(), id)
		if err != nil {
			writeScreenError(w, err)
			return
		}
		in, err := buildUpdateInput(req, existing)
		if err != nil {
			writeScreenError(w, err)
			return
		}
		sc, err := store.Update(r.Context(), id, in)
		if err != nil {
			writeScreenError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(sc)
	})

	mux.HandleFunc("DELETE /chat/screens/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := store.Delete(r.Context(), r.PathValue("id")); err != nil {
			writeScreenError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /overlay/chat/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, err := store.Get(r.Context(), id); err != nil {
			writeScreenError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(overlayHTML)
	})
}
