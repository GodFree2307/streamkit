package polls

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
	if s.db == nil {
		return DefaultSettings(), nil
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT config_json FROM polls_settings WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultSettings(), nil
	}
	if err != nil {
		return Settings{}, err
	}
	cfg := DefaultSettings()
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultSettings(), nil
	}
	norm, err := NormalizeSettings(cfg, nil)
	if err != nil {
		return DefaultSettings(), nil
	}
	return norm, nil
}

func (s *Store) SaveSettings(ctx context.Context, cfg Settings) error {
	if s.db == nil {
		return nil
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO polls_settings (id, config_json, updated_at)
		VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			config_json = excluded.config_json,
			updated_at = excluded.updated_at
	`, string(raw), time.Now().UTC().Format(time.RFC3339))
	return err
}

func (s *Store) ResetTheme(ctx context.Context, slug string) (bool, Settings, error) {
	cfg, err := s.GetSettings(ctx)
	if err != nil {
		return false, Settings{}, err
	}
	if cfg.Theme != slug {
		return false, cfg, nil
	}
	cfg.Theme = ThemeClassic
	if err := s.SaveSettings(ctx, cfg); err != nil {
		return false, Settings{}, err
	}
	return true, cfg, nil
}
