package counters

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/bot"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/themes"
)

const (
	KindNumber    = "number"
	KindUptime    = "uptime"
	KindCountdown = "countdown"
	KindStopwatch = "stopwatch"
	KindSubathon  = "subathon"

	StatePaused   = "paused"
	StateRunning  = "running"
	StateFinished = "finished"

	EventDonation   = "donation"
	EventSub        = "sub"
	EventResub      = "resub"
	EventGiftSub    = "gift_sub"
	EventBits       = "bits"
	EventRedemption = "redemption"
	EventRaid       = "raid"
	EventFollow     = "follow"

	ModePerEvent = "per_event"
	ModePerUnit  = "per_unit"

	SoundNone    = "none"
	SoundChime   = "chime"
	SoundBell    = "bell"
	SoundGong    = "gong"
	SoundFanfare = "fanfare"
	SoundAlarm   = "alarm"

	ThemeBadge      = "badge"
	ThemeBigNumber  = "big-number"
	ThemeNeon       = "neon"
	ThemeScoreboard = "scoreboard"

	MaxCounters           = 50
	MaxBindingsPerCounter = 30
	MaxLogRetention       = 500
	MaxAudioFileBytes     = 10 << 20
	MaxAudioFiles         = 50

	maxNameRunes        = 60
	maxAffixRunes       = 32
	maxZeroTextRunes    = 120
	maxChatMessageRunes = 300
	maxSceneNameRunes   = 120
	maxKeywordRunes     = 80
	maxRewardRunes      = 120
)

var (
	ErrNotFound        = errors.New("counter not found")
	ErrBindingNotFound = errors.New("binding not found")
	ErrExists          = errors.New("counter already exists")
	ErrInvalidInput    = errors.New("invalid input")
	ErrLimitReached    = errors.New("limit reached")
	ErrInvalidAudio    = errors.New("invalid audio file")
	ErrAudioTooLarge   = errors.New("audio file exceeds limit")
	ErrAudioNotFound   = errors.New("audio file not found")

	validSlugRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	validHexRE   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	validAudioRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}\.(mp3|wav|ogg)$`)
	durTokenRE   = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*(h|hr|hrs|ч|m|min|mins|м|мин|s|sec|secs|с|сек)`)

	validKinds = map[string]bool{
		KindNumber:    true,
		KindUptime:    true,
		KindCountdown: true,
		KindStopwatch: true,
		KindSubathon:  true,
	}

	validEventTypes = map[string]bool{
		EventDonation:   true,
		EventSub:        true,
		EventResub:      true,
		EventGiftSub:    true,
		EventBits:       true,
		EventRedemption: true,
		EventRaid:       true,
		EventFollow:     true,
	}

	validModes = map[string]bool{
		ModePerEvent: true,
		ModePerUnit:  true,
	}

	builtInSoundMap = map[string]bool{
		SoundNone:    true,
		SoundChime:   true,
		SoundBell:    true,
		SoundGong:    true,
		SoundFanfare: true,
		SoundAlarm:   true,
	}
)

type ChatSender interface {
	SendMessage(text string) bool
}

type OBSSwitcher interface {
	SwitchScene(ctx context.Context, sceneName string) error
}

type StreamProvider interface {
	StreamStatus(ctx context.Context) (bool, time.Time)
}

type SoundPreset struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func BuiltInThemes() []themes.Theme {
	return []themes.Theme{
		{ID: ThemeBadge, Name: "Значок", Description: "Компактная плашка с подписью и значением", BuiltIn: true},
		{ID: ThemeBigNumber, Name: "Крупная цифра", Description: "Минималистичный крупный индикатор без рамки", BuiltIn: true},
		{ID: ThemeNeon, Name: "Неон", Description: "Неоновая подсветка и контур", BuiltIn: true},
		{ID: ThemeScoreboard, Name: "Табло", Description: "Контрастное игровое табло с моноширинными цифрами", BuiltIn: true},
	}
}

func BuiltInSounds() []SoundPreset {
	return []SoundPreset{
		{ID: SoundNone, Label: "Без звука"},
		{ID: SoundChime, Label: "Перезвон"},
		{ID: SoundBell, Label: "Колокольчик"},
		{ID: SoundGong, Label: "Гонг"},
		{ID: SoundFanfare, Label: "Фанфары"},
		{ID: SoundAlarm, Label: "Сигнал"},
	}
}

type Counter struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Kind             string   `json:"kind"`
	Command          string   `json:"command"`
	CommandRole      string   `json:"commandRole"`
	Prefix           string   `json:"prefix"`
	Suffix           string   `json:"suffix"`
	InitialValue     float64  `json:"initialValue"`
	CurrentValue     float64  `json:"currentValue"`
	Step             float64  `json:"step"`
	MinValue         *float64 `json:"minValue,omitempty"`
	MaxValue         *float64 `json:"maxValue,omitempty"`
	TimerState       string   `json:"timerState"`
	TimerStartedAt   string   `json:"timerStartedAt,omitempty"`
	TimerTargetAt    string   `json:"timerTargetAt,omitempty"`
	RemainingSeconds float64  `json:"remainingSeconds"`
	ElapsedSeconds   float64  `json:"elapsedSeconds"`
	OnlyWhenLive     bool     `json:"onlyWhenLive"`
	ZeroFired        bool     `json:"zeroFired"`
	ZeroSound        string   `json:"zeroSound"`
	ZeroText         string   `json:"zeroText"`
	ZeroChatMessage  string   `json:"zeroChatMessage"`
	ZeroOBSScene     string   `json:"zeroObsScene"`
	Theme            string   `json:"theme"`
	AccentColor      string   `json:"accentColor"`
	TextColor        string   `json:"textColor"`
	BgColor          string   `json:"bgColor"`
	CreatedAt        string   `json:"createdAt"`
	UpdatedAt        string   `json:"updatedAt"`
}

type CounterInput struct {
	ID               string   `json:"id,omitempty"`
	Name             string   `json:"name"`
	Kind             string   `json:"kind,omitempty"`
	Command          string   `json:"command,omitempty"`
	CommandRole      string   `json:"commandRole,omitempty"`
	Prefix           string   `json:"prefix,omitempty"`
	Suffix           string   `json:"suffix,omitempty"`
	InitialValue     *float64 `json:"initialValue,omitempty"`
	CurrentValue     *float64 `json:"currentValue,omitempty"`
	Step             *float64 `json:"step,omitempty"`
	MinValue         *float64 `json:"minValue,omitempty"`
	MaxValue         *float64 `json:"maxValue,omitempty"`
	ClearMin         bool     `json:"clearMin,omitempty"`
	ClearMax         bool     `json:"clearMax,omitempty"`
	RemainingSeconds *float64 `json:"remainingSeconds,omitempty"`
	ElapsedSeconds   *float64 `json:"elapsedSeconds,omitempty"`
	OnlyWhenLive     *bool    `json:"onlyWhenLive,omitempty"`
	ZeroSound        *string  `json:"zeroSound,omitempty"`
	ZeroText         *string  `json:"zeroText,omitempty"`
	ZeroChatMessage  *string  `json:"zeroChatMessage,omitempty"`
	ZeroOBSScene     *string  `json:"zeroObsScene,omitempty"`
	Theme            string   `json:"theme,omitempty"`
	AccentColor      string   `json:"accentColor,omitempty"`
	TextColor        string   `json:"textColor,omitempty"`
	BgColor          string   `json:"bgColor,omitempty"`
}

type Binding struct {
	ID          string   `json:"id"`
	CounterID   string   `json:"counterId"`
	EventType   string   `json:"eventType"`
	Mode        string   `json:"mode"`
	Delta       float64  `json:"delta"`
	UnitSize    float64  `json:"unitSize"`
	Remainder   float64  `json:"remainder"`
	MinAmount   *float64 `json:"minAmount,omitempty"`
	MaxAmount   *float64 `json:"maxAmount,omitempty"`
	Keyword     string   `json:"keyword"`
	RewardMatch string   `json:"rewardMatch"`
	Enabled     bool     `json:"enabled"`
	CreatedAt   string   `json:"createdAt"`
	UpdatedAt   string   `json:"updatedAt"`
}

type BindingInput struct {
	EventType   string   `json:"eventType"`
	Mode        string   `json:"mode,omitempty"`
	Delta       *float64 `json:"delta,omitempty"`
	UnitSize    *float64 `json:"unitSize,omitempty"`
	Remainder   *float64 `json:"remainder,omitempty"`
	MinAmount   *float64 `json:"minAmount,omitempty"`
	MaxAmount   *float64 `json:"maxAmount,omitempty"`
	ClearMin    bool     `json:"clearMin,omitempty"`
	ClearMax    bool     `json:"clearMax,omitempty"`
	Keyword     string   `json:"keyword,omitempty"`
	RewardMatch string   `json:"rewardMatch,omitempty"`
	Enabled     *bool    `json:"enabled,omitempty"`
}

type LogEntry struct {
	ID        int64   `json:"id"`
	CounterID string  `json:"counterId"`
	Action    string  `json:"action"`
	Delta     float64 `json:"delta"`
	OldValue  float64 `json:"oldValue"`
	NewValue  float64 `json:"newValue"`
	Actor     string  `json:"actor,omitempty"`
	Source    string  `json:"source,omitempty"`
	Note      string  `json:"note,omitempty"`
	CreatedAt string  `json:"createdAt"`
}

type AdjustRequest struct {
	Action string   `json:"action"`
	Delta  *float64 `json:"delta,omitempty"`
	Value  *float64 `json:"value,omitempty"`
	Actor  string   `json:"actor,omitempty"`
	Source string   `json:"source,omitempty"`
	Note   string   `json:"note,omitempty"`
}

type CounterSnapshot struct {
	Counter
	EffectiveValue float64   `json:"effectiveValue"`
	DisplayValue   string    `json:"displayValue"`
	StatusLabel    string    `json:"statusLabel"`
	Running        bool      `json:"running"`
	Live           bool      `json:"live"`
	ZeroSoundURL   string    `json:"zeroSoundUrl,omitempty"`
	OverlayURL     string    `json:"overlayUrl"`
	Bindings       []Binding `json:"bindings"`
}

type ZeroEvent struct {
	CounterID    string `json:"counterId"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	ZeroSound    string `json:"zeroSound"`
	ZeroSoundURL string `json:"zeroSoundUrl,omitempty"`
	ZeroText     string `json:"zeroText"`
	Test         bool   `json:"test,omitempty"`
	FiredAt      string `json:"firedAt"`
}

type AudioFile struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	SizeBytes int64  `json:"sizeBytes"`
}

type IncomingEvent struct {
	EventType   string
	Units       float64
	Amount      float64
	Text        string
	RewardTitle string
	Actor       string
	Source      string
	Note        string
}

func ptrFloat(v float64) *float64 { return &v }
func ptrStr(v string) *string     { return &v }
func ptrBool(v bool) *bool        { return &v }

func StarterPresets() []CounterInput {
	return []CounterInput{
		{
			ID:           "deaths",
			Name:         "Смерти",
			Kind:         KindNumber,
			Command:      "!deaths",
			CommandRole:  string(bot.RoleModerator),
			Prefix:       "Смерти: ",
			InitialValue: ptrFloat(0),
			Step:         ptrFloat(1),
			MinValue:     ptrFloat(0),
			Theme:        ThemeBadge,
			AccentColor:  "#ff8c9e",
			TextColor:    "#f2eff8",
			BgColor:      "#14131a",
		},
		{
			ID:               "subathon",
			Name:             "Сабатон",
			Kind:             KindSubathon,
			Command:          "!subathon",
			CommandRole:      string(bot.RoleModerator),
			InitialValue:     ptrFloat(3600),
			RemainingSeconds: ptrFloat(3600),
			OnlyWhenLive:     ptrBool(false),
			ZeroSound:        ptrStr(SoundFanfare),
			ZeroText:         ptrStr("Сабатон завершён!"),
			Theme:            ThemeNeon,
			AccentColor:      "#abf2d0",
			TextColor:        "#f2eff8",
			BgColor:          "#14131a",
		},
		{
			ID:           "wins",
			Name:         "Победы",
			Kind:         KindNumber,
			Command:      "!wins",
			CommandRole:  string(bot.RoleModerator),
			Prefix:       "Победы: ",
			InitialValue: ptrFloat(0),
			Step:         ptrFloat(1),
			MinValue:     ptrFloat(0),
			Theme:        ThemeScoreboard,
			AccentColor:  "#88d8ff",
			TextColor:    "#f2eff8",
			BgColor:      "#14131a",
		},
		{
			ID:               "countdown",
			Name:             "Обратный отсчёт",
			Kind:             KindCountdown,
			Command:          "!timer",
			CommandRole:      string(bot.RoleModerator),
			InitialValue:     ptrFloat(300),
			RemainingSeconds: ptrFloat(300),
			ZeroSound:        ptrStr(SoundChime),
			ZeroText:         ptrStr("Время вышло!"),
			Theme:            ThemeBigNumber,
			AccentColor:      "#ffd97d",
			TextColor:        "#f2eff8",
			BgColor:          "transparent",
		},
		{
			ID:           "stopwatch",
			Name:         "Секундомер",
			Kind:         KindStopwatch,
			Command:      "!sw",
			CommandRole:  string(bot.RoleModerator),
			InitialValue: ptrFloat(0),
			Theme:        ThemeScoreboard,
			AccentColor:  "#c4b5fd",
			TextColor:    "#f2eff8",
			BgColor:      "#14131a",
		},
		{
			ID:          "uptime",
			Name:        "Аптайм стрима",
			Kind:        KindUptime,
			Command:     "!uptime-osd",
			CommandRole: string(bot.RoleEveryone),
			Prefix:      "В эфире: ",
			Theme:       ThemeBadge,
			AccentColor: "#abf2d0",
			TextColor:   "#f2eff8",
			BgColor:     "#14131a",
		},
	}
}

func IsTimerKind(kind string) bool {
	return kind == KindCountdown || kind == KindStopwatch || kind == KindSubathon
}

func IsCountdownKind(kind string) bool {
	return kind == KindCountdown || kind == KindSubathon
}

func IsValidHexColor(s string, allowTransparent bool) bool {
	t := strings.ToLower(strings.TrimSpace(s))
	if allowTransparent && t == "transparent" {
		return true
	}
	return validHexRE.MatchString(t)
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

func clampAffix(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

func ClampValue(v float64, minVal, maxVal *float64) float64 {
	if minVal != nil && v < *minVal {
		v = *minVal
	}
	if maxVal != nil && v > *maxVal {
		v = *maxVal
	}
	return round6(v)
}

func FormatNumber(v float64) string {
	if !isFinite(v) {
		return "0"
	}
	if math.Abs(v-math.Round(v)) < 1e-6 {
		return strconv.FormatInt(int64(math.Round(v)), 10)
	}
	s := strconv.FormatFloat(v, 'f', 2, 64)
	s = strings.TrimRight(s, "0")
	return strings.TrimRight(s, ".")
}

func FormatDuration(seconds float64) string {
	if !isFinite(seconds) || seconds < 0 {
		seconds = 0
	}
	total := int64(math.Floor(seconds + 0.001))
	h := total / 3600
	m := (total % 3600) / 60
	sec := total % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%02d:%02d", m, sec)
}

func ParseDurationSeconds(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	sign := 1.0
	if strings.HasPrefix(s, "+") {
		s = strings.TrimSpace(s[1:])
	} else if strings.HasPrefix(s, "-") {
		sign = -1.0
		s = strings.TrimSpace(s[1:])
	}
	if s == "" {
		return 0, false
	}

	// Plain number treated as seconds.
	if val, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64); err == nil && isFinite(val) && val >= 0 {
		return sign * val, true
	}

	matches := durTokenRE.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return 0, false
	}
	pos := 0
	total := 0.0
	for _, m := range matches {
		gap := strings.TrimSpace(s[pos:m[0]])
		if gap != "" {
			return 0, false
		}
		numStr := strings.ReplaceAll(s[m[2]:m[3]], ",", ".")
		val, err := strconv.ParseFloat(numStr, 64)
		if err != nil || !isFinite(val) || val < 0 {
			return 0, false
		}
		unit := strings.ToLower(s[m[4]:m[5]])
		switch unit {
		case "h", "hr", "hrs", "ч":
			total += val * 3600
		case "m", "min", "mins", "м", "мин":
			total += val * 60
		case "s", "sec", "secs", "с", "сек":
			total += val
		default:
			return 0, false
		}
		pos = m[1]
	}
	if strings.TrimSpace(s[pos:]) != "" {
		return 0, false
	}
	return sign * total, true
}

func IsValidAudioName(name string) bool {
	return validAudioRE.MatchString(name)
}

func NormalizeSound(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return SoundNone, nil
	}
	low := strings.ToLower(s)
	if builtInSoundMap[low] {
		return low, nil
	}
	if IsValidAudioName(low) {
		return low, nil
	}
	return "", fmt.Errorf("%w: invalid zeroSound %q", ErrInvalidInput, raw)
}

func SoundURLFor(sound string) string {
	if sound == "" || builtInSoundMap[sound] {
		return ""
	}
	if IsValidAudioName(sound) {
		return "/counters/audio/" + sound
	}
	return ""
}

func NormalizeCounter(id string, in CounterInput, existing *Counter, themeExists func(string) bool) (Counter, error) {
	cleanID := strings.ToLower(strings.TrimSpace(id))
	if !validSlugRE.MatchString(cleanID) {
		return Counter{}, fmt.Errorf("%w: invalid counter id", ErrInvalidInput)
	}
	c := Counter{
		ID:          cleanID,
		Kind:        KindNumber,
		CommandRole: string(bot.RoleModerator),
		Step:        1,
		TimerState:  StatePaused,
		ZeroSound:   SoundChime,
		Theme:       ThemeBadge,
		AccentColor: "#abf2d0",
		TextColor:   "#f2eff8",
		BgColor:     "#14131a",
	}
	if existing != nil {
		c = *existing
	}

	name := clampRunes(in.Name, maxNameRunes)
	if name == "" && existing != nil {
		name = existing.Name
	}
	if name == "" || hasControlChar(name) {
		return Counter{}, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	c.Name = name

	if strings.TrimSpace(in.Kind) != "" {
		kind := strings.ToLower(strings.TrimSpace(in.Kind))
		if !validKinds[kind] {
			return Counter{}, fmt.Errorf("%w: invalid kind %q", ErrInvalidInput, in.Kind)
		}
		if existing != nil && existing.Kind != kind {
			c.TimerState = StatePaused
			c.TimerStartedAt = ""
			c.TimerTargetAt = ""
			c.ZeroFired = false
		}
		c.Kind = kind
	}

	if in.Command != "" || (existing == nil && in.Command == "") {
		cmd := strings.TrimSpace(in.Command)
		if cmd == "" {
			c.Command = ""
		} else {
			norm, ok := bot.ValidTrigger(cmd)
			if !ok {
				return Counter{}, fmt.Errorf("%w: invalid command trigger %q", ErrInvalidInput, cmd)
			}
			c.Command = norm
		}
	} else if existing != nil && in.Command == "" {
		// Allow clearing only explicitly via update if caller passes empty; Wait: handle update cleanly.
		c.Command = existing.Command
	}

	if strings.TrimSpace(in.CommandRole) != "" {
		r := bot.Role(strings.ToLower(strings.TrimSpace(in.CommandRole)))
		if !bot.ValidRole(r) {
			return Counter{}, fmt.Errorf("%w: invalid commandRole %q", ErrInvalidInput, in.CommandRole)
		}
		c.CommandRole = string(r)
	}

	if in.Prefix != "" || existing == nil {
		p := clampAffix(in.Prefix, maxAffixRunes)
		if hasControlChar(p) {
			return Counter{}, fmt.Errorf("%w: invalid prefix", ErrInvalidInput)
		}
		c.Prefix = p
	}
	if in.Suffix != "" || existing == nil {
		sf := clampAffix(in.Suffix, maxAffixRunes)
		if hasControlChar(sf) {
			return Counter{}, fmt.Errorf("%w: invalid suffix", ErrInvalidInput)
		}
		c.Suffix = sf
	}

	if in.InitialValue != nil {
		if !isFinite(*in.InitialValue) {
			return Counter{}, fmt.Errorf("%w: invalid initialValue", ErrInvalidInput)
		}
		c.InitialValue = round6(*in.InitialValue)
		if existing == nil && in.CurrentValue == nil {
			c.CurrentValue = c.InitialValue
		}
		if existing == nil && IsCountdownKind(c.Kind) && in.RemainingSeconds == nil {
			c.RemainingSeconds = math.Max(0, c.InitialValue)
		}
	}
	if in.CurrentValue != nil {
		if !isFinite(*in.CurrentValue) {
			return Counter{}, fmt.Errorf("%w: invalid currentValue", ErrInvalidInput)
		}
		c.CurrentValue = round6(*in.CurrentValue)
	}
	if in.Step != nil {
		if !isFinite(*in.Step) || *in.Step <= 0 {
			return Counter{}, fmt.Errorf("%w: step must be positive", ErrInvalidInput)
		}
		c.Step = round6(*in.Step)
	}
	if in.ClearMin {
		c.MinValue = nil
	} else if in.MinValue != nil {
		if !isFinite(*in.MinValue) {
			return Counter{}, fmt.Errorf("%w: invalid minValue", ErrInvalidInput)
		}
		v := round6(*in.MinValue)
		c.MinValue = &v
	}
	if in.ClearMax {
		c.MaxValue = nil
	} else if in.MaxValue != nil {
		if !isFinite(*in.MaxValue) {
			return Counter{}, fmt.Errorf("%w: invalid maxValue", ErrInvalidInput)
		}
		v := round6(*in.MaxValue)
		c.MaxValue = &v
	}
	if c.MinValue != nil && c.MaxValue != nil && *c.MinValue > *c.MaxValue {
		return Counter{}, fmt.Errorf("%w: minValue cannot exceed maxValue", ErrInvalidInput)
	}
	if c.Kind == KindNumber {
		c.CurrentValue = ClampValue(c.CurrentValue, c.MinValue, c.MaxValue)
	}

	if in.RemainingSeconds != nil {
		if !isFinite(*in.RemainingSeconds) || *in.RemainingSeconds < 0 {
			return Counter{}, fmt.Errorf("%w: remainingSeconds must be >= 0", ErrInvalidInput)
		}
		c.RemainingSeconds = round6(*in.RemainingSeconds)
	}
	if in.ElapsedSeconds != nil {
		if !isFinite(*in.ElapsedSeconds) || *in.ElapsedSeconds < 0 {
			return Counter{}, fmt.Errorf("%w: elapsedSeconds must be >= 0", ErrInvalidInput)
		}
		c.ElapsedSeconds = round6(*in.ElapsedSeconds)
	}
	if in.OnlyWhenLive != nil {
		c.OnlyWhenLive = *in.OnlyWhenLive
	}

	if in.ZeroSound != nil {
		snd, err := NormalizeSound(*in.ZeroSound)
		if err != nil {
			return Counter{}, err
		}
		c.ZeroSound = snd
	}
	if in.ZeroText != nil {
		zt := clampRunes(*in.ZeroText, maxZeroTextRunes)
		if hasControlChar(zt) {
			return Counter{}, fmt.Errorf("%w: invalid zeroText", ErrInvalidInput)
		}
		c.ZeroText = zt
	}
	if in.ZeroChatMessage != nil {
		cm := clampRunes(*in.ZeroChatMessage, maxChatMessageRunes)
		if hasControlChar(cm) {
			return Counter{}, fmt.Errorf("%w: invalid zeroChatMessage", ErrInvalidInput)
		}
		c.ZeroChatMessage = cm
	}
	if in.ZeroOBSScene != nil {
		sc := clampRunes(*in.ZeroOBSScene, maxSceneNameRunes)
		if hasControlChar(sc) {
			return Counter{}, fmt.Errorf("%w: invalid zeroObsScene", ErrInvalidInput)
		}
		c.ZeroOBSScene = sc
	}

	if strings.TrimSpace(in.Theme) != "" {
		th := strings.ToLower(strings.TrimSpace(in.Theme))
		if !validSlugRE.MatchString(th) {
			return Counter{}, fmt.Errorf("%w: invalid theme", ErrInvalidInput)
		}
		if themeExists != nil && !themeExists(th) {
			return Counter{}, fmt.Errorf("%w: unknown theme %q", ErrInvalidInput, th)
		}
		c.Theme = th
	}
	if strings.TrimSpace(in.AccentColor) != "" {
		if !IsValidHexColor(in.AccentColor, false) {
			return Counter{}, fmt.Errorf("%w: invalid accentColor", ErrInvalidInput)
		}
		c.AccentColor = strings.ToLower(strings.TrimSpace(in.AccentColor))
	}
	if strings.TrimSpace(in.TextColor) != "" {
		if !IsValidHexColor(in.TextColor, false) {
			return Counter{}, fmt.Errorf("%w: invalid textColor", ErrInvalidInput)
		}
		c.TextColor = strings.ToLower(strings.TrimSpace(in.TextColor))
	}
	if strings.TrimSpace(in.BgColor) != "" {
		if !IsValidHexColor(in.BgColor, true) {
			return Counter{}, fmt.Errorf("%w: invalid bgColor", ErrInvalidInput)
		}
		c.BgColor = strings.ToLower(strings.TrimSpace(in.BgColor))
	}
	if !IsTimerKind(c.Kind) {
		c.TimerState = StatePaused
		c.TimerStartedAt = ""
		c.TimerTargetAt = ""
	}
	return c, nil
}

func NormalizeBinding(id, counterID string, in BindingInput, existing *Binding) (Binding, error) {
	b := Binding{
		ID:        id,
		CounterID: counterID,
		Mode:      ModePerEvent,
		Delta:     1,
		UnitSize:  1,
		Enabled:   true,
	}
	if existing != nil {
		b = *existing
	}
	if strings.TrimSpace(in.EventType) != "" {
		ev := strings.ToLower(strings.TrimSpace(in.EventType))
		if !validEventTypes[ev] {
			return Binding{}, fmt.Errorf("%w: invalid eventType %q", ErrInvalidInput, in.EventType)
		}
		b.EventType = ev
	}
	if b.EventType == "" {
		return Binding{}, fmt.Errorf("%w: eventType is required", ErrInvalidInput)
	}
	if strings.TrimSpace(in.Mode) != "" {
		m := strings.ToLower(strings.TrimSpace(in.Mode))
		if !validModes[m] {
			return Binding{}, fmt.Errorf("%w: invalid mode %q", ErrInvalidInput, in.Mode)
		}
		b.Mode = m
	}
	if in.Delta != nil {
		if !isFinite(*in.Delta) || *in.Delta == 0 {
			return Binding{}, fmt.Errorf("%w: delta must be non-zero", ErrInvalidInput)
		}
		b.Delta = round6(*in.Delta)
	}
	if in.UnitSize != nil {
		if !isFinite(*in.UnitSize) || *in.UnitSize <= 0 {
			return Binding{}, fmt.Errorf("%w: unitSize must be > 0", ErrInvalidInput)
		}
		b.UnitSize = round6(*in.UnitSize)
	}
	if b.UnitSize <= 0 {
		b.UnitSize = 1
	}
	if in.Remainder != nil {
		if !isFinite(*in.Remainder) || *in.Remainder < 0 {
			return Binding{}, fmt.Errorf("%w: remainder must be >= 0", ErrInvalidInput)
		}
		b.Remainder = round6(*in.Remainder)
	}
	if in.ClearMin {
		b.MinAmount = nil
	} else if in.MinAmount != nil {
		if !isFinite(*in.MinAmount) || *in.MinAmount < 0 {
			return Binding{}, fmt.Errorf("%w: invalid minAmount", ErrInvalidInput)
		}
		v := round6(*in.MinAmount)
		b.MinAmount = &v
	}
	if in.ClearMax {
		b.MaxAmount = nil
	} else if in.MaxAmount != nil {
		if !isFinite(*in.MaxAmount) || *in.MaxAmount < 0 {
			return Binding{}, fmt.Errorf("%w: invalid maxAmount", ErrInvalidInput)
		}
		v := round6(*in.MaxAmount)
		b.MaxAmount = &v
	}
	if b.MinAmount != nil && b.MaxAmount != nil && *b.MinAmount > *b.MaxAmount {
		return Binding{}, fmt.Errorf("%w: minAmount cannot exceed maxAmount", ErrInvalidInput)
	}
	if existing == nil || in.Keyword != "" {
		kw := clampRunes(in.Keyword, maxKeywordRunes)
		if hasControlChar(kw) {
			return Binding{}, fmt.Errorf("%w: invalid keyword", ErrInvalidInput)
		}
		b.Keyword = kw
	}
	if existing == nil || in.RewardMatch != "" {
		rm := clampRunes(in.RewardMatch, maxRewardRunes)
		if hasControlChar(rm) {
			return Binding{}, fmt.Errorf("%w: invalid rewardMatch", ErrInvalidInput)
		}
		b.RewardMatch = rm
	}
	if in.Enabled != nil {
		b.Enabled = *in.Enabled
	}
	return b, nil
}
