package donatestats

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/goal"
)

func TestAliasMergeConsistencyAcrossHistoryLeaderboardAndSummary(t *testing.T) {
	now := time.Date(2026, 12, 31, 14, 0, 0, 0, time.UTC)
	db := openTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var bus events.Bus
	mux := http.NewServeMux()
	Register(ctx, mux, db, &bus, nil, Options{
		OverlayHTML: []byte("ok"),
		Now:         func() time.Time { return now },
	})

	insertDonationRow(t, db, "h1", "AliceTwitch", 300, "RUB", "Привет!", 0, 0, 0, "2026-12-31T10:00:00Z")
	insertDonationRow(t, db, "h2", "AlicePay", 700, "RUB", "Второй перевод", 0, 0, 0, "2026-12-31T11:00:00Z")
	insertDonationRow(t, db, "h3", "Bob", 600, "RUB", "От Боба", 0, 0, 0, "2026-12-31T12:00:00Z")

	// Merge AliceTwitch and AlicePay -> AliceMain.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/donate/aliases", bytes.NewBufferString(`{"aliases":["AliceTwitch","alicepay"],"canonical":"AliceMain"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("POST aliases = %d: %s", w.Code, w.Body.String())
	}

	// Self-cycle rejected.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/donate/aliases", bytes.NewBufferString(`{"aliases":["AliceMain"],"canonical":"AliceTwitch"}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("cycle alias = %d, want 400", w.Code)
	}

	// History summary agrees on 2 unique donors, 1600 total, 3 count.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/donate/history?window=all&currency=RUB", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET history = %d: %s", w.Code, w.Body.String())
	}
	var hist HistoryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	if hist.Summary.UniqueDonors != 2 || hist.Summary.TotalAmount != 1600 || hist.Summary.Count != 3 || hist.Summary.LargestDonor != "AliceMain" {
		t.Fatalf("history summary = %+v", hist.Summary)
	}

	// Leaderboard top_donors shows AliceMain = 1000 above Bob = 600.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/donate/stats/data/default", nil))
	var wd WidgetData
	if err := json.Unmarshal(w.Body.Bytes(), &wd); err != nil {
		t.Fatal(err)
	}
	if len(wd.Blocks[0].Entries) != 2 || wd.Blocks[0].Entries[0].DonorName != "AliceMain" || wd.Blocks[0].Entries[0].Amount != 1000 {
		t.Fatalf("leaderboard = %+v", wd.Blocks[0].Entries)
	}

	// Stream summary also shows AliceMain = 1000 and 2 donors.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/donate/stats/summary?window=all", nil))
	var sum SummaryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}
	if sum.Stats.DonorCount != 2 || sum.Stats.TopDonor != "AliceMain" || sum.Stats.TopAmount != 1000 {
		t.Fatalf("summary = %+v", sum.Stats)
	}

	// Hide AliceMain from leaderboard -> Bob becomes #1 on leaderboard, while history total stays 1600.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/donate/flags", bytes.NewBufferString(`{"donorName":"AliceMain","hidden":true,"note":"hide"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("POST flags = %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/donate/stats/data/default", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &wd); err != nil {
		t.Fatal(err)
	}
	if len(wd.Blocks[0].Entries) != 1 || wd.Blocks[0].Entries[0].DonorName != "Bob" {
		t.Fatalf("hidden leaderboard = %+v, want only Bob", wd.Blocks[0].Entries)
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/donate/history?window=all", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	if hist.Summary.TotalAmount != 1600 {
		t.Fatalf("history total after hiding from leaderboard = %v, want 1600", hist.Summary.TotalAmount)
	}

	// Manual donation using an aliased & hidden nickname returns resolved canonicalDonor and isHidden immediately.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/donate/manual", bytes.NewBufferString(`{"donorName":"AlicePay","amount":50,"currency":"RUB"}`)))
	if w.Code != http.StatusCreated {
		t.Fatalf("POST aliased manual = %d: %s", w.Code, w.Body.String())
	}
	var manualItem HistoryItem
	if err := json.Unmarshal(w.Body.Bytes(), &manualItem); err != nil {
		t.Fatal(err)
	}
	if manualItem.CanonicalDonor != "AliceMain" || !manualItem.IsHidden {
		t.Fatalf("aliased manual item = %+v, want canonicalDonor=AliceMain isHidden=true", manualItem)
	}

	// Delete alias removes mapping cleanly.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/donate/aliases/alicepay", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("DELETE alias = %d, want 204", w.Code)
	}
}

func TestManualDonationsExclusionGoalSyncAndSearch(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	db := openTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var bus events.Bus
	mux := http.NewServeMux()
	goalSvc := goal.Register(ctx, mux, db, &bus, goal.Options{
		OverlayHTML: []byte("goal"),
		Now:         func() time.Time { return now },
	})
	Register(ctx, mux, db, &bus, nil, Options{
		OverlayHTML: []byte("ok"),
		Now:         func() time.Time { return now },
	})

	// Add manual entry via HTTP.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/donate/manual", bytes.NewBufferString(`{"donorName":"Мария","amount":500,"currency":"RUB","message":"Прямой перевод"}`)))
	if w.Code != http.StatusCreated {
		t.Fatalf("POST manual = %d: %s", w.Code, w.Body.String())
	}
	var created HistoryItem
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Provider != "manual" || created.Amount != 500 {
		t.Fatalf("created = %+v", created)
	}

	// Wait briefly for goal service to refresh on donatestats.updated.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if goalSvc.State().LedgerAmount == 500 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := goalSvc.State().LedgerAmount; got != 500 {
		t.Fatalf("goal ledger after manual donation = %v, want 500", got)
	}

	// Unicode search matches donor and message.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/donate/history?q=%D0%BF%D1%80%D1%8F%D0%BC%D0%BE%D0%B9", nil))
	var hist HistoryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	if len(hist.Items) != 1 || hist.Items[0].ID != created.ID {
		t.Fatalf("search items = %+v", hist.Items)
	}
	if len(hist.Summary.ByProvider) != 1 || hist.Summary.ByProvider[0].Provider != "manual" {
		t.Fatalf("byProvider = %+v", hist.Summary.ByProvider)
	}

	// Exclude donation removes it from summary totals and goal ledger.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPatch, "/donate/"+created.ID, bytes.NewBufferString(`{"excluded":true}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH exclude = %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/donate/history?includeExcluded=true", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	if hist.Summary.TotalAmount != 0 || hist.Summary.Count != 0 || hist.Summary.ExcludedCount != 1 || len(hist.Items) != 1 || !hist.Items[0].Excluded {
		t.Fatalf("after exclude = summary:%+v items:%+v", hist.Summary, hist.Items)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if goalSvc.State().LedgerAmount == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := goalSvc.State().LedgerAmount; got != 0 {
		t.Fatalf("goal ledger after exclude = %v, want 0", got)
	}
}

func TestManualStreamMarkersBoundStreamWindow(t *testing.T) {
	clock := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	db := openTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mux := http.NewServeMux()
	Register(ctx, mux, db, nil, nil, Options{
		OverlayHTML: []byte("ok"),
		Now:         func() time.Time { return clock },
	})

	insertDonationRow(t, db, "before", "Old", 100, "RUB", "", 0, 0, 0, "2026-12-31T09:50:00Z")

	// Start manual stream at 10:00Z.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/donate/streams/start", bytes.NewBufferString(`{"title":"YouTube IRL"}`)))
	if w.Code != http.StatusCreated {
		t.Fatalf("start stream = %d: %s", w.Code, w.Body.String())
	}

	insertDonationRow(t, db, "during", "Viewer", 250, "RUB", "", 0, 0, 0, "2026-12-31T10:30:00Z")

	// End manual stream at 11:00Z.
	clock = clock.Add(time.Hour)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/donate/streams/end", bytes.NewBufferString(`{}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("end stream = %d: %s", w.Code, w.Body.String())
	}

	insertDonationRow(t, db, "after", "Late", 400, "RUB", "", 0, 0, 0, "2026-12-31T11:15:00Z")

	// Stream window captures only the 250 donation inside 10:00Z..11:00Z.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/donate/history?window=stream", nil))
	var hist HistoryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	if hist.Summary.TotalAmount != 250 || hist.Summary.Count != 1 || hist.Items[0].ID != "during" {
		t.Fatalf("manual stream window = summary:%+v items:%+v", hist.Summary, hist.Items)
	}
}

func TestCSVExportUTF8BOMAndFormulaNeutralization(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	db := openTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mux := http.NewServeMux()
	Register(ctx, mux, db, nil, nil, Options{
		OverlayHTML: []byte("ok"),
		Now:         func() time.Time { return now },
	})

	// Insert formula-injection payloads and manual Russian entry.
	for _, tc := range []struct {
		id, donor, msg string
	}{
		{"c1", "=SUM(A1:A2)", "+1+2"},
		{"c2", "-100", "@evil"},
		{"c3", "  =cmd|' /C calc'!A0", "\t=1+1"},
	} {
		insertDonationRow(t, db, tc.id, tc.donor, 100, "RUB", tc.msg, 0, 0, 0, now.Format(time.RFC3339))
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/donate/manual", bytes.NewBufferString(`{"donorName":"Алексей","amount":750,"currency":"RUB","message":"За стрим!"}`)))
	if w.Code != http.StatusCreated {
		t.Fatalf("POST manual = %d", w.Code)
	}

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/donate/export.csv?window=all", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET export.csv = %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/csv") {
		t.Fatalf("Content-Type = %q", ct)
	}
	raw := w.Body.Bytes()
	if !bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("expected UTF-8 BOM prefix")
	}
	records, err := csv.NewReader(bytes.NewReader(raw[3:])).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 5 { // header + 4 rows
		t.Fatalf("csv rows = %d, want 5", len(records))
	}
	foundManual := false
	for _, rec := range records[1:] {
		donor, msg := rec[3], rec[9]
		if rec[2] == "manual" && donor == "Алексей" && msg == "За стрим!" {
			foundManual = true
		}
		if rec[0] == "c1" && (donor != "'=SUM(A1:A2)" || msg != "'+1+2") {
			t.Fatalf("c1 not neutralized: donor=%q msg=%q", donor, msg)
		}
		if rec[0] == "c2" && (donor != "'-100" || msg != "'@evil") {
			t.Fatalf("c2 not neutralized: donor=%q msg=%q", donor, msg)
		}
		if rec[0] == "c3" && (donor != "'  =cmd|' /C calc'!A0" || msg != "'\t=1+1") {
			t.Fatalf("c3 not neutralized: donor=%q msg=%q", donor, msg)
		}
	}
	if !foundManual {
		t.Fatal("expected manual Russian entry in CSV export")
	}
}
