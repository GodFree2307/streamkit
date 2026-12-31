package donations

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	ProviderDonationAlerts = "donationalerts"
	ProviderDonatePayRU    = "donatepay_ru"
	ProviderDonatePayEU    = "donatepay_eu"
	ProviderDonateX        = "donatex"
	ProviderFetta          = "fetta"
	ProviderTest           = "test"
	ProviderManual         = "manual"
	ProviderTwitch         = "twitch"

	DefaultBaseCurrency = "RUB"

	StateDisconnected = "disconnected"
	StateConnecting   = "connecting"
	StateConnected    = "connected"
	StatePolling      = "polling"
	StateError        = "error"

	EventStreamOnline  = "stream_online"
	EventStreamOffline = "stream_offline"
	EventFollow        = "follow"
	EventSub           = "sub"
	EventResub         = "resub"
	EventGiftSub       = "gift_sub"
	EventRaid          = "raid"
	EventBits          = "bits"
	EventDonation      = "donation"
	EventRedemption    = "redemption"

	maxErrorRunes      = 160
	maxGiftImageURLLen = 512
	maxCustomURLLen    = 512
	maxDonorNameRunes  = 120
	maxMessageRunes    = 1000
	maxGiftNameRunes   = 160
	maxExternalIDRunes = 180
	maxTitleRunes      = 200
)

var (
	AllProviders = []string{
		ProviderDonationAlerts,
		ProviderDonatePayRU,
		ProviderDonatePayEU,
		ProviderDonateX,
		ProviderFetta,
	}

	SupportedCurrencies = []string{"RUB", "USD", "EUR", "KZT", "UAH", "BYN", "GBP"}

	// Static approximate rates to RUB for normalized cross-currency ledger comparisons.
	currencyRatesToRUB = map[string]float64{
		"RUB": 1.0,
		"USD": 95.0,
		"EUR": 103.0,
		"GBP": 120.0,
		"KZT": 0.20,
		"UAH": 2.30,
		"BYN": 29.0,
	}

	providerMetaMap = map[string]providerMeta{
		ProviderDonationAlerts: {
			ID:            ProviderDonationAlerts,
			Label:         "DonationAlerts",
			DefaultAPIURL: "https://www.donationalerts.com",
			DefaultStream: "wss://centrifugo.donationalerts.com/connection/websocket",
		},
		ProviderDonatePayRU: {
			ID:            ProviderDonatePayRU,
			Label:         "DonatePay.ru",
			DefaultAPIURL: "https://donatepay.ru",
			DefaultStream: "wss://centrifugo.donatepay.ru/connection/websocket",
		},
		ProviderDonatePayEU: {
			ID:            ProviderDonatePayEU,
			Label:         "DonatePay.eu",
			DefaultAPIURL: "https://donatepay.eu",
			DefaultStream: "wss://centrifugo.donatepay.eu/connection/websocket",
		},
		ProviderDonateX: {
			ID:            ProviderDonateX,
			Label:         "DonateX",
			DefaultAPIURL: "https://donatex.gg",
			DefaultStream: "wss://ws.donatex.gg",
		},
		ProviderFetta: {
			ID:            ProviderFetta,
			Label:         "Fetta",
			DefaultAPIURL: "https://fetta.app",
			DefaultStream: "https://fetta.app/api/v1/donations/stream",
		},
	}

	accessTokenParamRE = regexp.MustCompile(`(?i)(access_token|token|api_key|key)=[^&\s]+`)

	ErrUnknownProvider = errors.New("unknown donation provider")
	ErrInvalidInput    = errors.New("invalid input")
)

type providerMeta struct {
	ID            string
	Label         string
	DefaultAPIURL string
	DefaultStream string
}

type Donation struct {
	ID           string  `json:"id"`
	Provider     string  `json:"provider"`
	ExternalID   string  `json:"externalId"`
	DonorName    string  `json:"donorName"`
	Amount       float64 `json:"amount"`
	Currency     string  `json:"currency"`
	AmountBase   float64 `json:"amountBase"`
	Message      string  `json:"message"`
	IsGift       bool    `json:"isGift"`
	GiftName     string  `json:"giftName"`
	GiftImageURL string  `json:"giftImageUrl"`
	GiftPrice    float64 `json:"giftPrice"`
	IsTest       bool    `json:"isTest"`
	Excluded     bool    `json:"excluded,omitempty"`
	CreatedAt    string  `json:"createdAt"`
	RawJSON      string  `json:"-"`
}

type ChannelEventRecord struct {
	ID          string `json:"id"`
	Provider    string `json:"provider"`
	ExternalID  string `json:"externalId"`
	EventType   string `json:"eventType"`
	UserLogin   string `json:"userLogin"`
	UserName    string `json:"userName"`
	Amount      string `json:"amount"`
	Currency    string `json:"currency"`
	Months      int    `json:"months"`
	Viewers     int    `json:"viewers"`
	Title       string `json:"title"`
	Message     string `json:"message"`
	PayloadJSON string `json:"-"`
	IsTest      bool   `json:"isTest"`
	CreatedAt   string `json:"createdAt"`
}

// ChannelEvent matches internal/bot.ChannelEvent for the shared "channel.event" bus topic.
type ChannelEvent struct {
	Type     string `json:"type"`
	User     string `json:"user,omitempty"`
	Amount   string `json:"amount,omitempty"`
	Currency string `json:"currency,omitempty"`
	Months   int    `json:"months,omitempty"`
	Viewers  int    `json:"viewers,omitempty"`
	Title    string `json:"title,omitempty"`
	Message  string `json:"message,omitempty"`
}

// RedemptionEvent matches internal/tts.RedemptionEvent for the shared "channel.redemption" bus topic.
type RedemptionEvent struct {
	ID          string `json:"id"`
	RewardID    string `json:"rewardId"`
	RewardTitle string `json:"rewardTitle"`
	UserLogin   string `json:"userLogin"`
	UserName    string `json:"userName"`
	UserInput   string `json:"userInput"`
}

type ProviderConfig struct {
	Provider           string `json:"provider"`
	Label              string `json:"label"`
	Enabled            bool   `json:"enabled"`
	TokenConfigured    bool   `json:"tokenConfigured"`
	SecretStorageReady bool   `json:"secretStorageReady"`
	APIBaseURL         string `json:"apiBaseUrl,omitempty"`
	StreamURL          string `json:"streamUrl,omitempty"`
	LastCursor         string `json:"lastCursor,omitempty"`
	UpdatedAt          string `json:"updatedAt,omitempty"`
}

type ProvidersResponse struct {
	BaseCurrency        string           `json:"baseCurrency"`
	SupportedCurrencies []string         `json:"supportedCurrencies"`
	SecretStorageReady  bool             `json:"secretStorageReady"`
	Providers           []ProviderConfig `json:"providers"`
}

type ProvidersUpdatePayload struct {
	BaseCurrency string                  `json:"baseCurrency,omitempty"`
	Providers    []ProviderUpdateRequest `json:"providers,omitempty"`
}

type ProviderUpdateRequest struct {
	Provider   string  `json:"provider"`
	Enabled    *bool   `json:"enabled,omitempty"`
	Token      *string `json:"token,omitempty"`
	ClearToken bool    `json:"clearToken,omitempty"`
	APIBaseURL *string `json:"apiBaseUrl,omitempty"`
	StreamURL  *string `json:"streamUrl,omitempty"`
}

type ProviderRuntimeStatus struct {
	Provider    string `json:"provider"`
	Label       string `json:"label"`
	Enabled     bool   `json:"enabled"`
	State       string `json:"state"`
	LastEventAt string `json:"lastEventAt,omitempty"`
	LastPollAt  string `json:"lastPollAt,omitempty"`
	LastError   string `json:"lastError,omitempty"`
}

type TwitchEventsStatus struct {
	Connected     bool     `json:"connected"`
	State         string   `json:"state"`
	Login         string   `json:"login,omitempty"`
	ActiveTopics  []string `json:"activeTopics"`
	GrantedScopes []string `json:"grantedScopes"`
	MissingScopes []string `json:"missingScopes"`
	LastError     string   `json:"lastError,omitempty"`
}

type StatusSnapshot struct {
	BaseCurrency       string                  `json:"baseCurrency"`
	SecretStorageReady bool                    `json:"secretStorageReady"`
	Twitch             TwitchEventsStatus      `json:"twitch"`
	Providers          []ProviderRuntimeStatus `json:"providers"`
	DonationCount      int                     `json:"donationCount"`
	ChannelEventCount  int                     `json:"channelEventCount"`
}

type RecentResponse struct {
	Donations     []Donation           `json:"donations"`
	ChannelEvents []ChannelEventRecord `json:"channelEvents"`
}

type ImportRequest struct {
	Provider string `json:"provider"`
	MaxPages int    `json:"maxPages,omitempty"`
}

type ImportResult struct {
	Provider string `json:"provider"`
	Fetched  int    `json:"fetched"`
	Inserted int    `json:"inserted"`
	Skipped  int    `json:"skipped"`
	Pages    int    `json:"pages"`
	Error    string `json:"error,omitempty"`
}

type TestEventRequest struct {
	Type         string  `json:"type"`
	User         string  `json:"user,omitempty"`
	Amount       float64 `json:"amount,omitempty"`
	Currency     string  `json:"currency,omitempty"`
	Months       int     `json:"months,omitempty"`
	Viewers      int     `json:"viewers,omitempty"`
	Title        string  `json:"title,omitempty"`
	Message      string  `json:"message,omitempty"`
	IsGift       bool    `json:"isGift,omitempty"`
	GiftName     string  `json:"giftName,omitempty"`
	GiftImageURL string  `json:"giftImageUrl,omitempty"`
	GiftPrice    float64 `json:"giftPrice,omitempty"`
}

func IsSupportedProvider(id string) bool {
	_, ok := providerMetaMap[id]
	return ok
}

func IsSupportedCurrency(code string) bool {
	_, ok := currencyRatesToRUB[strings.ToUpper(strings.TrimSpace(code))]
	return ok
}

func NormalizeCurrency(code string) string {
	c := strings.ToUpper(strings.TrimSpace(code))
	if c == "" {
		return DefaultBaseCurrency
	}
	return c
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func ConvertToBase(amount float64, fromCurrency, baseCurrency string) float64 {
	if math.IsNaN(amount) || math.IsInf(amount, 0) {
		return 0
	}
	from := NormalizeCurrency(fromCurrency)
	base := NormalizeCurrency(baseCurrency)
	if from == base {
		return round2(amount)
	}
	fromRate, okFrom := currencyRatesToRUB[from]
	baseRate, okBase := currencyRatesToRUB[base]
	if !okFrom || !okBase || baseRate == 0 {
		return round2(amount)
	}
	return round2((amount * fromRate) / baseRate)
}

func formatAmount(amount float64) string {
	if math.IsNaN(amount) || math.IsInf(amount, 0) {
		return "0"
	}
	if math.Abs(amount-math.Round(amount)) < 0.005 {
		return fmt.Sprintf("%.0f", math.Round(amount))
	}
	return fmt.Sprintf("%.2f", round2(amount))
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
	r := []rune(s)
	return string(r[:max])
}

func ValidateGiftImageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxGiftImageURLLen || hasControlChar(raw) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

func ValidateCustomURL(raw string, schemes []string, allowInsecure bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > maxCustomURLLen || hasControlChar(raw) {
		return "", fmt.Errorf("%w: invalid URL length or control characters", ErrInvalidInput)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%w: invalid URL", ErrInvalidInput)
	}
	scheme := strings.ToLower(u.Scheme)
	allowed := false
	for _, s := range schemes {
		if scheme == s {
			allowed = true
			break
		}
	}
	if !allowed && allowInsecure {
		if (scheme == "http" || scheme == "ws") && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost") {
			allowed = true
		}
	}
	if !allowed {
		return "", fmt.Errorf("%w: URL scheme %q is not allowed", ErrInvalidInput, scheme)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func SanitizeError(err error, secrets ...string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, sec := range secrets {
		if sec != "" {
			msg = strings.ReplaceAll(msg, sec, "[redacted]")
		}
	}
	msg = accessTokenParamRE.ReplaceAllString(msg, "$1=[redacted]")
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

func randomID(prefix string) string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return prefix + "-" + hex.EncodeToString(buf[:])
}
