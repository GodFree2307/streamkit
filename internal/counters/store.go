package counters

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

const (
	seededSettingKey = "counters.seeded"

	selectCounterCols = `id, name, kind, command, command_role, prefix, suffix,
		initial_value, current_value, step, min_value, max_value,
		timer_state, timer_started_at, timer_target_at, remaining_seconds, elapsed_seconds,
		only_when_live, zero_fired, zero_sound, zero_text, zero_chat_message, zero_obs_scene,
		theme, accent_color, text_color, bg_color, created_at, updated_at`

	selectBindingCols = `id, counter_id, event_type, mode, delta, unit_size, remainder,
		min_amount, max_amount, keyword, reward_match, enabled, created_at, updated_at`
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

func nullableFloat(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func scanCounter(scanner interface{ Scan(...any) error }) (Counter, error) {
	var (
		c          Counter
		minV, maxV sql.NullFloat64
		onlyLive   int
		zeroFired  int
	)
	err := scanner.Scan(
		&c.ID, &c.Name, &c.Kind, &c.Command, &c.CommandRole, &c.Prefix, &c.Suffix,
		&c.InitialValue, &c.CurrentValue, &c.Step, &minV, &maxV,
		&c.TimerState, &c.TimerStartedAt, &c.TimerTargetAt, &c.RemainingSeconds, &c.ElapsedSeconds,
		&onlyLive, &zeroFired, &c.ZeroSound, &c.ZeroText, &c.ZeroChatMessage, &c.ZeroOBSScene,
		&c.Theme, &c.AccentColor, &c.TextColor, &c.BgColor, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		return Counter{}, err
	}
	if minV.Valid {
		v := minV.Float64
		c.MinValue = &v
	}
	if maxV.Valid {
		v := maxV.Float64
		c.MaxValue = &v
	}
	c.OnlyWhenLive = onlyLive != 0
	c.ZeroFired = zeroFired != 0
	return c, nil
}

func scanBinding(scanner interface{ Scan(...any) error }) (Binding, error) {
	var (
		b          Binding
		minA, maxA sql.NullFloat64
		enabled    int
	)
	err := scanner.Scan(
		&b.ID, &b.CounterID, &b.EventType, &b.Mode, &b.Delta, &b.UnitSize, &b.Remainder,
		&minA, &maxA, &b.Keyword, &b.RewardMatch, &enabled, &b.CreatedAt, &b.UpdatedAt,
	)
	if err != nil {
		return Binding{}, err
	}
	if minA.Valid {
		v := minA.Float64
		b.MinAmount = &v
	}
	if maxA.Valid {
		v := maxA.Float64
		b.MaxAmount = &v
	}
	b.Enabled = enabled != 0
	return b, nil
}

func (s *Store) EnsureSeeded(ctx context.Context, themeExists func(string) bool) error {
	if s.db == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if val, err := storage.Get(ctx, s.db, seededSettingKey); err == nil && val == "1" {
		return nil
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM counters`).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		now := s.now().UTC().Format(time.RFC3339)
		presets := StarterPresets()
		for _, in := range presets {
			if in.ID != "deaths" && in.ID != "subathon" {
				continue
			}
			c, err := NormalizeCounter(in.ID, in, nil, themeExists)
			if err != nil {
				return err
			}
			c.CreatedAt = now
			c.UpdatedAt = now
			if err := s.insertCounterLocked(ctx, c); err != nil {
				return err
			}
		}
		b1, _ := NormalizeBinding("bind-subathon-don", "subathon", BindingInput{
			EventType: EventDonation,
			Mode:      ModePerUnit,
			UnitSize:  ptrFloat(100),
			Delta:     ptrFloat(60),
		}, nil)
		b1.CreatedAt = now
		b1.UpdatedAt = now
		_ = s.insertBindingLocked(ctx, b1)

		b2, _ := NormalizeBinding("bind-subathon-sub", "subathon", BindingInput{
			EventType: EventSub,
			Mode:      ModePerEvent,
			Delta:     ptrFloat(300),
		}, nil)
		b2.CreatedAt = now
		b2.UpdatedAt = now
		_ = s.insertBindingLocked(ctx, b2)
	}
	return storage.Set(ctx, s.db, seededSettingKey, "1")
}

func (s *Store) insertCounterLocked(ctx context.Context, c Counter) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO counters (
			id, name, kind, command, command_role, prefix, suffix,
			initial_value, current_value, step, min_value, max_value,
			timer_state, timer_started_at, timer_target_at, remaining_seconds, elapsed_seconds,
			only_when_live, zero_fired, zero_sound, zero_text, zero_chat_message, zero_obs_scene,
			theme, accent_color, text_color, bg_color, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.Name, c.Kind, c.Command, c.CommandRole, c.Prefix, c.Suffix,
		c.InitialValue, c.CurrentValue, c.Step, nullableFloat(c.MinValue), nullableFloat(c.MaxValue),
		c.TimerState, c.TimerStartedAt, c.TimerTargetAt, c.RemainingSeconds, c.ElapsedSeconds,
		boolToInt(c.OnlyWhenLive), boolToInt(c.ZeroFired), c.ZeroSound, c.ZeroText, c.ZeroChatMessage, c.ZeroOBSScene,
		c.Theme, c.AccentColor, c.TextColor, c.BgColor, c.CreatedAt, c.UpdatedAt,
	)
	return err
}

func (s *Store) updateCounterLocked(ctx context.Context, c Counter) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE counters SET
			name = ?, kind = ?, command = ?, command_role = ?, prefix = ?, suffix = ?,
			initial_value = ?, current_value = ?, step = ?, min_value = ?, max_value = ?,
			timer_state = ?, timer_started_at = ?, timer_target_at = ?, remaining_seconds = ?, elapsed_seconds = ?,
			only_when_live = ?, zero_fired = ?, zero_sound = ?, zero_text = ?, zero_chat_message = ?, zero_obs_scene = ?,
			theme = ?, accent_color = ?, text_color = ?, bg_color = ?, updated_at = ?
		WHERE id = ?`,
		c.Name, c.Kind, c.Command, c.CommandRole, c.Prefix, c.Suffix,
		c.InitialValue, c.CurrentValue, c.Step, nullableFloat(c.MinValue), nullableFloat(c.MaxValue),
		c.TimerState, c.TimerStartedAt, c.TimerTargetAt, c.RemainingSeconds, c.ElapsedSeconds,
		boolToInt(c.OnlyWhenLive), boolToInt(c.ZeroFired), c.ZeroSound, c.ZeroText, c.ZeroChatMessage, c.ZeroOBSScene,
		c.Theme, c.AccentColor, c.TextColor, c.BgColor, c.UpdatedAt, c.ID,
	)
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

func (s *Store) insertBindingLocked(ctx context.Context, b Binding) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO counter_bindings (
			id, counter_id, event_type, mode, delta, unit_size, remainder,
			min_amount, max_amount, keyword, reward_match, enabled, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.CounterID, b.EventType, b.Mode, b.Delta, b.UnitSize, b.Remainder,
		nullableFloat(b.MinAmount), nullableFloat(b.MaxAmount), b.Keyword, b.RewardMatch,
		boolToInt(b.Enabled), b.CreatedAt, b.UpdatedAt,
	)
	return err
}

func (s *Store) ListCounters(ctx context.Context) ([]Counter, error) {
	if s.db == nil {
		return []Counter{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+selectCounterCols+` FROM counters ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	out := make([]Counter, 0)
	for rows.Next() {
		c, err := scanCounter(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return out, nil
}

func (s *Store) GetCounter(ctx context.Context, id string) (Counter, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if !validSlugRE.MatchString(id) || s.db == nil {
		return Counter{}, ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+selectCounterCols+` FROM counters WHERE id = ?`, id)
	c, err := scanCounter(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Counter{}, ErrNotFound
	}
	return c, err
}

func (s *Store) CreateCounter(ctx context.Context, c Counter) (Counter, error) {
	if s.db == nil {
		return c, nil
	}
	now := s.now().UTC().Format(time.RFC3339)
	c.CreatedAt = now
	c.UpdatedAt = now
	s.mu.Lock()
	defer s.mu.Unlock()
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM counters`).Scan(&count); err != nil {
		return Counter{}, err
	}
	if count >= MaxCounters {
		return Counter{}, fmt.Errorf("%w: max %d counters", ErrLimitReached, MaxCounters)
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM counters WHERE id = ?`, c.ID).Scan(&exists); err != nil {
		return Counter{}, err
	}
	if exists > 0 {
		return Counter{}, ErrExists
	}
	if err := s.insertCounterLocked(ctx, c); err != nil {
		return Counter{}, err
	}
	return c, nil
}

func (s *Store) SaveCounter(ctx context.Context, c Counter) (Counter, error) {
	if s.db == nil {
		return c, nil
	}
	c.UpdatedAt = s.now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.updateCounterLocked(ctx, c); err != nil {
		return Counter{}, err
	}
	return c, nil
}

func (s *Store) DeleteCounter(ctx context.Context, id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if !validSlugRE.MatchString(id) || s.db == nil {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM counter_bindings WHERE counter_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM counter_log WHERE counter_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM counters WHERE id = ?`, id)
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
	return tx.Commit()
}

func (s *Store) ResetTheme(ctx context.Context, slug string) error {
	if s.db == nil {
		return nil
	}
	now := s.now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE counters SET theme = ?, updated_at = ? WHERE theme = ?`, ThemeBadge, now, slug)
	return err
}

func (s *Store) ListBindings(ctx context.Context, counterID string) ([]Binding, error) {
	if s.db == nil {
		return []Binding{}, nil
	}
	var (
		rows *sql.Rows
		err  error
	)
	if counterID != "" {
		rows, err = s.db.QueryContext(ctx, `SELECT `+selectBindingCols+` FROM counter_bindings WHERE counter_id = ? ORDER BY created_at ASC, id ASC`, counterID)
	} else {
		rows, err = s.db.QueryContext(ctx, `SELECT `+selectBindingCols+` FROM counter_bindings ORDER BY counter_id ASC, created_at ASC, id ASC`)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Binding, 0)
	for rows.Next() {
		b, err := scanBinding(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return out, nil
}

func (s *Store) CreateBinding(ctx context.Context, b Binding) (Binding, error) {
	if s.db == nil {
		return b, nil
	}
	now := s.now().UTC().Format(time.RFC3339)
	b.CreatedAt = now
	b.UpdatedAt = now
	s.mu.Lock()
	defer s.mu.Unlock()
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM counters WHERE id = ?`, b.CounterID).Scan(&exists); err != nil {
		return Binding{}, err
	}
	if exists == 0 {
		return Binding{}, ErrNotFound
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM counter_bindings WHERE counter_id = ?`, b.CounterID).Scan(&count); err != nil {
		return Binding{}, err
	}
	if count >= MaxBindingsPerCounter {
		return Binding{}, fmt.Errorf("%w: max %d bindings per counter", ErrLimitReached, MaxBindingsPerCounter)
	}
	if err := s.insertBindingLocked(ctx, b); err != nil {
		return Binding{}, err
	}
	return b, nil
}

func (s *Store) GetBinding(ctx context.Context, counterID, bindingID string) (Binding, error) {
	if s.db == nil {
		return Binding{}, ErrBindingNotFound
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+selectBindingCols+` FROM counter_bindings WHERE id = ? AND counter_id = ?`, bindingID, counterID)
	b, err := scanBinding(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Binding{}, ErrBindingNotFound
	}
	return b, err
}

func (s *Store) UpdateBinding(ctx context.Context, b Binding) (Binding, error) {
	if s.db == nil {
		return b, nil
	}
	b.UpdatedAt = s.now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `
		UPDATE counter_bindings SET
			event_type = ?, mode = ?, delta = ?, unit_size = ?, remainder = ?,
			min_amount = ?, max_amount = ?, keyword = ?, reward_match = ?, enabled = ?, updated_at = ?
		WHERE id = ? AND counter_id = ?`,
		b.EventType, b.Mode, b.Delta, b.UnitSize, b.Remainder,
		nullableFloat(b.MinAmount), nullableFloat(b.MaxAmount), b.Keyword, b.RewardMatch,
		boolToInt(b.Enabled), b.UpdatedAt, b.ID, b.CounterID,
	)
	if err != nil {
		return Binding{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Binding{}, err
	}
	if n == 0 {
		return Binding{}, ErrBindingNotFound
	}
	return b, nil
}

func (s *Store) UpdateBindingRemainder(ctx context.Context, bindingID string, remainder float64) error {
	if s.db == nil {
		return nil
	}
	now := s.now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE counter_bindings SET remainder = ?, updated_at = ? WHERE id = ?`, round6(remainder), now, bindingID)
	return err
}

func (s *Store) DeleteBinding(ctx context.Context, counterID, bindingID string) error {
	if s.db == nil {
		return ErrBindingNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM counter_bindings WHERE id = ? AND counter_id = ?`, bindingID, counterID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrBindingNotFound
	}
	return nil
}

func (s *Store) AppendLog(ctx context.Context, entry LogEntry) (LogEntry, error) {
	if s.db == nil {
		return entry, nil
	}
	if entry.CreatedAt == "" {
		entry.CreatedAt = s.now().UTC().Format(time.RFC3339)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO counter_log (counter_id, action, delta, old_value, new_value, actor, source, note, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.CounterID, entry.Action, round6(entry.Delta), round6(entry.OldValue), round6(entry.NewValue),
		clampRunes(entry.Actor, 80), clampRunes(entry.Source, 40), clampRunes(entry.Note, 200), entry.CreatedAt,
	)
	if err != nil {
		return LogEntry{}, err
	}
	id, _ := res.LastInsertId()
	entry.ID = id
	_, _ = s.db.ExecContext(ctx, `
		DELETE FROM counter_log
		WHERE counter_id = ? AND id NOT IN (
			SELECT id FROM counter_log WHERE counter_id = ? ORDER BY id DESC LIMIT ?
		)`,
		entry.CounterID, entry.CounterID, MaxLogRetention,
	)
	return entry, nil
}

func (s *Store) ListLog(ctx context.Context, counterID string, limit int) ([]LogEntry, error) {
	if s.db == nil {
		return []LogEntry{}, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, counter_id, action, delta, old_value, new_value, actor, source, note, created_at
		FROM counter_log
		WHERE counter_id = ?
		ORDER BY id DESC
		LIMIT ?`,
		counterID, limit,
	)
	if err != nil {
		return nil, err
	}
	out := make([]LogEntry, 0)
	for rows.Next() {
		var e LogEntry
		if err := rows.Scan(&e.ID, &e.CounterID, &e.Action, &e.Delta, &e.OldValue, &e.NewValue, &e.Actor, &e.Source, &e.Note, &e.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return out, nil
}
