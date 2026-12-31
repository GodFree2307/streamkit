package credits

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"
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
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT config_json FROM credits_settings WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	if err != nil {
		return def, err
	}
	var cfg Settings
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return def, nil
	}
	norm, err := NormalizeSettings(cfg)
	if err != nil {
		return def, nil
	}
	return norm, nil
}

func (s *Store) SaveSettings(ctx context.Context, in Settings) (Settings, error) {
	norm, err := NormalizeSettings(in)
	if err != nil {
		return Settings{}, err
	}
	if s.db == nil {
		return norm, nil
	}
	data, err := json.Marshal(norm)
	if err != nil {
		return Settings{}, err
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO credits_settings (id, config_json, updated_at)
		VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET config_json = excluded.config_json, updated_at = excluded.updated_at`,
		string(data), now,
	)
	if err != nil {
		return Settings{}, err
	}
	return norm, nil
}
