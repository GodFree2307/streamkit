package alerts

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	EventDonation   = "donation"
	EventGift       = "gift"
	EventFollow     = "follow"
	EventSub        = "sub"
	EventResub      = "resub"
	EventGiftSub    = "gift_sub"
	EventRaid       = "raid"
	EventBits       = "bits"
	EventRedemption = "redemption"

	AnimFade       = "fade"
	AnimFadeUp     = "fade_up"
	AnimFadeDown   = "fade_down"
	AnimSlideLeft  = "slide_left"
	AnimSlideRight = "slide_right"
	AnimZoom       = "zoom"

	TTSOff      = "off"
	TTSProvider = "provider"
	TTSPiper    = "piper"
	TTSVosk     = "vosk"
	TTSYandex   = "yandex"
	TTSBrowser  = "browser"

	MediaKindImage = "image"
	MediaKindVideo = "video"
	MediaKindAudio = "audio"

	DefaultDurationMs = 6000
	MinDurationMs     = 1500
	MaxDurationMs     = 60000
	DefaultMediaSize  = 280
	MinMediaSize      = 80
	MaxMediaSize      = 720
	DefaultTextSize   = 36
	MinTextSize       = 16
	MaxTextSize       = 96
	maxRuleNameRunes  = 80
	maxTemplateRunes  = 300
	maxUserRunes      = 80
	maxTierRunes      = 40
	maxRuleIDLen      = 48
)

var (
	ValidEventTypes = []string{
		EventDonation,
		EventGift,
		EventFollow,
		EventSub,
		EventResub,
		EventGiftSub,
		EventRaid,
		EventBits,
		EventRedemption,
	}

	ValidAnimations = []string{
		AnimFade,
		AnimFadeUp,
		AnimFadeDown,
		AnimSlideLeft,
		AnimSlideRight,
		AnimZoom,
	}

	ValidTTSEngines = []string{
		TTSOff,
		TTSProvider,
		TTSPiper,
		TTSVosk,
		TTSYandex,
		TTSBrowser,
	}

	AllowedFonts = []string{
		"Segoe UI",
		"Inter",
		"Montserrat",
		"Rubik",
		"JetBrains Mono",
		"Georgia",
		"Impact",
	}

	validEventSet = toSet(ValidEventTypes)
	validAnimSet  = toSet(ValidAnimations)
	validTTSSet   = toSet(ValidTTSEngines)
	validFontSet  = toSet(AllowedFonts)

	hexColorRE   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	ruleIDRE     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
	mediaNameRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,80}$`)
	mediaPathRE  = regexp.MustCompile(`^/alerts/media/([a-z0-9][a-z0-9._-]{0,80})$`)
	allowedImage = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true}
	allowedVideo = map[string]bool{".webm": true, ".mp4": true}
	allowedAudio = map[string]bool{".mp3": true, ".wav": true, ".ogg": true, ".flac": true, ".m4a": true}

	ErrInvalidRule   = errors.New("invalid alert rule")
	ErrRuleNotFound  = errors.New("alert rule not found")
	ErrInvalidMedia  = errors.New("invalid media file")
	ErrMediaNotFound = errors.New("media file not found")
	ErrMediaTooLarge = errors.New("media file exceeds size limit")
	ErrNothingReplay = errors.New("no alert played yet to replay")
	ErrInvalidImport = errors.New("invalid rule import payload")
)

func toSet(items []string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, s := range items {
		m[s] = true
	}
	return m
}

type Rule struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	EventType        string  `json:"eventType"`
	Enabled          bool    `json:"enabled"`
	Priority         int     `json:"priority"`
	MinAmount        float64 `json:"minAmount"`
	ExactAmount      float64 `json:"exactAmount"`
	MatchUser        string  `json:"matchUser"`
	MatchTier        string  `json:"matchTier"`
	DurationMs       int     `json:"durationMs"`
	MediaURL         string  `json:"mediaUrl"`
	MediaKind        string  `json:"mediaKind"`
	MediaSize        int     `json:"mediaSize"`
	SoundURL         string  `json:"soundUrl"`
	Volume           float64 `json:"volume"`
	TextTemplate     string  `json:"textTemplate"`
	FontFamily       string  `json:"fontFamily"`
	TextSize         int     `json:"textSize"`
	TextColor        string  `json:"textColor"`
	AccentColor      string  `json:"accentColor"`
	BgColor          string  `json:"bgColor"`
	EnterAnim        string  `json:"enterAnim"`
	ExitAnim         string  `json:"exitAnim"`
	TTSEngine        string  `json:"ttsEngine"`
	TTSMinAmount     float64 `json:"ttsMinAmount"`
	GiftHidePhoto    bool    `json:"giftHidePhoto"`
	GiftHidePrice    bool    `json:"giftHidePrice"`
	GiftReadItemName bool    `json:"giftReadItemName"`
	CreatedAt        string  `json:"createdAt"`
	UpdatedAt        string  `json:"updatedAt"`
}

type GlobalSettings struct {
	Enabled           bool    `json:"enabled"`
	MinDonationAmount float64 `json:"minDonationAmount"`
	DefaultDurationMs int     `json:"defaultDurationMs"`
}

func DefaultSettings() GlobalSettings {
	return GlobalSettings{
		Enabled:           true,
		MinDonationAmount: 0,
		DefaultDurationMs: DefaultDurationMs,
	}
}

type RulesResponse struct {
	Settings GlobalSettings `json:"settings"`
	Rules    []Rule         `json:"rules"`
}

type RulesUpdatePayload struct {
	Settings *GlobalSettings `json:"settings,omitempty"`
	Rules    []Rule          `json:"rules,omitempty"`
}

type IncomingEvent struct {
	EventType    string  `json:"eventType"`
	User         string  `json:"user"`
	UserLogin    string  `json:"userLogin"`
	Amount       float64 `json:"amount"`
	AmountBase   float64 `json:"amountBase"`
	Currency     string  `json:"currency"`
	Message      string  `json:"message"`
	Months       int     `json:"months"`
	Viewers      int     `json:"viewers"`
	Title        string  `json:"title"`
	IsGift       bool    `json:"isGift"`
	GiftName     string  `json:"giftName"`
	GiftImageURL string  `json:"giftImageUrl"`
	GiftPrice    float64 `json:"giftPrice"`
	IsTest       bool    `json:"isTest"`
}

type AlertPlayEvent struct {
	ID            string  `json:"id"`
	RuleID        string  `json:"ruleId"`
	RuleName      string  `json:"ruleName"`
	EventType     string  `json:"eventType"`
	Headline      string  `json:"headline"`
	Message       string  `json:"message"`
	User          string  `json:"user"`
	Amount        float64 `json:"amount"`
	Currency      string  `json:"currency"`
	IsGift        bool    `json:"isGift"`
	GiftName      string  `json:"giftName,omitempty"`
	GiftImageURL  string  `json:"giftImageUrl,omitempty"`
	GiftPrice     float64 `json:"giftPrice,omitempty"`
	HideGiftPhoto bool    `json:"hideGiftPhoto,omitempty"`
	HideGiftPrice bool    `json:"hideGiftPrice,omitempty"`
	MediaURL      string  `json:"mediaUrl,omitempty"`
	MediaKind     string  `json:"mediaKind,omitempty"`
	MediaSize     int     `json:"mediaSize"`
	SoundURL      string  `json:"soundUrl,omitempty"`
	Volume        float64 `json:"volume"`
	FontFamily    string  `json:"fontFamily"`
	TextSize      int     `json:"textSize"`
	TextColor     string  `json:"textColor"`
	AccentColor   string  `json:"accentColor"`
	BgColor       string  `json:"bgColor"`
	EnterAnim     string  `json:"enterAnim"`
	ExitAnim      string  `json:"exitAnim"`
	DurationMs    int     `json:"durationMs"`
	TTSMode       string  `json:"ttsMode,omitempty"`
	TTSAudioURL   string  `json:"ttsAudioUrl,omitempty"`
	TTSText       string  `json:"ttsText,omitempty"`
	TTSVolume     float64 `json:"ttsVolume,omitempty"`
	TTSRate       float64 `json:"ttsRate,omitempty"`
	IsTest        bool    `json:"isTest"`
	CreatedAt     string  `json:"createdAt"`
}

type QueueItem struct {
	ID        string `json:"id"`
	RuleID    string `json:"ruleId"`
	RuleName  string `json:"ruleName"`
	EventType string `json:"eventType"`
	Headline  string `json:"headline"`
	User      string `json:"user"`
	IsTest    bool   `json:"isTest"`
}

type StatusSnapshot struct {
	Enabled      bool       `json:"enabled"`
	Paused       bool       `json:"paused"`
	QueueDepth   int        `json:"queueDepth"`
	Current      *QueueItem `json:"current,omitempty"`
	HasReplay    bool       `json:"hasReplay"`
	PlayedCount  int        `json:"playedCount"`
	SkippedCount int        `json:"skippedCount"`
	LastError    string     `json:"lastError,omitempty"`
}

type TestAlertRequest struct {
	RuleID       string  `json:"ruleId,omitempty"`
	EventType    string  `json:"eventType,omitempty"`
	User         string  `json:"user,omitempty"`
	Amount       float64 `json:"amount,omitempty"`
	Currency     string  `json:"currency,omitempty"`
	Message      string  `json:"message,omitempty"`
	Months       int     `json:"months,omitempty"`
	Viewers      int     `json:"viewers,omitempty"`
	Title        string  `json:"title,omitempty"`
	IsGift       bool    `json:"isGift,omitempty"`
	GiftName     string  `json:"giftName,omitempty"`
	GiftImageURL string  `json:"giftImageUrl,omitempty"`
	GiftPrice    float64 `json:"giftPrice,omitempty"`
}

type MediaFile struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	Kind        string `json:"kind"`
	SizeBytes   int64  `json:"sizeBytes"`
	ContentType string `json:"contentType"`
}

type ImportRulesRequest struct {
	Source  string `json:"source,omitempty"`
	Payload any    `json:"payload"`
	Replace bool   `json:"replace,omitempty"`
}

type ImportRulesResult struct {
	Source   string `json:"source"`
	Imported int    `json:"imported"`
	Rules    []Rule `json:"rules"`
}

func ValidateHexColor(raw, fallback string, allowTransparent bool) string {
	s := strings.TrimSpace(raw)
	if allowTransparent && strings.EqualFold(s, "transparent") {
		return "transparent"
	}
	if hexColorRE.MatchString(s) {
		return strings.ToLower(s)
	}
	return fallback
}

func MediaKindForExt(ext string) string {
	ext = strings.ToLower(ext)
	switch {
	case allowedImage[ext]:
		return MediaKindImage
	case allowedVideo[ext]:
		return MediaKindVideo
	case allowedAudio[ext]:
		return MediaKindAudio
	default:
		return ""
	}
}

func ValidateLocalMediaURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	m := mediaPathRE.FindStringSubmatch(s)
	if len(m) != 2 {
		return ""
	}
	name := m[1]
	if strings.Contains(name, "..") {
		return ""
	}
	if MediaKindForExt(path.Ext(name)) == "" {
		return ""
	}
	return "/alerts/media/" + name
}

func ValidateGiftImageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 || hasControlChar(raw) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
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

func clampInt(v, minV, maxV, fallback int) int {
	if v == 0 {
		v = fallback
	}
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func cleanFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return math.Round(v*100) / 100
}

func randomID(prefix string) string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return prefix + "-" + hex.EncodeToString(buf[:])
}

func defaultTemplateFor(eventType string) string {
	switch eventType {
	case EventDonation:
		return "{user} задонатил {amount} {currency}"
	case EventGift:
		return "{user} подарил «{gift}» ({giftPrice} {currency})"
	case EventFollow:
		return "Новый фолловер: {user}!"
	case EventSub:
		return "{user} оформил подписку ({title})"
	case EventResub:
		return "{user} продлил подписку ({months} мес.)"
	case EventGiftSub:
		return "{user} подарил {amount} подп.!"
	case EventRaid:
		return "Рейд от {user} ({viewers} зрителей)!"
	case EventBits:
		return "{user} отправил {amount} Bits!"
	case EventRedemption:
		return "{user} выбрал награду «{title}»"
	default:
		return "{user}"
	}
}

func NormalizeRule(r Rule) (Rule, error) {
	r.EventType = strings.ToLower(strings.TrimSpace(r.EventType))
	if !validEventSet[r.EventType] {
		return Rule{}, fmt.Errorf("%w: unsupported event type %q", ErrInvalidRule, r.EventType)
	}
	r.ID = strings.ToLower(strings.TrimSpace(r.ID))
	if r.ID == "" {
		r.ID = randomID("rule")
	}
	if !ruleIDRE.MatchString(r.ID) || len(r.ID) > maxRuleIDLen {
		return Rule{}, fmt.Errorf("%w: invalid rule id %q", ErrInvalidRule, r.ID)
	}
	r.Name = clampRunes(r.Name, maxRuleNameRunes)
	if r.Name == "" {
		r.Name = r.EventType
	}
	r.MinAmount = cleanFloat(r.MinAmount)
	r.ExactAmount = cleanFloat(r.ExactAmount)
	r.TTSMinAmount = cleanFloat(r.TTSMinAmount)
	r.MatchUser = strings.TrimPrefix(clampRunes(r.MatchUser, maxUserRunes), "@")
	r.MatchTier = clampRunes(r.MatchTier, maxTierRunes)
	r.DurationMs = clampInt(r.DurationMs, MinDurationMs, MaxDurationMs, DefaultDurationMs)
	r.MediaSize = clampInt(r.MediaSize, MinMediaSize, MaxMediaSize, DefaultMediaSize)
	r.TextSize = clampInt(r.TextSize, MinTextSize, MaxTextSize, DefaultTextSize)

	r.MediaURL = ValidateLocalMediaURL(r.MediaURL)
	if r.MediaURL != "" {
		kind := MediaKindForExt(path.Ext(r.MediaURL))
		if kind == MediaKindImage || kind == MediaKindVideo {
			r.MediaKind = kind
		} else {
			r.MediaURL = ""
			r.MediaKind = ""
		}
	} else {
		r.MediaKind = ""
	}
	r.SoundURL = ValidateLocalMediaURL(r.SoundURL)
	if r.SoundURL != "" && MediaKindForExt(path.Ext(r.SoundURL)) != MediaKindAudio {
		r.SoundURL = ""
	}

	if math.IsNaN(r.Volume) || math.IsInf(r.Volume, 0) {
		r.Volume = 0.8
	}
	if r.Volume < 0 {
		r.Volume = 0
	} else if r.Volume > 1 {
		r.Volume = 1
	}

	r.TextTemplate = clampRunes(r.TextTemplate, maxTemplateRunes)
	if r.TextTemplate == "" {
		r.TextTemplate = defaultTemplateFor(r.EventType)
	}
	if !validFontSet[r.FontFamily] {
		r.FontFamily = "Segoe UI"
	}
	r.TextColor = ValidateHexColor(r.TextColor, "#f2eff8", false)
	r.AccentColor = ValidateHexColor(r.AccentColor, "#abf2d0", false)
	r.BgColor = ValidateHexColor(r.BgColor, "#14131a", true)

	r.EnterAnim = strings.ToLower(strings.TrimSpace(r.EnterAnim))
	if !validAnimSet[r.EnterAnim] {
		r.EnterAnim = AnimFadeUp
	}
	r.ExitAnim = strings.ToLower(strings.TrimSpace(r.ExitAnim))
	if !validAnimSet[r.ExitAnim] {
		r.ExitAnim = AnimFadeDown
	}
	r.TTSEngine = strings.ToLower(strings.TrimSpace(r.TTSEngine))
	if !validTTSSet[r.TTSEngine] {
		r.TTSEngine = TTSOff
	}
	return r, nil
}

func IsValidRuleID(id string) bool {
	return ruleIDRE.MatchString(strings.ToLower(strings.TrimSpace(id)))
}

func IsValidMediaName(name string) bool {
	return mediaNameRE.MatchString(name) && !strings.Contains(name, "..") && MediaKindForExt(path.Ext(name)) != ""
}

func DefaultRules() []Rule {
	return []Rule{
		{
			ID: "don-base", Name: "Донат базовый", EventType: EventDonation, Enabled: true,
			MinAmount: 0, DurationMs: 6000, MediaSize: 280, Volume: 0.8,
			TextTemplate: "{user} задонатил {amount} {currency}",
			FontFamily:   "Segoe UI", TextSize: 36, TextColor: "#f2eff8", AccentColor: "#abf2d0", BgColor: "#14131a",
			EnterAnim: AnimFadeUp, ExitAnim: AnimFadeDown, TTSEngine: TTSOff, GiftReadItemName: true,
		},
		{
			ID: "don-mid", Name: "Крупный донат", EventType: EventDonation, Enabled: true,
			MinAmount: 500, DurationMs: 8000, MediaSize: 320, Volume: 0.9,
			TextTemplate: "{user} задонатил {amount} {currency}!",
			FontFamily:   "Segoe UI", TextSize: 40, TextColor: "#f2eff8", AccentColor: "#ffd166", BgColor: "#1e1a12",
			EnterAnim: AnimZoom, ExitAnim: AnimFadeDown, TTSEngine: TTSOff, GiftReadItemName: true,
		},
		{
			ID: "don-epic", Name: "Эпический донат", EventType: EventDonation, Enabled: true,
			MinAmount: 1000, DurationMs: 10000, MediaSize: 360, Volume: 1.0,
			TextTemplate: "ЛЕГЕНДА! {user} задонатил {amount} {currency}!",
			FontFamily:   "Segoe UI", TextSize: 44, TextColor: "#fff4f8", AccentColor: "#ff6b9d", BgColor: "#26121c",
			EnterAnim: AnimZoom, ExitAnim: AnimFadeDown, TTSEngine: TTSOff, GiftReadItemName: true,
		},
		{
			ID: "gift-default", Name: "Подарок", EventType: EventGift, Enabled: true,
			MinAmount: 0, DurationMs: 7000, MediaSize: 300, Volume: 0.85,
			TextTemplate: "{user} подарил «{gift}» ({giftPrice} {currency})",
			FontFamily:   "Segoe UI", TextSize: 36, TextColor: "#f2eff8", AccentColor: "#f4bfff", BgColor: "#211528",
			EnterAnim: AnimZoom, ExitAnim: AnimFadeDown, TTSEngine: TTSOff, GiftReadItemName: true,
		},
		{
			ID: "follow-default", Name: "Фоллоу", EventType: EventFollow, Enabled: true,
			DurationMs: 5000, MediaSize: 240, Volume: 0.7,
			TextTemplate: "Новый фолловер: {user}!",
			FontFamily:   "Segoe UI", TextSize: 34, TextColor: "#f2eff8", AccentColor: "#abf2d0", BgColor: "#141c19",
			EnterAnim: AnimSlideLeft, ExitAnim: AnimSlideRight, TTSEngine: TTSOff,
		},
		{
			ID: "sub-default", Name: "Подписка", EventType: EventSub, Enabled: true,
			DurationMs: 6000, MediaSize: 280, Volume: 0.8,
			TextTemplate: "{user} оформил подписку ({title})!",
			FontFamily:   "Segoe UI", TextSize: 36, TextColor: "#f2eff8", AccentColor: "#8ecae6", BgColor: "#141b24",
			EnterAnim: AnimFadeUp, ExitAnim: AnimFadeDown, TTSEngine: TTSOff,
		},
		{
			ID: "sub-prime", Name: "Подписка Prime", EventType: EventSub, Enabled: true,
			MatchTier: "prime", DurationMs: 7000, MediaSize: 300, Volume: 0.85,
			TextTemplate: "{user} оформил Prime-подписку!",
			FontFamily:   "Segoe UI", TextSize: 38, TextColor: "#f4efff", AccentColor: "#9146ff", BgColor: "#1d142c",
			EnterAnim: AnimZoom, ExitAnim: AnimFadeDown, TTSEngine: TTSOff,
		},
		{
			ID: "resub-default", Name: "Продление подписки", EventType: EventResub, Enabled: true,
			DurationMs: 7000, MediaSize: 280, Volume: 0.8,
			TextTemplate: "{user} уже {months} мес. с нами ({title})!",
			FontFamily:   "Segoe UI", TextSize: 36, TextColor: "#f2eff8", AccentColor: "#8ecae6", BgColor: "#141b24",
			EnterAnim: AnimFadeUp, ExitAnim: AnimFadeDown, TTSEngine: TTSOff,
		},
		{
			ID: "gift-sub-default", Name: "Подарочные подписки", EventType: EventGiftSub, Enabled: true,
			DurationMs: 7500, MediaSize: 300, Volume: 0.9,
			TextTemplate: "{user} подарил {amount} подп.!",
			FontFamily:   "Segoe UI", TextSize: 38, TextColor: "#f2eff8", AccentColor: "#c7c4ff", BgColor: "#19162e",
			EnterAnim: AnimZoom, ExitAnim: AnimFadeDown, TTSEngine: TTSOff,
		},
		{
			ID: "raid-default", Name: "Рейд", EventType: EventRaid, Enabled: true,
			DurationMs: 9000, MediaSize: 320, Volume: 0.95,
			TextTemplate: "Рейд от {user}: {viewers} зрителей!",
			FontFamily:   "Segoe UI", TextSize: 40, TextColor: "#fff8ee", AccentColor: "#ffb703", BgColor: "#241d11",
			EnterAnim: AnimSlideRight, ExitAnim: AnimSlideLeft, TTSEngine: TTSOff,
		},
		{
			ID: "bits-default", Name: "Bits", EventType: EventBits, Enabled: true,
			DurationMs: 6500, MediaSize: 280, Volume: 0.8,
			TextTemplate: "{user} отправил {amount} Bits!",
			FontFamily:   "Segoe UI", TextSize: 36, TextColor: "#f2eff8", AccentColor: "#a8dadc", BgColor: "#132024",
			EnterAnim: AnimFadeUp, ExitAnim: AnimFadeDown, TTSEngine: TTSOff,
		},
		{
			ID: "redemption-default", Name: "Награда за баллы", EventType: EventRedemption, Enabled: true,
			DurationMs: 6000, MediaSize: 260, Volume: 0.75,
			TextTemplate: "{user} выбрал награду «{title}»",
			FontFamily:   "Segoe UI", TextSize: 34, TextColor: "#f2eff8", AccentColor: "#abf2d0", BgColor: "#151a1d",
			EnterAnim: AnimFade, ExitAnim: AnimFade, TTSEngine: TTSOff,
		},
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func formatNumber(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	if math.Abs(v-math.Round(v)) < 0.005 {
		return fmt.Sprintf("%.0f", math.Round(v))
	}
	return fmt.Sprintf("%.2f", math.Round(v*100)/100)
}

func CloneSlice(in []Rule) []Rule {
	return slices.Clone(in)
}
