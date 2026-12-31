package bot

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

const (
	enabledSettingKey = "bot.enabled"
	maxCommands       = 200
	maxTimers         = 50
	maxResponseRunes  = 450
	maxGroupRunes     = 40
	maxTimerNameRunes = 60
	maxCooldownSec    = 86400
	minTimerSec       = 60
	maxTimerSec       = 86400
	maxMinChatLines   = 1000
)

var (
	ErrInvalid  = errors.New("invalid bot configuration")
	ErrExists   = errors.New("already exists")
	ErrNotFound = errors.New("not found")
)

type Command struct {
	ID             string `json:"id"`
	Trigger        string `json:"trigger"`
	Response       string `json:"response"`
	Group          string `json:"group"`
	Permission     Role   `json:"permission"`
	CooldownGlobal int    `json:"cooldownGlobal"`
	CooldownUser   int    `json:"cooldownUser"`
	Enabled        bool   `json:"enabled"`
	UsageCount     int    `json:"usageCount"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}

type Timer struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Message         string `json:"message"`
	IntervalSeconds int    `json:"intervalSeconds"`
	MinChatLines    int    `json:"minChatLines"`
	OnlyWhenLive    bool   `json:"onlyWhenLive"`
	Enabled         bool   `json:"enabled"`
	CreatedAt       string `json:"createdAt"`
	UpdatedAt       string `json:"updatedAt"`
}

type EventReply struct {
	EventType string `json:"eventType"`
	Label     string `json:"label"`
	Template  string `json:"template"`
	Enabled   bool   `json:"enabled"`
	UpdatedAt string `json:"updatedAt"`
}

type defaultReplySpec struct {
	EventType string
	Label     string
	Template  string
}

var defaultReplies = []defaultReplySpec{
	{EventType: "stream_online", Label: "Начало эфира", Template: "Стрим начался! {title}"},
	{EventType: "stream_offline", Label: "Завершение эфира", Template: "Спасибо всем за стрим!"},
	{EventType: "follow", Label: "Фоллоу", Template: "Добро пожаловать, {user}! Спасибо за фоллоу."},
	{EventType: "sub", Label: "Подписка", Template: "Спасибо за подписку, {user}!"},
	{EventType: "resub", Label: "Продление подписки", Template: "Спасибо, {user}, за {months} мес. поддержки!"},
	{EventType: "gift_sub", Label: "Подарочная подписка", Template: "Спасибо {user} за подарочную подписку!"},
	{EventType: "raid", Label: "Рейд", Template: "Спасибо {user} за рейд ({viewers} зрит.)!"},
	{EventType: "bits", Label: "Bits / Cheers", Template: "Спасибо {user} за {amount} bits!"},
	{EventType: "donation", Label: "Донат", Template: "Спасибо {user} за поддержку: {amount} {currency}!"},
}

var replyLabels = func() map[string]string {
	m := make(map[string]string, len(defaultReplies))
	for _, spec := range defaultReplies {
		m[spec.EventType] = spec.Label
	}
	return m
}()

type Store struct {
	db *sql.DB
	mu sync.Mutex
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func cleanText(raw string, maxRunes int, allowEmpty bool) (string, bool) {
	s := strings.TrimSpace(raw)
	if !allowEmpty && s == "" {
		return "", false
	}
	if utf8.RuneCountInString(s) > maxRunes {
		return "", false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return s, true
}

func newID(prefix string) string {
	return prefix + "-" + strings.ToLower(rand.Text())[:12]
}

func (s *Store) GetEnabled(ctx context.Context) bool {
	if s.db == nil {
		return true
	}
	val, err := storage.Get(ctx, s.db, enabledSettingKey)
	if err != nil {
		return true
	}
	return val != "false"
}

func (s *Store) SetEnabled(ctx context.Context, enabled bool) error {
	if s.db == nil {
		return nil
	}
	raw := "false"
	if enabled {
		raw = "true"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return storage.Set(ctx, s.db, enabledSettingKey, raw)
}

func scanCommand(sc interface{ Scan(...any) error }) (Command, error) {
	var (
		c          Command
		perm       string
		enabledInt int
	)
	if err := sc.Scan(&c.ID, &c.Trigger, &c.Response, &c.Group, &perm, &c.CooldownGlobal, &c.CooldownUser, &enabledInt, &c.UsageCount, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return Command{}, err
	}
	c.Permission = Role(perm)
	c.Enabled = enabledInt != 0
	return c, nil
}

const commandCols = `id, trigger, response, group_name, permission, cooldown_global, cooldown_user, enabled, usage_count, created_at, updated_at`

func validateCommandFields(trigger, response, group string, perm Role, cdGlobal, cdUser int) (string, string, string, error) {
	trig, ok := ValidTrigger(trigger)
	if !ok {
		return "", "", "", fmt.Errorf("%w: invalid trigger", ErrInvalid)
	}
	resp, ok := cleanText(response, maxResponseRunes, false)
	if !ok {
		return "", "", "", fmt.Errorf("%w: invalid response", ErrInvalid)
	}
	grp, ok := cleanText(group, maxGroupRunes, true)
	if !ok {
		return "", "", "", fmt.Errorf("%w: invalid group", ErrInvalid)
	}
	if !ValidRole(perm) {
		return "", "", "", fmt.Errorf("%w: invalid permission", ErrInvalid)
	}
	if cdGlobal < 0 || cdGlobal > maxCooldownSec || cdUser < 0 || cdUser > maxCooldownSec {
		return "", "", "", fmt.Errorf("%w: invalid cooldown", ErrInvalid)
	}
	return trig, resp, grp, nil
}

func (s *Store) ListCommands(ctx context.Context, query, group string) ([]Command, []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+commandCols+` FROM bot_commands ORDER BY trigger ASC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	needle := strings.ToLower(strings.TrimSpace(query))
	groupFilter := strings.ToLower(strings.TrimSpace(group))
	groupSet := make(map[string]struct{})
	out := make([]Command, 0)
	for rows.Next() {
		cmd, err := scanCommand(rows)
		if err != nil {
			return nil, nil, err
		}
		if cmd.Group != "" {
			groupSet[cmd.Group] = struct{}{}
		}
		if groupFilter != "" && strings.ToLower(cmd.Group) != groupFilter {
			continue
		}
		if needle != "" &&
			!strings.Contains(strings.ToLower(cmd.Trigger), needle) &&
			!strings.Contains(strings.ToLower(cmd.Response), needle) &&
			!strings.Contains(strings.ToLower(cmd.Group), needle) {
			continue
		}
		out = append(out, cmd)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	groups := make([]string, 0, len(groupSet))
	for g := range groupSet {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	return out, groups, nil
}

func (s *Store) GetCommandByTrigger(ctx context.Context, trigger string) (Command, bool, error) {
	t := strings.ToLower(strings.TrimSpace(trigger))
	s.mu.Lock()
	defer s.mu.Unlock()
	cmd, err := scanCommand(s.db.QueryRowContext(ctx, `SELECT `+commandCols+` FROM bot_commands WHERE trigger = ?`, t))
	if errors.Is(err, sql.ErrNoRows) {
		return Command{}, false, nil
	}
	if err != nil {
		return Command{}, false, err
	}
	return cmd, true, nil
}

func (s *Store) CreateCommand(ctx context.Context, c Command) (Command, error) {
	trig, resp, grp, err := validateCommandFields(c.Trigger, c.Response, c.Group, c.Permission, c.CooldownGlobal, c.CooldownUser)
	if err != nil {
		return Command{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_commands`).Scan(&count); err != nil {
		return Command{}, err
	}
	if count >= maxCommands {
		return Command{}, fmt.Errorf("%w: command limit reached", ErrInvalid)
	}
	var dup int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_commands WHERE trigger = ?`, trig).Scan(&dup); err != nil {
		return Command{}, err
	}
	if dup > 0 {
		return Command{}, ErrExists
	}
	now := time.Now().UTC().Format(time.RFC3339)
	id := newID("cmd")
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO bot_commands (id, trigger, response, group_name, permission, cooldown_global, cooldown_user, enabled, usage_count, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
	`, id, trig, resp, grp, string(c.Permission), c.CooldownGlobal, c.CooldownUser, boolToInt(c.Enabled), now, now); err != nil {
		return Command{}, err
	}
	return Command{
		ID:             id,
		Trigger:        trig,
		Response:       resp,
		Group:          grp,
		Permission:     c.Permission,
		CooldownGlobal: c.CooldownGlobal,
		CooldownUser:   c.CooldownUser,
		Enabled:        c.Enabled,
		UsageCount:     0,
		CreatedAt:      now,
		UpdatedAt:      now,
	}, nil
}

func (s *Store) UpdateCommand(ctx context.Context, id string, c Command) (Command, error) {
	trig, resp, grp, err := validateCommandFields(c.Trigger, c.Response, c.Group, c.Permission, c.CooldownGlobal, c.CooldownUser)
	if err != nil {
		return Command{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := scanCommand(s.db.QueryRowContext(ctx, `SELECT `+commandCols+` FROM bot_commands WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Command{}, ErrNotFound
	} else if err != nil {
		return Command{}, err
	}
	var dup int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_commands WHERE trigger = ? AND id != ?`, trig, id).Scan(&dup); err != nil {
		return Command{}, err
	}
	if dup > 0 {
		return Command{}, ErrExists
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, `
		UPDATE bot_commands SET trigger = ?, response = ?, group_name = ?, permission = ?, cooldown_global = ?, cooldown_user = ?, enabled = ?, updated_at = ?
		WHERE id = ?
	`, trig, resp, grp, string(c.Permission), c.CooldownGlobal, c.CooldownUser, boolToInt(c.Enabled), now, id); err != nil {
		return Command{}, err
	}
	return Command{
		ID:             id,
		Trigger:        trig,
		Response:       resp,
		Group:          grp,
		Permission:     c.Permission,
		CooldownGlobal: c.CooldownGlobal,
		CooldownUser:   c.CooldownUser,
		Enabled:        c.Enabled,
		UsageCount:     cur.UsageCount,
		CreatedAt:      cur.CreatedAt,
		UpdatedAt:      now,
	}, nil
}

func (s *Store) DeleteCommand(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM bot_commands WHERE id = ?`, id)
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

func (s *Store) IncrementUsage(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE bot_commands SET usage_count = usage_count + 1 WHERE id = ?`, id)
	return err
}

func scanTimer(sc interface{ Scan(...any) error }) (Timer, error) {
	var (
		t          Timer
		liveInt    int
		enabledInt int
	)
	if err := sc.Scan(&t.ID, &t.Name, &t.Message, &t.IntervalSeconds, &t.MinChatLines, &liveInt, &enabledInt, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return Timer{}, err
	}
	t.OnlyWhenLive = liveInt != 0
	t.Enabled = enabledInt != 0
	return t, nil
}

const timerCols = `id, name, message, interval_seconds, min_chat_lines, only_when_live, enabled, created_at, updated_at`

func validateTimerFields(t Timer) (string, string, error) {
	name, ok := cleanText(t.Name, maxTimerNameRunes, false)
	if !ok {
		return "", "", fmt.Errorf("%w: invalid timer name", ErrInvalid)
	}
	msg, ok := cleanText(t.Message, maxResponseRunes, false)
	if !ok {
		return "", "", fmt.Errorf("%w: invalid timer message", ErrInvalid)
	}
	if t.IntervalSeconds < minTimerSec || t.IntervalSeconds > maxTimerSec {
		return "", "", fmt.Errorf("%w: intervalSeconds must be %d..%d", ErrInvalid, minTimerSec, maxTimerSec)
	}
	if t.MinChatLines < 0 || t.MinChatLines > maxMinChatLines {
		return "", "", fmt.Errorf("%w: minChatLines must be 0..%d", ErrInvalid, maxMinChatLines)
	}
	return name, msg, nil
}

func (s *Store) ListTimers(ctx context.Context) ([]Timer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+timerCols+` FROM bot_timers ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Timer, 0)
	for rows.Next() {
		t, err := scanTimer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) CreateTimer(ctx context.Context, t Timer) (Timer, error) {
	name, msg, err := validateTimerFields(t)
	if err != nil {
		return Timer{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_timers`).Scan(&count); err != nil {
		return Timer{}, err
	}
	if count >= maxTimers {
		return Timer{}, fmt.Errorf("%w: timer limit reached", ErrInvalid)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	id := newID("tmr")
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO bot_timers (id, name, message, interval_seconds, min_chat_lines, only_when_live, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, name, msg, t.IntervalSeconds, t.MinChatLines, boolToInt(t.OnlyWhenLive), boolToInt(t.Enabled), now, now); err != nil {
		return Timer{}, err
	}
	return Timer{
		ID:              id,
		Name:            name,
		Message:         msg,
		IntervalSeconds: t.IntervalSeconds,
		MinChatLines:    t.MinChatLines,
		OnlyWhenLive:    t.OnlyWhenLive,
		Enabled:         t.Enabled,
		CreatedAt:       now,
		UpdatedAt:       now,
	}, nil
}

func (s *Store) UpdateTimer(ctx context.Context, id string, t Timer) (Timer, error) {
	name, msg, err := validateTimerFields(t)
	if err != nil {
		return Timer{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := scanTimer(s.db.QueryRowContext(ctx, `SELECT `+timerCols+` FROM bot_timers WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Timer{}, ErrNotFound
	} else if err != nil {
		return Timer{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, `
		UPDATE bot_timers SET name = ?, message = ?, interval_seconds = ?, min_chat_lines = ?, only_when_live = ?, enabled = ?, updated_at = ?
		WHERE id = ?
	`, name, msg, t.IntervalSeconds, t.MinChatLines, boolToInt(t.OnlyWhenLive), boolToInt(t.Enabled), now, id); err != nil {
		return Timer{}, err
	}
	return Timer{
		ID:              id,
		Name:            name,
		Message:         msg,
		IntervalSeconds: t.IntervalSeconds,
		MinChatLines:    t.MinChatLines,
		OnlyWhenLive:    t.OnlyWhenLive,
		Enabled:         t.Enabled,
		CreatedAt:       cur.CreatedAt,
		UpdatedAt:       now,
	}, nil
}

func (s *Store) DeleteTimer(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM bot_timers WHERE id = ?`, id)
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

func (s *Store) ensureRepliesLocked(ctx context.Context) error {
	now := time.Now().UTC().Format(time.RFC3339)
	for _, spec := range defaultReplies {
		if _, err := s.db.ExecContext(ctx, `
			INSERT OR IGNORE INTO bot_event_replies (event_type, template, enabled, updated_at)
			VALUES (?, ?, 0, ?)
		`, spec.EventType, spec.Template, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ListReplies(ctx context.Context) ([]EventReply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listRepliesLocked(ctx)
}

func (s *Store) listRepliesLocked(ctx context.Context) ([]EventReply, error) {
	if err := s.ensureRepliesLocked(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT event_type, template, enabled, updated_at FROM bot_event_replies`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byType := make(map[string]EventReply, len(defaultReplies))
	for rows.Next() {
		var (
			r          EventReply
			enabledInt int
		)
		if err := rows.Scan(&r.EventType, &r.Template, &enabledInt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Enabled = enabledInt != 0
		r.Label = replyLabels[r.EventType]
		byType[r.EventType] = r
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]EventReply, 0, len(defaultReplies))
	for _, spec := range defaultReplies {
		if r, ok := byType[spec.EventType]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *Store) UpdateReplies(ctx context.Context, items []EventReply) ([]EventReply, error) {
	type cleanedReply struct {
		eventType string
		template  string
		enabled   bool
	}
	cleaned := make([]cleanedReply, 0, len(items))
	for _, item := range items {
		et := strings.ToLower(strings.TrimSpace(item.EventType))
		if _, ok := replyLabels[et]; !ok {
			return nil, fmt.Errorf("%w: unknown event type %q", ErrInvalid, item.EventType)
		}
		tpl, ok := cleanText(item.Template, maxResponseRunes, true)
		if !ok {
			return nil, fmt.Errorf("%w: invalid template for %s", ErrInvalid, et)
		}
		cleaned = append(cleaned, cleanedReply{eventType: et, template: tpl, enabled: item.Enabled})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureRepliesLocked(ctx); err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, item := range cleaned {
		if _, err := tx.ExecContext(ctx, `
			UPDATE bot_event_replies SET template = ?, enabled = ?, updated_at = ?
			WHERE event_type = ?
		`, item.template, boolToInt(item.enabled), now, item.eventType); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.listRepliesLocked(ctx)
}
