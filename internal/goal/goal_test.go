package goal

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/themes"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "goal-test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func seedDonation(t *testing.T, db *sql.DB, id string, amount float64, currency string, isGift, isTest, excluded int, createdAt string) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO donations (
			id, provider, external_id, donor_name, amount, currency, amount_base,
			message, is_gift, is_test, excluded, created_at
		) VALUES (?, 'donationalerts', ?, 'Donor', ?, ?, ?, 'hi', ?, ?, ?, ?)`,
		id, id, amount, currency, amount, isGift, isTest, excluded, createdAt,
	)
	if err != nil {
		t.Fatal(err)
	}
}

func TestLedgerProgressLiveUpdateAndGiftFilter(t *testing.T) {
	db := openTestDB(t)
	bus := new(events.Bus)
	ch, unsub := bus.Subscribe()
	defer unsub()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// Seed real, gift, USD, test, and excluded donations.
	seedDonation(t, db, "d1", 1000, "RUB", 0, 0, 0, "2026-12-30T10:00:00Z")
	seedDonation(t, db, "d2", 500, "RUB", 1, 0, 0, "2026-12-30T11:00:00Z")
	seedDonation(t, db, "d3", 10, "USD", 0, 0, 0, "2026-12-30T12:00:00Z")   // 950 RUB
	seedDonation(t, db, "d4", 9999, "RUB", 0, 1, 0, "2026-12-30T13:00:00Z") // is_test ignored
	seedDonation(t, db, "d5", 8888, "RUB", 0, 0, 1, "2026-12-30T14:00:00Z") // excluded ignored

	mux := http.NewServeMux()
	svc := Register(ctx, mux, db, bus, Options{OverlayHTML: []byte("<html>goal</html>")})

	// Default includeGifts=true: 1000 + 500 + 950 = 2450 RUB.
	if st := svc.State(); st.LedgerAmount != 2450 || st.CurrentAmount != 2450 || st.RemainingAmount != 7550 {
		t.Fatalf("initial state = %+v, want ledger=2450 current=2450 remaining=7550", st)
	}

	// Exclude gifts & add startOffset=550 -> 1000 + 950 = 1950 ledger, 2500 current.
	body := `{"title":"Mic","targetAmount":10000,"startOffset":550,"currency":"RUB","currencyFormat":"symbol","includeGifts":false,"sourceMode":"ledger","theme":"neon"}`
	pw := httptest.NewRecorder()
	mux.ServeHTTP(pw, httptest.NewRequest(http.MethodPut, "/goal/settings", strings.NewReader(body)))
	if pw.Code != http.StatusOK {
		t.Fatalf("PUT /goal/settings = %d: %s", pw.Code, pw.Body.String())
	}
	if st := svc.State(); st.LedgerAmount != 1950 || st.CurrentAmount != 2500 || st.FormattedCurrent != "2 500 ₽" {
		t.Fatalf("updated state = %+v, want ledger=1950 current=2500", st)
	}

	// Live real donation published to bus updates goal progress in real time.
	seedDonation(t, db, "d6", 2500, "RUB", 0, 0, 0, "2026-12-31T08:00:00Z")
	bus.Publish(events.Event{Topic: "donation", Data: `{"id":"d6","amount":2500,"isTest":false}`})

	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Topic == "goal.updated" {
				var st GoalState
				if json.Unmarshal([]byte(ev.Data), &st) == nil && st.CurrentAmount == 5000 {
					return
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for live goal.updated (current=%v)", svc.State().CurrentAmount)
		}
	}
}

func TestExternalWidgetSyncSuccessAndGracefulFailure(t *testing.T) {
	// Reject non-HTTPS / foreign hosts when AllowInsecureURLs is false.
	if _, err := ValidateExternalURL(ExternalDonationAlerts, "http://www.donationalerts.com/widget/goal/1", false); err == nil {
		t.Fatal("expected non-HTTPS rejection")
	}
	if _, err := ValidateExternalURL(ExternalDonationAlerts, "https://evil.example/widget", false); err == nil {
		t.Fatal("expected foreign host rejection")
	}
	if _, err := ValidateExternalURL(ExternalDonateX, "https://donatex.gg/widget/goal/abc", false); err != nil {
		t.Fatalf("expected valid DonateX URL, got %v", err)
	}

	var mode atomic.Int32 // 0 = DA JSON, 1 = DonateX HTML, 2 = HTTP 500
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 0:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"raised_amount":"3200.50","goal_amount":10000,"title":"DA Goal"}}`))
		case 1:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<div data-raised="4500" data-target="10000">Goal</div>`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	db := openTestDB(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mux := http.NewServeMux()
	svc := Register(ctx, mux, db, new(events.Bus), Options{
		HTTPClient:        srv.Client(),
		AllowInsecureURLs: true,
		SyncInterval:      80 * time.Millisecond,
	})

	putBody := `{"title":"Ext","targetAmount":10000,"currency":"RUB","sourceMode":"external","externalProvider":"donationalerts","externalUrl":"` + srv.URL + `/goal"}`
	pw := httptest.NewRecorder()
	mux.ServeHTTP(pw, httptest.NewRequest(http.MethodPut, "/goal/settings", strings.NewReader(putBody)))
	if pw.Code != http.StatusOK {
		t.Fatalf("PUT external settings = %d: %s", pw.Code, pw.Body.String())
	}

	waitCond := func(desc string, fn func(GoalState) bool) {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if fn(svc.State()) {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s; state=%+v", desc, svc.State())
	}

	waitCond("DA JSON sync", func(st GoalState) bool {
		return st.SyncState == "ok" && st.ExternalAmount == 3200.5 && st.CurrentAmount == 3200.5
	})

	// Switch mock to HTML widget format.
	mode.Store(1)
	waitCond("HTML widget sync", func(st GoalState) bool {
		return st.SyncState == "ok" && st.ExternalAmount == 4500
	})

	// Simulate outage: SyncState turns "error" while last valid ExternalAmount is preserved.
	mode.Store(2)
	waitCond("graceful sync failure", func(st GoalState) bool {
		return st.SyncState == "error" && st.SyncError != "" && st.ExternalAmount == 4500
	})
}

func TestQuickTestButtonsDoNotPolluteDonationsLedger(t *testing.T) {
	db := openTestDB(t)
	bus := new(events.Bus)
	ch, unsub := bus.Subscribe()
	defer unsub()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	mux := http.NewServeMux()
	_ = Register(ctx, mux, db, bus, Options{})

	post := func(body string) GoalState {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/goal/test", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("POST /goal/test %s = %d: %s", body, w.Code, w.Body.String())
		}
		var st GoalState
		if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}

	if st := post(`{"delta":500}`); st.TestDelta != 500 || st.CurrentAmount != 500 {
		t.Fatalf("+500 state = %+v", st)
	}
	if st := post(`{"delta":2000}`); st.TestDelta != 2500 || st.CurrentAmount != 2500 || st.FormattedCurrent != "2 500 ₽" {
		t.Fatalf("+2000 state = %+v", st)
	}
	if st := post(`{"reset":true}`); st.TestDelta != 0 || st.CurrentAmount != 0 {
		t.Fatalf("reset state = %+v", st)
	}

	// Ensure at least one goal.updated event was emitted and donations table stayed empty.
	select {
	case ev := <-ch:
		if ev.Topic != "goal.updated" {
			t.Fatalf("unexpected topic %q", ev.Topic)
		}
	case <-time.After(time.Second):
		t.Fatal("expected goal.updated event")
	}

	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM donations`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("donations count = %d, err=%v; want 0", count, err)
	}
}

func TestCustomGoalThemeUploadAndDeleteReset(t *testing.T) {
	db := openTestDB(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	mux := http.NewServeMux()
	themeStore := themes.NewStoreWithBuiltIns(filepath.Join(t.TempDir(), "goal"), BuiltInThemes())
	svc := Register(ctx, mux, db, new(events.Bus), Options{ThemeExists: themeStore.Exists})
	themes.RegisterNamespace(mux, "/goal/themes", "/themes/goal", themeStore, func(ctx context.Context, slug string) {
		_ = svc.ResetTheme(ctx, slug)
	})

	// Build minimal valid ZIP archive with index.html.
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	f, _ := zw.Create("index.html")
	_, _ = f.Write([]byte("<html><body>Custom Goal</body></html>"))
	_ = zw.Close()

	var formBuf bytes.Buffer
	mw := multipart.NewWriter(&formBuf)
	_ = mw.WriteField("slug", "retro-bar")
	_ = mw.WriteField("name", "Retro Bar")
	part, _ := mw.CreateFormFile("file", "retro-bar.zip")
	_, _ = part.Write(zipBuf.Bytes())
	_ = mw.Close()

	uw := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/goal/themes", &formBuf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	mux.ServeHTTP(uw, req)
	if uw.Code != http.StatusCreated {
		t.Fatalf("POST /goal/themes = %d: %s", uw.Code, uw.Body.String())
	}

	// Select custom theme in goal settings.
	pw := httptest.NewRecorder()
	mux.ServeHTTP(pw, httptest.NewRequest(http.MethodPut, "/goal/settings", strings.NewReader(`{"title":"Goal","targetAmount":5000,"currency":"RUB","theme":"retro-bar"}`)))
	if pw.Code != http.StatusOK || svc.State().Settings.Theme != "retro-bar" {
		t.Fatalf("expected retro-bar theme active, got %d %+v", pw.Code, svc.State().Settings.Theme)
	}

	// Verify asset served via os.OpenRoot.
	aw := httptest.NewRecorder()
	mux.ServeHTTP(aw, httptest.NewRequest(http.MethodGet, "/themes/goal/retro-bar/index.html", nil))
	if aw.Code != http.StatusOK || !strings.Contains(aw.Body.String(), "Custom Goal") {
		t.Fatalf("GET /themes/goal/retro-bar/index.html = %d %q", aw.Code, aw.Body.String())
	}

	// Delete custom theme -> resets goal_settings.theme back to "classic".
	dw := httptest.NewRecorder()
	mux.ServeHTTP(dw, httptest.NewRequest(http.MethodDelete, "/goal/themes/retro-bar", nil))
	if dw.Code != http.StatusNoContent {
		t.Fatalf("DELETE /goal/themes/retro-bar = %d", dw.Code)
	}
	if got := svc.State().Settings.Theme; got != "classic" {
		t.Fatalf("theme after delete = %q, want classic", got)
	}
}
