package overlays

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/bot"
)

const (
	TriggerSingle     = "single"
	TriggerCumulative = "cumulative"
	TriggerEither     = "either"

	OBSActionNone        = "none"
	OBSActionStopStream  = "stop_stream"
	OBSActionSwitchScene = "switch_scene"

	StateIdle      = "idle"
	StateCountdown = "countdown"
	StateFinal     = "final"
	StateExecuted  = "executed"
	StateCancelled = "cancelled"

	AnimBurst    = "burst"
	AnimSlide    = "slide"
	AnimZoom     = "zoom"
	AnimNeonWave = "neon-wave"

	SoundNone    = "none"
	SoundChime   = "chime"
	SoundBell    = "bell"
	SoundGong    = "gong"
	SoundFanfare = "fanfare"
	SoundAlarm   = "alarm"

	MaxMediaFileBytes = 15 << 20
	MaxMediaFiles     = 50

	maxTitleRunes    = 120
	maxSubtitleRunes = 240
	maxFinalRunes    = 160
	maxSceneRunes    = 120
	maxChatRunes     = 300
	maxCurrencyRunes = 8
)

var (
	ErrInvalidInput  = errors.New("invalid input")
	ErrInvalidMedia  = errors.New("invalid media file")
	ErrMediaTooLarge = errors.New("media file exceeds limit")
	ErrMediaNotFound = errors.New("media file not found")

	validHexRE   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	validMediaRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}\.(png|jpg|jpeg|gif|webp|webm|mp4|mp3|wav|ogg)$`)

	validTriggerModes = map[string]bool{
		TriggerSingle:     true,
		TriggerCumulative: true,
		TriggerEither:     true,
	}

	validOBSActions = map[string]bool{
		OBSActionNone:        true,
		OBSActionStopStream:  true,
		OBSActionSwitchScene: true,
	}

	validAnimations = map[string]bool{
		AnimBurst:    true,
		AnimSlide:    true,
		AnimZoom:     true,
		AnimNeonWave: true,
	}

	builtInSounds = map[string]bool{
		SoundNone:    true,
		SoundChime:   true,
		SoundBell:    true,
		SoundGong:    true,
		SoundFanfare: true,
		SoundAlarm:   true,
	}
)

type OBSController interface {
	StopStream(ctx context.Context) error
	SwitchScene(ctx context.Context, sceneName string) error
}

type ChatSender interface {
	SendMessage(text string) bool
}

type SoundPreset struct {
	ID    string `json:"id"`
	Label string `json:"label"`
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

type EndStreamSettings struct {
	Enabled             bool    `json:"enabled"`
	TriggerMode         string  `json:"triggerMode"`
	SingleThreshold     float64 `json:"singleThreshold"`
	CumulativeThreshold float64 `json:"cumulativeThreshold"`
	Currency            string  `json:"currency"`
	IncludeGifts        bool    `json:"includeGifts"`
	CumulativeSince     string  `json:"cumulativeSince,omitempty"`
	CountdownSeconds    int     `json:"countdownSeconds"`
	FinalScreenSeconds  int     `json:"finalScreenSeconds"`
	Title               string  `json:"title"`
	Subtitle            string  `json:"subtitle"`
	FinalText           string  `json:"finalText"`
	OBSAction           string  `json:"obsAction"`
	OBSScene            string  `json:"obsScene"`
	Sound               string  `json:"sound"`
	CancelCommand       string  `json:"cancelCommand"`
	CancelRole          string  `json:"cancelRole"`
	ChatOnTrigger       string  `json:"chatOnTrigger"`
	ChatOnCancel        string  `json:"chatOnCancel"`
	AccentColor         string  `json:"accentColor"`
	TextColor           string  `json:"textColor"`
	BgColor             string  `json:"bgColor"`
}

func DefaultEndStreamSettings() EndStreamSettings {
	return EndStreamSettings{
		Enabled:             false,
		TriggerMode:         TriggerSingle,
		SingleThreshold:     5000,
		CumulativeThreshold: 20000,
		Currency:            "RUB",
		IncludeGifts:        true,
		CountdownSeconds:    60,
		FinalScreenSeconds:  6,
		Title:               "СТРИМ ЗАВЕРШАЕТСЯ",
		Subtitle:            "{donor} запустил финальный отсчёт ({amount} {currency})!",
		FinalText:           "СПАСИБО ЗА СТРИМ!",
		OBSAction:           OBSActionSwitchScene,
		OBSScene:            "Ending",
		Sound:               SoundAlarm,
		CancelCommand:       "!cancelend",
		CancelRole:          string(bot.RoleModerator),
		ChatOnTrigger:       "Внимание! {donor} запустил отсчёт завершения стрима ({amount} {currency}).",
		ChatOnCancel:        "Отсчёт завершения стрима отменён ({user}).",
		AccentColor:         "#ff5e7e",
		TextColor:           "#f2eff8",
		BgColor:             "#14131a",
	}
}

type EndStreamState struct {
	State            string  `json:"state"`
	Active           bool    `json:"active"`
	IsTest           bool    `json:"isTest,omitempty"`
	ExecuteOBS       bool    `json:"executeObs"`
	TriggerReason    string  `json:"triggerReason,omitempty"`
	DonorName        string  `json:"donorName,omitempty"`
	Amount           float64 `json:"amount,omitempty"`
	Currency         string  `json:"currency,omitempty"`
	CumulativeTotal  float64 `json:"cumulativeTotal"`
	Title            string  `json:"title"`
	Subtitle         string  `json:"subtitle"`
	FinalText        string  `json:"finalText"`
	Sound            string  `json:"sound"`
	SoundURL         string  `json:"soundUrl,omitempty"`
	AccentColor      string  `json:"accentColor"`
	TextColor        string  `json:"textColor"`
	BgColor          string  `json:"bgColor"`
	OBSAction        string  `json:"obsAction"`
	OBSScene         string  `json:"obsScene,omitempty"`
	StartedAt        string  `json:"startedAt,omitempty"`
	CountdownEndsAt  string  `json:"countdownEndsAt,omitempty"`
	ActionAt         string  `json:"actionAt,omitempty"`
	RemainingSeconds float64 `json:"remainingSeconds"`
	CancelledBy      string  `json:"cancelledBy,omitempty"`
	ExecutedAction   string  `json:"executedAction,omitempty"`
	LastError        string  `json:"lastError,omitempty"`
}

type RaidSettings struct {
	Enabled          bool   `json:"enabled"`
	MinViewers       int    `json:"minViewers"`
	DurationSeconds  int    `json:"durationSeconds"`
	TitleTemplate    string `json:"titleTemplate"`
	SubtitleTemplate string `json:"subtitleTemplate"`
	Animation        string `json:"animation"`
	Sound            string `json:"sound"`
	MediaFile        string `json:"mediaFile"`
	Volume           int    `json:"volume"`
	AccentColor      string `json:"accentColor"`
	TextColor        string `json:"textColor"`
	BgColor          string `json:"bgColor"`
}

func DefaultRaidSettings() RaidSettings {
	return RaidSettings{
		Enabled:          true,
		MinViewers:       1,
		DurationSeconds:  10,
		TitleTemplate:    "РЕЙД ОТ {user}!",
		SubtitleTemplate: "{viewers} зрителей ворвались на стрим!",
		Animation:        AnimBurst,
		Sound:            SoundFanfare,
		MediaFile:        "",
		Volume:           80,
		AccentColor:      "#abf2d0",
		TextColor:        "#f2eff8",
		BgColor:          "#14131a",
	}
}

type RaidPayload struct {
	ID              string `json:"id"`
	User            string `json:"user"`
	Viewers         int    `json:"viewers"`
	Title           string `json:"title"`
	Subtitle        string `json:"subtitle"`
	DurationSeconds int    `json:"durationSeconds"`
	Animation       string `json:"animation"`
	Sound           string `json:"sound"`
	SoundURL        string `json:"soundUrl,omitempty"`
	MediaURL        string `json:"mediaUrl,omitempty"`
	MediaKind       string `json:"mediaKind,omitempty"`
	Volume          int    `json:"volume"`
	AccentColor     string `json:"accentColor"`
	TextColor       string `json:"textColor"`
	BgColor         string `json:"bgColor"`
	IsTest          bool   `json:"isTest,omitempty"`
	FiredAt         string `json:"firedAt"`
}

type MediaFile struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Kind      string `json:"kind"`
	SizeBytes int64  `json:"sizeBytes"`
}

type TestEndStreamRequest struct {
	CountdownSeconds int     `json:"countdownSeconds,omitempty"`
	ExecuteOBS       bool    `json:"executeObs,omitempty"`
	DonorName        string  `json:"donorName,omitempty"`
	Amount           float64 `json:"amount,omitempty"`
}

type TestRaidRequest struct {
	User    string `json:"user,omitempty"`
	Viewers int    `json:"viewers,omitempty"`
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

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func MediaKindForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return "image"
	case ".webm", ".mp4":
		return "video"
	case ".mp3", ".wav", ".ogg":
		return "audio"
	default:
		return ""
	}
}

func IsValidMediaName(name string) bool {
	return validMediaRE.MatchString(name)
}

func MediaURLFor(name string) (url, kind string) {
	clean := strings.ToLower(strings.TrimSpace(name))
	if !IsValidMediaName(clean) {
		return "", ""
	}
	return "/overlays/media/" + clean, MediaKindForExt(filepath.Ext(clean))
}

func SoundURLFor(sound string) string {
	clean := strings.ToLower(strings.TrimSpace(sound))
	if clean == "" || builtInSounds[clean] {
		return ""
	}
	if IsValidMediaName(clean) && MediaKindForExt(filepath.Ext(clean)) == "audio" {
		return "/overlays/media/" + clean
	}
	return ""
}

func NormalizeSound(raw string, fallback string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return fallback, nil
	}
	if builtInSounds[s] {
		return s, nil
	}
	if IsValidMediaName(s) && MediaKindForExt(filepath.Ext(s)) == "audio" {
		return s, nil
	}
	return "", fmt.Errorf("%w: invalid sound %q", ErrInvalidInput, raw)
}

func normalizeHex(raw, fallback string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return fallback, nil
	}
	if !validHexRE.MatchString(s) {
		return "", fmt.Errorf("%w: invalid color %q", ErrInvalidInput, raw)
	}
	return s, nil
}

func NormalizeEndStream(in EndStreamSettings) (EndStreamSettings, error) {
	def := DefaultEndStreamSettings()
	out := in

	if out.TriggerMode == "" {
		out.TriggerMode = def.TriggerMode
	}
	out.TriggerMode = strings.ToLower(strings.TrimSpace(out.TriggerMode))
	if !validTriggerModes[out.TriggerMode] {
		return EndStreamSettings{}, fmt.Errorf("%w: invalid triggerMode %q", ErrInvalidInput, out.TriggerMode)
	}
	if !isFinite(out.SingleThreshold) || out.SingleThreshold < 0 {
		return EndStreamSettings{}, fmt.Errorf("%w: invalid singleThreshold", ErrInvalidInput)
	}
	if !isFinite(out.CumulativeThreshold) || out.CumulativeThreshold < 0 {
		return EndStreamSettings{}, fmt.Errorf("%w: invalid cumulativeThreshold", ErrInvalidInput)
	}
	out.SingleThreshold = math.Round(out.SingleThreshold*100) / 100
	out.CumulativeThreshold = math.Round(out.CumulativeThreshold*100) / 100

	out.Currency = strings.ToUpper(clampRunes(out.Currency, maxCurrencyRunes))
	if out.Currency == "" {
		out.Currency = def.Currency
	}
	if hasControlChar(out.Currency) {
		return EndStreamSettings{}, fmt.Errorf("%w: invalid currency", ErrInvalidInput)
	}
	out.CumulativeSince = strings.TrimSpace(out.CumulativeSince)

	if out.CountdownSeconds == 0 {
		out.CountdownSeconds = def.CountdownSeconds
	}
	if out.CountdownSeconds < 1 || out.CountdownSeconds > 3600 {
		return EndStreamSettings{}, fmt.Errorf("%w: countdownSeconds must be 1..3600", ErrInvalidInput)
	}
	if out.FinalScreenSeconds < 0 || out.FinalScreenSeconds > 60 {
		return EndStreamSettings{}, fmt.Errorf("%w: finalScreenSeconds must be 0..60", ErrInvalidInput)
	}

	out.Title = clampRunes(out.Title, maxTitleRunes)
	if out.Title == "" {
		out.Title = def.Title
	}
	out.Subtitle = clampRunes(out.Subtitle, maxSubtitleRunes)
	out.FinalText = clampRunes(out.FinalText, maxFinalRunes)
	if hasControlChar(out.Title) || hasControlChar(out.Subtitle) || hasControlChar(out.FinalText) {
		return EndStreamSettings{}, fmt.Errorf("%w: control chars in text", ErrInvalidInput)
	}

	if out.OBSAction == "" {
		out.OBSAction = def.OBSAction
	}
	out.OBSAction = strings.ToLower(strings.TrimSpace(out.OBSAction))
	if !validOBSActions[out.OBSAction] {
		return EndStreamSettings{}, fmt.Errorf("%w: invalid obsAction %q", ErrInvalidInput, out.OBSAction)
	}
	out.OBSScene = clampRunes(out.OBSScene, maxSceneRunes)
	if hasControlChar(out.OBSScene) {
		return EndStreamSettings{}, fmt.Errorf("%w: invalid obsScene", ErrInvalidInput)
	}

	snd, err := NormalizeSound(out.Sound, def.Sound)
	if err != nil {
		return EndStreamSettings{}, err
	}
	out.Sound = snd

	out.CancelCommand = strings.TrimSpace(out.CancelCommand)
	if out.CancelCommand != "" {
		norm, ok := bot.ValidTrigger(out.CancelCommand)
		if !ok {
			return EndStreamSettings{}, fmt.Errorf("%w: invalid cancelCommand %q", ErrInvalidInput, out.CancelCommand)
		}
		out.CancelCommand = norm
	}

	if strings.TrimSpace(out.CancelRole) == "" {
		out.CancelRole = def.CancelRole
	} else {
		r := bot.Role(strings.ToLower(strings.TrimSpace(out.CancelRole)))
		if !bot.ValidRole(r) {
			return EndStreamSettings{}, fmt.Errorf("%w: invalid cancelRole %q", ErrInvalidInput, out.CancelRole)
		}
		out.CancelRole = string(r)
	}

	out.ChatOnTrigger = clampRunes(out.ChatOnTrigger, maxChatRunes)
	out.ChatOnCancel = clampRunes(out.ChatOnCancel, maxChatRunes)
	if hasControlChar(out.ChatOnTrigger) || hasControlChar(out.ChatOnCancel) {
		return EndStreamSettings{}, fmt.Errorf("%w: control chars in chat message", ErrInvalidInput)
	}

	if out.AccentColor, err = normalizeHex(out.AccentColor, def.AccentColor); err != nil {
		return EndStreamSettings{}, err
	}
	if out.TextColor, err = normalizeHex(out.TextColor, def.TextColor); err != nil {
		return EndStreamSettings{}, err
	}
	if out.BgColor, err = normalizeHex(out.BgColor, def.BgColor); err != nil {
		return EndStreamSettings{}, err
	}
	return out, nil
}

func NormalizeRaid(in RaidSettings) (RaidSettings, error) {
	def := DefaultRaidSettings()
	out := in

	if out.MinViewers < 0 {
		out.MinViewers = 0
	}
	if out.MinViewers > 1000000 {
		return RaidSettings{}, fmt.Errorf("%w: minViewers out of range", ErrInvalidInput)
	}
	if out.DurationSeconds == 0 {
		out.DurationSeconds = def.DurationSeconds
	}
	if out.DurationSeconds < 3 || out.DurationSeconds > 60 {
		return RaidSettings{}, fmt.Errorf("%w: durationSeconds must be 3..60", ErrInvalidInput)
	}
	out.TitleTemplate = clampRunes(out.TitleTemplate, maxTitleRunes)
	if out.TitleTemplate == "" {
		out.TitleTemplate = def.TitleTemplate
	}
	out.SubtitleTemplate = clampRunes(out.SubtitleTemplate, maxSubtitleRunes)
	if hasControlChar(out.TitleTemplate) || hasControlChar(out.SubtitleTemplate) {
		return RaidSettings{}, fmt.Errorf("%w: control chars in template", ErrInvalidInput)
	}

	if out.Animation == "" {
		out.Animation = def.Animation
	}
	out.Animation = strings.ToLower(strings.TrimSpace(out.Animation))
	if !validAnimations[out.Animation] {
		return RaidSettings{}, fmt.Errorf("%w: invalid animation %q", ErrInvalidInput, out.Animation)
	}

	snd, err := NormalizeSound(out.Sound, def.Sound)
	if err != nil {
		return RaidSettings{}, err
	}
	out.Sound = snd

	mf := strings.ToLower(strings.TrimSpace(out.MediaFile))
	if mf != "" {
		if !IsValidMediaName(mf) {
			return RaidSettings{}, fmt.Errorf("%w: invalid mediaFile %q", ErrInvalidInput, out.MediaFile)
		}
		out.MediaFile = mf
	} else {
		out.MediaFile = ""
	}

	if out.Volume < 0 {
		out.Volume = 0
	}
	if out.Volume > 100 {
		out.Volume = 100
	}
	if out.AccentColor, err = normalizeHex(out.AccentColor, def.AccentColor); err != nil {
		return RaidSettings{}, err
	}
	if out.TextColor, err = normalizeHex(out.TextColor, def.TextColor); err != nil {
		return RaidSettings{}, err
	}
	if out.BgColor, err = normalizeHex(out.BgColor, def.BgColor); err != nil {
		return RaidSettings{}, err
	}
	return out, nil
}
