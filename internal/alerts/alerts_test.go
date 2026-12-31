package alerts

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/tts"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "alerts-test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

type fakeSynth struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeSynth) SynthesizeForAlert(_ context.Context, engineID, text string) (tts.PlayEvent, error) {
	f.mu.Lock()
	f.calls = append(f.calls, engineID+":"+text)
	f.mu.Unlock()
	return tts.PlayEvent{
		ID:         "alert-tts-mock1",
		Text:       text,
		Engine:     engineID,
		Mode:       "audio",
		AudioURL:   "/tts/audio/alert-tts-mock1",
		Volume:     0.85,
		Rate:       1.0,
		DurationMs: 1000,
	}, nil
}

func TestRuleMatchingTierPriorityVariantAndViewerOverride(t *testing.T) {
	rules := DefaultRules()
	rules = append(rules,
		Rule{ID: "don-exact", Name: "Ровно 666", EventType: EventDonation, Enabled: true, ExactAmount: 666, TextTemplate: "666! {user}"},
		Rule{ID: "don-vip-user", Name: "Особый зритель", EventType: EventDonation, Enabled: true, MatchUser: "Alice", MinAmount: 10, TextTemplate: "Привет, королева {user}!"},
		Rule{ID: "sub-t1", Name: "Tier 1 Sub", EventType: EventSub, Enabled: true, MatchTier: "Tier 1", TextTemplate: "T1 {user}"},
	)

	// Donation tiers: 150 -> base, 600 -> mid, 1500 -> epic.
	if r, ok := MatchRule(rules, IncomingEvent{EventType: EventDonation, User: "Bob", Amount: 150, Currency: "RUB"}); !ok || r.ID != "don-base" {
		t.Fatalf("150 RUB matched %+v (ok=%v), want don-base", r.ID, ok)
	}
	if r, ok := MatchRule(rules, IncomingEvent{EventType: EventDonation, User: "Bob", Amount: 600, Currency: "RUB"}); !ok || r.ID != "don-mid" {
		t.Fatalf("600 RUB matched %+v (ok=%v), want don-mid", r.ID, ok)
	}
	if r, ok := MatchRule(rules, IncomingEvent{EventType: EventDonation, User: "Bob", Amount: 1500, Currency: "RUB"}); !ok || r.ID != "don-epic" {
		t.Fatalf("1500 RUB matched %+v (ok=%v), want don-epic", r.ID, ok)
	}

	// Exact amount beats min-amount tier.
	if r, ok := MatchRule(rules, IncomingEvent{EventType: EventDonation, User: "Bob", Amount: 666, Currency: "RUB"}); !ok || r.ID != "don-exact" {
		t.Fatalf("666 RUB matched %+v (ok=%v), want don-exact", r.ID, ok)
	}

	// Specific viewer override beats exact amount & tiers.
	if r, ok := MatchRule(rules, IncomingEvent{EventType: EventDonation, User: "alice", Amount: 666, Currency: "RUB"}); !ok || r.ID != "don-vip-user" {
		t.Fatalf("Alice override matched %+v (ok=%v), want don-vip-user", r.ID, ok)
	}

	// Sub variants: Prime vs Tier 1 vs default.
	if r, ok := MatchRule(rules, IncomingEvent{EventType: EventSub, User: "P", Title: "Prime"}); !ok || r.ID != "sub-prime" {
		t.Fatalf("Prime sub matched %+v (ok=%v), want sub-prime", r.ID, ok)
	}
	if r, ok := MatchRule(rules, IncomingEvent{EventType: EventSub, User: "T", Title: "Tier 1"}); !ok || r.ID != "sub-t1" {
		t.Fatalf("Tier 1 sub matched %+v (ok=%v), want sub-t1", r.ID, ok)
	}
	if r, ok := MatchRule(rules, IncomingEvent{EventType: EventSub, User: "X", Title: "Tier 3"}); !ok || r.ID != "sub-default" {
		t.Fatalf("Tier 3 sub matched %+v (ok=%v), want sub-default", r.ID, ok)
	}

	// Gift fallback to donation rules when all gift rules are disabled.
	noGift := make([]Rule, 0, len(rules))
	for _, r := range rules {
		cp := r
		if cp.EventType == EventGift {
			cp.Enabled = false
		}
		noGift = append(noGift, cp)
	}
	if r, ok := MatchRule(noGift, IncomingEvent{EventType: EventGift, IsGift: true, User: "G", Amount: 600}); !ok || r.ID != "don-mid" {
		t.Fatalf("gift fallback matched %+v (ok=%v), want don-mid", r.ID, ok)
	}

	// Single-pass template expansion must NOT re-expand "{amount}" inside user message/name.
	got := ExpandTemplate("{user}: {message} ({amount} {currency})", IncomingEvent{
		User:     "Bob {amount}",
		Amount:   250,
		Currency: "RUB",
		Message:  "check {amount} {user}",
	})
	want := "Bob {amount}: check {amount} {user} (250 RUB)"
	if got != want {
		t.Fatalf("ExpandTemplate = %q, want %q", got, want)
	}
}

func TestSerialQueuePauseSkipReplayAndNoLedgerPollution(t *testing.T) {
	db := openTestDB(t)
	bus := new(events.Bus)
	ch, unsub := bus.Subscribe()
	defer unsub()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	synth := &fakeSynth{}
	mux := http.NewServeMux()
	svc := Register(ctx, mux, db, bus, synth, Options{
		DataDir:         t.TempDir(),
		OverlayHTML:     []byte("<html>ok</html>"),
		WatchdogPadding: 200 * time.Millisecond,
	})

	// Configure gift rule with Piper TTS + item name readout.
	giftRule, err := svc.Store().GetRule(ctx, "gift-default")
	if err != nil {
		t.Fatal(err)
	}
	giftRule.TTSEngine = TTSPiper
	giftRule.GiftReadItemName = true
	giftRule.DurationMs = 2000
	if _, err := svc.Store().UpsertRule(ctx, giftRule); err != nil {
		t.Fatal(err)
	}

	// Pause queue first, enqueue two test alerts -> nothing plays yet.
	svc.SetPaused(true)
	tw1 := httptest.NewRecorder()
	mux.ServeHTTP(tw1, httptest.NewRequest(http.MethodPost, "/alerts/test", strings.NewReader(`{"eventType":"gift","user":"Max","amount":300,"giftName":"Золотой кот","message":"Лови"}`)))
	if tw1.Code != http.StatusAccepted {
		t.Fatalf("test 1 status = %d: %s", tw1.Code, tw1.Body.String())
	}
	tw2 := httptest.NewRecorder()
	mux.ServeHTTP(tw2, httptest.NewRequest(http.MethodPost, "/alerts/test", strings.NewReader(`{"eventType":"follow","user":"Second"}`)))
	if tw2.Code != http.StatusAccepted {
		t.Fatalf("test 2 status = %d: %s", tw2.Code, tw2.Body.String())
	}
	if st := svc.Status(); st.QueueDepth != 2 || st.Current != nil {
		t.Fatalf("while paused expected depth=2 current=nil, got %+v", st)
	}

	// Unpause -> first alert (gift) plays with TTS audio URL and item name readout.
	svc.SetPaused(false)
	var first, second AlertPlayEvent
	var sawSkip bool
	waitForPlay := func(label string) AlertPlayEvent {
		deadline := time.After(2 * time.Second)
		for {
			select {
			case ev := <-ch:
				if ev.Topic == "alert.skip" {
					sawSkip = true
				}
				if ev.Topic == "alert.play" {
					var p AlertPlayEvent
					if json.Unmarshal([]byte(ev.Data), &p) == nil {
						return p
					}
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %s alert.play", label)
			}
		}
	}

	first = waitForPlay("first")
	if first.EventType != EventGift || first.TTSMode != "audio" || first.TTSAudioURL != "/tts/audio/alert-tts-mock1" || !strings.Contains(first.TTSText, "Подарок Золотой кот") {
		t.Fatalf("unexpected first alert: %+v", first)
	}

	// Skip current -> second alert plays next.
	if !svc.SkipCurrent() {
		t.Fatal("expected SkipCurrent to return true")
	}
	second = waitForPlay("second")
	if second.EventType != EventFollow || second.User != "Second" {
		t.Fatalf("unexpected second alert: %+v", second)
	}
	if !sawSkip {
		t.Fatal("expected alert.skip event to be published")
	}

	// Complete second and verify replay re-plays it.
	svc.Complete(second.ID)
	replayed, err := svc.ReplayLast()
	if err != nil {
		t.Fatalf("ReplayLast err = %v", err)
	}
	third := waitForPlay("replayed")
	if third.ID != replayed.ID || third.User != "Second" {
		t.Fatalf("unexpected replayed alert: %+v vs %+v", third, replayed)
	}

	// Verify /alerts/test never polluted SQLite donations or channel_events.
	var dc, ec int
	_ = db.QueryRow(`SELECT COUNT(*) FROM donations`).Scan(&dc)
	_ = db.QueryRow(`SELECT COUNT(*) FROM channel_events`).Scan(&ec)
	if dc != 0 || ec != 0 {
		t.Fatalf("expected 0 ledger rows after /alerts/test, got donations=%d channel_events=%d", dc, ec)
	}
}

func TestMediaUploadServingAndTraversalRejection(t *testing.T) {
	db := openTestDB(t)
	mux := http.NewServeMux()
	_ = Register(t.Context(), mux, db, new(events.Bus), nil, Options{
		DataDir:     t.TempDir(),
		OverlayHTML: []byte("<html>ok</html>"),
	})

	upload := func(filename string, content []byte) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		part, _ := mw.CreateFormFile("file", filename)
		_, _ = part.Write(content)
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/alerts/media", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	// Reject dangerous extensions.
	for _, bad := range []string{"evil.svg", "page.html", "script.js"} {
		if w := upload(bad, []byte("<svg onload=alert(1)>")); w.Code != http.StatusBadRequest {
			t.Fatalf("upload(%q) = %d, want 400", bad, w.Code)
		}
	}

	// Accept valid PNG and serve via os.OpenRoot with nosniff.
	w := upload("celebrate.png", []byte("\x89PNG\r\n\x1a\nfake"))
	if w.Code != http.StatusCreated {
		t.Fatalf("valid PNG upload = %d: %s", w.Code, w.Body.String())
	}
	var mf MediaFile
	if err := json.Unmarshal(w.Body.Bytes(), &mf); err != nil {
		t.Fatal(err)
	}
	sw := httptest.NewRecorder()
	mux.ServeHTTP(sw, httptest.NewRequest(http.MethodGet, mf.URL, nil))
	if sw.Code != http.StatusOK || sw.Header().Get("X-Content-Type-Options") != "nosniff" || sw.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("GET %s = %d headers=%v", mf.URL, sw.Code, sw.Header())
	}

	// Traversal must fail with 404.
	for _, trav := range []string{"/alerts/media/..%2Fsecret.png", "/alerts/media/a..b.png"} {
		tw := httptest.NewRecorder()
		mux.ServeHTTP(tw, httptest.NewRequest(http.MethodGet, trav, nil))
		if tw.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", trav, tw.Code)
		}
	}
}

func TestRuleImportFromProviders(t *testing.T) {
	cases := []struct {
		name       string
		source     string
		payload    string
		wantSource string
		wantMin    float64
		wantDurMs  int
	}{
		{
			name:       "DonationAlerts",
			source:     "auto",
			payload:    `{"variations":[{"name":"DA VIP","min_amount":300,"duration":7,"sound_volume":75,"title_template":"{user} {amount}","is_tts":true,"image_url":"https://evil.example/img.gif"}]}`,
			wantSource: "donationalerts",
			wantMin:    300,
			wantDurMs:  7000,
		},
		{
			name:       "DonatePay",
			source:     "auto",
			payload:    `{"alerts":[{"title":"DP Mid","sum":"500","duration":9,"volume":90,"header":"{user}!" ,"tts":true,"sound":"https://evil.example/a.mp3"}]}`,
			wantSource: "donatepay",
			wantMin:    500,
			wantDurMs:  9000,
		},
		{
			name:       "DonateX",
			source:     "donatex",
			payload:    `[{"name":"DX Gift","eventType":"gift","minAmount":250,"durationMs":8500,"volume":0.6,"template":"{user} {gift}","giftHidePrice":true,"mediaUrl":"https://evil.example/g.png"}]`,
			wantSource: "donatex",
			wantMin:    250,
			wantDurMs:  8500,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, rules, err := ImportRules(tc.source, json.RawMessage(tc.payload))
			if err != nil {
				t.Fatalf("ImportRules err = %v", err)
			}
			if src != tc.wantSource || len(rules) != 1 {
				t.Fatalf("src=%q rules=%d, want %q / 1", src, len(rules), tc.wantSource)
			}
			r := rules[0]
			if r.MinAmount != tc.wantMin || r.DurationMs != tc.wantDurMs {
				t.Fatalf("imported rule mismatch: %+v", r)
			}
			if r.MediaURL != "" || r.SoundURL != "" {
				t.Fatalf("external media/sound URLs must be stripped on import: %+v", r)
			}
		})
	}
}

func TestDonationAndChannelEventIntegration(t *testing.T) {
	db := openTestDB(t)
	bus := new(events.Bus)
	ch, unsub := bus.Subscribe()
	defer unsub()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	_ = Register(ctx, http.NewServeMux(), db, bus, nil, Options{
		DataDir:         t.TempDir(),
		WatchdogPadding: 150 * time.Millisecond,
	})

	// Publish donation + duplicate channel.event{type:"donation"} -> only donation alert queues.
	bus.Publish(events.Event{
		Topic: "donation",
		Data:  `{"donorName":"Donor","amount":1200,"amountBase":1200,"currency":"RUB","message":"Epic!","isGift":false,"isTest":true}`,
	})
	bus.Publish(events.Event{
		Topic: "channel.event",
		Data:  `{"type":"donation","user":"Donor","amount":"1200","currency":"RUB","message":"Epic!"}`,
	})

	deadline := time.After(2 * time.Second)
	var plays []AlertPlayEvent
	for {
		select {
		case ev := <-ch:
			if ev.Topic == "alert.play" {
				var p AlertPlayEvent
				if json.Unmarshal([]byte(ev.Data), &p) == nil {
					plays = append(plays, p)
				}
			}
		case <-time.After(250 * time.Millisecond):
			if len(plays) == 0 {
				continue
			}
			goto done
		case <-deadline:
			goto done
		}
	}
done:
	if len(plays) != 1 || plays[0].RuleID != "don-epic" {
		t.Fatalf("expected strictly 1 don-epic alert play, got %+v", plays)
	}
}
