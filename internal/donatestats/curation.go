package donatestats

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

var (
	ErrInvalidInput = errors.New("invalid input")
	ErrNotFound     = errors.New("not found")
)

const (
	baseCurrencyKey      = "donations.base_currency"
	maxDonorNameRunes    = 120
	maxMessageRunes      = 1000
	maxGiftNameRunes     = 160
	maxNoteRunes         = 200
	maxStreamTitleRunes  = 120
	maxManualAmountValue = 1_000_000_000.0
)

type DonorAlias struct {
	Alias     string `json:"alias"`
	Canonical string `json:"canonical"`
	CreatedAt string `json:"createdAt"`
}

type AliasRequest struct {
	Alias     string   `json:"alias,omitempty"`
	Aliases   []string `json:"aliases,omitempty"`
	Canonical string   `json:"canonical"`
}

type DonorFlag struct {
	DonorName string `json:"donorName"`
	Hidden    bool   `json:"hidden"`
	Note      string `json:"note"`
	UpdatedAt string `json:"updatedAt"`
}

type DonorFlagRequest struct {
	DonorName string `json:"donorName"`
	Hidden    bool   `json:"hidden"`
	Note      string `json:"note,omitempty"`
}

type ManualDonationRequest struct {
	DonorName string  `json:"donorName"`
	Amount    float64 `json:"amount"`
	Currency  string  `json:"currency"`
	Message   string  `json:"message,omitempty"`
	IsGift    bool    `json:"isGift,omitempty"`
	GiftName  string  `json:"giftName,omitempty"`
	CreatedAt string  `json:"createdAt,omitempty"`
}

type PatchDonationRequest struct {
	Excluded  *bool   `json:"excluded,omitempty"`
	DonorName *string `json:"donorName,omitempty"`
	Message   *string `json:"message,omitempty"`
}

type ManualStream struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	StartedAt string `json:"startedAt"`
	EndedAt   string `json:"endedAt,omitempty"`
	Active    bool   `json:"active"`
}

type StreamMarkerRequest struct {
	Title string `json:"title,omitempty"`
}

type StreamsResponse struct {
	Active         *ManualStream  `json:"active,omitempty"`
	Streams        []ManualStream `json:"streams"`
	EffectiveStart string         `json:"effectiveStart,omitempty"`
	EffectiveEnd   string         `json:"effectiveEnd,omitempty"`
}

func (s *Store) GetBaseCurrency(ctx context.Context) string {
	if s.db == nil {
		return donations.DefaultBaseCurrency
	}
	val, err := storage.Get(ctx, s.db, baseCurrencyKey)
	if errors.Is(err, sql.ErrNoRows) || err != nil {
		return donations.DefaultBaseCurrency
	}
	norm := donations.NormalizeCurrency(val)
	if !donations.IsSupportedCurrency(norm) {
		return donations.DefaultBaseCurrency
	}
	return norm
}

func (s *Store) ListAliases(ctx context.Context) ([]DonorAlias, error) {
	if s.db == nil {
		return []DonorAlias{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT alias_name, canonical_name, created_at
		FROM donor_aliases
		ORDER BY LOWER(canonical_name) ASC, LOWER(alias_name) ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DonorAlias, 0)
	for rows.Next() {
		var a DonorAlias
		if err := rows.Scan(&a.Alias, &a.Canonical, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) UpsertAliases(ctx context.Context, aliases []string, canonical string) ([]DonorAlias, error) {
	canon := clampRunes(canonical, maxDonorNameRunes)
	if canon == "" || hasControlChar(canon) {
		return nil, fmt.Errorf("%w: canonical name is required", ErrInvalidInput)
	}
	canonKey := strings.ToLower(canon)

	cleaned := make([]string, 0, len(aliases))
	seen := make(map[string]bool)
	for _, raw := range aliases {
		a := strings.ToLower(clampRunes(raw, maxDonorNameRunes))
		if a == "" || hasControlChar(a) || a == canonKey || seen[a] {
			continue
		}
		seen[a] = true
		cleaned = append(cleaned, a)
	}
	if len(cleaned) == 0 {
		return nil, fmt.Errorf("%w: at least one distinct alias is required", ErrInvalidInput)
	}
	if s.db == nil {
		return []DonorAlias{}, nil
	}

	now := s.now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()

	// Prevent direct/short cycles by checking existing alias mappings.
	existing := make(map[string]string)
	rows, err := s.db.QueryContext(ctx, `SELECT alias_name, canonical_name FROM donor_aliases`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var a, c string
		if rows.Scan(&a, &c) == nil {
			existing[strings.ToLower(strings.TrimSpace(a))] = strings.ToLower(strings.TrimSpace(c))
		}
	}
	rows.Close()
	for _, a := range cleaned {
		existing[a] = canonKey
	}
	for _, a := range cleaned {
		cur := existing[a]
		for hops := 0; hops < 8 && cur != ""; hops++ {
			if cur == a {
				return nil, fmt.Errorf("%w: alias mapping would create a cycle", ErrInvalidInput)
			}
			cur = existing[cur]
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, a := range cleaned {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO donor_aliases (alias_name, canonical_name, created_at)
			VALUES (?, ?, ?)
			ON CONFLICT(alias_name) DO UPDATE SET
				canonical_name = excluded.canonical_name,
				created_at     = excluded.created_at`,
			a, canon, now,
		); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.ListAliases(ctx)
}

func (s *Store) DeleteAlias(ctx context.Context, alias string) error {
	a := strings.ToLower(strings.TrimSpace(alias))
	if a == "" {
		return ErrNotFound
	}
	if s.db == nil {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM donor_aliases WHERE alias_name = ?`, a)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListFlags(ctx context.Context) ([]DonorFlag, error) {
	if s.db == nil {
		return []DonorFlag{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT donor_name, hidden, note, updated_at
		FROM donor_flags
		ORDER BY LOWER(donor_name) ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DonorFlag, 0)
	for rows.Next() {
		var (
			f      DonorFlag
			hidden int
		)
		if err := rows.Scan(&f.DonorName, &hidden, &f.Note, &f.UpdatedAt); err != nil {
			return nil, err
		}
		f.Hidden = hidden != 0
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) SetDonorFlag(ctx context.Context, donorName string, hidden bool, note string) (DonorFlag, error) {
	name := strings.ToLower(clampRunes(donorName, maxDonorNameRunes))
	if name == "" || hasControlChar(name) {
		return DonorFlag{}, fmt.Errorf("%w: donorName is required", ErrInvalidInput)
	}
	cleanNote := clampRunes(note, maxNoteRunes)
	if hasControlChar(cleanNote) {
		return DonorFlag{}, fmt.Errorf("%w: invalid note", ErrInvalidInput)
	}
	now := s.now().UTC().Format(time.RFC3339)
	flag := DonorFlag{
		DonorName: name,
		Hidden:    hidden,
		Note:      cleanNote,
		UpdatedAt: now,
	}
	if s.db == nil {
		return flag, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !hidden && cleanNote == "" {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM donor_flags WHERE donor_name = ?`, name); err != nil {
			return DonorFlag{}, err
		}
		return flag, nil
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO donor_flags (donor_name, hidden, note, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(donor_name) DO UPDATE SET
			hidden     = excluded.hidden,
			note       = excluded.note,
			updated_at = excluded.updated_at`,
		name, boolToInt(hidden), cleanNote, now,
	); err != nil {
		return DonorFlag{}, err
	}
	return flag, nil
}

func (s *Store) InsertManualDonation(ctx context.Context, req ManualDonationRequest) (HistoryItem, error) {
	if math.IsNaN(req.Amount) || math.IsInf(req.Amount, 0) || req.Amount <= 0 || req.Amount > maxManualAmountValue {
		return HistoryItem{}, fmt.Errorf("%w: amount must be positive", ErrInvalidInput)
	}
	curCode := donations.NormalizeCurrency(req.Currency)
	if !donations.IsSupportedCurrency(curCode) {
		return HistoryItem{}, fmt.Errorf("%w: unsupported currency %q", ErrInvalidInput, curCode)
	}
	donor := clampRunes(req.DonorName, maxDonorNameRunes)
	if donor == "" {
		donor = "Аноним"
	}
	if hasControlChar(donor) {
		return HistoryItem{}, fmt.Errorf("%w: invalid donorName", ErrInvalidInput)
	}
	msg := clampRunes(req.Message, maxMessageRunes)
	giftName := clampRunes(req.GiftName, maxGiftNameRunes)

	created := s.now().UTC()
	if ts := strings.TrimSpace(req.CreatedAt); ts != "" {
		parsed := parseTimestamp(ts)
		if parsed.IsZero() {
			return HistoryItem{}, fmt.Errorf("%w: createdAt must be RFC3339", ErrInvalidInput)
		}
		created = parsed
	}
	createdStr := created.UTC().Format(time.RFC3339)
	amount := round2(req.Amount)
	baseCur := s.GetBaseCurrency(ctx)
	amountBase := donations.ConvertToBase(amount, curCode, baseCur)

	id := randomID("man")
	if s.db != nil {
		s.mu.Lock()
		_, err := s.db.ExecContext(ctx, `
			INSERT INTO donations (
				id, provider, external_id, donor_name, amount, currency, amount_base,
				message, is_gift, gift_name, gift_image_url, gift_price,
				is_test, excluded, created_at, raw_json
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 0, 0, 0, ?, '{}')`,
			id, donations.ProviderManual, id, donor, amount, curCode, amountBase,
			msg, boolToInt(req.IsGift), giftName, createdStr,
		)
		s.mu.Unlock()
		if err != nil {
			return HistoryItem{}, err
		}
	}
	canon, _, _, isHidden := ResolveDonor(donor, s.LoadCuration(ctx), "Аноним")
	return HistoryItem{
		ID:              id,
		Provider:        donations.ProviderManual,
		ExternalID:      id,
		DonorName:       donor,
		CanonicalDonor:  canon,
		IsHidden:        isHidden,
		Amount:          amount,
		Currency:        curCode,
		AmountConverted: amountBase,
		FormattedAmount: FormatCurrency(amount, curCode, FormatSymbol),
		Message:         msg,
		IsGift:          req.IsGift,
		GiftName:        giftName,
		Excluded:        false,
		CreatedAt:       createdStr,
	}, nil
}

func (s *Store) PatchDonation(ctx context.Context, id string, req PatchDonationRequest) (HistoryItem, error) {
	id = strings.TrimSpace(id)
	if id == "" || hasControlChar(id) {
		return HistoryItem{}, ErrNotFound
	}
	if s.db == nil {
		return HistoryItem{}, ErrNotFound
	}
	s.mu.Lock()

	var (
		row      HistoryRow
		isGift   int
		excluded int
		tsRaw    string
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT id, provider, external_id, donor_name, amount, currency, amount_base,
		       message, is_gift, gift_name, excluded, created_at
		FROM donations
		WHERE id = ? AND is_test = 0`, id).Scan(
		&row.ID, &row.Provider, &row.ExternalID, &row.DonorName, &row.Amount, &row.Currency, &row.AmountBase,
		&row.Message, &isGift, &row.GiftName, &excluded, &tsRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		return HistoryItem{}, ErrNotFound
	}
	if err != nil {
		s.mu.Unlock()
		return HistoryItem{}, err
	}
	row.IsGift = isGift != 0
	row.Excluded = excluded != 0
	row.CreatedAt = parseTimestamp(tsRaw)

	if req.Excluded != nil {
		row.Excluded = *req.Excluded
	}
	if req.DonorName != nil {
		name := clampRunes(*req.DonorName, maxDonorNameRunes)
		if name == "" || hasControlChar(name) {
			s.mu.Unlock()
			return HistoryItem{}, fmt.Errorf("%w: donorName must not be empty", ErrInvalidInput)
		}
		row.DonorName = name
	}
	if req.Message != nil {
		row.Message = clampRunes(*req.Message, maxMessageRunes)
	}

	if _, err := s.db.ExecContext(ctx, `
		UPDATE donations SET donor_name = ?, message = ?, excluded = ?
		WHERE id = ? AND is_test = 0`,
		row.DonorName, row.Message, boolToInt(row.Excluded), id,
	); err != nil {
		s.mu.Unlock()
		return HistoryItem{}, err
	}
	s.mu.Unlock()

	baseCur := s.GetBaseCurrency(ctx)
	converted := donations.ConvertToBase(row.Amount, row.Currency, baseCur)
	canon, _, _, isHidden := ResolveDonor(row.DonorName, s.LoadCuration(ctx), "Аноним")
	return HistoryItem{
		ID:              row.ID,
		Provider:        row.Provider,
		ExternalID:      row.ExternalID,
		DonorName:       row.DonorName,
		CanonicalDonor:  canon,
		IsHidden:        isHidden,
		Amount:          row.Amount,
		Currency:        row.Currency,
		AmountConverted: converted,
		FormattedAmount: FormatCurrency(row.Amount, row.Currency, FormatSymbol),
		Message:         row.Message,
		IsGift:          row.IsGift,
		GiftName:        row.GiftName,
		Excluded:        row.Excluded,
		CreatedAt:       tsRaw,
	}, nil
}

func (s *Store) ListManualStreams(ctx context.Context, limit int) ([]ManualStream, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if s.db == nil {
		return []ManualStream{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, title, started_at, ended_at
		FROM manual_streams
		ORDER BY started_at DESC, rowid DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ManualStream, 0)
	for rows.Next() {
		var st ManualStream
		if err := rows.Scan(&st.ID, &st.Title, &st.StartedAt, &st.EndedAt); err != nil {
			return nil, err
		}
		st.Active = strings.TrimSpace(st.EndedAt) == ""
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) StartManualStream(ctx context.Context, title string) (ManualStream, error) {
	cleanTitle := clampRunes(title, maxStreamTitleRunes)
	if hasControlChar(cleanTitle) {
		return ManualStream{}, fmt.Errorf("%w: invalid stream title", ErrInvalidInput)
	}
	now := s.now().UTC().Format(time.RFC3339)
	st := ManualStream{
		ID:        randomID("str"),
		Title:     cleanTitle,
		StartedAt: now,
		EndedAt:   "",
		Active:    true,
	}
	if s.db == nil {
		return st, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ManualStream{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE manual_streams SET ended_at = ? WHERE ended_at = ''`, now); err != nil {
		_ = tx.Rollback()
		return ManualStream{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO manual_streams (id, title, started_at, ended_at)
		VALUES (?, ?, ?, '')`,
		st.ID, st.Title, st.StartedAt,
	); err != nil {
		_ = tx.Rollback()
		return ManualStream{}, err
	}
	if err := tx.Commit(); err != nil {
		return ManualStream{}, err
	}
	return st, nil
}

func (s *Store) EndManualStream(ctx context.Context) (ManualStream, bool, error) {
	if s.db == nil {
		return ManualStream{}, false, nil
	}
	now := s.now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	var st ManualStream
	err := s.db.QueryRowContext(ctx, `
		SELECT id, title, started_at, ended_at
		FROM manual_streams
		WHERE ended_at = ''
		ORDER BY started_at DESC, rowid DESC
		LIMIT 1`).Scan(&st.ID, &st.Title, &st.StartedAt, &st.EndedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ManualStream{}, false, nil
	}
	if err != nil {
		return ManualStream{}, false, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE manual_streams SET ended_at = ? WHERE id = ?`, now, st.ID); err != nil {
		return ManualStream{}, false, err
	}
	st.EndedAt = now
	st.Active = false
	return st, true, nil
}

func (s *Store) StreamsSnapshot(ctx context.Context) (StreamsResponse, error) {
	streams, err := s.ListManualStreams(ctx, 20)
	if err != nil {
		return StreamsResponse{}, err
	}
	var active *ManualStream
	for i := range streams {
		if streams[i].Active {
			copySt := streams[i]
			active = &copySt
			break
		}
	}
	start, end := s.StreamBounds(ctx)
	var startStr, endStr string
	if !start.IsZero() {
		startStr = start.UTC().Format(time.RFC3339)
	}
	if !end.IsZero() {
		endStr = end.UTC().Format(time.RFC3339)
	}
	return StreamsResponse{
		Active:         active,
		Streams:        streams,
		EffectiveStart: startStr,
		EffectiveEnd:   endStr,
	}, nil
}
