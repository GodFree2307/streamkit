package donatestats

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

const announcementsKey = "donatestats.announcements"

type Store struct {
	db  *sql.DB
	now func() time.Time
	mu  sync.Mutex
}

func NewStore(db *sql.DB, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{db: db, now: now}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func randomID(prefix string) string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return prefix + "-" + hex.EncodeToString(buf[:])
}

func parseTimestamp(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func (s *Store) EnsureDefault(ctx context.Context) error {
	if s.db == nil {
		return nil
	}
	def := DefaultWidget()
	now := s.now().UTC().Format(time.RFC3339)
	blocksJSON, _ := json.Marshal(def.CarouselBlocks)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO donate_stat_widgets (
			id, name, mode, window_kind, preset, limit_count, title,
			currency, currency_format, timezone, include_gifts,
			show_anonymous, anonymous_label, show_messages, max_name_length,
			reveal_mode, carousel_blocks_json, carousel_interval_sec,
			bg_color, card_color, text_color, accent_color,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		def.ID, def.Name, def.Mode, def.Window, def.Preset, def.Limit, def.Title,
		def.Currency, def.CurrencyFormat, def.Timezone, boolToInt(def.IncludeGifts),
		boolToInt(def.ShowAnonymous), def.AnonymousLabel, boolToInt(def.ShowMessages), def.MaxNameLength,
		def.RevealMode, string(blocksJSON), def.CarouselIntervalSec,
		def.BgColor, def.CardColor, def.TextColor, def.AccentColor,
		now, now,
	)
	return err
}

func scanWidget(scanner interface{ Scan(...any) error }) (Widget, error) {
	var (
		w             Widget
		includeGifts  int
		showAnonymous int
		showMessages  int
		blocksJSON    string
	)
	err := scanner.Scan(
		&w.ID, &w.Name, &w.Mode, &w.Window, &w.Preset, &w.Limit, &w.Title,
		&w.Currency, &w.CurrencyFormat, &w.Timezone, &includeGifts,
		&showAnonymous, &w.AnonymousLabel, &showMessages, &w.MaxNameLength,
		&w.RevealMode, &blocksJSON, &w.CarouselIntervalSec,
		&w.BgColor, &w.CardColor, &w.TextColor, &w.AccentColor,
		&w.CreatedAt, &w.UpdatedAt,
	)
	if err != nil {
		return Widget{}, err
	}
	w.IncludeGifts = includeGifts != 0
	w.ShowAnonymous = showAnonymous != 0
	w.ShowMessages = showMessages != 0
	if blocksJSON != "" {
		_ = json.Unmarshal([]byte(blocksJSON), &w.CarouselBlocks)
	}
	if len(w.CarouselBlocks) == 0 {
		w.CarouselBlocks = append([]string{}, defaultCarouselBlocks...)
	}
	return w, nil
}

const selectWidgetCols = `id, name, mode, window_kind, preset, limit_count, title,
	currency, currency_format, timezone, include_gifts,
	show_anonymous, anonymous_label, show_messages, max_name_length,
	reveal_mode, carousel_blocks_json, carousel_interval_sec,
	bg_color, card_color, text_color, accent_color,
	created_at, updated_at`

func (s *Store) ListWidgets(ctx context.Context) ([]Widget, error) {
	if s.db == nil {
		return []Widget{DefaultWidget()}, nil
	}
	if err := s.EnsureDefault(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+selectWidgetCols+`
		FROM donate_stat_widgets
		ORDER BY CASE WHEN id = ? THEN 0 ELSE 1 END, created_at ASC, id ASC`,
		DefaultWidgetID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Widget, 0)
	for rows.Next() {
		w, err := scanWidget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) GetWidget(ctx context.Context, id string) (Widget, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" || !validWidgetIDRE.MatchString(id) {
		return Widget{}, ErrWidgetNotFound
	}
	if s.db == nil {
		if id == DefaultWidgetID {
			return DefaultWidget(), nil
		}
		return Widget{}, ErrWidgetNotFound
	}
	if id == DefaultWidgetID {
		if err := s.EnsureDefault(ctx); err != nil {
			return Widget{}, err
		}
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+selectWidgetCols+` FROM donate_stat_widgets WHERE id = ?`, id)
	w, err := scanWidget(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Widget{}, ErrWidgetNotFound
	}
	return w, err
}

func (s *Store) CreateWidget(ctx context.Context, input Widget) (Widget, error) {
	w, err := NormalizeWidget(input)
	if err != nil {
		return Widget{}, err
	}
	if w.ID == "" {
		w.ID = randomID("ds")
	}
	now := s.now().UTC().Format(time.RFC3339)
	w.CreatedAt = now
	w.UpdatedAt = now
	if s.db == nil {
		return w, nil
	}
	if err := s.EnsureDefault(ctx); err != nil {
		return Widget{}, err
	}
	blocksJSON, _ := json.Marshal(w.CarouselBlocks)
	s.mu.Lock()
	defer s.mu.Unlock()

	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM donate_stat_widgets`).Scan(&count); err != nil {
		return Widget{}, err
	}
	if count >= MaxWidgets {
		return Widget{}, ErrInvalidWidget
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM donate_stat_widgets WHERE id = ?`, w.ID).Scan(&exists); err != nil {
		return Widget{}, err
	}
	if exists > 0 {
		return Widget{}, ErrWidgetExists
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO donate_stat_widgets (
			id, name, mode, window_kind, preset, limit_count, title,
			currency, currency_format, timezone, include_gifts,
			show_anonymous, anonymous_label, show_messages, max_name_length,
			reveal_mode, carousel_blocks_json, carousel_interval_sec,
			bg_color, card_color, text_color, accent_color,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		w.ID, w.Name, w.Mode, w.Window, w.Preset, w.Limit, w.Title,
		w.Currency, w.CurrencyFormat, w.Timezone, boolToInt(w.IncludeGifts),
		boolToInt(w.ShowAnonymous), w.AnonymousLabel, boolToInt(w.ShowMessages), w.MaxNameLength,
		w.RevealMode, string(blocksJSON), w.CarouselIntervalSec,
		w.BgColor, w.CardColor, w.TextColor, w.AccentColor,
		now, now,
	)
	if err != nil {
		return Widget{}, err
	}
	return w, nil
}

func (s *Store) UpdateWidget(ctx context.Context, id string, input Widget) (Widget, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if !validWidgetIDRE.MatchString(id) {
		return Widget{}, ErrWidgetNotFound
	}
	input.ID = id
	w, err := NormalizeWidget(input)
	if err != nil {
		return Widget{}, err
	}
	if s.db == nil {
		return w, nil
	}
	if id == DefaultWidgetID {
		if err := s.EnsureDefault(ctx); err != nil {
			return Widget{}, err
		}
	}
	now := s.now().UTC().Format(time.RFC3339)
	blocksJSON, _ := json.Marshal(w.CarouselBlocks)
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `
		UPDATE donate_stat_widgets SET
			name = ?, mode = ?, window_kind = ?, preset = ?, limit_count = ?, title = ?,
			currency = ?, currency_format = ?, timezone = ?, include_gifts = ?,
			show_anonymous = ?, anonymous_label = ?, show_messages = ?, max_name_length = ?,
			reveal_mode = ?, carousel_blocks_json = ?, carousel_interval_sec = ?,
			bg_color = ?, card_color = ?, text_color = ?, accent_color = ?,
			updated_at = ?
		WHERE id = ?`,
		w.Name, w.Mode, w.Window, w.Preset, w.Limit, w.Title,
		w.Currency, w.CurrencyFormat, w.Timezone, boolToInt(w.IncludeGifts),
		boolToInt(w.ShowAnonymous), w.AnonymousLabel, boolToInt(w.ShowMessages), w.MaxNameLength,
		w.RevealMode, string(blocksJSON), w.CarouselIntervalSec,
		w.BgColor, w.CardColor, w.TextColor, w.AccentColor,
		now, id,
	)
	if err != nil {
		return Widget{}, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Widget{}, err
	}
	if affected == 0 {
		return Widget{}, ErrWidgetNotFound
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+selectWidgetCols+` FROM donate_stat_widgets WHERE id = ?`, id)
	return scanWidget(row)
}

func (s *Store) DeleteWidget(ctx context.Context, id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == DefaultWidgetID {
		return ErrCannotDeleteDefault
	}
	if !validWidgetIDRE.MatchString(id) {
		return ErrWidgetNotFound
	}
	if s.db == nil {
		return ErrWidgetNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM donate_stat_widgets WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrWidgetNotFound
	}
	return nil
}

func (s *Store) GetAnnouncements(ctx context.Context) (AnnouncementSettings, error) {
	def := DefaultAnnouncementSettings()
	if s.db == nil {
		return def, nil
	}
	raw, err := storage.Get(ctx, s.db, announcementsKey)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	if err != nil {
		return def, err
	}
	var cfg AnnouncementSettings
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return def, nil
	}
	norm, err := NormalizeAnnouncements(cfg)
	if err != nil {
		return def, nil
	}
	return norm, nil
}

func (s *Store) SaveAnnouncements(ctx context.Context, cfg AnnouncementSettings) (AnnouncementSettings, error) {
	norm, err := NormalizeAnnouncements(cfg)
	if err != nil {
		return AnnouncementSettings{}, err
	}
	if s.db == nil {
		return norm, nil
	}
	data, err := json.Marshal(norm)
	if err != nil {
		return AnnouncementSettings{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := storage.Set(ctx, s.db, announcementsKey, string(data)); err != nil {
		return AnnouncementSettings{}, err
	}
	return norm, nil
}

func (s *Store) tableExists(ctx context.Context, name string) bool {
	if s.db == nil {
		return false
	}
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&count)
	return err == nil && count == 1
}

func (s *Store) LoadDonations(ctx context.Context) ([]DonationRow, error) {
	if s.db == nil {
		return []DonationRow{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, donor_name, amount, currency, amount_base, message, is_gift, gift_name, created_at
		FROM donations
		WHERE is_test = 0 AND excluded = 0
		ORDER BY created_at ASC, rowid ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DonationRow, 0)
	for rows.Next() {
		var (
			r         DonationRow
			isGift    int
			createdAt string
		)
		if err := rows.Scan(
			&r.ID, &r.DonorName, &r.Amount, &r.Currency, &r.AmountBase,
			&r.Message, &isGift, &r.GiftName, &createdAt,
		); err != nil {
			return nil, err
		}
		r.IsGift = isGift != 0
		r.Currency = donations.NormalizeCurrency(r.Currency)
		r.CreatedAt = parseTimestamp(createdAt)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) LoadCuration(ctx context.Context) Curation {
	cur := Curation{
		Aliases:      make(map[string]string),
		HiddenDonors: make(map[string]bool),
	}
	if s.db == nil {
		return cur
	}
	if s.tableExists(ctx, "donor_aliases") {
		rows, err := s.db.QueryContext(ctx, `SELECT alias_name, canonical_name FROM donor_aliases`)
		if err == nil {
			for rows.Next() {
				var alias, canonical string
				if rows.Scan(&alias, &canonical) == nil {
					a := strings.ToLower(strings.TrimSpace(alias))
					c := strings.TrimSpace(canonical)
					if a != "" && c != "" {
						cur.Aliases[a] = c
					}
				}
			}
			rows.Close()
		}
	}
	if s.tableExists(ctx, "donor_flags") {
		rows, err := s.db.QueryContext(ctx, `SELECT donor_name FROM donor_flags WHERE hidden = 1`)
		if err == nil {
			for rows.Next() {
				var name string
				if rows.Scan(&name) == nil {
					n := strings.ToLower(strings.TrimSpace(name))
					if n != "" {
						cur.HiddenDonors[n] = true
					}
				}
			}
			rows.Close()
		}
	}
	return cur
}

func (s *Store) StreamBounds(ctx context.Context) (start, end time.Time) {
	if s.db == nil {
		return time.Time{}, time.Time{}
	}
	var onlineRaw string
	err := s.db.QueryRowContext(ctx, `
		SELECT created_at FROM channel_events
		WHERE event_type = ? AND is_test = 0
		ORDER BY created_at DESC, rowid DESC LIMIT 1`,
		donations.EventStreamOnline,
	).Scan(&onlineRaw)
	if err == nil {
		start = parseTimestamp(onlineRaw)
		if !start.IsZero() {
			var offlineRaw string
			errOff := s.db.QueryRowContext(ctx, `
				SELECT created_at FROM channel_events
				WHERE event_type = ? AND is_test = 0
				ORDER BY created_at DESC, rowid DESC LIMIT 1`,
				donations.EventStreamOffline,
			).Scan(&offlineRaw)
			if errOff == nil {
				off := parseTimestamp(offlineRaw)
				if !off.IsZero() && !off.Before(start) {
					end = off
				}
			}
		}
	}

	if s.tableExists(ctx, "manual_streams") {
		var (
			mStartRaw string
			mEndRaw   sql.NullString
		)
		errM := s.db.QueryRowContext(ctx, `
			SELECT started_at, ended_at FROM manual_streams
			ORDER BY started_at DESC, rowid DESC LIMIT 1`).Scan(&mStartRaw, &mEndRaw)
		if errM == nil {
			ms := parseTimestamp(mStartRaw)
			if !ms.IsZero() && (start.IsZero() || ms.After(start)) {
				start = ms
				end = time.Time{}
				if mEndRaw.Valid {
					me := parseTimestamp(mEndRaw.String)
					if !me.IsZero() && !me.Before(ms) {
						end = me
					}
				}
			}
		}
	}
	return start, end
}
