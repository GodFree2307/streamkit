package donations

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	maxConnectorBodyBytes = 2 << 20
	maxStreamFrameBytes   = 1 << 20
)

type Connector interface {
	ID() string
	Label() string
	FetchRecent(ctx context.Context, client *http.Client, cfg ProviderConfig, token string, page int) ([]Donation, bool, error)
	Stream(ctx context.Context, client *http.Client, cfg ProviderConfig, token string, onConnected func(), onDonation func(Donation)) error
}

func DefaultConnectors() map[string]Connector {
	return map[string]Connector{
		ProviderDonationAlerts: &donationAlertsConnector{},
		ProviderDonatePayRU: &donatePayConnector{
			id:            ProviderDonatePayRU,
			label:         "DonatePay.ru",
			defaultAPIURL: providerMetaMap[ProviderDonatePayRU].DefaultAPIURL,
			defaultStream: providerMetaMap[ProviderDonatePayRU].DefaultStream,
		},
		ProviderDonatePayEU: &donatePayConnector{
			id:            ProviderDonatePayEU,
			label:         "DonatePay.eu",
			defaultAPIURL: providerMetaMap[ProviderDonatePayEU].DefaultAPIURL,
			defaultStream: providerMetaMap[ProviderDonatePayEU].DefaultStream,
		},
		ProviderDonateX: &donateXConnector{},
		ProviderFetta:   &fettaConnector{},
	}
}

func resolveURL(override, fallback string) string {
	if s := strings.TrimRight(strings.TrimSpace(override), "/"); s != "" {
		return s
	}
	return strings.TrimRight(fallback, "/")
}

func decodeFlexID(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&n) == nil {
		return n.String()
	}
	return ""
}

func decodeFlexFloat(raw json.RawMessage) float64 {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0
	}
	var f float64
	if json.Unmarshal(raw, &f) == nil {
		return f
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		s = strings.ReplaceAll(strings.TrimSpace(s), ",", ".")
		if parsed, err := strconv.ParseFloat(s, 64); err == nil {
			return parsed
		}
	}
	return 0
}

func normalizeTimestamp(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func doJSONGet(ctx context.Context, client *http.Client, endpoint string, bearerToken string, secretToRedact string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("некорректный адрес API провайдера")
	}
	req.Header.Set("Accept", "application/json")
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New(SanitizeError(err, bearerToken, secretToRedact))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxConnectorBodyBytes))
	if err != nil {
		return nil, errors.New(SanitizeError(err, bearerToken, secretToRedact))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d от провайдера", resp.StatusCode)
	}
	return body, nil
}

// --- DonationAlerts ---

type donationAlertsConnector struct{}

func (c *donationAlertsConnector) ID() string    { return ProviderDonationAlerts }
func (c *donationAlertsConnector) Label() string { return "DonationAlerts" }

type daDonationPayload struct {
	ID        json.RawMessage `json:"id"`
	Username  string          `json:"username"`
	Name      string          `json:"name"`
	Amount    json.RawMessage `json:"amount"`
	Currency  string          `json:"currency"`
	Message   string          `json:"message"`
	CreatedAt string          `json:"created_at"`
}

func parseDonationAlertsItem(raw json.RawMessage) (Donation, bool) {
	var p daDonationPayload
	if json.Unmarshal(raw, &p) != nil {
		return Donation{}, false
	}
	extID := decodeFlexID(p.ID)
	if extID == "" {
		return Donation{}, false
	}
	name := strings.TrimSpace(p.Username)
	if name == "" {
		name = strings.TrimSpace(p.Name)
	}
	return Donation{
		Provider:   ProviderDonationAlerts,
		ExternalID: extID,
		DonorName:  name,
		Amount:     decodeFlexFloat(p.Amount),
		Currency:   NormalizeCurrency(p.Currency),
		Message:    p.Message,
		CreatedAt:  normalizeTimestamp(p.CreatedAt),
		RawJSON:    string(raw),
	}, true
}

func (c *donationAlertsConnector) FetchRecent(ctx context.Context, client *http.Client, cfg ProviderConfig, token string, page int) ([]Donation, bool, error) {
	if token == "" {
		return nil, false, errors.New("не задан токен DonationAlerts")
	}
	if page <= 0 {
		page = 1
	}
	base := resolveURL(cfg.APIBaseURL, providerMetaMap[ProviderDonationAlerts].DefaultAPIURL)
	endpoint := fmt.Sprintf("%s/api/v1/alerts/donations?page=%d", base, page)
	body, err := doJSONGet(ctx, client, endpoint, token, token)
	if err != nil {
		return nil, false, err
	}
	var resp struct {
		Data []json.RawMessage `json:"data"`
		Meta struct {
			CurrentPage int `json:"current_page"`
			LastPage    int `json:"last_page"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, false, errors.New("ошибка разбора ответа DonationAlerts")
	}
	out := make([]Donation, 0, len(resp.Data))
	for _, raw := range resp.Data {
		if d, ok := parseDonationAlertsItem(raw); ok {
			out = append(out, d)
		}
	}
	hasMore := resp.Meta.LastPage > 0 && resp.Meta.CurrentPage < resp.Meta.LastPage
	return out, hasMore, nil
}

func (c *donationAlertsConnector) Stream(ctx context.Context, client *http.Client, cfg ProviderConfig, token string, onConnected func(), onDonation func(Donation)) error {
	if token == "" {
		return errors.New("не задан токен DonationAlerts")
	}
	wsURL := resolveURL(cfg.StreamURL, providerMetaMap[ProviderDonationAlerts].DefaultStream)
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return errors.New(SanitizeError(err, token))
	}
	defer conn.Close(websocket.StatusNormalClosure, "shutdown")
	conn.SetReadLimit(maxStreamFrameBytes)

	authFrame, _ := json.Marshal(map[string]any{
		"params": map[string]string{"token": token},
		"id":     1,
	})
	if err := conn.Write(ctx, websocket.MessageText, authFrame); err != nil {
		return errors.New(SanitizeError(err, token))
	}
	if onConnected != nil {
		onConnected()
	}

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return errors.New(SanitizeError(err, token))
		}
		if d, ok := extractCentrifugoDonation(data, parseDonationAlertsItem); ok {
			if onDonation != nil {
				onDonation(d)
			}
		}
	}
}

func extractCentrifugoDonation(frame []byte, parse func(json.RawMessage) (Donation, bool)) (Donation, bool) {
	var env struct {
		Result struct {
			Data struct {
				Data json.RawMessage `json:"data"`
			} `json:"data"`
		} `json:"result"`
		Push struct {
			Pub struct {
				Data json.RawMessage `json:"data"`
			} `json:"pub"`
		} `json:"push"`
	}
	if json.Unmarshal(frame, &env) != nil {
		return Donation{}, false
	}
	if len(env.Result.Data.Data) > 0 {
		if d, ok := parse(env.Result.Data.Data); ok {
			return d, true
		}
	}
	if len(env.Push.Pub.Data) > 0 {
		if d, ok := parse(env.Push.Pub.Data); ok {
			return d, true
		}
	}
	return Donation{}, false
}

// --- DonatePay (.ru / .eu) ---

type donatePayConnector struct {
	id            string
	label         string
	defaultAPIURL string
	defaultStream string
}

func (c *donatePayConnector) ID() string    { return c.id }
func (c *donatePayConnector) Label() string { return c.label }

type dpDonationPayload struct {
	ID        json.RawMessage `json:"id"`
	Name      string          `json:"name"`
	Username  string          `json:"username"`
	Sum       json.RawMessage `json:"sum"`
	Amount    json.RawMessage `json:"amount"`
	Currency  string          `json:"currency"`
	Comment   string          `json:"comment"`
	Message   string          `json:"message"`
	CreatedAt string          `json:"created_at"`
	Vars      struct {
		Name    string          `json:"name"`
		Sum     json.RawMessage `json:"sum"`
		Comment string          `json:"comment"`
		Cur     string          `json:"currency"`
	} `json:"vars"`
}

func (c *donatePayConnector) parseItem(raw json.RawMessage) (Donation, bool) {
	var p dpDonationPayload
	if json.Unmarshal(raw, &p) != nil {
		return Donation{}, false
	}
	extID := decodeFlexID(p.ID)
	if extID == "" {
		return Donation{}, false
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = strings.TrimSpace(p.Username)
	}
	if name == "" {
		name = strings.TrimSpace(p.Vars.Name)
	}
	amount := decodeFlexFloat(p.Sum)
	if amount == 0 {
		amount = decodeFlexFloat(p.Amount)
	}
	if amount == 0 {
		amount = decodeFlexFloat(p.Vars.Sum)
	}
	msg := p.Comment
	if msg == "" {
		msg = p.Message
	}
	if msg == "" {
		msg = p.Vars.Comment
	}
	cur := p.Currency
	if cur == "" {
		cur = p.Vars.Cur
	}
	return Donation{
		Provider:   c.id,
		ExternalID: extID,
		DonorName:  name,
		Amount:     amount,
		Currency:   NormalizeCurrency(cur),
		Message:    msg,
		CreatedAt:  normalizeTimestamp(p.CreatedAt),
		RawJSON:    string(raw),
	}, true
}

func (c *donatePayConnector) FetchRecent(ctx context.Context, client *http.Client, cfg ProviderConfig, token string, page int) ([]Donation, bool, error) {
	if token == "" {
		return nil, false, fmt.Errorf("не задан токен %s", c.label)
	}
	if page <= 0 {
		page = 1
	}
	base := resolveURL(cfg.APIBaseURL, c.defaultAPIURL)
	endpoint := fmt.Sprintf(
		"%s/api/v1/transactions?access_token=%s&type=donation&status=success&limit=25&page=%d",
		base, url.QueryEscape(token), page,
	)
	body, err := doJSONGet(ctx, client, endpoint, "", token)
	if err != nil {
		return nil, false, err
	}
	var resp struct {
		Status string            `json:"status"`
		Data   []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, false, fmt.Errorf("ошибка разбора ответа %s", c.label)
	}
	out := make([]Donation, 0, len(resp.Data))
	for _, raw := range resp.Data {
		if d, ok := c.parseItem(raw); ok {
			out = append(out, d)
		}
	}
	return out, len(resp.Data) >= 25, nil
}

func (c *donatePayConnector) fetchSocketToken(ctx context.Context, client *http.Client, baseURL, token string) (string, error) {
	payload, _ := json.Marshal(map[string]string{"access_token": token})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v2/socket/token", bytes.NewReader(payload))
	if err != nil {
		return "", errors.New("некорректный адрес API DonatePay")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New(SanitizeError(err, token))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return "", errors.New(SanitizeError(err, token))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d при получении socket-токена %s", resp.StatusCode, c.label)
	}
	var parsed struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(body, &parsed) != nil || strings.TrimSpace(parsed.Token) == "" {
		return "", fmt.Errorf("пустой socket-токен %s", c.label)
	}
	return strings.TrimSpace(parsed.Token), nil
}

func (c *donatePayConnector) Stream(ctx context.Context, client *http.Client, cfg ProviderConfig, token string, onConnected func(), onDonation func(Donation)) error {
	if token == "" {
		return fmt.Errorf("не задан токен %s", c.label)
	}
	base := resolveURL(cfg.APIBaseURL, c.defaultAPIURL)
	socketToken, err := c.fetchSocketToken(ctx, client, base, token)
	if err != nil {
		return err
	}
	wsURL := resolveURL(cfg.StreamURL, c.defaultStream)
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return errors.New(SanitizeError(err, token, socketToken))
	}
	defer conn.Close(websocket.StatusNormalClosure, "shutdown")
	conn.SetReadLimit(maxStreamFrameBytes)

	authFrame, _ := json.Marshal(map[string]any{
		"params": map[string]string{"token": socketToken},
		"id":     1,
	})
	if err := conn.Write(ctx, websocket.MessageText, authFrame); err != nil {
		return errors.New(SanitizeError(err, token, socketToken))
	}
	if onConnected != nil {
		onConnected()
	}

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return errors.New(SanitizeError(err, token, socketToken))
		}
		if d, ok := extractCentrifugoDonation(data, c.parseItem); ok {
			if onDonation != nil {
				onDonation(d)
			}
		}
	}
}

// --- DonateX ---

type donateXConnector struct{}

func (c *donateXConnector) ID() string    { return ProviderDonateX }
func (c *donateXConnector) Label() string { return "DonateX" }

type giftDonationPayload struct {
	ID           json.RawMessage `json:"id"`
	DonorName    string          `json:"donorName"`
	Username     string          `json:"username"`
	Name         string          `json:"name"`
	Amount       json.RawMessage `json:"amount"`
	Currency     string          `json:"currency"`
	Message      string          `json:"message"`
	IsGift       bool            `json:"isGift"`
	IsGiftSnake  bool            `json:"is_gift"`
	GiftName     string          `json:"giftName"`
	GiftImageURL string          `json:"giftImageUrl"`
	GiftPrice    json.RawMessage `json:"giftPrice"`
	Gift         *struct {
		Name     string          `json:"name"`
		ImageURL string          `json:"imageUrl"`
		Image    string          `json:"image_url"`
		Price    json.RawMessage `json:"price"`
	} `json:"gift"`
	CreatedAt string `json:"createdAt"`
	Created   string `json:"created_at"`
}

func parseGiftDonation(provider string, raw json.RawMessage) (Donation, bool) {
	var p giftDonationPayload
	if json.Unmarshal(raw, &p) != nil {
		return Donation{}, false
	}
	extID := decodeFlexID(p.ID)
	if extID == "" {
		return Donation{}, false
	}
	donor := strings.TrimSpace(p.DonorName)
	if donor == "" {
		donor = strings.TrimSpace(p.Username)
	}
	if donor == "" {
		donor = strings.TrimSpace(p.Name)
	}
	isGift := p.IsGift || p.IsGiftSnake || p.Gift != nil
	giftName := strings.TrimSpace(p.GiftName)
	giftImg := strings.TrimSpace(p.GiftImageURL)
	giftPrice := decodeFlexFloat(p.GiftPrice)
	if p.Gift != nil {
		if giftName == "" {
			giftName = strings.TrimSpace(p.Gift.Name)
		}
		if giftImg == "" {
			giftImg = strings.TrimSpace(p.Gift.ImageURL)
		}
		if giftImg == "" {
			giftImg = strings.TrimSpace(p.Gift.Image)
		}
		if giftPrice == 0 {
			giftPrice = decodeFlexFloat(p.Gift.Price)
		}
	}
	amount := decodeFlexFloat(p.Amount)
	if amount == 0 && isGift && giftPrice > 0 {
		amount = giftPrice
	}
	ts := normalizeTimestamp(p.CreatedAt)
	if ts == "" {
		ts = normalizeTimestamp(p.Created)
	}
	return Donation{
		Provider:     provider,
		ExternalID:   extID,
		DonorName:    donor,
		Amount:       amount,
		Currency:     NormalizeCurrency(p.Currency),
		Message:      p.Message,
		IsGift:       isGift,
		GiftName:     giftName,
		GiftImageURL: ValidateGiftImageURL(giftImg),
		GiftPrice:    giftPrice,
		CreatedAt:    ts,
		RawJSON:      string(raw),
	}, true
}

func (c *donateXConnector) FetchRecent(ctx context.Context, client *http.Client, cfg ProviderConfig, token string, page int) ([]Donation, bool, error) {
	if token == "" {
		return nil, false, errors.New("не задан токен DonateX")
	}
	if page <= 0 {
		page = 1
	}
	base := resolveURL(cfg.APIBaseURL, providerMetaMap[ProviderDonateX].DefaultAPIURL)
	endpoint := fmt.Sprintf("%s/api/public/v1/donations?page=%d&limit=25", base, page)
	body, err := doJSONGet(ctx, client, endpoint, token, token)
	if err != nil {
		return nil, false, err
	}
	var resp struct {
		Data    []json.RawMessage `json:"data"`
		Items   []json.RawMessage `json:"items"`
		HasMore bool              `json:"hasMore"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, false, errors.New("ошибка разбора ответа DonateX")
	}
	items := resp.Data
	if len(items) == 0 {
		items = resp.Items
	}
	out := make([]Donation, 0, len(items))
	for _, raw := range items {
		if d, ok := parseGiftDonation(ProviderDonateX, raw); ok {
			out = append(out, d)
		}
	}
	return out, resp.HasMore || len(items) >= 25, nil
}

func (c *donateXConnector) Stream(ctx context.Context, client *http.Client, cfg ProviderConfig, token string, onConnected func(), onDonation func(Donation)) error {
	if token == "" {
		return errors.New("не задан токен DonateX")
	}
	wsURL := resolveURL(cfg.StreamURL, providerMetaMap[ProviderDonateX].DefaultStream)
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: client,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		return errors.New(SanitizeError(err, token))
	}
	defer conn.Close(websocket.StatusNormalClosure, "shutdown")
	conn.SetReadLimit(maxStreamFrameBytes)

	if onConnected != nil {
		onConnected()
	}
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return errors.New(SanitizeError(err, token))
		}
		if d, ok := parseGiftDonation(ProviderDonateX, data); ok {
			if onDonation != nil {
				onDonation(d)
			}
			continue
		}
		var env struct {
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal(data, &env) == nil && len(env.Data) > 0 {
			if d, ok := parseGiftDonation(ProviderDonateX, env.Data); ok && onDonation != nil {
				onDonation(d)
			}
		}
	}
}

// --- Fetta ---

type fettaConnector struct{}

func (c *fettaConnector) ID() string    { return ProviderFetta }
func (c *fettaConnector) Label() string { return "Fetta" }

func (c *fettaConnector) FetchRecent(ctx context.Context, client *http.Client, cfg ProviderConfig, token string, page int) ([]Donation, bool, error) {
	if token == "" {
		return nil, false, errors.New("не задан токен Fetta")
	}
	if page <= 0 {
		page = 1
	}
	base := resolveURL(cfg.APIBaseURL, providerMetaMap[ProviderFetta].DefaultAPIURL)
	endpoint := fmt.Sprintf("%s/api/v1/donations?page=%d&limit=25", base, page)
	body, err := doJSONGet(ctx, client, endpoint, token, token)
	if err != nil {
		return nil, false, err
	}
	var resp struct {
		Data    []json.RawMessage `json:"data"`
		Items   []json.RawMessage `json:"items"`
		HasMore bool              `json:"hasMore"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, false, errors.New("ошибка разбора ответа Fetta")
	}
	items := resp.Data
	if len(items) == 0 {
		items = resp.Items
	}
	out := make([]Donation, 0, len(items))
	for _, raw := range items {
		if d, ok := parseGiftDonation(ProviderFetta, raw); ok {
			out = append(out, d)
		}
	}
	return out, resp.HasMore || len(items) >= 25, nil
}

func (c *fettaConnector) Stream(ctx context.Context, client *http.Client, cfg ProviderConfig, token string, onConnected func(), onDonation func(Donation)) error {
	if token == "" {
		return errors.New("не задан токен Fetta")
	}
	streamURL := cfg.StreamURL
	if strings.TrimSpace(streamURL) == "" {
		if cfg.APIBaseURL != "" {
			streamURL = resolveURL(cfg.APIBaseURL, "") + "/api/v1/donations/stream"
		} else {
			streamURL = providerMetaMap[ProviderFetta].DefaultStream
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
	if err != nil {
		return errors.New("некорректный адрес потока Fetta")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New(SanitizeError(err, token))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d от потока Fetta", resp.StatusCode)
	}
	if onConnected != nil {
		onConnected()
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 16*1024), maxStreamFrameBytes)
	var dataLines []string
	flush := func() {
		if len(dataLines) == 0 {
			return
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		if d, ok := parseGiftDonation(ProviderFetta, []byte(payload)); ok && onDonation != nil {
			onDonation(d)
		}
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "data:") {
			val := strings.TrimPrefix(line, "data:")
			val = strings.TrimPrefix(val, " ")
			dataLines = append(dataLines, val)
		}
	}
	flush()
	if err := scanner.Err(); err != nil {
		return errors.New(SanitizeError(err, token))
	}
	return io.EOF
}
