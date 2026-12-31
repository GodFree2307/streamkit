package overlays

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"time"
)

const (
	keyEndStream = "end_stream"
	keyRaid      = "raid"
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

func parseTimeFlexible(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

func (s *Store) getJSON(ctx context.Context, key string, dst any) (bool, error) {
	if s.db == nil {
		return false, nil
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT config_json FROM special_overlay_settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return false, nil
	}
	return true, nil
}

func (s *Store) putJSON(ctx context.Context, key string, val any) error {
	if s.db == nil {
		return nil
	}
	data, err := json.Marshal(val)
	if err != nil {
		return err
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO special_overlay_settings (key, config_json, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET config_json = excluded.config_json, updated_at = excluded.updated_at`,
		key, string(data), now,
	)
	return err
}

func (s *Store) GetEndStream(ctx context.Context) (EndStreamSettings, error) {
	cfg := DefaultEndStreamSettings()
	found, err := s.getJSON(ctx, keyEndStream, &cfg)
	if err != nil || !found {
		return DefaultEndStreamSettings(), err
	}
	norm, err := NormalizeEndStream(cfg)
	if err != nil {
		return DefaultEndStreamSettings(), nil
	}
	return norm, nil
}

func (s *Store) SaveEndStream(ctx context.Context, in EndStreamSettings) (EndStreamSettings, error) {
	norm, err := NormalizeEndStream(in)
	if err != nil {
		return EndStreamSettings{}, err
	}
	if err := s.putJSON(ctx, keyEndStream, norm); err != nil {
		return EndStreamSettings{}, err
	}
	return norm, nil
}

func (s *Store) GetRaid(ctx context.Context) (RaidSettings, error) {
	cfg := DefaultRaidSettings()
	found, err := s.getJSON(ctx, keyRaid, &cfg)
	if err != nil || !found {
		return DefaultRaidSettings(), err
	}
	norm, err := NormalizeRaid(cfg)
	if err != nil {
		return DefaultRaidSettings(), nil
	}
	return norm, nil
}

func (s *Store) SaveRaid(ctx context.Context, in RaidSettings) (RaidSettings, error) {
	norm, err := NormalizeRaid(in)
	if err != nil {
		return RaidSettings{}, err
	}
	if err := s.putJSON(ctx, keyRaid, norm); err != nil {
		return RaidSettings{}, err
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

// StreamCumulativeTotal sums non-test, non-excluded donations since the latest of:
// sinceOverride, active manual stream start, latest stream_online event, or UTC midnight.
func (s *Store) StreamCumulativeTotal(ctx context.Context, includeGifts bool, sinceOverride string) float64 {
	if s.db == nil || !s.tableExists(ctx, "donations") {
		return 0
	}
	now := s.now().UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	if s.tableExists(ctx, "manual_streams") {
		var started string
		if err := s.db.QueryRowContext(ctx, `SELECT started_at FROM manual_streams WHERE ended_at = '' ORDER BY started_at DESC LIMIT 1`).Scan(&started); err == nil {
			if t, ok := parseTimeFlexible(started); ok && t.After(cutoff) {
				cutoff = t
			}
		}
	}
	if s.tableExists(ctx, "channel_events") {
		var created string
		if err := s.db.QueryRowContext(ctx, `SELECT created_at FROM channel_events WHERE event_type = 'stream_online' AND is_test = 0 ORDER BY created_at DESC LIMIT 1`).Scan(&created); err == nil {
			if t, ok := parseTimeFlexible(created); ok && t.After(cutoff) {
				cutoff = t
			}
		}
	}
	if t, ok := parseTimeFlexible(sinceOverride); ok && t.After(cutoff) {
		cutoff = t
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT amount, amount_base, is_gift, created_at
		FROM donations
		WHERE is_test = 0 AND excluded = 0`)
	if err != nil {
		return 0
	}
	type donRow struct {
		amount    float64
		amtBase   float64
		isGift    bool
		createdAt string
	}
	list := make([]donRow, 0)
	for rows.Next() {
		var (
			r      donRow
			isGift int
		)
		if err := rows.Scan(&r.amount, &r.amtBase, &isGift, &r.createdAt); err != nil {
			rows.Close()
			return 0
		}
		r.isGift = isGift != 0
		list = append(list, r)
	}
	rows.Close()

	total := 0.0
	for _, r := range list {
		if !includeGifts && r.isGift {
			continue
		}
		t, ok := parseTimeFlexible(r.createdAt)
		if !ok || t.Before(cutoff) {
			continue
		}
		val := r.amtBase
		if val <= 0 {
			val = r.amount
		}
		if val > 0 && isFinite(val) {
			total += val
		}
	}
	return math.Round(total*100) / 100
}
