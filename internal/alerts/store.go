package alerts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

const settingsKVKey = "alerts.settings"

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

func (s *Store) GetSettings(ctx context.Context) (GlobalSettings, error) {
	def := DefaultSettings()
	if s.db == nil {
		return def, nil
	}
	raw, err := storage.Get(ctx, s.db, settingsKVKey)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	if err != nil {
		return def, err
	}
	var cfg GlobalSettings
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return def, nil
	}
	cfg.MinDonationAmount = cleanFloat(cfg.MinDonationAmount)
	cfg.DefaultDurationMs = clampInt(cfg.DefaultDurationMs, MinDurationMs, MaxDurationMs, DefaultDurationMs)
	return cfg, nil
}

func (s *Store) SaveSettings(ctx context.Context, cfg GlobalSettings) (GlobalSettings, error) {
	cfg.MinDonationAmount = cleanFloat(cfg.MinDonationAmount)
	cfg.DefaultDurationMs = clampInt(cfg.DefaultDurationMs, MinDurationMs, MaxDurationMs, DefaultDurationMs)
	if s.db == nil {
		return cfg, nil
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return cfg, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := storage.Set(ctx, s.db, settingsKVKey, string(data)); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (s *Store) SeedDefaultsIfEmpty(ctx context.Context) error {
	if s.db == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM alert_rules`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	now := s.now().UTC().Format(time.RFC3339)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	for _, r := range DefaultRules() {
		norm, err := NormalizeRule(r)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := execUpsertRule(ctx, tx, norm, now); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func execUpsertRule(ctx context.Context, ex sqlExecer, r Rule, now string) error {
	_, err := ex.ExecContext(ctx, `
		INSERT INTO alert_rules (
			id, name, event_type, enabled, priority, min_amount, exact_amount,
			match_user, match_tier, duration_ms, media_url, media_kind, media_size,
			sound_url, volume, text_template, font_family, text_size,
			text_color, accent_color, bg_color, enter_anim, exit_anim,
			tts_engine, tts_min_amount, gift_hide_photo, gift_hide_price,
			gift_read_item_name, created_at, updated_at
		) VALUES (
			?, ?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?, ?, ?, ?,
			?, ?, ?, ?,
			?, ?, ?
		)
		ON CONFLICT(id) DO UPDATE SET
			name                = excluded.name,
			event_type          = excluded.event_type,
			enabled             = excluded.enabled,
			priority            = excluded.priority,
			min_amount          = excluded.min_amount,
			exact_amount        = excluded.exact_amount,
			match_user          = excluded.match_user,
			match_tier          = excluded.match_tier,
			duration_ms         = excluded.duration_ms,
			media_url           = excluded.media_url,
			media_kind          = excluded.media_kind,
			media_size          = excluded.media_size,
			sound_url           = excluded.sound_url,
			volume              = excluded.volume,
			text_template       = excluded.text_template,
			font_family         = excluded.font_family,
			text_size           = excluded.text_size,
			text_color          = excluded.text_color,
			accent_color        = excluded.accent_color,
			bg_color            = excluded.bg_color,
			enter_anim          = excluded.enter_anim,
			exit_anim           = excluded.exit_anim,
			tts_engine          = excluded.tts_engine,
			tts_min_amount      = excluded.tts_min_amount,
			gift_hide_photo     = excluded.gift_hide_photo,
			gift_hide_price     = excluded.gift_hide_price,
			gift_read_item_name = excluded.gift_read_item_name,
			updated_at          = excluded.updated_at`,
		r.ID, r.Name, r.EventType, boolToInt(r.Enabled), r.Priority, r.MinAmount, r.ExactAmount,
		r.MatchUser, r.MatchTier, r.DurationMs, r.MediaURL, r.MediaKind, r.MediaSize,
		r.SoundURL, r.Volume, r.TextTemplate, r.FontFamily, r.TextSize,
		r.TextColor, r.AccentColor, r.BgColor, r.EnterAnim, r.ExitAnim,
		r.TTSEngine, r.TTSMinAmount, boolToInt(r.GiftHidePhoto), boolToInt(r.GiftHidePrice),
		boolToInt(r.GiftReadItemName), now, now,
	)
	return err
}

func scanRule(scanner interface{ Scan(dest ...any) error }) (Rule, error) {
	var (
		r             Rule
		enabled       int
		giftHidePhoto int
		giftHidePrice int
		giftReadName  int
	)
	err := scanner.Scan(
		&r.ID, &r.Name, &r.EventType, &enabled, &r.Priority, &r.MinAmount, &r.ExactAmount,
		&r.MatchUser, &r.MatchTier, &r.DurationMs, &r.MediaURL, &r.MediaKind, &r.MediaSize,
		&r.SoundURL, &r.Volume, &r.TextTemplate, &r.FontFamily, &r.TextSize,
		&r.TextColor, &r.AccentColor, &r.BgColor, &r.EnterAnim, &r.ExitAnim,
		&r.TTSEngine, &r.TTSMinAmount, &giftHidePhoto, &giftHidePrice,
		&giftReadName, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return Rule{}, err
	}
	r.Enabled = enabled != 0
	r.GiftHidePhoto = giftHidePhoto != 0
	r.GiftHidePrice = giftHidePrice != 0
	r.GiftReadItemName = giftReadName != 0
	return r, nil
}

const selectRuleCols = `
	id, name, event_type, enabled, priority, min_amount, exact_amount,
	match_user, match_tier, duration_ms, media_url, media_kind, media_size,
	sound_url, volume, text_template, font_family, text_size,
	text_color, accent_color, bg_color, enter_anim, exit_anim,
	tts_engine, tts_min_amount, gift_hide_photo, gift_hide_price,
	gift_read_item_name, created_at, updated_at`

func (s *Store) ListRules(ctx context.Context) ([]Rule, error) {
	if s.db == nil {
		return DefaultRules(), nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+selectRuleCols+` FROM alert_rules ORDER BY event_type ASC, min_amount ASC, priority DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Rule, 0)
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetRule(ctx context.Context, id string) (Rule, error) {
	if s.db == nil {
		return Rule{}, ErrRuleNotFound
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+selectRuleCols+` FROM alert_rules WHERE id = ?`, id)
	r, err := scanRule(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Rule{}, ErrRuleNotFound
	}
	return r, err
}

func (s *Store) UpsertRule(ctx context.Context, r Rule) (Rule, error) {
	norm, err := NormalizeRule(r)
	if err != nil {
		return Rule{}, err
	}
	if s.db == nil {
		return norm, nil
	}
	now := s.now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := execUpsertRule(ctx, s.db, norm, now); err != nil {
		return Rule{}, err
	}
	return s.GetRule(ctx, norm.ID)
}

func (s *Store) ReplaceRules(ctx context.Context, rules []Rule) ([]Rule, error) {
	normalized := make([]Rule, 0, len(rules))
	for _, r := range rules {
		norm, err := NormalizeRule(r)
		if err != nil {
			return nil, err
		}
		normalized = append(normalized, norm)
	}
	if s.db == nil {
		return normalized, nil
	}
	now := s.now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM alert_rules`); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	for _, norm := range normalized {
		if err := execUpsertRule(ctx, tx, norm, now); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.ListRules(ctx)
}

func (s *Store) DeleteRule(ctx context.Context, id string) error {
	if !IsValidRuleID(id) {
		return ErrRuleNotFound
	}
	if s.db == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM alert_rules WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrRuleNotFound
	}
	return nil
}
