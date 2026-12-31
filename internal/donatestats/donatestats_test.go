package donatestats

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

type mockSender struct {
	mu   sync.Mutex
	msgs []string
}

func (m *mockSender) SendMessage(text string) bool {
	m.mu.Lock()
	m.msgs = append(m.msgs, text)
	m.mu.Unlock()
	return true
}

func (m *mockSender) list() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.msgs))
	copy(out, m.msgs)
	return out
}

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "ds.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func insertDonationRow(t *testing.T, db *sql.DB, id, donor string, amount float64, cur, msg string, isGift, isTest, excluded int, createdAt string) {
	t.Helper()
	base := donations.ConvertToBase(amount, cur, "RUB")
	_, err := db.Exec(`
		INSERT INTO donations (
			id, provider, external_id, donor_name, amount, currency, amount_base,
			message, is_gift, gift_name, gift_image_url, gift_price,
			is_test, excluded, created_at, raw_json
		) VALUES (?, 'donationalerts', ?, ?, ?, ?, ?, ?, ?, '', '', 0, ?, ?, ?, '{}')`,
		id, "ext-"+id, donor, amount, cur, base, msg, isGift, isTest, excluded, createdAt,
	)
	if err != nil {
		t.Fatal(err)
	}
}

func TestWindowBoundsAcrossTimezones(t *testing.T) {
	// 2026-12-31 22:30:00 UTC is:
	// - 2026-12-31 22:30 UTC
	// - 2027-01-01 01:30 Europe/Moscow (UTC+3) -> Friday Jan 1, 2027
	// - 2027-01-01 03:30 Asia/Almaty (UTC+5)   -> Friday Jan 1, 2027
	// - 2026-12-31 17:30 America/New_York (UTC-5) -> Thursday Dec 31, 2026
	now := time.Date(2026, 12, 31, 22, 30, 0, 0, time.UTC)

	tests := []struct {
		name      string
		tz        string
		window    string
		wantStart string
	}{
		{"utc today", "UTC", WindowToday, "2026-12-31T00:00:00Z"},
		{"moscow today rolled year", "Europe/Moscow", WindowToday, "2026-12-31T21:00:00Z"},
		{"almaty today rolled year", "Asia/Almaty", WindowToday, "2026-12-31T19:00:00Z"},
		{"ny today", "America/New_York", WindowToday, "2026-12-31T05:00:00Z"},
		{"moscow month jan 2027", "Europe/Moscow", WindowMonth, "2026-12-31T21:00:00Z"},
		{"ny month dec 2026", "America/New_York", WindowMonth, "2026-12-01T05:00:00Z"},
		{"utc week monday", "UTC", WindowWeek, "2026-12-28T00:00:00Z"},
		{"almaty week monday", "Asia/Almaty", WindowWeek, "2026-12-27T19:00:00Z"},
		{"last 7d", "UTC", WindowLast7d, "2026-12-24T22:30:00Z"},
		{"last 30d", "UTC", WindowLast30d, "2026-12-01T22:30:00Z"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			loc := ResolveLocation(tc.tz)
			start, end := WindowBounds(tc.window, now, loc, time.Time{}, time.Time{})
			if !end.IsZero() {
				t.Fatalf("unexpected non-zero end: %v", end)
			}
			if got := start.UTC().Format(time.RFC3339); got != tc.wantStart {
				t.Fatalf("start = %s, want %s", got, tc.wantStart)
			}
		})
	}

	// All time returns zero bounds.
	if s, e := WindowBounds(WindowAll, now, time.UTC, time.Time{}, time.Time{}); !s.IsZero() || !e.IsZero() {
		t.Fatalf("WindowAll bounds = %v, %v; want zero", s, e)
	}

	// Mixed RFC3339 offsets compare accurately against UTC window bounds.
	rows := []DonationRow{
		{ID: "1", DonorName: "Alice", Amount: 100, Currency: "RUB", CreatedAt: parseTimestamp("2026-12-31T23:55:00+03:00")}, // 20:55Z -> before Moscow Jan 1 (21:00Z)
		{ID: "2", DonorName: "Bob", Amount: 200, Currency: "RUB", CreatedAt: parseTimestamp("2027-01-01T00:05:00+03:00")},   // 21:05Z -> inside Moscow Jan 1 (21:00Z)
	}
	w := DefaultWidget()
	w.Window = WindowToday
	w.Timezone = "Europe/Moscow"
	data := Aggregate(rows, w, Curation{}, now, time.Time{}, time.Time{})
	if len(data.Blocks) != 1 || data.Blocks[0].TotalAmount != 200 || data.Blocks[0].DonationCount != 1 {
		t.Fatalf("moscow mixed-offset aggregate = %+v, want total=200 count=1", data.Blocks)
	}
}

func TestAliasMergeHiddenAndAnonymousFiltering(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	db := openTestDB(t)
	ctx := context.Background()

	// Create optional 2.5 curation tables to verify SQLite integration seamlessly.
	if _, err := db.Exec(`
		CREATE TABLE donor_aliases (alias_name TEXT PRIMARY KEY, canonical_name TEXT NOT NULL);
		CREATE TABLE donor_flags (donor_name TEXT PRIMARY KEY, hidden INTEGER NOT NULL DEFAULT 0);
		INSERT INTO donor_aliases (alias_name, canonical_name) VALUES ('alicesecond', 'AliceMain');
		INSERT INTO donor_aliases (alias_name, canonical_name) VALUES ('alicetwitch', 'AliceSecond');
		INSERT INTO donor_flags (donor_name, hidden) VALUES ('secretwhale', 1);
	`); err != nil {
		t.Fatal(err)
	}

	insertDonationRow(t, db, "d1", "AliceTwitch", 300, "RUB", "first", 0, 0, 0, "2026-12-31T10:00:00Z")
	insertDonationRow(t, db, "d2", "AliceSecond", 10, "USD", "second", 0, 0, 0, "2026-12-31T10:05:00Z") // 10 * 95 = 950 RUB
	insertDonationRow(t, db, "d3", "SecretWhale", 9999, "RUB", "hidden", 0, 0, 0, "2026-12-31T10:10:00Z")
	insertDonationRow(t, db, "d4", "", 500, "RUB", "anon msg", 0, 0, 0, "2026-12-31T10:15:00Z")
	insertDonationRow(t, db, "d5", "TestGuy", 5000, "RUB", "test", 0, 1, 0, "2026-12-31T10:20:00Z")
	insertDonationRow(t, db, "d6", "ExcludedGuy", 5000, "RUB", "excluded", 0, 0, 1, "2026-12-31T10:25:00Z")
	insertDonationRow(t, db, "d7", "VeryLongNicknameHere", 150, "RUB", "long", 0, 0, 0, "2026-12-31T10:30:00Z")

	store := NewStore(db, func() time.Time { return now })
	rows, err := store.LoadDonations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 {
		t.Fatalf("LoadDonations returned %d rows, want 5 (test and excluded filtered out)", len(rows))
	}
	cur := store.LoadCuration(ctx)

	w := DefaultWidget()
	w.Window = WindowAll
	w.ShowAnonymous = false
	w.MaxNameLength = 10
	data := Aggregate(rows, w, cur, now, time.Time{}, time.Time{})
	block := data.Blocks[0]
	if len(block.Entries) != 2 {
		t.Fatalf("entries = %+v, want 2 (AliceMain + truncated long name)", block.Entries)
	}
	if block.Entries[0].DonorName != "AliceMain" || block.Entries[0].Amount != 1250 || block.Entries[0].Count != 2 {
		t.Fatalf("top donor = %+v, want AliceMain 1250 count=2", block.Entries[0])
	}
	if got := []rune(block.Entries[1].DonorName); len(got) != 10 || got[len(got)-1] != '…' {
		t.Fatalf("truncated name = %q (runes=%d), want 10 runes ending in ellipsis", block.Entries[1].DonorName, len(got))
	}

	// ShowAnonymous = true includes anonymous donor entry.
	w.ShowAnonymous = true
	w.AnonymousLabel = "Инкогнито"
	data = Aggregate(rows, w, cur, now, time.Time{}, time.Time{})
	foundAnon := false
	for _, e := range data.Blocks[0].Entries {
		if e.IsAnonymous && e.DonorName == "Инкогнито" && e.Amount == 500 {
			foundAnon = true
		}
	}
	if !foundAnon {
		t.Fatalf("expected anonymous entry 'Инкогнито' with 500 in %+v", data.Blocks[0].Entries)
	}
}

func TestAllModesAndPresetsValidation(t *testing.T) {
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	rows := []DonationRow{
		{ID: "1", DonorName: "Alice", Amount: 200, Currency: "RUB", Message: "m1", CreatedAt: now.Add(-30 * time.Minute)},
		{ID: "2", DonorName: "Bob", Amount: 800, Currency: "RUB", Message: "m2", CreatedAt: now.Add(-20 * time.Minute)},
		{ID: "3", DonorName: "Alice", Amount: 300, Currency: "RUB", Message: "m3", IsGift: true, GiftName: "Кофе", CreatedAt: now.Add(-10 * time.Minute)},
	}

	for _, preset := range []string{PresetList, PresetTicker, PresetPodium, PresetCard, PresetNeon, PresetGold} {
		w := DefaultWidget()
		w.Preset = preset
		if _, err := NormalizeWidget(w); err != nil {
			t.Fatalf("preset %q should be valid: %v", preset, err)
		}
	}

	bad := DefaultWidget()
	bad.Timezone = "Mars/Olympus"
	if _, err := NormalizeWidget(bad); err == nil {
		t.Fatal("expected invalid timezone error")
	}

	w := DefaultWidget()
	w.Window = WindowAll
	w.Mode = ModeCarousel
	w.CarouselBlocks = []string{ModeTopDonors, ModeBiggest, ModeLatest, ModeRecent, ModePeriodTotal}
	w.Limit = 2
	data := Aggregate(rows, w, Curation{}, now, time.Time{}, time.Time{})
	if len(data.Blocks) != 5 {
		t.Fatalf("carousel blocks = %d, want 5", len(data.Blocks))
	}
	if data.Blocks[0].Entries[0].DonorName != "Bob" || data.Blocks[0].Entries[0].Amount != 800 {
		t.Fatalf("top = %+v, want Bob 800", data.Blocks[0].Entries)
	}
	if data.Blocks[1].Entries[0].DonorName != "Bob" || data.Blocks[1].Entries[0].Amount != 800 {
		t.Fatalf("biggest = %+v, want Bob 800", data.Blocks[1].Entries)
	}
	if data.Blocks[2].Entries[0].DonorName != "Alice" || !data.Blocks[2].Entries[0].IsGift {
		t.Fatalf("latest = %+v, want Alice gift", data.Blocks[2].Entries)
	}
	if len(data.Blocks[3].Entries) != 2 || data.Blocks[3].Entries[0].Message != "m3" {
		t.Fatalf("recent = %+v, want 2 entries starting with m3", data.Blocks[3].Entries)
	}
	if data.Blocks[4].TotalAmount != 1300 || data.Blocks[4].DonationCount != 3 || data.Blocks[4].DonorCount != 2 {
		t.Fatalf("period_total = %+v, want 1300/3/2", data.Blocks[4])
	}

	// Exclude gifts drops Alice's 300 gift.
	w.IncludeGifts = false
	dataNoGifts := Aggregate(rows, w, Curation{}, now, time.Time{}, time.Time{})
	if dataNoGifts.Blocks[4].TotalAmount != 1000 || dataNoGifts.Blocks[4].DonationCount != 2 {
		t.Fatalf("without gifts = %+v, want 1000/2", dataNoGifts.Blocks[4])
	}
}

func TestAutomatedTriggersAndAliasLeaderGuard(t *testing.T) {
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	cfg := DefaultAnnouncementSettings()
	cfg.Step.Enabled = true
	cfg.Step.StepAmount = 1000
	cfg.Step.SendChat = true
	cfg.Target.Enabled = true
	cfg.Target.TargetAmount = 2000
	cfg.Target.SendChat = true
	cfg.Record.Enabled = true
	cfg.Record.SendChat = true
	cfg.NewLeader.Enabled = true
	cfg.NewLeader.SendChat = true

	cur := Curation{
		Aliases: map[string]string{
			"alicealt": "Alice",
			"bobalt":   "Bob",
		},
	}

	before := []DonationRow{
		{ID: "1", DonorName: "Alice", Amount: 900, Currency: "RUB", CreatedAt: now.Add(-10 * time.Minute)},
	}
	// Same aliased donor donates again -> no new leader, but crosses step 1000, not target 2000, not record 900.
	sameLeaderInc := DonationRow{ID: "2", DonorName: "AliceAlt", Amount: 500, Currency: "RUB", CreatedAt: now.Add(-5 * time.Minute)}
	afterSame := append(append([]DonationRow{}, before...), sameLeaderInc)
	fires := EvaluateDonationTriggers(before, afterSame, sameLeaderInc, cfg, cur)
	if len(fires) != 1 || fires[0].Kind != FlashStep {
		t.Fatalf("same-leader fires = %+v, want only step", fires)
	}

	// Another aliased donor donates 1600 -> crosses step (1400->3000), target (1400->3000 >= 2000), record (1600 > 900), new leader (Bob > Alice).
	overtakeInc := DonationRow{ID: "3", DonorName: "BobAlt", Amount: 1600, Currency: "RUB", CreatedAt: now}
	afterOvertake := append(append([]DonationRow{}, afterSame...), overtakeInc)
	fires = EvaluateDonationTriggers(afterSame, afterOvertake, overtakeInc, cfg, cur)
	if len(fires) != 4 {
		t.Fatalf("overtake fires len = %d (%+v), want 4", len(fires), fires)
	}
	byKind := make(map[string]TriggerFire)
	for _, f := range fires {
		byKind[f.Kind] = f
	}
	if !strings.Contains(byKind[FlashRecord].Message, "900 ₽") || !strings.Contains(byKind[FlashRecord].Message, "Bob") {
		t.Fatalf("record message = %q, want previous 900 ₽ and Bob", byKind[FlashRecord].Message)
	}
	if !strings.Contains(byKind[FlashNewLeader].Message, "Bob") || !strings.Contains(byKind[FlashNewLeader].Message, "Alice") {
		t.Fatalf("leader message = %q, want Bob overtaking Alice", byKind[FlashNewLeader].Message)
	}
}

func TestStreamSummarySinglePassAndAutoOffline(t *testing.T) {
	now := time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC)
	db := openTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var bus events.Bus
	sender := &mockSender{}

	// Seed stream_online event so WindowStream captures rows after it.
	if _, err := db.Exec(`
		INSERT INTO channel_events (id, provider, external_id, event_type, created_at)
		VALUES ('ev1', 'twitch', 'tw-1', 'stream_online', '2026-12-31T16:00:00Z')
	`); err != nil {
		t.Fatal(err)
	}
	// Donor named "{total}" verifies single-pass template expansion!
	insertDonationRow(t, db, "d1", "{total}", 1200, "RUB", "hi", 0, 0, 0, "2026-12-31T16:30:00Z")
	insertDonationRow(t, db, "d2", "Bob", 300, "RUB", "yo", 0, 0, 0, "2026-12-31T17:00:00Z")
	insertDonationRow(t, db, "d0", "OldGuy", 9999, "RUB", "old", 0, 0, 0, "2026-12-30T10:00:00Z")

	svc := Register(ctx, http.NewServeMux(), db, &bus, sender, Options{
		OverlayHTML: []byte("ok"),
		Now:         func() time.Time { return now },
	})
	cfg := DefaultAnnouncementSettings()
	cfg.Timezone = "UTC"
	cfg.SummaryAutoSendOnOffline = true
	cfg.SummaryTemplate = "{date}: donors={donors} count={count} total={total} top={top} biggest={biggest}"
	if _, err := svc.Store().SaveAnnouncements(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	ch, unsub := bus.Subscribe()
	defer unsub()

	// Publish stream_offline and confirm summary flash + chat send.
	bus.Publish(events.Event{Topic: "channel.event", Data: `{"type":"stream_offline"}`})

	deadline := time.After(2 * time.Second)
	var gotFlash FlashEvent
	for gotFlash.Kind == "" {
		select {
		case ev := <-ch:
			if ev.Topic == "donatestats.flash" {
				if err := json.Unmarshal([]byte(ev.Data), &gotFlash); err != nil {
					t.Fatal(err)
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for stream_offline summary flash")
		}
	}
	want := "31.12.2026: donors=2 count=2 total=1 500 ₽ top={total} (1 200 ₽) biggest={total} (1 200 ₽)"
	if gotFlash.Message != want {
		t.Fatalf("summary flash = %q, want %q", gotFlash.Message, want)
	}
	sent := sender.list()
	if len(sent) != 1 || sent[0] != want {
		t.Fatalf("sent chat = %+v, want [%q]", sent, want)
	}
}

func TestWidgetCRUDLiveUpdatesAndTestFlashIsolation(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	db := openTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var bus events.Bus
	sender := &mockSender{}
	mux := http.NewServeMux()
	Register(ctx, mux, db, &bus, sender, Options{
		OverlayHTML: []byte("<html>stats</html>"),
		Now:         func() time.Time { return now },
	})

	// List widgets ensures default exists.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/donate/stats/widgets", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET widgets = %d: %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Widgets []Widget `json:"widgets"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil || len(listResp.Widgets) != 1 || listResp.Widgets[0].ID != "default" {
		t.Fatalf("widgets = %+v err=%v", listResp.Widgets, err)
	}

	// Default cannot be deleted.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/donate/stats/widgets/default", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("DELETE default = %d, want 400", w.Code)
	}

	// Create custom widget, duplicate returns 409, update works, delete works.
	body := `{"id":"ticker-1","name":"Ticker","mode":"recent","preset":"ticker","window":"all","limit":3}`
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/donate/stats/widgets", bytes.NewBufferString(body)))
	if w.Code != http.StatusCreated {
		t.Fatalf("POST widget = %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/donate/stats/widgets", bytes.NewBufferString(body)))
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate POST widget = %d, want 409", w.Code)
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/donate/stats/widgets/ticker-1", bytes.NewBufferString(`{"name":"Ticker Updated","mode":"recent","preset":"neon","window":"all","limit":4}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT widget = %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/donate/stats/data/ticker-1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET data = %d: %s", w.Code, w.Body.String())
	}

	// Invalid overlay ID returns 404.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/overlay/donate/stats/BAD..ID", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("GET bad overlay = %d, want 404", w.Code)
	}

	// Live donation triggers donatestats.updated; test donation does not.
	ch, unsub := bus.Subscribe()
	defer unsub()
	bus.Publish(events.Event{Topic: "donation", Data: `{"id":"t1","donorName":"T","amount":9999,"currency":"RUB","isTest":true}`})
	waitTest := time.NewTimer(60 * time.Millisecond)
	for {
		select {
		case ev := <-ch:
			if ev.Topic == "donatestats.updated" || ev.Topic == "donatestats.flash" {
				waitTest.Stop()
				t.Fatalf("test donation must not trigger update, got %+v", ev)
			}
		case <-waitTest.C:
			goto afterTestDonation
		}
	}
afterTestDonation:

	insertDonationRow(t, db, "real-1", "Alice", 500, "RUB", "hi", 0, 0, 0, now.Format(time.RFC3339))
	bus.Publish(events.Event{Topic: "donation", Data: `{"id":"real-1","donorName":"Alice","amount":500,"currency":"RUB","isTest":false,"createdAt":"2026-12-31T12:00:00Z"}`})
	waitReal := time.NewTimer(2 * time.Second)
	defer waitReal.Stop()
	for {
		select {
		case ev := <-ch:
			if ev.Topic == "donatestats.updated" {
				goto afterRealDonation
			}
		case <-waitReal.C:
			t.Fatal("timed out waiting for donatestats.updated")
		}
	}
afterRealDonation:

	// Test flash does not mutate donations table.
	var beforeCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM donations`).Scan(&beforeCount); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/donate/stats/announcements/test", bytes.NewBufferString(`{"kind":"record"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("POST test flash = %d: %s", w.Code, w.Body.String())
	}
	var afterCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM donations`).Scan(&afterCount); err != nil {
		t.Fatal(err)
	}
	if beforeCount != afterCount {
		t.Fatalf("test flash polluted donations table: %d -> %d", beforeCount, afterCount)
	}

	// Delete custom widget succeeds.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/donate/stats/widgets/ticker-1", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("DELETE ticker-1 = %d, want 204", w.Code)
	}
}
