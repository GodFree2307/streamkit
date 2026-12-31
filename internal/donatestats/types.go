package donatestats

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/themes"
)

const (
	ModeTopDonors   = "top_donors"
	ModeBiggest     = "biggest"
	ModeLatest      = "latest"
	ModeRecent      = "recent"
	ModePeriodTotal = "period_total"
	ModeCarousel    = "carousel"

	WindowStream  = "stream"
	WindowToday   = "today"
	WindowWeek    = "week"
	WindowMonth   = "month"
	WindowLast7d  = "last_7d"
	WindowLast30d = "last_30d"
	WindowAll     = "all"

	PresetList   = "list"
	PresetTicker = "ticker"
	PresetPodium = "podium"
	PresetCard   = "card"
	PresetNeon   = "neon"
	PresetGold   = "gold"

	RevealSimultaneous = "simultaneous"
	RevealSequential   = "sequential"

	FormatSymbol = "symbol"
	FormatCode   = "code"
	FormatShort  = "short"

	ScopeStream = "stream"
	ScopeAll    = "all"

	FlashStep      = "step"
	FlashTarget    = "target"
	FlashRecord    = "record"
	FlashNewLeader = "new_leader"
	FlashSummary   = "summary"

	DefaultWidgetID = "default"
	MaxWidgets      = 50

	maxNameRunes      = 60
	maxTitleRunes     = 80
	maxAnonLabelRunes = 32
	maxTemplateRunes  = 400
	maxSoundLen       = 160
	maxLogEntries     = 20
)

var (
	ErrInvalidWidget        = errors.New("invalid donate stat widget")
	ErrWidgetNotFound       = errors.New("donate stat widget not found")
	ErrWidgetExists         = errors.New("donate stat widget already exists")
	ErrCannotDeleteDefault  = errors.New("cannot delete default widget")
	ErrInvalidAnnouncements = errors.New("invalid announcement settings")

	validWidgetIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	hexColorRE      = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	alertMediaRE    = regexp.MustCompile(`^/alerts/media/[a-z0-9][a-z0-9._-]{0,63}\.(mp3|wav|ogg|flac|m4a)$`)

	validModes = map[string]bool{
		ModeTopDonors:   true,
		ModeBiggest:     true,
		ModeLatest:      true,
		ModeRecent:      true,
		ModePeriodTotal: true,
		ModeCarousel:    true,
	}
	validBlockModes = map[string]bool{
		ModeTopDonors:   true,
		ModeBiggest:     true,
		ModeLatest:      true,
		ModeRecent:      true,
		ModePeriodTotal: true,
	}
	validWindows = map[string]bool{
		WindowStream:  true,
		WindowToday:   true,
		WindowWeek:    true,
		WindowMonth:   true,
		WindowLast7d:  true,
		WindowLast30d: true,
		WindowAll:     true,
	}
	validPresets = map[string]bool{
		PresetList:   true,
		PresetTicker: true,
		PresetPodium: true,
		PresetCard:   true,
		PresetNeon:   true,
		PresetGold:   true,
	}

	builtInPresets = []themes.Theme{
		{ID: PresetList, Name: "Список", Description: "Классический вертикальный список", BuiltIn: true},
		{ID: PresetTicker, Name: "Бегущая строка", Description: "Компактная однострочная лента", BuiltIn: true},
		{ID: PresetPodium, Name: "Пьедестал", Description: "Выделение топ-3 лидеров", BuiltIn: true},
		{ID: PresetCard, Name: "Карточка", Description: "Акцентная карточка для одного значения", BuiltIn: true},
		{ID: PresetNeon, Name: "Неон", Description: "Неоновая подсветка рамки и сумм", BuiltIn: true},
		{ID: PresetGold, Name: "Золотая рамка", Description: "Премиальный золотой акцент", BuiltIn: true},
	}

	defaultCarouselBlocks = []string{ModeTopDonors, ModeBiggest, ModeLatest, ModePeriodTotal}

	currencySymbols = map[string]struct {
		symbol string
		prefix bool
	}{
		"RUB": {symbol: "₽", prefix: false},
		"USD": {symbol: "$", prefix: true},
		"EUR": {symbol: "€", prefix: true},
		"KZT": {symbol: "₸", prefix: false},
		"UAH": {symbol: "₴", prefix: false},
		"BYN": {symbol: "Br", prefix: false},
		"GBP": {symbol: "£", prefix: true},
	}
)

type Widget struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Mode                string   `json:"mode"`
	Window              string   `json:"window"`
	Preset              string   `json:"preset"`
	Limit               int      `json:"limit"`
	Title               string   `json:"title"`
	Currency            string   `json:"currency"`
	CurrencyFormat      string   `json:"currencyFormat"`
	Timezone            string   `json:"timezone"`
	IncludeGifts        bool     `json:"includeGifts"`
	ShowAnonymous       bool     `json:"showAnonymous"`
	AnonymousLabel      string   `json:"anonymousLabel"`
	ShowMessages        bool     `json:"showMessages"`
	MaxNameLength       int      `json:"maxNameLength"`
	RevealMode          string   `json:"revealMode"`
	CarouselBlocks      []string `json:"carouselBlocks"`
	CarouselIntervalSec int      `json:"carouselIntervalSec"`
	BgColor             string   `json:"bgColor"`
	CardColor           string   `json:"cardColor"`
	TextColor           string   `json:"textColor"`
	AccentColor         string   `json:"accentColor"`
	CreatedAt           string   `json:"createdAt"`
	UpdatedAt           string   `json:"updatedAt"`
}

type Entry struct {
	Rank            int     `json:"rank"`
	DonorName       string  `json:"donorName"`
	Amount          float64 `json:"amount"`
	FormattedAmount string  `json:"formattedAmount"`
	Count           int     `json:"count"`
	Message         string  `json:"message,omitempty"`
	IsAnonymous     bool    `json:"isAnonymous,omitempty"`
	IsGift          bool    `json:"isGift,omitempty"`
	GiftName        string  `json:"giftName,omitempty"`
	CreatedAt       string  `json:"createdAt,omitempty"`
}

type StatBlock struct {
	Mode           string  `json:"mode"`
	Title          string  `json:"title"`
	TotalAmount    float64 `json:"totalAmount"`
	FormattedTotal string  `json:"formattedTotal"`
	DonationCount  int     `json:"donationCount"`
	DonorCount     int     `json:"donorCount"`
	Entries        []Entry `json:"entries"`
}

type WidgetData struct {
	Widget      Widget      `json:"widget"`
	WindowStart string      `json:"windowStart,omitempty"`
	WindowEnd   string      `json:"windowEnd,omitempty"`
	Blocks      []StatBlock `json:"blocks"`
	UpdatedAt   string      `json:"updatedAt"`
}

type TriggerRule struct {
	Enabled      bool    `json:"enabled"`
	OverlayFlash bool    `json:"overlayFlash"`
	Sound        string  `json:"sound"`
	SendChat     bool    `json:"sendChat"`
	StepAmount   float64 `json:"stepAmount,omitempty"`
	TargetAmount float64 `json:"targetAmount,omitempty"`
	Scope        string  `json:"scope"`
	Template     string  `json:"template"`
}

type AnnouncementSettings struct {
	Currency                 string      `json:"currency"`
	CurrencyFormat           string      `json:"currencyFormat"`
	Timezone                 string      `json:"timezone"`
	IncludeGifts             bool        `json:"includeGifts"`
	FlashDurationMs          int         `json:"flashDurationMs"`
	Step                     TriggerRule `json:"step"`
	Target                   TriggerRule `json:"target"`
	Record                   TriggerRule `json:"record"`
	NewLeader                TriggerRule `json:"newLeader"`
	SummaryTemplate          string      `json:"summaryTemplate"`
	SummaryWindow            string      `json:"summaryWindow"`
	SummaryAutoSendOnOffline bool        `json:"summaryAutoSendOnOffline"`
	SummaryOverlayFlash      bool        `json:"summaryOverlayFlash"`
	SummarySendWhenEmpty     bool        `json:"summarySendWhenEmpty"`
}

type FlashEvent struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Message    string `json:"message"`
	Sound      string `json:"sound,omitempty"`
	DurationMs int    `json:"durationMs"`
	CreatedAt  string `json:"createdAt"`
}

type AnnouncementLogEntry struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Message   string `json:"message"`
	SentChat  bool   `json:"sentChat"`
	Flashed   bool   `json:"flashed"`
	CreatedAt string `json:"createdAt"`
}

type SummaryStats struct {
	Window         string  `json:"window"`
	TotalAmount    float64 `json:"totalAmount"`
	FormattedTotal string  `json:"formattedTotal"`
	DonationCount  int     `json:"donationCount"`
	DonorCount     int     `json:"donorCount"`
	TopDonor       string  `json:"topDonor"`
	TopAmount      float64 `json:"topAmount"`
	BiggestDonor   string  `json:"biggestDonor"`
	BiggestAmount  float64 `json:"biggestAmount"`
	Date           string  `json:"date"`
}

type SummaryResponse struct {
	Stats   SummaryStats `json:"stats"`
	Message string       `json:"message"`
}

type SummarySendRequest struct {
	Window string `json:"window,omitempty"`
	Chat   *bool  `json:"chat,omitempty"`
	Flash  *bool  `json:"flash,omitempty"`
}

type SummarySendResponse struct {
	Stats   SummaryStats `json:"stats"`
	Message string       `json:"message"`
	Sent    bool         `json:"sent"`
	Flashed bool         `json:"flashed"`
}

type TestFlashRequest struct {
	Kind string `json:"kind"`
}

func BuiltInPresets() []themes.Theme {
	out := make([]themes.Theme, len(builtInPresets))
	copy(out, builtInPresets)
	return out
}

func DefaultWidget() Widget {
	return Widget{
		ID:                  DefaultWidgetID,
		Name:                "Топ донатеров стрима",
		Mode:                ModeTopDonors,
		Window:              WindowStream,
		Preset:              PresetList,
		Limit:               5,
		Title:               "",
		Currency:            donations.DefaultBaseCurrency,
		CurrencyFormat:      FormatSymbol,
		Timezone:            "",
		IncludeGifts:        true,
		ShowAnonymous:       true,
		AnonymousLabel:      "Аноним",
		ShowMessages:        true,
		MaxNameLength:       24,
		RevealMode:          RevealSimultaneous,
		CarouselBlocks:      append([]string{}, defaultCarouselBlocks...),
		CarouselIntervalSec: 8,
		BgColor:             "#14131a",
		CardColor:           "#1c1b24",
		TextColor:           "#f2eff8",
		AccentColor:         "#abf2d0",
	}
}

func DefaultAnnouncementSettings() AnnouncementSettings {
	return AnnouncementSettings{
		Currency:        donations.DefaultBaseCurrency,
		CurrencyFormat:  FormatSymbol,
		Timezone:        "",
		IncludeGifts:    true,
		FlashDurationMs: 6000,
		Step: TriggerRule{
			Enabled:      false,
			OverlayFlash: true,
			Sound:        "chime",
			SendChat:     false,
			StepAmount:   1000,
			Scope:        ScopeStream,
			Template:     "Новый рубеж донатов: {total}! Спасибо, {user}!",
		},
		Target: TriggerRule{
			Enabled:      false,
			OverlayFlash: true,
			Sound:        "chime",
			SendChat:     false,
			TargetAmount: 5000,
			Scope:        ScopeStream,
			Template:     "Цель по донатам достигнута: {total} из {target}! Спасибо, {user}!",
		},
		Record: TriggerRule{
			Enabled:      true,
			OverlayFlash: true,
			Sound:        "chime",
			SendChat:     false,
			Scope:        ScopeStream,
			Template:     "Новый рекорд доната: {user} — {amount}! Предыдущий рекорд: {previous}.",
		},
		NewLeader: TriggerRule{
			Enabled:      true,
			OverlayFlash: true,
			Sound:        "chime",
			SendChat:     false,
			Scope:        ScopeStream,
			Template:     "Новый лидер топа донатеров: {user} ({total})! Предыдущий лидер: {previous}.",
		},
		SummaryTemplate:          "Итоги стрима ({date}): {count} донатов от {donors} донатеров на сумму {total}. Топ-1: {top}. Крупнейший донат: {biggest}.",
		SummaryWindow:            WindowStream,
		SummaryAutoSendOnOffline: false,
		SummaryOverlayFlash:      true,
		SummarySendWhenEmpty:     false,
	}
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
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

func validateHex(raw, fallback string, allowTransparent bool) string {
	s := strings.TrimSpace(raw)
	if allowTransparent && strings.EqualFold(s, "transparent") {
		return "transparent"
	}
	if hexColorRE.MatchString(s) {
		return strings.ToLower(s)
	}
	return fallback
}

func validateSound(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "none" || s == "chime" {
		return s, nil
	}
	if len(s) > maxSoundLen || hasControlChar(s) || !alertMediaRE.MatchString(s) {
		return "", fmt.Errorf("%w: invalid sound path", ErrInvalidAnnouncements)
	}
	return s, nil
}

func validateTimezone(raw string, invalidErr error) (string, error) {
	tz := strings.TrimSpace(raw)
	if tz == "" {
		return "", nil
	}
	if len(tz) > 64 || hasControlChar(tz) {
		return "", fmt.Errorf("%w: invalid timezone", invalidErr)
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return "", fmt.Errorf("%w: unknown timezone %q", invalidErr, tz)
	}
	return tz, nil
}

func DefaultTitleForMode(mode string) string {
	switch mode {
	case ModeTopDonors:
		return "Топ донатеров"
	case ModeBiggest:
		return "Крупнейший донат"
	case ModeLatest:
		return "Последний донат"
	case ModeRecent:
		return "Недавние донаты"
	case ModePeriodTotal:
		return "Сумма донатов"
	case ModeCarousel:
		return "Статистика донатов"
	default:
		return "Топ донатеров"
	}
}

func WindowLabel(window string) string {
	switch window {
	case WindowStream:
		return "текущий стрим"
	case WindowToday:
		return "сегодня"
	case WindowWeek:
		return "неделя"
	case WindowMonth:
		return "месяц"
	case WindowLast7d:
		return "7 дней"
	case WindowLast30d:
		return "30 дней"
	case WindowAll:
		return "всё время"
	default:
		return window
	}
}

func NormalizeWidget(w Widget) (Widget, error) {
	w.ID = strings.ToLower(strings.TrimSpace(w.ID))
	if w.ID != "" && !validWidgetIDRE.MatchString(w.ID) {
		return Widget{}, fmt.Errorf("%w: invalid widget id", ErrInvalidWidget)
	}
	w.Name = clampRunes(w.Name, maxNameRunes)
	if w.Name == "" {
		w.Name = "Виджет статистики"
	}
	w.Mode = strings.ToLower(strings.TrimSpace(w.Mode))
	if w.Mode == "" {
		w.Mode = ModeTopDonors
	}
	if !validModes[w.Mode] {
		return Widget{}, fmt.Errorf("%w: unsupported mode %q", ErrInvalidWidget, w.Mode)
	}
	w.Window = strings.ToLower(strings.TrimSpace(w.Window))
	if w.Window == "" {
		w.Window = WindowStream
	}
	if !validWindows[w.Window] {
		return Widget{}, fmt.Errorf("%w: unsupported window %q", ErrInvalidWidget, w.Window)
	}
	w.Preset = strings.ToLower(strings.TrimSpace(w.Preset))
	if w.Preset == "" {
		w.Preset = PresetList
	}
	if !validPresets[w.Preset] {
		return Widget{}, fmt.Errorf("%w: unsupported preset %q", ErrInvalidWidget, w.Preset)
	}
	if w.Limit == 0 {
		w.Limit = 5
	}
	if w.Limit < 1 {
		w.Limit = 1
	} else if w.Limit > 25 {
		w.Limit = 25
	}
	w.Title = clampRunes(w.Title, maxTitleRunes)
	w.Currency = donations.NormalizeCurrency(w.Currency)
	if !donations.IsSupportedCurrency(w.Currency) {
		return Widget{}, fmt.Errorf("%w: unsupported currency %q", ErrInvalidWidget, w.Currency)
	}
	w.CurrencyFormat = strings.ToLower(strings.TrimSpace(w.CurrencyFormat))
	switch w.CurrencyFormat {
	case FormatSymbol, FormatCode, FormatShort:
	default:
		w.CurrencyFormat = FormatSymbol
	}
	tz, err := validateTimezone(w.Timezone, ErrInvalidWidget)
	if err != nil {
		return Widget{}, err
	}
	w.Timezone = tz

	w.AnonymousLabel = clampRunes(w.AnonymousLabel, maxAnonLabelRunes)
	if w.AnonymousLabel == "" {
		w.AnonymousLabel = "Аноним"
	}
	if w.MaxNameLength == 0 {
		w.MaxNameLength = 24
	}
	if w.MaxNameLength < 6 {
		w.MaxNameLength = 6
	} else if w.MaxNameLength > 64 {
		w.MaxNameLength = 64
	}
	w.RevealMode = strings.ToLower(strings.TrimSpace(w.RevealMode))
	if w.RevealMode != RevealSequential {
		w.RevealMode = RevealSimultaneous
	}

	seen := make(map[string]bool, len(w.CarouselBlocks))
	blocks := make([]string, 0, len(w.CarouselBlocks))
	for _, b := range w.CarouselBlocks {
		key := strings.ToLower(strings.TrimSpace(b))
		if validBlockModes[key] && !seen[key] {
			seen[key] = true
			blocks = append(blocks, key)
		}
	}
	if len(blocks) == 0 {
		blocks = append([]string{}, defaultCarouselBlocks...)
	}
	w.CarouselBlocks = blocks

	if w.CarouselIntervalSec == 0 {
		w.CarouselIntervalSec = 8
	}
	if w.CarouselIntervalSec < 3 {
		w.CarouselIntervalSec = 3
	} else if w.CarouselIntervalSec > 120 {
		w.CarouselIntervalSec = 120
	}

	w.BgColor = validateHex(w.BgColor, "#14131a", true)
	w.CardColor = validateHex(w.CardColor, "#1c1b24", true)
	w.TextColor = validateHex(w.TextColor, "#f2eff8", false)
	w.AccentColor = validateHex(w.AccentColor, "#abf2d0", false)
	return w, nil
}

func normalizeRule(r TriggerRule, def TriggerRule) (TriggerRule, error) {
	r.Scope = strings.ToLower(strings.TrimSpace(r.Scope))
	if r.Scope != ScopeAll {
		r.Scope = ScopeStream
	}
	snd, err := validateSound(r.Sound)
	if err != nil {
		return TriggerRule{}, err
	}
	r.Sound = snd
	if math.IsNaN(r.StepAmount) || math.IsInf(r.StepAmount, 0) || r.StepAmount < 0 {
		return TriggerRule{}, fmt.Errorf("%w: stepAmount must be non-negative", ErrInvalidAnnouncements)
	}
	if math.IsNaN(r.TargetAmount) || math.IsInf(r.TargetAmount, 0) || r.TargetAmount < 0 {
		return TriggerRule{}, fmt.Errorf("%w: targetAmount must be non-negative", ErrInvalidAnnouncements)
	}
	r.StepAmount = round2(r.StepAmount)
	r.TargetAmount = round2(r.TargetAmount)
	r.Template = clampRunes(r.Template, maxTemplateRunes)
	if r.Template == "" {
		r.Template = def.Template
	}
	return r, nil
}

func NormalizeAnnouncements(cfg AnnouncementSettings) (AnnouncementSettings, error) {
	def := DefaultAnnouncementSettings()
	cfg.Currency = donations.NormalizeCurrency(cfg.Currency)
	if !donations.IsSupportedCurrency(cfg.Currency) {
		return AnnouncementSettings{}, fmt.Errorf("%w: unsupported currency %q", ErrInvalidAnnouncements, cfg.Currency)
	}
	cfg.CurrencyFormat = strings.ToLower(strings.TrimSpace(cfg.CurrencyFormat))
	switch cfg.CurrencyFormat {
	case FormatSymbol, FormatCode, FormatShort:
	default:
		cfg.CurrencyFormat = FormatSymbol
	}
	tz, err := validateTimezone(cfg.Timezone, ErrInvalidAnnouncements)
	if err != nil {
		return AnnouncementSettings{}, err
	}
	cfg.Timezone = tz

	if cfg.FlashDurationMs == 0 {
		cfg.FlashDurationMs = def.FlashDurationMs
	}
	if cfg.FlashDurationMs < 2000 {
		cfg.FlashDurationMs = 2000
	} else if cfg.FlashDurationMs > 30000 {
		cfg.FlashDurationMs = 30000
	}

	step, err := normalizeRule(cfg.Step, def.Step)
	if err != nil {
		return AnnouncementSettings{}, err
	}
	cfg.Step = step
	target, err := normalizeRule(cfg.Target, def.Target)
	if err != nil {
		return AnnouncementSettings{}, err
	}
	cfg.Target = target
	record, err := normalizeRule(cfg.Record, def.Record)
	if err != nil {
		return AnnouncementSettings{}, err
	}
	cfg.Record = record
	leader, err := normalizeRule(cfg.NewLeader, def.NewLeader)
	if err != nil {
		return AnnouncementSettings{}, err
	}
	cfg.NewLeader = leader

	cfg.SummaryTemplate = clampRunes(cfg.SummaryTemplate, maxTemplateRunes)
	if cfg.SummaryTemplate == "" {
		cfg.SummaryTemplate = def.SummaryTemplate
	}
	cfg.SummaryWindow = strings.ToLower(strings.TrimSpace(cfg.SummaryWindow))
	if cfg.SummaryWindow == "" {
		cfg.SummaryWindow = WindowStream
	}
	if !validWindows[cfg.SummaryWindow] {
		return AnnouncementSettings{}, fmt.Errorf("%w: unsupported summaryWindow %q", ErrInvalidAnnouncements, cfg.SummaryWindow)
	}
	return cfg, nil
}

func groupThousands(intPart string) string {
	n := len(intPart)
	if n <= 3 {
		return intPart
	}
	var b strings.Builder
	b.Grow(n + n/3)
	for i, ch := range intPart {
		if i > 0 && (n-i)%3 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(ch)
	}
	return b.String()
}

func formatGroupedAmount(amount float64) string {
	neg := amount < 0
	if neg {
		amount = -amount
	}
	amount = round2(amount)
	var raw string
	if math.Abs(amount-math.Round(amount)) < 0.005 {
		raw = fmt.Sprintf("%.0f", math.Round(amount))
	} else {
		raw = fmt.Sprintf("%.2f", amount)
	}
	parts := strings.SplitN(raw, ".", 2)
	out := groupThousands(parts[0])
	if len(parts) == 2 {
		out += "." + parts[1]
	}
	if neg {
		return "-" + out
	}
	return out
}

func formatShortAmount(amount float64) string {
	neg := amount < 0
	if neg {
		amount = -amount
	}
	var out string
	switch {
	case amount >= 1_000_000:
		v := amount / 1_000_000
		if math.Abs(v-math.Round(v)) < 0.05 {
			out = fmt.Sprintf("%.0fM", v)
		} else {
			out = fmt.Sprintf("%.1fM", v)
		}
	case amount >= 1000:
		v := amount / 1000
		if math.Abs(v-math.Round(v)) < 0.05 {
			out = fmt.Sprintf("%.0fk", v)
		} else {
			out = fmt.Sprintf("%.1fk", v)
		}
	default:
		out = formatGroupedAmount(amount)
	}
	if neg {
		return "-" + out
	}
	return out
}

func FormatCurrency(amount float64, currency, format string) string {
	cur := donations.NormalizeCurrency(currency)
	switch format {
	case FormatCode:
		return formatGroupedAmount(amount) + " " + cur
	case FormatShort:
		num := formatShortAmount(amount)
		if info, ok := currencySymbols[cur]; ok {
			if info.prefix {
				return info.symbol + num
			}
			return num + " " + info.symbol
		}
		return num + " " + cur
	default:
		num := formatGroupedAmount(amount)
		if info, ok := currencySymbols[cur]; ok {
			if info.prefix {
				return info.symbol + num
			}
			return num + " " + info.symbol
		}
		return num + " " + cur
	}
}

func TruncateName(name string, maxRunes int) string {
	s := strings.TrimSpace(name)
	if maxRunes <= 0 {
		return s
	}
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(rs[:maxRunes-1]) + "…"
}

// ExpandTemplate replaces {key} placeholders in a single pass so user-supplied values
// containing tokens like "{total}" or "{previous}" are never re-expanded.
func ExpandTemplate(tpl string, vars map[string]string) string {
	var b strings.Builder
	b.Grow(len(tpl))
	for i := 0; i < len(tpl); {
		if tpl[i] != '{' {
			b.WriteByte(tpl[i])
			i++
			continue
		}
		end := strings.IndexByte(tpl[i+1:], '}')
		if end <= 0 {
			b.WriteByte(tpl[i])
			i++
			continue
		}
		key := tpl[i+1 : i+1+end]
		if val, ok := vars[key]; ok {
			b.WriteString(val)
			i += end + 2
			continue
		}
		b.WriteByte(tpl[i])
		i++
	}
	return b.String()
}
