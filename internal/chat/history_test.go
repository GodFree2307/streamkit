package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

func TestHistoryPersistsAcrossReopenAndEnforcesRetentionCap(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "history.db")
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	store := NewHistoryStore(db, 3)

	sameTS := "2026-12-30T18:00:00Z"
	msgs := []Message{
		{ID: "m1", Source: "demo", Author: "One", Text: "first", Timestamp: sameTS, Kind: "chat"},
		{
			ID:        "m2",
			Source:    "twitch",
			Author:    "Two",
			Login:     "TwoUser",
			Color:     "#11AA22",
			Badges:    []string{"moderator", "subscriber"},
			Text:      "second\nline with Kappa",
			Emotes:    []Emote{{ID: "25", Name: "Kappa", URL: "https://static-cdn.jtvnw.net/emoticons/v2/25/default/dark/2.0", Start: 17, End: 22}},
			ReplyTo:   &Reply{MessageID: "m1", Author: "One", Text: "first"},
			Timestamp: sameTS,
			Kind:      "action",
		},
		{ID: "m2", Source: "twitch", Author: "Dup", Text: "duplicate should be ignored", Timestamp: sameTS, Kind: "chat"},
		{ID: "m3", Source: "demo", Author: "Three", Text: "third", Timestamp: sameTS, Kind: "system"},
		{ID: "m4", Source: "demo", Author: "Four", Text: "fourth", Timestamp: sameTS, Kind: "chat"},
	}
	for _, m := range msgs {
		if err := store.Save(ctx, m); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	store2 := NewHistoryStore(reopened, 3)
	page, err := store2.Query(ctx, HistoryQuery{IncludeBots: true, IncludeDeleted: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 3 || len(page.Messages) != 3 || page.HasMore {
		t.Fatalf("unexpected page after reopen: total=%d len=%d hasMore=%v", page.Total, len(page.Messages), page.HasMore)
	}
	// Ordered newest seq first; m1 was pruned by the 3-row retention cap.
	if page.Messages[0].ID != "m4" || page.Messages[1].ID != "m3" || page.Messages[2].ID != "m2" {
		t.Fatalf("unexpected order: %s, %s, %s", page.Messages[0].ID, page.Messages[1].ID, page.Messages[2].ID)
	}
	m2 := page.Messages[2]
	if m2.Login != "twouser" || m2.Color != "#11AA22" || m2.Kind != "action" || m2.Text != "second\nline with Kappa" {
		t.Fatalf("m2 fields mismatch: %+v", m2)
	}
	if !slices.Equal(m2.Badges, []string{"moderator", "subscriber"}) {
		t.Fatalf("m2 badges = %v", m2.Badges)
	}
	if len(m2.Emotes) != 1 || m2.Emotes[0].ID != "25" || m2.Emotes[0].Start != 17 || m2.Emotes[0].End != 22 {
		t.Fatalf("m2 emotes = %+v", m2.Emotes)
	}
	if m2.ReplyTo == nil || m2.ReplyTo.MessageID != "m1" || m2.ReplyTo.Author != "One" || m2.ReplyTo.Text != "first" {
		t.Fatalf("m2 reply = %+v", m2.ReplyTo)
	}
}

func TestHistorySoftDeletesSingleUserAndClear(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := NewHistoryStore(db, 100)

	for _, m := range []Message{
		{ID: "d1", Source: "twitch", Author: "Alice", Login: "alice", Text: "one", Timestamp: "2026-12-30T18:00:00Z", Kind: "chat"},
		{ID: "d2", Source: "twitch", Author: "Bob", Login: "bob", Text: "two", Timestamp: "2026-12-30T18:00:01Z", Kind: "chat"},
		{ID: "d3", Source: "twitch", Author: "Bob", Login: "bob", Text: "three", Timestamp: "2026-12-30T18:00:02Z", Kind: "chat"},
		{ID: "d4", Source: "twitch", Author: "Cara", Login: "cara", Text: "four", Timestamp: "2026-12-30T18:00:03Z", Kind: "chat"},
	} {
		if err := store.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	if err := store.MarkDeleted(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeletedByLogin(ctx, "@Bob"); err != nil {
		t.Fatal(err)
	}

	visible, err := store.Query(ctx, HistoryQuery{IncludeBots: true, IncludeDeleted: false, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if visible.Total != 1 || visible.Messages[0].ID != "d4" {
		t.Fatalf("visible = %+v, want only d4", visible)
	}

	all, err := store.Query(ctx, HistoryQuery{IncludeBots: true, IncludeDeleted: true, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if all.Total != 4 {
		t.Fatalf("all total = %d, want 4", all.Total)
	}
	for _, msg := range all.Messages {
		wantDeleted := msg.ID != "d4"
		if msg.Deleted != wantDeleted {
			t.Errorf("msg %s deleted=%v, want %v", msg.ID, msg.Deleted, wantDeleted)
		}
	}

	if err := store.MarkAllDeleted(ctx); err != nil {
		t.Fatal(err)
	}
	noneVisible, err := store.Query(ctx, HistoryQuery{IncludeBots: true, IncludeDeleted: false, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if noneVisible.Total != 0 || len(noneVisible.Messages) != 0 {
		t.Fatalf("expected 0 non-deleted messages after MarkAllDeleted, got %+v", noneVisible)
	}
}

func TestHistorySearchUnicodeAuthorKindBotsAndPagination(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	store := NewHistoryStore(db, 100)
	bots, err := NewBotFilter(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerHistoryRoutes(mux, store, bots)

	seed := []Message{
		{ID: "s1", Source: "demo", Author: "Алиса", Text: "Привет 100%_test!", Timestamp: "2026-12-30T18:00:01Z", Kind: "chat"},
		{ID: "s2", Source: "demo", Author: "Nightbot", Text: "Привет от бота", Timestamp: "2026-12-30T18:00:02Z", Kind: "chat"},
		{ID: "s3", Source: "twitch", Author: "Helper", Login: "streamelements", Text: "Стрим идёт", Timestamp: "2026-12-30T18:00:03Z", Kind: "system"},
		{ID: "s4", Source: "twitch", Author: "Bob", Login: "bob", Text: "прыгает высоко", Timestamp: "2026-12-30T18:00:04Z", Kind: "action"},
		{ID: "s5", Source: "demo", Author: "Алиса", Text: "второе сообщение", Timestamp: "2026-12-30T18:00:05Z", Kind: "chat"},
		{ID: "s6", Source: "demo", Author: "Charlie", Text: "привет чат", Timestamp: "2026-12-30T18:00:06Z", Kind: "chat"},
	}
	for _, m := range seed {
		if err := store.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	getPage := func(rawQuery string) HistoryPage {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/chat/history?"+rawQuery, nil))
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET ?%s status=%d cache=%q body=%s", rawQuery, w.Code, w.Header().Get("Cache-Control"), w.Body.String())
		}
		var page HistoryPage
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}

	// Cyrillic case-insensitive search hides bots by default.
	q := url.Values{"q": {"ПРИВЕТ"}}
	p := getPage(q.Encode())
	if p.Total != 2 || len(p.Messages) != 2 || p.Messages[0].ID != "s6" || p.Messages[1].ID != "s1" {
		t.Fatalf("unicode search without bots = %+v", p)
	}

	// includeBots=true includes Nightbot and flags isBot.
	q.Set("includeBots", "true")
	p = getPage(q.Encode())
	if p.Total != 3 || p.Messages[1].ID != "s2" || !p.Messages[1].IsBot {
		t.Fatalf("unicode search with bots = %+v", p)
	}

	// Literal SQL wildcard characters % and _ must not act as wildcards.
	q = url.Values{"q": {"100%_test"}}
	p = getPage(q.Encode())
	if p.Total != 1 || p.Messages[0].ID != "s1" {
		t.Fatalf("literal wildcard search = %+v", p)
	}

	// Author filter strips leading '@' and matches substring/login.
	p = getPage(url.Values{"author": {"@алис"}}.Encode())
	if p.Total != 2 || p.Messages[0].ID != "s5" || p.Messages[1].ID != "s1" {
		t.Fatalf("author search = %+v", p)
	}
	p = getPage(url.Values{"author": {"streamelements"}, "includeBots": {"true"}}.Encode())
	if p.Total != 1 || p.Messages[0].ID != "s3" || !p.Messages[0].IsBot {
		t.Fatalf("bot login search = %+v", p)
	}

	// Kind filter.
	p = getPage(url.Values{"kind": {"action"}}.Encode())
	if p.Total != 1 || p.Messages[0].ID != "s4" {
		t.Fatalf("kind filter = %+v", p)
	}

	// Cursor pagination across non-bot rows (s6, s5, s4, s1) with limit=2.
	p1 := getPage("limit=2")
	if p1.Total != 4 || !p1.HasMore || p1.NextBefore == 0 || len(p1.Messages) != 2 || p1.Messages[0].ID != "s6" || p1.Messages[1].ID != "s5" {
		t.Fatalf("page 1 = %+v", p1)
	}
	p2 := getPage(fmt.Sprintf("limit=2&before=%d", p1.NextBefore))
	if p2.Total != 4 || p2.HasMore || p2.NextBefore != 0 || len(p2.Messages) != 2 || p2.Messages[0].ID != "s4" || p2.Messages[1].ID != "s1" {
		t.Fatalf("page 2 = %+v", p2)
	}

	// Validation errors.
	for _, bad := range []string{"kind=whisper", "includeBots=maybe", "includeDeleted=nope", "limit=0", "limit=201", "limit=abc", "before=0", "before=-5", "before=xyz"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/chat/history?"+bad, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("query %q status=%d, want 400", bad, w.Code)
		}
	}

	// DELETE /chat/history clears all rows.
	dw := httptest.NewRecorder()
	mux.ServeHTTP(dw, httptest.NewRequest(http.MethodDelete, "/chat/history", nil))
	if dw.Code != http.StatusNoContent {
		t.Fatalf("DELETE status=%d, want 204", dw.Code)
	}
	empty := getPage("includeBots=true")
	if empty.Total != 0 || len(empty.Messages) != 0 || empty.Messages == nil {
		t.Fatalf("after DELETE page = %+v", empty)
	}
}
