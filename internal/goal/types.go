package goal

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/themes"
)

const (
	SourceLedger   = "ledger"
	SourceExternal = "external"

	ExternalNone           = ""
	ExternalDonationAlerts = "donationalerts"
	ExternalDonateX        = "donatex"

	FormatSymbol = "symbol"
	FormatCode   = "code"
	FormatShort  = "short"

	DefaultTitle      = "Сбор на новый микрофон"
	DefaultTarget     = 10000.0
	DefaultCurrency   = "RUB"
	DefaultTheme      = "classic"
	maxTitleRunes     = 100
	maxExternalURLLen = 512
	maxTargetAmount   = 1_000_000_000.0
)

var (
	hexColorRE = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

	builtInGoalThemes = []themes.Theme{
		{ID: "classic", Name: "Классическая", Description: "Карточка с градиентной полосой прогресса", BuiltIn: true},
		{ID: "minimal", Name: "Минимализм", Description: "Компактная прозрачная полоса без рамки", BuiltIn: true},
		{ID: "neon", Name: "Неон", Description: "Неоновая подсветка шкалы и суммы", BuiltIn: true},
		{ID: "glass", Name: "Стекло", Description: "Полупрозрачная капсула с бликом", BuiltIn: true},
	}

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

	ErrInvalidSettings = errors.New("invalid goal settings")
	ErrInvalidExternal = errors.New("invalid external widget URL")
)

func BuiltInThemes() []themes.Theme {
	out := make([]themes.Theme, len(builtInGoalThemes))
	copy(out, builtInGoalThemes)
	return out
}

type Settings struct {
	Title            string  `json:"title"`
	TargetAmount     float64 `json:"targetAmount"`
	StartOffset      float64 `json:"startOffset"`
	Currency         string  `json:"currency"`
	CurrencyFormat   string  `json:"currencyFormat"`
	IncludeGifts     bool    `json:"includeGifts"`
	SinceTimestamp   string  `json:"sinceTimestamp,omitempty"`
	SourceMode       string  `json:"sourceMode"`
	ExternalProvider string  `json:"externalProvider,omitempty"`
	ExternalURL      string  `json:"externalUrl,omitempty"`
	Theme            string  `json:"theme"`
	BarColor         string  `json:"barColor"`
	TrackColor       string  `json:"trackColor"`
	TextColor        string  `json:"textColor"`
	BgColor          string  `json:"bgColor"`
	ShowPercent      bool    `json:"showPercent"`
	ShowRemaining    bool    `json:"showRemaining"`
	UpdatedAt        string  `json:"updatedAt,omitempty"`
}

func DefaultSettings() Settings {
	return Settings{
		Title:          DefaultTitle,
		TargetAmount:   DefaultTarget,
		StartOffset:    0,
		Currency:       DefaultCurrency,
		CurrencyFormat: FormatSymbol,
		IncludeGifts:   true,
		SourceMode:     SourceLedger,
		Theme:          DefaultTheme,
		BarColor:       "#abf2d0",
		TrackColor:     "#24222c",
		TextColor:      "#f2eff8",
		BgColor:        "#14131a",
		ShowPercent:    true,
		ShowRemaining:  false,
	}
}

type GoalState struct {
	Settings           Settings `json:"settings"`
	LedgerAmount       float64  `json:"ledgerAmount"`
	ExternalAmount     float64  `json:"externalAmount"`
	TestDelta          float64  `json:"testDelta"`
	CurrentAmount      float64  `json:"currentAmount"`
	TargetAmount       float64  `json:"targetAmount"`
	RemainingAmount    float64  `json:"remainingAmount"`
	Percent            float64  `json:"percent"`
	ProgressPercent    float64  `json:"progressPercent"`
	FormattedCurrent   string   `json:"formattedCurrent"`
	FormattedTarget    string   `json:"formattedTarget"`
	FormattedRemaining string   `json:"formattedRemaining"`
	SyncState          string   `json:"syncState"`
	LastSyncAt         string   `json:"lastSyncAt,omitempty"`
	SyncError          string   `json:"syncError,omitempty"`
	UpdatedAt          string   `json:"updatedAt"`
}

type TestRequest struct {
	Delta float64 `json:"delta,omitempty"`
	Reset bool    `json:"reset,omitempty"`
}

type ExternalSnapshot struct {
	Raised   float64
	Target   float64
	Title    string
	Currency string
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

func isHostMatch(host, base string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	return host == base || strings.HasSuffix(host, "."+base)
}

func isAllowedExternalHost(provider, host string) bool {
	switch provider {
	case ExternalDonationAlerts:
		return isHostMatch(host, "donationalerts.com")
	case ExternalDonateX:
		return isHostMatch(host, "donatex.gg")
	default:
		return isHostMatch(host, "donationalerts.com") || isHostMatch(host, "donatex.gg")
	}
}

// ValidateExternalURL enforces HTTPS and provider host allowlists in production,
// permitting loopback HTTP strictly when allowInsecure is true for tests.
func ValidateExternalURL(provider, raw string, allowInsecure bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > maxExternalURLLen || hasControlChar(raw) {
		return "", fmt.Errorf("%w: URL length or control characters invalid", ErrInvalidExternal)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%w: malformed URL", ErrInvalidExternal)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if allowInsecure && scheme == "http" && (host == "127.0.0.1" || host == "localhost") {
		return u.String(), nil
	}
	if scheme != "https" {
		return "", fmt.Errorf("%w: external widget URL must use https", ErrInvalidExternal)
	}
	if !isAllowedExternalHost(provider, host) {
		return "", fmt.Errorf("%w: host %q is not allowlisted", ErrInvalidExternal, host)
	}
	return u.String(), nil
}

func NormalizeSettings(cfg Settings, themeExists func(string) bool, allowInsecure bool) (Settings, error) {
	cfg.Title = clampRunes(cfg.Title, maxTitleRunes)
	if cfg.Title == "" {
		cfg.Title = DefaultTitle
	}
	if math.IsNaN(cfg.TargetAmount) || math.IsInf(cfg.TargetAmount, 0) || cfg.TargetAmount < 1 || cfg.TargetAmount > maxTargetAmount {
		return Settings{}, fmt.Errorf("%w: targetAmount must be between 1 and %.0f", ErrInvalidSettings, maxTargetAmount)
	}
	cfg.TargetAmount = round2(cfg.TargetAmount)
	if math.IsNaN(cfg.StartOffset) || math.IsInf(cfg.StartOffset, 0) || cfg.StartOffset < 0 {
		cfg.StartOffset = 0
	}
	cfg.StartOffset = round2(cfg.StartOffset)

	cfg.Currency = donations.NormalizeCurrency(cfg.Currency)
	if !donations.IsSupportedCurrency(cfg.Currency) {
		return Settings{}, fmt.Errorf("%w: unsupported currency %q", ErrInvalidSettings, cfg.Currency)
	}
	cfg.CurrencyFormat = strings.ToLower(strings.TrimSpace(cfg.CurrencyFormat))
	switch cfg.CurrencyFormat {
	case FormatSymbol, FormatCode, FormatShort:
	default:
		cfg.CurrencyFormat = FormatSymbol
	}

	cfg.SinceTimestamp = strings.TrimSpace(cfg.SinceTimestamp)
	if cfg.SinceTimestamp != "" {
		// Validate non-empty sinceTimestamp as RFC3339-like date/time string via store/caller safely.
		if hasControlChar(cfg.SinceTimestamp) || len(cfg.SinceTimestamp) > 40 {
			return Settings{}, fmt.Errorf("%w: invalid sinceTimestamp", ErrInvalidSettings)
		}
	}

	cfg.SourceMode = strings.ToLower(strings.TrimSpace(cfg.SourceMode))
	if cfg.SourceMode != SourceExternal {
		cfg.SourceMode = SourceLedger
	}
	cfg.ExternalProvider = strings.ToLower(strings.TrimSpace(cfg.ExternalProvider))
	switch cfg.ExternalProvider {
	case ExternalNone, ExternalDonationAlerts, ExternalDonateX:
	default:
		return Settings{}, fmt.Errorf("%w: unsupported externalProvider %q", ErrInvalidSettings, cfg.ExternalProvider)
	}
	extURL, err := ValidateExternalURL(cfg.ExternalProvider, cfg.ExternalURL, allowInsecure)
	if err != nil {
		return Settings{}, err
	}
	cfg.ExternalURL = extURL

	cfg.Theme = strings.ToLower(strings.TrimSpace(cfg.Theme))
	if cfg.Theme == "" {
		cfg.Theme = DefaultTheme
	}
	if themeExists != nil && !themeExists(cfg.Theme) {
		cfg.Theme = DefaultTheme
	}

	cfg.BarColor = validateHex(cfg.BarColor, "#abf2d0", false)
	cfg.TrackColor = validateHex(cfg.TrackColor, "#24222c", false)
	cfg.TextColor = validateHex(cfg.TextColor, "#f2eff8", false)
	cfg.BgColor = validateHex(cfg.BgColor, "#14131a", true)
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
