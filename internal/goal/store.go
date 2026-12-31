package goal

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
)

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

func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
	def := DefaultSettings()
	if s.db == nil {
		return def, nil
	}
	var (
		cfg           Settings
		includeGifts  int
		showPercent   int
		showRemaining int
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT title, target_amount, start_offset, currency, currency_format,
		       include_gifts, since_timestamp, source_mode, external_provider,
		       external_url, theme, bar_color, track_color, text_color, bg_color,
		       show_percent, show_remaining, updated_at
		FROM goal_settings
		WHERE id = 1`).Scan(
		&cfg.Title, &cfg.TargetAmount, &cfg.StartOffset, &cfg.Currency, &cfg.CurrencyFormat,
		&includeGifts, &cfg.SinceTimestamp, &cfg.SourceMode, &cfg.ExternalProvider,
		&cfg.ExternalURL, &cfg.Theme, &cfg.BarColor, &cfg.TrackColor, &cfg.TextColor, &cfg.BgColor,
		&showPercent, &showRemaining, &cfg.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	if err != nil {
		return def, err
	}
	cfg.IncludeGifts = includeGifts != 0
	cfg.ShowPercent = showPercent != 0
	cfg.ShowRemaining = showRemaining != 0
	return cfg, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) SaveSettings(ctx context.Context, cfg Settings) (Settings, error) {
	now := s.now().UTC().Format(time.RFC3339)
	cfg.UpdatedAt = now
	if s.db == nil {
		return cfg, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO goal_settings (
			id, title, target_amount, start_offset, currency, currency_format,
			include_gifts, since_timestamp, source_mode, external_provider,
			external_url, theme, bar_color, track_color, text_color, bg_color,
			show_percent, show_remaining, updated_at
		) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			title             = excluded.title,
			target_amount     = excluded.target_amount,
			start_offset      = excluded.start_offset,
			currency          = excluded.currency,
			currency_format   = excluded.currency_format,
			include_gifts     = excluded.include_gifts,
			since_timestamp   = excluded.since_timestamp,
			source_mode       = excluded.source_mode,
			external_provider = excluded.external_provider,
			external_url      = excluded.external_url,
			theme             = excluded.theme,
			bar_color         = excluded.bar_color,
			track_color       = excluded.track_color,
			text_color        = excluded.text_color,
			bg_color          = excluded.bg_color,
			show_percent      = excluded.show_percent,
			show_remaining    = excluded.show_remaining,
			updated_at        = excluded.updated_at`,
		cfg.Title, cfg.TargetAmount, cfg.StartOffset, cfg.Currency, cfg.CurrencyFormat,
		boolToInt(cfg.IncludeGifts), cfg.SinceTimestamp, cfg.SourceMode, cfg.ExternalProvider,
		cfg.ExternalURL, cfg.Theme, cfg.BarColor, cfg.TrackColor, cfg.TextColor, cfg.BgColor,
		boolToInt(cfg.ShowPercent), boolToInt(cfg.ShowRemaining), now,
	)
	if err != nil {
		return Settings{}, err
	}
	return cfg, nil
}

func (s *Store) ResetTheme(ctx context.Context, slug string) (bool, error) {
	if s.db == nil || strings.TrimSpace(slug) == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `UPDATE goal_settings SET theme = ? WHERE id = 1 AND theme = ?`, DefaultTheme, slug)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) LedgerTotal(ctx context.Context, includeGifts bool, sinceTimestamp string, targetCurrency string) (float64, error) {
	if s.db == nil {
		return 0, nil
	}
	query := `SELECT amount, currency FROM donations WHERE is_test = 0 AND excluded = 0`
	var args []any
	if !includeGifts {
		query += ` AND is_gift = 0`
	}
	if ts := strings.TrimSpace(sinceTimestamp); ts != "" {
		query += ` AND created_at >= ?`
		args = append(args, ts)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var total float64
	for rows.Next() {
		var (
			amount   float64
			currency string
		)
		if err := rows.Scan(&amount, &currency); err != nil {
			return 0, err
		}
		total += donations.ConvertToBase(amount, currency, targetCurrency)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return round2(total), nil
}
