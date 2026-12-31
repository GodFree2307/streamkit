package polls

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/themes"
)

const (
	KindPoll       = "poll"
	KindPrediction = "prediction"

	PhaseActive    = "active"
	PhaseLocked    = "locked"
	PhaseCompleted = "completed"
	PhaseCancelled = "cancelled"

	ThemeClassic = "classic"
	ThemeCompact = "compact"
	ThemeNeon    = "neon"
	ThemeGlass   = "glass"

	PosTopLeft     = "top-left"
	PosTopRight    = "top-right"
	PosBottomLeft  = "bottom-left"
	PosBottomRight = "bottom-right"
	PosCenter      = "center"

	StateDisconnected = "disconnected"
	StateConnecting   = "connecting"
	StateConnected    = "connected"

	MinAutoHideSeconds = 0
	MaxAutoHideSeconds = 120
	DefaultAutoHideSec = 12

	MinWidthPx     = 260
	MaxWidthPx     = 960
	DefaultWidthPx = 440

	maxChoices     = 10
	maxTitleRunes  = 160
	maxChoiceRunes = 80
)

var (
	ErrInvalidInput = errors.New("invalid polls input")

	hexColorRE = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

	validPositions = map[string]bool{
		PosTopLeft:     true,
		PosTopRight:    true,
		PosBottomLeft:  true,
		PosBottomRight: true,
		PosCenter:      true,
	}

	builtInThemes = []themes.Theme{
		{ID: ThemeClassic, Name: "Классическая", Description: "Карточка с полосами прогресса и таймером", BuiltIn: true},
		{ID: ThemeCompact, Name: "Компактная", Description: "Узкая плашка с плотным списком вариантов", BuiltIn: true},
		{ID: ThemeNeon, Name: "Неон", Description: "Яркая неоновая обводка и подсветка лидера", BuiltIn: true},
		{ID: ThemeGlass, Name: "Стекло", Description: "Полупрозрачная капсула с мягким бликом", BuiltIn: true},
	}
)

func BuiltInThemes() []themes.Theme {
	out := make([]themes.Theme, len(builtInThemes))
	copy(out, builtInThemes)
	return out
}

type Settings struct {
	Enabled         bool   `json:"enabled"`
	ShowPolls       bool   `json:"showPolls"`
	ShowPredictions bool   `json:"showPredictions"`
	AutoHideSeconds int    `json:"autoHideSeconds"`
	ShowCounts      bool   `json:"showCounts"`
	ShowPercent     bool   `json:"showPercent"`
	ShowTimer       bool   `json:"showTimer"`
	ShowPredictors  bool   `json:"showPredictors"`
	Theme           string `json:"theme"`
	Position        string `json:"position"`
	AccentColor     string `json:"accentColor"`
	TextColor       string `json:"textColor"`
	BgColor         string `json:"bgColor"`
	WidthPx         int    `json:"widthPx"`
}

func DefaultSettings() Settings {
	return Settings{
		Enabled:         true,
		ShowPolls:       true,
		ShowPredictions: true,
		AutoHideSeconds: DefaultAutoHideSec,
		ShowCounts:      true,
		ShowPercent:     true,
		ShowTimer:       true,
		ShowPredictors:  true,
		Theme:           ThemeClassic,
		Position:        PosTopRight,
		AccentColor:     "#abf2d0",
		TextColor:       "#f2eff8",
		BgColor:         "#14131a",
		WidthPx:         DefaultWidthPx,
	}
}

type Option struct {
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	Color         string  `json:"color,omitempty"`
	Votes         int     `json:"votes"`
	ChannelPoints int     `json:"channelPoints"`
	Users         int     `json:"users"`
	Percent       float64 `json:"percent"`
	Odds          float64 `json:"odds,omitempty"`
	Winner        bool    `json:"winner,omitempty"`
	TopPredictor  string  `json:"topPredictor,omitempty"`
}

type ActiveItem struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Status      string   `json:"status"`
	Options     []Option `json:"options"`
	TotalVotes  int      `json:"totalVotes"`
	TotalPoints int      `json:"totalPoints"`
	TotalUsers  int      `json:"totalUsers"`
	WinnerIDs   []string `json:"winnerIds,omitempty"`
	StartedAt   string   `json:"startedAt,omitempty"`
	EndsAt      string   `json:"endsAt,omitempty"`
	EndedAt     string   `json:"endedAt,omitempty"`
	HideAt      string   `json:"hideAt,omitempty"`
	Simulated   bool     `json:"simulated,omitempty"`
	UpdatedAt   string   `json:"updatedAt"`
}

type TwitchStatus struct {
	Connected     bool     `json:"connected"`
	State         string   `json:"state"`
	Login         string   `json:"login,omitempty"`
	ActiveTopics  []string `json:"activeTopics"`
	GrantedScopes []string `json:"grantedScopes"`
	MissingScopes []string `json:"missingScopes"`
	LastError     string   `json:"lastError,omitempty"`
}

type StateSnapshot struct {
	Settings   Settings     `json:"settings"`
	Active     *ActiveItem  `json:"active"`
	Twitch     TwitchStatus `json:"twitch"`
	ServerTime string       `json:"serverTime"`
}

type SimulateRequest struct {
	Action          string   `json:"action"`
	Kind            string   `json:"kind,omitempty"`
	Title           string   `json:"title,omitempty"`
	DurationSeconds int      `json:"durationSeconds,omitempty"`
	Choices         []string `json:"choices,omitempty"`
	WinnerIndex     *int     `json:"winnerIndex,omitempty"`
	Cancel          bool     `json:"cancel,omitempty"`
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

func normalizeHex(raw, fallback string, allowTransparent bool) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return fallback, nil
	}
	if allowTransparent && s == "transparent" {
		return "transparent", nil
	}
	if !hexColorRE.MatchString(s) {
		return "", fmt.Errorf("%w: invalid color %q", ErrInvalidInput, raw)
	}
	return s, nil
}

func NormalizeSettings(in Settings, themeExists func(string) bool) (Settings, error) {
	def := DefaultSettings()
	out := in

	if out.AutoHideSeconds < MinAutoHideSeconds || out.AutoHideSeconds > MaxAutoHideSeconds {
		return Settings{}, fmt.Errorf("%w: autoHideSeconds must be %d..%d", ErrInvalidInput, MinAutoHideSeconds, MaxAutoHideSeconds)
	}
	if out.WidthPx == 0 {
		out.WidthPx = def.WidthPx
	}
	if out.WidthPx < MinWidthPx || out.WidthPx > MaxWidthPx {
		return Settings{}, fmt.Errorf("%w: widthPx must be %d..%d", ErrInvalidInput, MinWidthPx, MaxWidthPx)
	}

	out.Position = strings.ToLower(strings.TrimSpace(out.Position))
	if out.Position == "" {
		out.Position = def.Position
	}
	if !validPositions[out.Position] {
		return Settings{}, fmt.Errorf("%w: invalid position %q", ErrInvalidInput, out.Position)
	}

	out.Theme = strings.ToLower(strings.TrimSpace(out.Theme))
	if out.Theme == "" {
		out.Theme = def.Theme
	}
	if themeExists != nil && !themeExists(out.Theme) {
		return Settings{}, fmt.Errorf("%w: unknown theme %q", ErrInvalidInput, out.Theme)
	}

	var err error
	if out.AccentColor, err = normalizeHex(out.AccentColor, def.AccentColor, false); err != nil {
		return Settings{}, err
	}
	if out.TextColor, err = normalizeHex(out.TextColor, def.TextColor, false); err != nil {
		return Settings{}, err
	}
	if out.BgColor, err = normalizeHex(out.BgColor, def.BgColor, true); err != nil {
		return Settings{}, err
	}
	return out, nil
}
