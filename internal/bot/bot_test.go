package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/twitch"
)

type fakeAuth struct {
	mu           sync.Mutex
	session      twitch.Session
	token        string
	refreshToken string
	refreshCalls atomic.Int32
	listeners    map[int]func(twitch.Session)
	nextID       int
}

func (f *fakeAuth) Session() twitch.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.session
}

func (f *fakeAuth) AccessToken(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.token == "" {
		return "", twitch.ErrNotConnected
	}
	return f.token, nil
}

func (f *fakeAuth) RefreshToken(context.Context) (string, error) {
	f.refreshCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refreshToken != "" {
		f.token = f.refreshToken
	}
	return f.token, nil
}

func (f *fakeAuth) OnChange(fn func(twitch.Session)) func() {
	f.mu.Lock()
	if f.listeners == nil {
		f.listeners = map[int]func(twitch.Session){}
	}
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

func TestCommandParserTemplatePermissionsAndCooldowns(t *testing.T) {
	trig, args, raw, ok := ParseCommand("  !Дискорд  foo  bar ")
	if !ok || trig != "!дискорд" || len(args) != 2 || args[0] != "foo" || raw != "foo  bar" {
		t.Fatalf("ParseCommand = (%q, %v, %q, %v)", trig, args, raw, ok)
	}
	if _, _, _, ok := ParseCommand("hello world"); ok {
		t.Fatal("plain text must not parse as command")
	}

	// Single-pass template expansion must NOT re-expand {uptime} injected via {args}.
	got := ExpandTemplate("Hi {user}: {1} / {args} ({uptime}, {viewers})", map[string]string{
		"user":    "Alice",
		"1":       "first",
		"args":    "{uptime}",
		"uptime":  "2ч 10м",
		"viewers": "42",
	})
	if got != "Hi Alice: first / {uptime} (2ч 10м, 42)" {
		t.Fatalf("ExpandTemplate double-expanded: %q", got)
	}

	if !RoleAllows(RoleModerator, RoleVIP) || RoleAllows(RoleSubscriber, RoleModerator) || RoleFromBadges([]string{"subscriber", "vip"}) != RoleVIP {
		t.Fatal("role hierarchy check failed")
	}

	cd := NewCooldownTracker()
	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	if !cd.Allow("!hi", "alice", 5, 15, now) {
		t.Fatal("first call should be allowed")
	}
	if cd.Allow("!hi", "bob", 5, 15, now.Add(2*time.Second)) {
		t.Fatal("global cooldown should block bob")
	}
	if cd.Allow("!hi", "alice", 5, 15, now.Add(6*time.Second)) {
		t.Fatal("user cooldown should block alice")
	}
	if !cd.Allow("!hi", "bob", 5, 15, now.Add(6*time.Second)) {
		t.Fatal("bob should pass once global cooldown expires")
	}
	if !cd.Allow("!hi", "alice", 5, 15, now.Add(16*time.Second)) {
		t.Fatal("alice should pass once user cooldown expires")
	}
}

func TestBuiltinRegistryAndCommandsList(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "bot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mux := http.NewServeMux()
	svc := register(t.Context(), mux, db, nil, nil, Options{SendInterval: 10 * time.Millisecond})

	if err := svc.RegisterBuiltin(BuiltinCommand{
		Trigger:    "!deaths",
		Permission: RoleEveryone,
		Handler: func(context.Context, Invocation) (string, error) {
			return "Deaths: 3", nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	// User command colliding with built-in trigger is rejected with 409.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/bot/commands", strings.NewReader(`{"trigger":"!deaths","response":"override"}`)))
	if w.Code != http.StatusConflict {
		t.Fatalf("collision status = %d, want 409", w.Code)
	}

	// Add mod-only and everyone custom commands.
	for _, body := range []string{
		`{"trigger":"!discord","response":"https://discord.example","permission":"everyone"}`,
		`{"trigger":"!modonly","response":"secret","permission":"moderator"}`,
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/bot/commands", strings.NewReader(body)))
		if w.Code != http.StatusCreated {
			t.Fatalf("POST command %s = %d %s", body, w.Code, w.Body.String())
		}
	}

	everyoneList, err := svc.handleCommandsList(t.Context(), Invocation{Role: RoleEveryone})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(everyoneList, "!commands") || !strings.Contains(everyoneList, "!deaths") || !strings.Contains(everyoneList, "!discord") || strings.Contains(everyoneList, "!modonly") {
		t.Fatalf("unexpected everyone commands list: %q", everyoneList)
	}
	modList, err := svc.handleCommandsList(t.Context(), Invocation{Role: RoleModerator})
	if err != nil || !strings.Contains(modList, "!modonly") {
		t.Fatalf("mod list missing !modonly: %q", modList)
	}
}

func TestBotCommandsTimersRepliesCRUDAndValidation(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "bot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mux := http.NewServeMux()
	register(t.Context(), mux, db, nil, nil, Options{SendInterval: 10 * time.Millisecond})

	req := func(method, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
		return w
	}

	// Create command with Cyrillic trigger and group.
	cw := req(http.MethodPost, "/bot/commands", `{"trigger":"!ПриВет","response":"Привет, {user}!","group":"инфо","permission":"everyone","cooldownGlobal":1,"cooldownUser":2,"enabled":true}`)
	if cw.Code != http.StatusCreated {
		t.Fatalf("POST cmd = %d %s", cw.Code, cw.Body.String())
	}
	var created Command
	_ = json.Unmarshal(cw.Body.Bytes(), &created)
	if created.Trigger != "!привет" {
		t.Fatalf("trigger not normalized: %+v", created)
	}

	// Search by Cyrillic substring and group.
	gw := req(http.MethodGet, "/bot/commands?q=ПРИВ&group=ИНФО", "")
	if gw.Code != http.StatusOK || !strings.Contains(gw.Body.String(), created.ID) {
		t.Fatalf("search failed: %d %s", gw.Code, gw.Body.String())
	}

	// Invalid command rejected.
	if w := req(http.MethodPost, "/bot/commands", `{"trigger":"bad","response":"hi"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid trigger status = %d, want 400", w.Code)
	}

	// Timer CRUD + validation.
	tw := req(http.MethodPost, "/bot/timers", `{"name":"Promo","message":"Follow!","intervalSeconds":120,"minChatLines":3,"onlyWhenLive":true,"enabled":true}`)
	if tw.Code != http.StatusCreated {
		t.Fatalf("POST timer = %d %s", tw.Code, tw.Body.String())
	}
	var tmr Timer
	_ = json.Unmarshal(tw.Body.Bytes(), &tmr)
	if w := req(http.MethodPost, "/bot/timers", `{"name":"TooFast","message":"x","intervalSeconds":10}`); w.Code != http.StatusBadRequest {
		t.Fatalf("fast timer status = %d, want 400", w.Code)
	}
	if w := req(http.MethodDelete, "/bot/timers/"+tmr.ID, ""); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE timer = %d", w.Code)
	}

	// Replies auto-seed 9 defaults and update cleanly.
	rw := req(http.MethodGet, "/bot/replies", "")
	var rlist struct {
		Replies []EventReply `json:"replies"`
	}
	_ = json.Unmarshal(rw.Body.Bytes(), &rlist)
	if len(rlist.Replies) != 9 {
		t.Fatalf("expected 9 seeded replies, got %d", len(rlist.Replies))
	}
	uw := req(http.MethodPut, "/bot/replies", `{"replies":[{"eventType":"follow","template":"Thx {user}!","enabled":true}]}`)
	if uw.Code != http.StatusOK || !strings.Contains(uw.Body.String(), `"Thx {user}!"`) {
		t.Fatalf("PUT replies = %d %s", uw.Code, uw.Body.String())
	}

	// Toggle bot status.
	sw := req(http.MethodPost, "/bot/status", `{"enabled":false}`)
	if sw.Code != http.StatusOK || !strings.Contains(sw.Body.String(), `"enabled":false`) {
		t.Fatalf("POST status = %d %s", sw.Code, sw.Body.String())
	}
}

func TestTimersRespectIntervalActivityAndLiveGuard(t *testing.T) {
	var live atomic.Bool
	sentCh := make(chan string, 4)
	helix := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/helix/streams":
			if !live.Load() {
				_, _ = w.Write([]byte(`{"data":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"started_at":"2026-12-30T17:00:00Z","viewer_count":77,"title":"Test","game_name":"Go"}]}`))
		case "/helix/chat/messages":
			var body struct {
				Message string `json:"message"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			sentCh <- body.Message
			_, _ = w.Write([]byte(`{"data":[{"message_id":"tmr-1","is_sent":true}]}`))
		}
	}))
	defer helix.Close()

	db, err := storage.Open(filepath.Join(t.TempDir(), "bot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	auth := &fakeAuth{
		session: twitch.Session{ClientID: "cid", UserID: "99", Login: "host", Scopes: []string{twitch.ScopeReadChat, twitch.ScopeWriteChat}, Active: true},
		token:   "tok",
	}
	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	var nowNS atomic.Int64
	nowNS.Store(now.UnixNano())
	svc := register(t.Context(), http.NewServeMux(), db, nil, auth, Options{
		MessagesURL:       helix.URL + "/helix/chat/messages",
		StreamsURL:        helix.URL + "/helix/streams",
		SendInterval:      5 * time.Millisecond,
		TimerTickInterval: time.Hour,
		StreamCacheTTL:    time.Nanosecond,
		Now:               func() time.Time { return time.Unix(0, nowNS.Load()).UTC() },
	})
	_, err = svc.store.CreateTimer(t.Context(), Timer{
		Name:            "Check",
		Message:         "Uptime {uptime}, viewers {viewers}",
		IntervalSeconds: 60,
		MinChatLines:    2,
		OnlyWhenLive:    true,
		Enabled:         true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Offline + 0 lines -> does not fire.
	svc.checkTimers(t.Context())
	select {
	case msg := <-sentCh:
		t.Fatalf("timer fired while offline with insufficient chat lines: %q", msg)
	case <-time.After(30 * time.Millisecond):
	}

	// Offline + enough lines -> still blocked by onlyWhenLive.
	svc.mu.Lock()
	svc.chatLines = 3
	svc.mu.Unlock()
	svc.checkTimers(t.Context())
	select {
	case msg := <-sentCh:
		t.Fatalf("timer fired while offline despite onlyWhenLive=true: %q", msg)
	case <-time.After(30 * time.Millisecond):
	}

	// Live + enough lines -> fires!
	live.Store(true)
	nowNS.Store(now.Add(time.Second).UnixNano())
	svc.checkTimers(t.Context())
	select {
	case msg := <-sentCh:
		if msg != "Uptime 1ч 0м, viewers 77" {
			t.Fatalf("unexpected timer message: %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected timer to deliver message once live")
	}

	// Second check immediately after does not fire until interval & new lines accrue.
	svc.checkTimers(t.Context())
	select {
	case msg := <-sentCh:
		t.Fatalf("timer fired before interval/chat lines reset: %q", msg)
	case <-time.After(30 * time.Millisecond):
	}
}

func TestEventAutoRepliesAndBurstSpacing(t *testing.T) {
	type sentRecord struct {
		message string
		at      time.Time
	}
	var (
		mu       sync.Mutex
		sent     []sentRecord
		first401 atomic.Bool
	)
	first401.Store(true)
	done := make(chan struct{}, 1)
	helix := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/helix/chat/messages" {
			if first401.CompareAndSwap(true, false) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var body struct {
				Message string `json:"message"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sent = append(sent, sentRecord{message: body.Message, at: time.Now()})
			n := len(sent)
			mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"data":[{"message_id":"bot-msg-%d","is_sent":true}]}`, n)
			if n == 3 {
				done <- struct{}{}
			}
		}
	}))
	defer helix.Close()

	db, err := storage.Open(filepath.Join(t.TempDir(), "bot.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var bus events.Bus
	auth := &fakeAuth{
		session:      twitch.Session{ClientID: "cid", UserID: "99", Login: "host", Scopes: []string{twitch.ScopeReadChat, twitch.ScopeWriteChat}, Active: true},
		token:        "expired",
		refreshToken: "fresh",
	}
	svc := register(t.Context(), http.NewServeMux(), db, &bus, auth, Options{
		MessagesURL:       helix.URL + "/helix/chat/messages",
		StreamsURL:        helix.URL + "/helix/streams",
		SendInterval:      45 * time.Millisecond,
		TimerTickInterval: time.Hour,
	})
	_, err = svc.store.UpdateReplies(t.Context(), []EventReply{
		{EventType: "follow", Template: "Hi {user}!", Enabled: true},
		{EventType: "raid", Template: "Raid {user} ({viewers})", Enabled: true},
		{EventType: "donation", Template: "Donate {user} {amount} {currency}", Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	svc.HandleChannelEvent(t.Context(), ChannelEvent{Type: "follow", User: "Alice"})
	svc.HandleChannelEvent(t.Context(), ChannelEvent{Type: "raid", User: "Bob", Viewers: 12})
	svc.HandleChannelEvent(t.Context(), ChannelEvent{Type: "donation", User: "Cara", Amount: "100", Currency: "RUB"})

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for 3 paced replies")
	}
	if auth.refreshCalls.Load() != 1 {
		t.Fatalf("expected 1 token refresh on 401, got %d", auth.refreshCalls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 3 {
		t.Fatalf("sent len = %d", len(sent))
	}
	for i := 1; i < len(sent); i++ {
		if gap := sent[i].at.Sub(sent[i-1].at); gap < 35*time.Millisecond {
			t.Errorf("burst spacing %d->%d too short: %v", i-1, i, gap)
		}
	}
	if !svc.isSentByBot("bot-msg-1") {
		t.Fatal("expected sent message ID to be recorded for loop prevention")
	}
	// Demo messages must never trigger live Helix sends.
	svc.bus.Publish(events.Event{Topic: "chat", Data: `{"id":"demo-1","source":"demo","author":"Host","text":"!commands"}`})
	time.Sleep(30 * time.Millisecond)
	if len(svc.queue) != 0 {
		t.Fatal("demo message should not trigger live bot send")
	}
}

func TestSendMessageSanitizesAndEnqueues(t *testing.T) {
	var nilSvc *Service
	if nilSvc.SendMessage("hello") {
		t.Fatal("nil service must return false")
	}
	svc := &Service{queue: make(chan queuedMessage, 4)}
	if svc.SendMessage("   \r\n\t\x00  ") {
		t.Fatal("empty/control-only message must be rejected")
	}
	if !svc.SendMessage("Привет\nмир\x07!") {
		t.Fatal("expected valid message to be enqueued")
	}
	got := <-svc.queue
	if got.text != "Привет мир!" || got.replyToID != "" {
		t.Fatalf("queued = %+v, want text=%q replyToID=%q", got, "Привет мир!", "")
	}
}
