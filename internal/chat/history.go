package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

const (
	DefaultHistoryLimit = 10000
	defaultPageLimit    = 50
	maxPageLimit        = 200
)

type HistoryMessage struct {
	Message
	Seq     int64 `json:"seq"`
	Deleted bool  `json:"deleted"`
	IsBot   bool  `json:"isBot"`
}

type HistoryQuery struct {
	Query          string
	Author         string
	Kind           string
	IncludeBots    bool
	IncludeDeleted bool
	BotLogins      []string
	Before         int64
	Limit          int
}

type HistoryPage struct {
	Messages   []HistoryMessage `json:"messages"`
	HasMore    bool             `json:"hasMore"`
	NextBefore int64            `json:"nextBefore,omitempty"`
	Total      int              `json:"total"`
}

type HistoryStore struct {
	db      *sql.DB
	mu      sync.Mutex
	maxRows int
}

// NewHistoryStore wraps db for bounded chat history persistence.
func NewHistoryStore(db *sql.DB, maxRows int) *HistoryStore {
	if maxRows <= 0 {
		maxRows = DefaultHistoryLimit
	}
	return &HistoryStore{db: db, maxRows: maxRows}
}

// Save persists a chat message (ignoring duplicate IDs) and enforces the maxRows retention cap.
func (s *HistoryStore) Save(ctx context.Context, msg Message) error {
	badgesJSON := "[]"
	if len(msg.Badges) > 0 {
		b, err := json.Marshal(msg.Badges)
		if err != nil {
			return err
		}
		badgesJSON = string(b)
	}
	emotesJSON := "[]"
	if len(msg.Emotes) > 0 {
		b, err := json.Marshal(msg.Emotes)
		if err != nil {
			return err
		}
		emotesJSON = string(b)
	}
	replyJSON := ""
	if msg.ReplyTo != nil {
		b, err := json.Marshal(msg.ReplyTo)
		if err != nil {
			return err
		}
		replyJSON = string(b)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO chat_messages
			(id, source, author, login, color, badges_json, text, emotes_json, reply_json, timestamp, kind, deleted)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)
	`, msg.ID, msg.Source, msg.Author, strings.ToLower(msg.Login), msg.Color, badgesJSON, msg.Text, emotesJSON, replyJSON, msg.Timestamp, msg.Kind); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM chat_messages
		WHERE seq <= (
			SELECT seq FROM chat_messages
			ORDER BY seq DESC
			LIMIT 1 OFFSET ?
		)
	`, s.maxRows); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *HistoryStore) MarkDeleted(ctx context.Context, messageID string) error {
	if messageID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE chat_messages SET deleted = 1 WHERE id = ?`, messageID)
	return err
}

func (s *HistoryStore) MarkDeletedByLogin(ctx context.Context, login string) error {
	key := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(login), "@"))
	if key == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE chat_messages SET deleted = 1 WHERE login = ?`, key)
	return err
}

func (s *HistoryStore) MarkAllDeleted(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE chat_messages SET deleted = 1 WHERE deleted = 0`)
	return err
}

func (s *HistoryStore) Clear(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM chat_messages`)
	return err
}

func (s *HistoryStore) Query(ctx context.Context, q HistoryQuery) (HistoryPage, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = defaultPageLimit
	} else if limit > maxPageLimit {
		limit = maxPageLimit
	}
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	authorNeedle := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(q.Author), "@"))

	botSet := make(map[string]struct{}, len(q.BotLogins))
	botArgs := make([]any, 0, len(q.BotLogins))
	for _, b := range q.BotLogins {
		key := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(b), "@"))
		if key == "" {
			continue
		}
		if _, exists := botSet[key]; exists {
			continue
		}
		botSet[key] = struct{}{}
		botArgs = append(botArgs, key)
	}

	var conds []string
	var args []any
	if q.Kind != "" {
		conds = append(conds, `kind = ?`)
		args = append(args, q.Kind)
	}
	if !q.IncludeDeleted {
		conds = append(conds, `deleted = 0`)
	}
	if !q.IncludeBots && len(botArgs) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(botArgs)), ",")
		conds = append(conds, `(CASE WHEN login != '' THEN login ELSE LOWER(author) END) NOT IN (`+placeholders+`)`)
		args = append(args, botArgs...)
	}

	whereSQL := ""
	if len(conds) > 0 {
		whereSQL = " WHERE " + strings.Join(conds, " AND ")
	}

	out := make([]HistoryMessage, 0)
	isBotRow := func(login, author string) bool {
		if len(botSet) == 0 {
			return false
		}
		key := login
		if key == "" {
			key = strings.ToLower(author)
		}
		_, ok := botSet[key]
		return ok
	}

	// Fast SQL-only path when no Unicode text/author search is active.
	if needle == "" && authorNeedle == "" {
		var total int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_messages`+whereSQL, args...).Scan(&total); err != nil {
			return HistoryPage{}, err
		}
		pageConds := append([]string{}, conds...)
		pageArgs := append([]any{}, args...)
		if q.Before > 0 {
			pageConds = append(pageConds, `seq < ?`)
			pageArgs = append(pageArgs, q.Before)
		}
		pageWhere := ""
		if len(pageConds) > 0 {
			pageWhere = " WHERE " + strings.Join(pageConds, " AND ")
		}
		pageArgs = append(pageArgs, limit+1)
		rows, err := s.db.QueryContext(ctx, `
			SELECT seq, id, source, author, login, color, badges_json, text, emotes_json, reply_json, timestamp, kind, deleted
			FROM chat_messages`+pageWhere+` ORDER BY seq DESC LIMIT ?`, pageArgs...)
		if err != nil {
			return HistoryPage{}, err
		}
		defer rows.Close()

		hasMore := false
		for rows.Next() {
			row, err := scanHistoryRow(rows)
			if err != nil {
				return HistoryPage{}, err
			}
			if len(out) >= limit {
				hasMore = true
				break
			}
			row.IsBot = isBotRow(row.Login, row.Author)
			out = append(out, row)
		}
		if err := rows.Err(); err != nil {
			return HistoryPage{}, err
		}
		var nextBefore int64
		if hasMore && len(out) > 0 {
			nextBefore = out[len(out)-1].Seq
		}
		return HistoryPage{
			Messages:   out,
			HasMore:    hasMore,
			NextBefore: nextBefore,
			Total:      total,
		}, nil
	}

	// SQLite LIKE/LOWER are ASCII-only, so match text/author filters in Go for full Unicode support.
	rows, err := s.db.QueryContext(ctx, `
		SELECT seq, id, source, author, login, color, badges_json, text, emotes_json, reply_json, timestamp, kind, deleted
		FROM chat_messages`+whereSQL+` ORDER BY seq DESC`, args...)
	if err != nil {
		return HistoryPage{}, err
	}
	defer rows.Close()

	total := 0
	hasMore := false
	for rows.Next() {
		var (
			seq        int64
			id         string
			source     string
			author     string
			login      string
			color      string
			badgesJSON string
			text       string
			emotesJSON string
			replyJSON  string
			timestamp  string
			kind       string
			deletedInt int
		)
		if err := rows.Scan(&seq, &id, &source, &author, &login, &color, &badgesJSON, &text, &emotesJSON, &replyJSON, &timestamp, &kind, &deletedInt); err != nil {
			return HistoryPage{}, err
		}
		authorLower := strings.ToLower(author)
		if authorNeedle != "" && !strings.Contains(login, authorNeedle) && !strings.Contains(authorLower, authorNeedle) {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(text), needle) && !strings.Contains(authorLower, needle) && !strings.Contains(login, needle) {
			continue
		}
		total++
		if q.Before > 0 && seq >= q.Before {
			continue
		}
		if len(out) >= limit {
			hasMore = true
			continue
		}
		item, err := buildHistoryMessage(seq, id, source, author, login, color, badgesJSON, text, emotesJSON, replyJSON, timestamp, kind, deletedInt)
		if err != nil {
			return HistoryPage{}, err
		}
		item.IsBot = isBotRow(login, author)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return HistoryPage{}, err
	}
	var nextBefore int64
	if hasMore && len(out) > 0 {
		nextBefore = out[len(out)-1].Seq
	}
	return HistoryPage{
		Messages:   out,
		HasMore:    hasMore,
		NextBefore: nextBefore,
		Total:      total,
	}, nil
}

func scanHistoryRow(rows *sql.Rows) (HistoryMessage, error) {
	var (
		seq        int64
		id         string
		source     string
		author     string
		login      string
		color      string
		badgesJSON string
		text       string
		emotesJSON string
		replyJSON  string
		timestamp  string
		kind       string
		deletedInt int
	)
	if err := rows.Scan(&seq, &id, &source, &author, &login, &color, &badgesJSON, &text, &emotesJSON, &replyJSON, &timestamp, &kind, &deletedInt); err != nil {
		return HistoryMessage{}, err
	}
	return buildHistoryMessage(seq, id, source, author, login, color, badgesJSON, text, emotesJSON, replyJSON, timestamp, kind, deletedInt)
}

func buildHistoryMessage(seq int64, id, source, author, login, color, badgesJSON, text, emotesJSON, replyJSON, timestamp, kind string, deletedInt int) (HistoryMessage, error) {
	var badges []string
	if badgesJSON != "" && badgesJSON != "[]" {
		if err := json.Unmarshal([]byte(badgesJSON), &badges); err != nil {
			return HistoryMessage{}, err
		}
	}
	var emotes []Emote
	if emotesJSON != "" && emotesJSON != "[]" {
		if err := json.Unmarshal([]byte(emotesJSON), &emotes); err != nil {
			return HistoryMessage{}, err
		}
	}
	var reply *Reply
	if replyJSON != "" {
		var r Reply
		if err := json.Unmarshal([]byte(replyJSON), &r); err != nil {
			return HistoryMessage{}, err
		}
		reply = &r
	}
	return HistoryMessage{
		Message: Message{
			ID:        id,
			Source:    source,
			Author:    author,
			Login:     login,
			Color:     color,
			Badges:    badges,
			Text:      text,
			Emotes:    emotes,
			ReplyTo:   reply,
			Timestamp: timestamp,
			Kind:      kind,
		},
		Seq:     seq,
		Deleted: deletedInt != 0,
	}, nil
}

func parseQueryBool(raw string, fallback bool) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return fallback, true
	case "true", "1":
		return true, true
	case "false", "0":
		return false, true
	default:
		return false, false
	}
}

func registerHistoryRoutes(mux *http.ServeMux, store *HistoryStore, bots *BotFilter) {
	mux.HandleFunc("GET /chat/history", func(w http.ResponseWriter, r *http.Request) {
		params := r.URL.Query()
		kind := strings.TrimSpace(params.Get("kind"))
		switch kind {
		case "", "chat", "action", "system":
		default:
			http.Error(w, "Invalid kind filter", http.StatusBadRequest)
			return
		}
		includeBots, ok := parseQueryBool(params.Get("includeBots"), false)
		if !ok {
			http.Error(w, "Invalid includeBots parameter", http.StatusBadRequest)
			return
		}
		includeDeleted, ok := parseQueryBool(params.Get("includeDeleted"), true)
		if !ok {
			http.Error(w, "Invalid includeDeleted parameter", http.StatusBadRequest)
			return
		}
		limit := defaultPageLimit
		if raw := strings.TrimSpace(params.Get("limit")); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v < 1 || v > maxPageLimit {
				http.Error(w, "Invalid limit parameter", http.StatusBadRequest)
				return
			}
			limit = v
		}
		var before int64
		if raw := strings.TrimSpace(params.Get("before")); raw != "" {
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || v <= 0 {
				http.Error(w, "Invalid before parameter", http.StatusBadRequest)
				return
			}
			before = v
		}
		page, err := store.Query(r.Context(), HistoryQuery{
			Query:          params.Get("q"),
			Author:         params.Get("author"),
			Kind:           kind,
			IncludeBots:    includeBots,
			IncludeDeleted: includeDeleted,
			BotLogins:      bots.Effective(),
			Before:         before,
			Limit:          limit,
		})
		if err != nil {
			http.Error(w, "Could not query chat history", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(page)
	})
	mux.HandleFunc("DELETE /chat/history", func(w http.ResponseWriter, r *http.Request) {
		if err := store.Clear(r.Context()); err != nil {
			http.Error(w, "Could not clear chat history", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
