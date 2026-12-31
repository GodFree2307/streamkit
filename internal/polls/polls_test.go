package polls

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/twitch"
)

type fakeAuth struct {
	mu        sync.Mutex
	sess      twitch.Session
	nextID    int
	listeners map[int]func(twitch.Session)
}

func newFakeAuth(sess twitch.Session) *fakeAuth {
	return &fakeAuth{
		sess:      sess,
		listeners: make(map[int]func(twitch.Session)),
	}
}

func (f *fakeAuth) Session() twitch.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := f.sess
	cp.Scopes = slices.Clone(f.sess.Scopes)
	return cp
}

func (f *fakeAuth) AccessToken(context.Context) (string, error) {
	return "fake-access-token", nil
}

func (f *fakeAuth) RefreshToken(context.Context) (string, error) {
	return "fake-access-token", nil
}

func (f *fakeAuth) OnChange(fn func(twitch.Session)) func() {
	f.mu.Lock()
	f.nextID++
	id := f.nextID
	f.listeners[id] = fn
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		delete(f.listeners, id)
		f.mu.Unlock()
	}
}

func (f *fakeAuth) SetSession(sess twitch.Session) {
	f.mu.Lock()
	f.sess = sess
	fns := make([]func(twitch.Session), 0, len(f.listeners))
	for _, fn := range f.listeners {
		fns = append(fns, fn)
	}
	cp := sess
	cp.Scopes = slices.Clone(sess.Scopes)
	f.mu.Unlock()
	for _, fn := range fns {
		fn(cp)
	}
}

func TestPollEventSubLifecycleAndAutoHide(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "polls.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	bus := new(events.Bus)
	ch, unsub := bus.Subscribe()
	defer unsub()

	now := time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC)
	svc := NewService(ctx, db, bus, nil, Options{
		Now:          func() time.Time { return now },
		AutoHideUnit: 10 * time.Millisecond,
	})
	svc.Start()

	// Configure short auto-hide (4 * 10ms = 40ms).
	cfg := DefaultSettings()
	cfg.AutoHideSeconds = 4
	if err := svc.store.SaveSettings(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.settings = cfg
	svc.mu.Unlock()

	readNext := func() StateSnapshot {
		t.Helper()
		select {
		case ev := <-ch:
			if ev.Topic != "polls.state" {
				t.Fatalf("unexpected topic %q", ev.Topic)
			}
			var snap StateSnapshot
			if err := json.Unmarshal([]byte(ev.Data), &snap); err != nil {
				t.Fatalf("decode snapshot: %v", err)
			}
			return snap
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for polls.state event")
			return StateSnapshot{}
		}
	}

	svc.ApplyNotification(twitch.Notification{
		SubscriptionType: "channel.poll.begin",
		Event: json.RawMessage(`{
			"id":"poll-1",
			"title":"Next game?",
			"choices":[
				{"id":"c1","title":"Horror"},
				{"id":"c2","title":"RPG"}
			],
			"started_at":"2026-12-31T20:00:00Z",
			"ends_at":"2026-12-31T20:01:00Z"
		}`),
	})
	snap := readNext()
	if snap.Active == nil || snap.Active.Kind != KindPoll || snap.Active.Status != PhaseActive || len(snap.Active.Options) != 2 {
		t.Fatalf("unexpected begin snap: %+v", snap.Active)
	}

	svc.ApplyNotification(twitch.Notification{
		SubscriptionType: "channel.poll.progress",
		Event: json.RawMessage(`{
			"id":"poll-1",
			"title":"Next game?",
			"choices":[
				{"id":"c1","title":"Horror","votes":3,"channel_points_votes":1,"bits_votes":0},
				{"id":"c2","title":"RPG","votes":1,"channel_points_votes":0,"bits_votes":0}
			],
			"started_at":"2026-12-31T20:00:00Z",
			"ends_at":"2026-12-31T20:01:00Z"
		}`),
	})
	snap = readNext()
	if snap.Active.TotalVotes != 4 || snap.Active.Options[0].Percent != 75 || snap.Active.Options[1].Percent != 25 {
		t.Fatalf("unexpected progress percentages: %+v", snap.Active)
	}

	svc.ApplyNotification(twitch.Notification{
		SubscriptionType: "channel.poll.end",
		Event: json.RawMessage(`{
			"id":"poll-1",
			"title":"Next game?",
			"status":"completed",
			"choices":[
				{"id":"c1","title":"Horror","votes":2,"channel_points_votes":6,"bits_votes":2},
				{"id":"c2","title":"RPG","votes":2}
			],
			"ended_at":"2026-12-31T20:00:45Z"
		}`),
	})
	snap = readNext()
	if snap.Active == nil || snap.Active.Status != PhaseCompleted {
		t.Fatalf("expected completed poll, got %+v", snap.Active)
	}
	if snap.Active.TotalVotes != 10 || !snap.Active.Options[0].Winner || snap.Active.Options[1].Winner || snap.Active.Options[0].Percent != 80 {
		t.Fatalf("unexpected end winner/totals: %+v", snap.Active)
	}
	if snap.Active.HideAt == "" {
		t.Fatal("expected hideAt timestamp on completed poll")
	}

	// Auto-hide clears active item and publishes polls.state.
	snap = readNext()
	if snap.Active != nil {
		t.Fatalf("expected active item cleared after auto-hide, got %+v", snap.Active)
	}
}

func TestPredictionEventSubLifecycleLockAndCancel(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "pred.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	svc := NewService(ctx, db, nil, nil, Options{
		AutoHideUnit: 5 * time.Millisecond,
	})
	svc.Start()
	svc.mu.Lock()
	svc.settings.AutoHideSeconds = 5
	svc.mu.Unlock()

	svc.ApplyNotification(twitch.Notification{
		SubscriptionType: "channel.prediction.begin",
		Event: json.RawMessage(`{
			"id":"pred-1",
			"title":"Beat boss first try?",
			"outcomes":[
				{"id":"o1","title":"Believe","color":"blue","users":0,"channel_points":0},
				{"id":"o2","title":"Doubt","color":"pink","users":0,"channel_points":0}
			],
			"locks_at":"2026-12-31T20:02:00Z"
		}`),
	})
	if got := svc.Snapshot().Active; got == nil || got.Kind != KindPrediction || got.Options[0].Color != "#38bdf8" || got.Options[1].Color != "#f472b6" {
		t.Fatalf("unexpected prediction begin: %+v", got)
	}

	svc.ApplyNotification(twitch.Notification{
		SubscriptionType: "channel.prediction.progress",
		Event: json.RawMessage(`{
			"id":"pred-1",
			"title":"Beat boss first try?",
			"outcomes":[
				{"id":"o1","title":"Believe","color":"blue","users":2,"channel_points":250,"top_predictors":[{"user_name":"Alice","channel_points_used":200}]},
				{"id":"o2","title":"Doubt","color":"pink","users":4,"channel_points":750,"top_predictors":[{"user_login":"bob_gg","channel_points_used":500}]}
			],
			"locks_at":"2026-12-31T20:02:00Z"
		}`),
	})
	got := svc.Snapshot().Active
	if got.TotalPoints != 1000 || got.TotalUsers != 6 || got.Options[0].Percent != 25 || got.Options[0].Odds != 4 || got.Options[0].TopPredictor != "Alice" || got.Options[1].TopPredictor != "bob_gg" {
		t.Fatalf("unexpected prediction progress: %+v", got)
	}

	svc.ApplyNotification(twitch.Notification{
		SubscriptionType: "channel.prediction.lock",
		Event: json.RawMessage(`{
			"id":"pred-1",
			"title":"Beat boss first try?",
			"outcomes":[
				{"id":"o1","title":"Believe","color":"blue","users":2,"channel_points":250},
				{"id":"o2","title":"Doubt","color":"pink","users":4,"channel_points":750}
			]
		}`),
	})
	if got := svc.Snapshot().Active; got.Status != PhaseLocked || got.EndsAt != "" {
		t.Fatalf("expected locked prediction, got %+v", got)
	}

	svc.ApplyNotification(twitch.Notification{
		SubscriptionType: "channel.prediction.end",
		Event: json.RawMessage(`{
			"id":"pred-1",
			"title":"Beat boss first try?",
			"status":"resolved",
			"winning_outcome_id":"o2",
			"outcomes":[
				{"id":"o1","title":"Believe","color":"blue","users":2,"channel_points":250},
				{"id":"o2","title":"Doubt","color":"pink","users":4,"channel_points":750}
			]
		}`),
	})
	got = svc.Snapshot().Active
	if got.Status != PhaseCompleted || !got.Options[1].Winner || got.Options[0].Winner {
		t.Fatalf("expected o2 winner, got %+v", got)
	}

	// Canceled prediction maps to PhaseCancelled and clears after auto-hide.
	svc.ApplyNotification(twitch.Notification{
		SubscriptionType: "channel.prediction.end",
		Event: json.RawMessage(`{
			"id":"pred-2",
			"title":"Canceled bet",
			"status":"canceled",
			"outcomes":[
				{"id":"o1","title":"Yes","color":"blue","users":1,"channel_points":50}
			]
		}`),
	})
	if got := svc.Snapshot().Active; got == nil || got.Status != PhaseCancelled {
		t.Fatalf("expected cancelled prediction, got %+v", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if svc.Snapshot().Active == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("expected canceled prediction to auto-hide, still have %+v", svc.Snapshot().Active)
}

func TestPollsEventSubWebSocketIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var (
		mu      sync.Mutex
		subList []string
	)
	helix := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Type string `json:"type"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		subList = append(subList, body.Type)
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer helix.Close()

	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		welcome, _ := json.Marshal(map[string]any{
			"metadata": map[string]any{
				"message_id":   "w-1",
				"message_type": "session_welcome",
			},
			"payload": map[string]any{
				"session": map[string]any{
					"id":                        "sess-polls",
					"keepalive_timeout_seconds": 10,
				},
			},
		})
		_ = conn.Write(ctx, websocket.MessageText, welcome)
		<-ctx.Done()
	}))
	defer wsServer.Close()

	auth := newFakeAuth(twitch.Session{
		Active:   true,
		ClientID: "testclient123",
		UserID:   "777",
		Login:    "streamer",
		Scopes:   []string{twitch.ScopeReadChat, twitch.ScopeReadPolls, twitch.ScopeReadPredictions},
	})
	svc := NewService(ctx, nil, nil, auth, Options{
		WSURL:            "ws" + strings.TrimPrefix(wsServer.URL, "http"),
		SubscriptionsURL: helix.URL,
	})
	svc.Start()

	waitSubs := func(wantCount int) []string {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			n := len(subList)
			cp := slices.Clone(subList)
			mu.Unlock()
			if n >= wantCount {
				return cp
			}
			time.Sleep(15 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("got %d subscriptions (%v), want %d", len(subList), subList, wantCount)
		return nil
	}

	gotAll := waitSubs(7)
	for _, want := range []string{
		"channel.poll.begin", "channel.poll.progress", "channel.poll.end",
		"channel.prediction.begin", "channel.prediction.progress", "channel.prediction.lock", "channel.prediction.end",
	} {
		if !slices.Contains(gotAll, want) {
			t.Fatalf("missing subscription %s in %v", want, gotAll)
		}
	}

	// Downgrading to poll-only scope reconciles cleanly and registers only the 3 poll topics.
	mu.Lock()
	subList = nil
	mu.Unlock()
	auth.SetSession(twitch.Session{
		Active:   true,
		ClientID: "testclient123",
		UserID:   "777",
		Login:    "streamer",
		Scopes:   []string{twitch.ScopeReadChat, twitch.ScopeReadPolls},
	})
	gotPollOnly := waitSubs(3)
	for _, typ := range gotPollOnly {
		if strings.HasPrefix(typ, "channel.prediction.") {
			t.Fatalf("unexpected prediction subscription with poll-only scope: %v", gotPollOnly)
		}
	}
	if len(gotPollOnly) != 3 {
		t.Fatalf("expected 3 poll subscriptions, got %v", gotPollOnly)
	}
}

func TestPollsSettingsPersistenceAndThemeReset(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "settings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	themeExists := func(slug string) bool {
		return slug == ThemeClassic || slug == ThemeNeon || slug == "my-custom"
	}
	svc := NewService(ctx, db, nil, nil, Options{ThemeExists: themeExists})

	if _, err := NormalizeSettings(Settings{WidthPx: 100, Position: PosTopRight}, themeExists); err == nil {
		t.Fatal("expected error for too-small widthPx")
	}
	if _, err := NormalizeSettings(Settings{WidthPx: 400, Position: "invalid"}, themeExists); err == nil {
		t.Fatal("expected error for invalid position")
	}
	if _, err := NormalizeSettings(Settings{WidthPx: 400, Position: PosTopLeft, Theme: "missing"}, themeExists); err == nil {
		t.Fatal("expected error for unknown theme")
	}

	cfg := DefaultSettings()
	cfg.Theme = "my-custom"
	cfg.BgColor = "transparent"
	cfg.AutoHideSeconds = 0
	norm, err := NormalizeSettings(cfg, themeExists)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.store.SaveSettings(ctx, norm); err != nil {
		t.Fatal(err)
	}

	reopened := NewService(ctx, db, nil, nil, Options{ThemeExists: themeExists})
	got := reopened.Snapshot().Settings
	if got.Theme != "my-custom" || got.BgColor != "transparent" || got.AutoHideSeconds != 0 {
		t.Fatalf("unexpected persisted settings: %+v", got)
	}

	if err := reopened.ResetTheme(ctx, "my-custom"); err != nil {
		t.Fatal(err)
	}
	if reopened.Snapshot().Settings.Theme != ThemeClassic {
		t.Fatalf("expected theme reset to classic, got %q", reopened.Snapshot().Settings.Theme)
	}
}

func TestPollsSimulateHTTPFlow(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "http.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	mux := http.NewServeMux()
	bus := new(events.Bus)
	Register(ctx, mux, db, bus, nil, Options{
		OverlayHTML: []byte("<html>polls-ok</html>"),
	})

	doSim := func(body string, wantCode int) StateSnapshot {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/polls/simulate", strings.NewReader(body))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != wantCode {
			t.Fatalf("POST /polls/simulate %s = %d, want %d (body=%s)", body, w.Code, wantCode, w.Body.String())
		}
		if wantCode != http.StatusOK {
			return StateSnapshot{}
		}
		var snap StateSnapshot
		if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
			t.Fatalf("decode snap: %v", err)
		}
		return snap
	}

	// Overlay serves HTML.
	ow := httptest.NewRecorder()
	mux.ServeHTTP(ow, httptest.NewRequest(http.MethodGet, "/overlay/polls", nil))
	if ow.Code != http.StatusOK || !strings.Contains(ow.Body.String(), "polls-ok") {
		t.Fatalf("GET /overlay/polls = %d, %q", ow.Code, ow.Body.String())
	}

	// Poll lifecycle: begin -> progress -> end -> clear.
	snap := doSim(`{"action":"begin","kind":"poll","title":"Best map?","choices":["A","B"]}`, http.StatusOK)
	if snap.Active == nil || snap.Active.Title != "Best map?" || len(snap.Active.Options) != 2 {
		t.Fatalf("unexpected sim poll begin: %+v", snap.Active)
	}
	snap = doSim(`{"action":"progress"}`, http.StatusOK)
	if snap.Active.TotalVotes <= 0 {
		t.Fatalf("expected votes > 0 after progress: %+v", snap.Active)
	}
	snap = doSim(`{"action":"end","winnerIndex":1}`, http.StatusOK)
	if snap.Active.Status != PhaseCompleted || !snap.Active.Options[1].Winner {
		t.Fatalf("expected option 1 winner: %+v", snap.Active)
	}
	snap = doSim(`{"action":"clear"}`, http.StatusOK)
	if snap.Active != nil {
		t.Fatalf("expected cleared state, got %+v", snap.Active)
	}

	// Prediction lifecycle: begin -> progress -> lock -> end.
	snap = doSim(`{"action":"begin","kind":"prediction"}`, http.StatusOK)
	if snap.Active == nil || snap.Active.Kind != KindPrediction {
		t.Fatalf("expected prediction, got %+v", snap.Active)
	}
	snap = doSim(`{"action":"progress"}`, http.StatusOK)
	if snap.Active.TotalPoints <= 0 || snap.Active.Options[0].Odds <= 0 {
		t.Fatalf("expected points and odds after progress: %+v", snap.Active)
	}
	snap = doSim(`{"action":"lock"}`, http.StatusOK)
	if snap.Active.Status != PhaseLocked {
		t.Fatalf("expected locked prediction, got %+v", snap.Active)
	}
	snap = doSim(`{"action":"end","winnerIndex":0}`, http.StatusOK)
	if snap.Active.Status != PhaseCompleted || !snap.Active.Options[0].Winner {
		t.Fatalf("expected outcome 0 winner: %+v", snap.Active)
	}

	// Invalid actions fail with 400.
	doSim(`{"action":"bogus"}`, http.StatusBadRequest)
	doSim(`{"action":"lock"}`, http.StatusBadRequest)

	// GET /polls/active matches latest state.
	aw := httptest.NewRecorder()
	mux.ServeHTTP(aw, httptest.NewRequest(http.MethodGet, "/polls/active", nil))
	if aw.Code != http.StatusOK {
		t.Fatalf("GET /polls/active = %d", aw.Code)
	}
}
