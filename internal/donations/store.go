package donations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

const baseCurrencyKey = "donations.base_currency"

type providerDiskConfig struct {
	APIBaseURL string `json:"apiBaseUrl,omitempty"`
	StreamURL  string `json:"streamUrl,omitempty"`
}

type Store struct {
	db                *sql.DB
	now               func() time.Time
	allowInsecureURLs bool

	mu         sync.Mutex
	memSecrets map[string]string
}

func NewStore(db *sql.DB, now func() time.Time, allowInsecureURLs bool) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{
		db:                db,
		now:               now,
		allowInsecureURLs: allowInsecureURLs,
		memSecrets:        make(map[string]string),
	}
}

func (s *Store) GetBaseCurrency(ctx context.Context) (string, error) {
	if s.db == nil {
		return DefaultBaseCurrency, nil
	}
	val, err := storage.Get(ctx, s.db, baseCurrencyKey)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultBaseCurrency, nil
	}
	if err != nil {
		return DefaultBaseCurrency, err
	}
	val = NormalizeCurrency(val)
	if !IsSupportedCurrency(val) {
		return DefaultBaseCurrency, nil
	}
	return val, nil
}

func (s *Store) SetBaseCurrency(ctx context.Context, code string) (string, error) {
	norm := strings.ToUpper(strings.TrimSpace(code))
	if !IsSupportedCurrency(norm) {
		return "", ErrInvalidInput
	}
	if s.db != nil {
		if err := storage.Set(ctx, s.db, baseCurrencyKey, norm); err != nil {
			return "", err
		}
	}
	return norm, nil
}

func (s *Store) ListProviders(ctx context.Context) ([]ProviderConfig, error) {
	out := make([]ProviderConfig, 0, len(AllProviders))
	for _, id := range AllProviders {
		cfg, err := s.GetProvider(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, cfg)
	}
	return out, nil
}

func (s *Store) GetProvider(ctx context.Context, id string) (ProviderConfig, error) {
	meta, ok := providerMetaMap[id]
	if !ok {
		return ProviderConfig{}, ErrUnknownProvider
	}
	cfg := ProviderConfig{
		Provider:           meta.ID,
		Label:              meta.Label,
		SecretStorageReady: storage.SecretStorageAvailable(),
	}
	if s.db == nil {
		s.mu.Lock()
		cfg.TokenConfigured = s.memSecrets[id] != ""
		s.mu.Unlock()
		return cfg, nil
	}
	var (
		enabled      int
		configJSON   string
		secretSealed string
		lastCursor   string
		updatedAt    string
	)
	err := s.db.QueryRowContext(
		ctx,
		`SELECT enabled, config_json, secret_sealed, last_cursor, updated_at FROM donation_providers WHERE provider = ?`,
		id,
	).Scan(&enabled, &configJSON, &secretSealed, &lastCursor, &updatedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ProviderConfig{}, err
	}
	if err == nil {
		cfg.Enabled = enabled != 0
		cfg.LastCursor = lastCursor
		cfg.UpdatedAt = updatedAt
		if configJSON != "" {
			var disk providerDiskConfig
			if json.Unmarshal([]byte(configJSON), &disk) == nil {
				cfg.APIBaseURL = disk.APIBaseURL
				cfg.StreamURL = disk.StreamURL
			}
		}
	}
	s.mu.Lock()
	memSet := s.memSecrets[id] != ""
	s.mu.Unlock()
	cfg.TokenConfigured = secretSealed != "" || memSet
	return cfg, nil
}

func (s *Store) SaveProvider(ctx context.Context, req ProviderUpdateRequest) (ProviderConfig, error) {
	if !IsSupportedProvider(req.Provider) {
		return ProviderConfig{}, ErrUnknownProvider
	}
	current, err := s.GetProvider(ctx, req.Provider)
	if err != nil {
		return ProviderConfig{}, err
	}
	if req.Enabled != nil {
		current.Enabled = *req.Enabled
	}
	if req.APIBaseURL != nil {
		apiURL, err := ValidateCustomURL(*req.APIBaseURL, []string{"https"}, s.allowInsecureURLs)
		if err != nil {
			return ProviderConfig{}, err
		}
		current.APIBaseURL = apiURL
	}
	if req.StreamURL != nil {
		schemes := []string{"wss", "https"}
		if req.Provider == ProviderFetta {
			schemes = []string{"https"}
		} else {
			schemes = []string{"wss"}
		}
		streamURL, err := ValidateCustomURL(*req.StreamURL, schemes, s.allowInsecureURLs)
		if err != nil {
			return ProviderConfig{}, err
		}
		current.StreamURL = streamURL
	}

	var (
		hasExistingSealed bool
		existingSealed    string
	)
	if s.db != nil {
		err := s.db.QueryRowContext(ctx, `SELECT secret_sealed FROM donation_providers WHERE provider = ?`, req.Provider).Scan(&existingSealed)
		if err == nil {
			hasExistingSealed = true
		} else if !errors.Is(err, sql.ErrNoRows) {
			return ProviderConfig{}, err
		}
	}
	_ = hasExistingSealed

	newSealed := existingSealed
	var updateMem bool
	var newMemToken string

	switch {
	case req.ClearToken:
		newSealed = ""
		updateMem = true
		newMemToken = ""
	case req.Token != nil:
		tok := strings.TrimSpace(*req.Token)
		if tok != "" {
			if storage.SecretStorageAvailable() {
				sealed, err := storage.SealSecret(tok)
				if err != nil {
					return ProviderConfig{}, err
				}
				newSealed = sealed
				updateMem = true
				newMemToken = ""
			} else {
				// Never write plaintext secrets outside Windows DPAPI.
				newSealed = ""
				updateMem = true
				newMemToken = tok
			}
		}
	}

	diskJSON, err := json.Marshal(providerDiskConfig{
		APIBaseURL: current.APIBaseURL,
		StreamURL:  current.StreamURL,
	})
	if err != nil {
		return ProviderConfig{}, err
	}
	updatedAt := s.now().UTC().Format(time.RFC3339)
	enabledInt := 0
	if current.Enabled {
		enabledInt = 1
	}

	if s.db != nil {
		_, err = s.db.ExecContext(
			ctx,
			`INSERT INTO donation_providers (provider, enabled, config_json, secret_sealed, last_cursor, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?)
			 ON CONFLICT(provider) DO UPDATE SET
			   enabled = excluded.enabled,
			   config_json = excluded.config_json,
			   secret_sealed = excluded.secret_sealed,
			   updated_at = excluded.updated_at`,
			req.Provider, enabledInt, string(diskJSON), newSealed, current.LastCursor, updatedAt,
		)
		if err != nil {
			return ProviderConfig{}, err
		}
	}

	if updateMem {
		s.mu.Lock()
		if newMemToken == "" {
			delete(s.memSecrets, req.Provider)
		} else {
			s.memSecrets[req.Provider] = newMemToken
		}
		s.mu.Unlock()
	}

	return s.GetProvider(ctx, req.Provider)
}

func (s *Store) ProviderToken(ctx context.Context, id string) string {
	s.mu.Lock()
	if tok := s.memSecrets[id]; tok != "" {
		s.mu.Unlock()
		return tok
	}
	s.mu.Unlock()
	if s.db == nil || !storage.SecretStorageAvailable() {
		return ""
	}
	var sealed string
	if err := s.db.QueryRowContext(ctx, `SELECT secret_sealed FROM donation_providers WHERE provider = ?`, id).Scan(&sealed); err != nil || sealed == "" {
		return ""
	}
	tok, err := storage.UnsealSecret(sealed)
	if err != nil {
		return ""
	}
	return tok
}

func (s *Store) UpdateCursor(ctx context.Context, id, cursor string) error {
	if s.db == nil || !IsSupportedProvider(id) {
		return nil
	}
	updatedAt := s.now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(
		ctx,
		`UPDATE donation_providers SET last_cursor = ?, updated_at = ? WHERE provider = ?`,
		clampRunes(cursor, maxExternalIDRunes), updatedAt, id,
	)
	return err
}

func (s *Store) InsertDonation(ctx context.Context, d Donation) (Donation, bool, error) {
	if d.ID == "" {
		d.ID = randomID("don")
	}
	d.Provider = clampRunes(d.Provider, 40)
	d.ExternalID = clampRunes(d.ExternalID, maxExternalIDRunes)
	if d.ExternalID == "" {
		d.ExternalID = d.ID
	}
	d.DonorName = clampRunes(d.DonorName, maxDonorNameRunes)
	if d.DonorName == "" {
		d.DonorName = "Аноним"
	}
	d.Amount = round2(d.Amount)
	d.Currency = NormalizeCurrency(d.Currency)
	if d.AmountBase == 0 && d.Amount != 0 {
		base, _ := s.GetBaseCurrency(ctx)
		d.AmountBase = ConvertToBase(d.Amount, d.Currency, base)
	} else {
		d.AmountBase = round2(d.AmountBase)
	}
	d.Message = clampRunes(d.Message, maxMessageRunes)
	d.GiftName = clampRunes(d.GiftName, maxGiftNameRunes)
	d.GiftImageURL = ValidateGiftImageURL(d.GiftImageURL)
	d.GiftPrice = round2(d.GiftPrice)
	if d.CreatedAt == "" {
		d.CreatedAt = s.now().UTC().Format(time.RFC3339)
	}
	if s.db == nil {
		return d, true, nil
	}
	isGift := 0
	if d.IsGift {
		isGift = 1
	}
	isTest := 0
	if d.IsTest {
		isTest = 1
	}
	excluded := 0
	if d.Excluded {
		excluded = 1
	}
	res, err := s.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO donations (
			id, provider, external_id, donor_name, amount, currency, amount_base,
			message, is_gift, gift_name, gift_image_url, gift_price,
			is_test, excluded, created_at, raw_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.Provider, d.ExternalID, d.DonorName, d.Amount, d.Currency, d.AmountBase,
		d.Message, isGift, d.GiftName, d.GiftImageURL, d.GiftPrice,
		isTest, excluded, d.CreatedAt, d.RawJSON,
	)
	if err != nil {
		return d, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return d, false, err
	}
	return d, affected == 1, nil
}

func (s *Store) InsertChannelEvent(ctx context.Context, ev ChannelEventRecord) (ChannelEventRecord, bool, error) {
	if ev.ID == "" {
		ev.ID = randomID("evt")
	}
	ev.Provider = clampRunes(ev.Provider, 40)
	ev.ExternalID = clampRunes(ev.ExternalID, maxExternalIDRunes)
	if ev.ExternalID == "" {
		ev.ExternalID = ev.ID
	}
	ev.EventType = clampRunes(ev.EventType, 40)
	ev.UserLogin = clampRunes(ev.UserLogin, 80)
	ev.UserName = clampRunes(ev.UserName, maxDonorNameRunes)
	ev.Amount = clampRunes(ev.Amount, 40)
	ev.Currency = clampRunes(ev.Currency, 12)
	ev.Title = clampRunes(ev.Title, maxTitleRunes)
	ev.Message = clampRunes(ev.Message, maxMessageRunes)
	if ev.CreatedAt == "" {
		ev.CreatedAt = s.now().UTC().Format(time.RFC3339)
	}
	if s.db == nil {
		return ev, true, nil
	}
	isTest := 0
	if ev.IsTest {
		isTest = 1
	}
	res, err := s.db.ExecContext(
		ctx,
		`INSERT OR IGNORE INTO channel_events (
			id, provider, external_id, event_type, user_login, user_name,
			amount, currency, months, viewers, title, message, payload_json, is_test, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.Provider, ev.ExternalID, ev.EventType, ev.UserLogin, ev.UserName,
		ev.Amount, ev.Currency, ev.Months, ev.Viewers, ev.Title, ev.Message, ev.PayloadJSON, isTest, ev.CreatedAt,
	)
	if err != nil {
		return ev, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return ev, false, err
	}
	return ev, affected == 1, nil
}

func (s *Store) RecentDonations(ctx context.Context, limit int) ([]Donation, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	if s.db == nil {
		return []Donation{}, nil
	}
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, provider, external_id, donor_name, amount, currency, amount_base,
		        message, is_gift, gift_name, gift_image_url, gift_price,
		        is_test, excluded, created_at
		 FROM donations
		 ORDER BY created_at DESC, rowid DESC
		 LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Donation, 0)
	for rows.Next() {
		var (
			d        Donation
			isGift   int
			isTest   int
			excluded int
		)
		if err := rows.Scan(
			&d.ID, &d.Provider, &d.ExternalID, &d.DonorName, &d.Amount, &d.Currency, &d.AmountBase,
			&d.Message, &isGift, &d.GiftName, &d.GiftImageURL, &d.GiftPrice,
			&isTest, &excluded, &d.CreatedAt,
		); err != nil {
			return nil, err
		}
		d.IsGift = isGift != 0
		d.IsTest = isTest != 0
		d.Excluded = excluded != 0
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) RecentChannelEvents(ctx context.Context, limit int) ([]ChannelEventRecord, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	if s.db == nil {
		return []ChannelEventRecord{}, nil
	}
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, provider, external_id, event_type, user_login, user_name,
		        amount, currency, months, viewers, title, message, is_test, created_at
		 FROM channel_events
		 ORDER BY created_at DESC, rowid DESC
		 LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ChannelEventRecord, 0)
	for rows.Next() {
		var (
			ev     ChannelEventRecord
			isTest int
		)
		if err := rows.Scan(
			&ev.ID, &ev.Provider, &ev.ExternalID, &ev.EventType, &ev.UserLogin, &ev.UserName,
			&ev.Amount, &ev.Currency, &ev.Months, &ev.Viewers, &ev.Title, &ev.Message, &isTest, &ev.CreatedAt,
		); err != nil {
			return nil, err
		}
		ev.IsTest = isTest != 0
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) Counts(ctx context.Context) (int, int, error) {
	if s.db == nil {
		return 0, 0, nil
	}
	var dc, ec int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM donations`).Scan(&dc); err != nil {
		return 0, 0, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM channel_events`).Scan(&ec); err != nil {
		return 0, 0, err
	}
	return dc, ec, nil
}
