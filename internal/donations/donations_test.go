package donations

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/twitch"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "donations-test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

type fakeAuth struct {
	mu        sync.Mutex
	sess      twitch.Session
	listeners []func(twitch.Session)
}

func (f *fakeAuth) Session() twitch.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := f.sess
	cp.Scopes = slices.Clone(f.sess.Scopes)
	return cp
}

func (f *fakeAuth) SetSession(s twitch.Session) {
	f.mu.Lock()
	f.sess = s
	ls := slices.Clone(f.listeners)
	f.mu.Unlock()
	for _, fn := range ls {
		fn(f.Session())
	}
}

func (f *fakeAuth) AccessToken(context.Context) (string, error) {
	return "mock-twitch-access-token", nil
}

func (f *fakeAuth) RefreshToken(context.Context) (string, error) {
	return "mock-twitch-refresh-token", nil
}

func (f *fakeAuth) OnChange(fn func(twitch.Session)) func() {
	f.mu.Lock()
	f.listeners = append(f.listeners, fn)
	idx := len(f.listeners) - 1
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		f.listeners[idx] = func(twitch.Session) {}
		f.mu.Unlock()
	}
}

type stubConnector struct {
	id          string
	label       string
	fetchFn     func(ctx context.Context, page int) ([]Donation, bool, error)
	streamFn    func(ctx context.Context, onConnected func(), onDonation func(Donation)) error
	streamCalls atomic.Int32
	fetchCalls  atomic.Int32
}

func (s *stubConnector) ID() string    { return s.id }
func (s *stubConnector) Label() string { return s.label }

func (s *stubConnector) FetchRecent(ctx context.Context, _ *http.Client, _ ProviderConfig, _ string, page int) ([]Donation, bool, error) {
	s.fetchCalls.Add(1)
	if s.fetchFn != nil {
		return s.fetchFn(ctx, page)
	}
	return nil, false, nil
}

func (s *stubConnector) Stream(ctx context.Context, _ *http.Client, _ ProviderConfig, _ string, onConnected func(), onDonation func(Donation)) error {
	s.streamCalls.Add(1)
	if s.streamFn != nil {
		return s.streamFn(ctx, onConnected, onDonation)
	}
	if onConnected != nil {
		onConnected()
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestDeduplicationAcrossStreamPollingBackfillAndImport(t *testing.T) {
	db := openTestDB(t)
	bus := new(events.Bus)
	ch, unsub := bus.Subscribe()
	defer unsub()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	streamPush := make(chan Donation, 2)
	stub := &stubConnector{
		id:    ProviderDonationAlerts,
		label: "DonationAlerts",
		fetchFn: func(_ context.Context, page int) ([]Donation, bool, error) {
			if page > 1 {
				return nil, false, nil
			}
			return []Donation{
				{Provider: ProviderDonationAlerts, ExternalID: "ext-backfill", DonorName: "OldDonor", Amount: 100, Currency: "RUB", Message: "missed"},
				{Provider: ProviderDonationAlerts, ExternalID: "ext-dup", DonorName: "Alice", Amount: 10, Currency: "USD", Message: "hello"},
			}, false, nil
		},
		streamFn: func(ctx context.Context, onConnected func(), onDonation func(Donation)) error {
			onConnected()
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case d := <-streamPush:
					onDonation(d)
				}
			}
		},
	}

	svc := NewService(ctx, db, bus, nil, Options{
		Connectors:           map[string]Connector{ProviderDonationAlerts: stub},
		FallbackPollInterval: 50 * time.Millisecond,
		StreamRetryInterval:  200 * time.Millisecond,
	})
	enabled := true
	tok := "secret-da-token"
	if _, err := svc.Store().SaveProvider(ctx, ProviderUpdateRequest{
		Provider: ProviderDonationAlerts,
		Enabled:  &enabled,
		Token:    &tok,
	}); err != nil {
		t.Fatal(err)
	}
	svc.Start()

	// Wait for startup backfill + stream connect.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		dc, _, _ := svc.Store().Counts(ctx)
		if dc == 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	dc, _, err := svc.Store().Counts(ctx)
	if err != nil || dc != 2 {
		t.Fatalf("after backfill donation count = %d, err=%v; want 2", dc, err)
	}

	// Send duplicate via stream (must NOT insert or emit), then a unique live donation.
	streamPush <- Donation{Provider: ProviderDonationAlerts, ExternalID: "ext-dup", DonorName: "Alice", Amount: 10, Currency: "USD", Message: "dup"}
	streamPush <- Donation{Provider: ProviderDonationAlerts, ExternalID: "ext-live", DonorName: "Bob", Amount: 20, Currency: "USD", Message: "live!"}

	// Wait for live bus events.
	var liveDonations []Donation
	var liveChannelEvents []ChannelEvent
	wait := time.After(2 * time.Second)
collect:
	for len(liveDonations) < 1 || len(liveChannelEvents) < 1 {
		select {
		case ev := <-ch:
			if ev.Topic == "donation" {
				var d Donation
				if json.Unmarshal([]byte(ev.Data), &d) == nil {
					liveDonations = append(liveDonations, d)
				}
			} else if ev.Topic == "channel.event" {
				var ce ChannelEvent
				if json.Unmarshal([]byte(ev.Data), &ce) == nil {
					liveChannelEvents = append(liveChannelEvents, ce)
				}
			}
		case <-wait:
			break collect
		}
	}
	if len(liveDonations) != 1 || liveDonations[0].ExternalID != "ext-live" {
		t.Fatalf("live donations = %+v, want strictly 1 (ext-live)", liveDonations)
	}
	if liveDonations[0].Amount != 20 || liveDonations[0].Currency != "USD" || liveDonations[0].AmountBase != 1900 {
		t.Fatalf("expected normalized USD->RUB amountBase 1900, got %+v", liveDonations[0])
	}
	if len(liveChannelEvents) != 1 || liveChannelEvents[0].Type != EventDonation || liveChannelEvents[0].User != "Bob" || liveChannelEvents[0].Amount != "20" {
		t.Fatalf("live channel.event = %+v", liveChannelEvents)
	}

	// Historical import must skip duplicates and not emit live events.
	res, err := svc.ImportHistory(ctx, ProviderDonationAlerts, 2)
	if err != nil {
		t.Fatalf("ImportHistory err = %v", err)
	}
	if res.Fetched != 2 || res.Inserted != 0 || res.Skipped != 2 {
		t.Fatalf("ImportHistory = %+v, want fetched=2 inserted=0 skipped=2", res)
	}

	dc, _, _ = svc.Store().Counts(ctx)
	if dc != 3 {
		t.Fatalf("final donation count = %d, want 3", dc)
	}
}

func TestAllFiveConnectorsAndGiftMetadata(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// 1. DonationAlerts mock
	daServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "")
			_, auth, err := conn.Read(r.Context())
			if err != nil || !strings.Contains(string(auth), "da-tok") {
				return
			}
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"result":{"data":{"data":{"id":999,"username":"StreamFan","amount":"250.5","currency":"RUB","message":"da live"}}}}`))
			<-r.Context().Done()
			return
		}
		if r.Header.Get("Authorization") != "Bearer da-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":101,"username":"DAUser","amount":150,"currency":"RUB","message":"hi","created_at":"2026-12-31 10:00:00"}],"meta":{"current_page":1,"last_page":2}}`))
	}))
	defer daServer.Close()

	da := &donationAlertsConnector{}
	daCfg := ProviderConfig{APIBaseURL: daServer.URL, StreamURL: "ws" + strings.TrimPrefix(daServer.URL, "http") + "/ws"}
	daItems, more, err := da.FetchRecent(ctx, daServer.Client(), daCfg, "da-tok", 1)
	if err != nil || !more || len(daItems) != 1 || daItems[0].ExternalID != "101" || daItems[0].Amount != 150 {
		t.Fatalf("DonationAlerts FetchRecent = %+v more=%v err=%v", daItems, more, err)
	}
	daGot := make(chan Donation, 1)
	sCtx, sCancel := context.WithCancel(ctx)
	go func() {
		_ = da.Stream(sCtx, daServer.Client(), daCfg, "da-tok", func() {}, func(d Donation) { daGot <- d; sCancel() })
	}()
	select {
	case d := <-daGot:
		if d.ExternalID != "999" || d.DonorName != "StreamFan" || d.Amount != 250.5 {
			t.Fatalf("DonationAlerts Stream = %+v", d)
		}
	case <-ctx.Done():
		t.Fatal("DonationAlerts Stream timed out")
	}

	// 2 & 3. DonatePay (.ru and .eu) mock
	dpSecret := "super-secret-dp-token"
	dpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/transactions":
			if r.URL.Query().Get("access_token") == "bad" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"status":"success","data":[{"id":"dp-1","name":"DPUser","sum":"500","currency":"RUB","comment":"dp rest","created_at":"2026-12-31T10:05:00Z"}]}`))
		case "/api/v2/socket/token":
			_, _ = w.Write([]byte(`{"token":"sock-jwt-1"}`))
		case "/ws":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "")
			_, auth, err := conn.Read(r.Context())
			if err != nil || !strings.Contains(string(auth), "sock-jwt-1") {
				return
			}
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"push":{"pub":{"data":{"id":777,"vars":{"name":"WSFan","sum":"300","comment":"dp ws","currency":"EUR"}}}}}`))
			<-r.Context().Done()
		}
	}))
	defer dpServer.Close()

	for _, id := range []string{ProviderDonatePayRU, ProviderDonatePayEU} {
		dp := DefaultConnectors()[id]
		dpCfg := ProviderConfig{APIBaseURL: dpServer.URL, StreamURL: "ws" + strings.TrimPrefix(dpServer.URL, "http") + "/ws"}
		items, _, err := dp.FetchRecent(ctx, dpServer.Client(), dpCfg, dpSecret, 1)
		if err != nil || len(items) != 1 || items[0].Provider != id || items[0].ExternalID != "dp-1" || items[0].Amount != 500 {
			t.Fatalf("%s FetchRecent = %+v err=%v", id, items, err)
		}
		_, _, badErr := dp.FetchRecent(ctx, dpServer.Client(), dpCfg, "bad", 1)
		if badErr == nil || strings.Contains(badErr.Error(), "access_token=bad") {
			t.Fatalf("%s error leaked token: %v", id, badErr)
		}
		got := make(chan Donation, 1)
		dCtx, dCancel := context.WithCancel(ctx)
		go func() {
			_ = dp.Stream(dCtx, dpServer.Client(), dpCfg, dpSecret, func() {}, func(d Donation) { got <- d; dCancel() })
		}()
		select {
		case d := <-got:
			if d.ExternalID != "777" || d.DonorName != "WSFan" || d.Currency != "EUR" || d.Amount != 300 {
				t.Fatalf("%s Stream = %+v", id, d)
			}
		case <-ctx.Done():
			t.Fatalf("%s Stream timed out", id)
		}
	}

	// 4. DonateX mock (gift metadata + HTTPS image validation + WS)
	dxServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			if r.Header.Get("Authorization") != "Bearer dx-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "")
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"id":"dx-ws-1","donorName":"GiftFan","currency":"RUB","gift":{"name":"Cat Plush","imageUrl":"https://cdn.donatex.gg/cat.png","price":450}}`))
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"dx-1","donorName":"BadImg","amount":100,"currency":"RUB","isGift":true,"giftName":"Badge","giftImageUrl":"http://insecure.example/x.png","giftPrice":100}],"hasMore":false}`))
	}))
	defer dxServer.Close()

	dx := &donateXConnector{}
	dxCfg := ProviderConfig{APIBaseURL: dxServer.URL, StreamURL: "ws" + strings.TrimPrefix(dxServer.URL, "http") + "/ws"}
	dxItems, _, err := dx.FetchRecent(ctx, dxServer.Client(), dxCfg, "dx-tok", 1)
	if err != nil || len(dxItems) != 1 || !dxItems[0].IsGift || dxItems[0].GiftName != "Badge" || dxItems[0].GiftImageURL != "" {
		t.Fatalf("DonateX FetchRecent = %+v err=%v (expected insecure image URL dropped)", dxItems, err)
	}
	dxGot := make(chan Donation, 1)
	dxCtx, dxCancel := context.WithCancel(ctx)
	go func() {
		_ = dx.Stream(dxCtx, dxServer.Client(), dxCfg, "dx-tok", func() {}, func(d Donation) { dxGot <- d; dxCancel() })
	}()
	select {
	case d := <-dxGot:
		if d.ExternalID != "dx-ws-1" || !d.IsGift || d.GiftName != "Cat Plush" || d.GiftImageURL != "https://cdn.donatex.gg/cat.png" || d.Amount != 450 {
			t.Fatalf("DonateX Stream = %+v", d)
		}
	case <-ctx.Done():
		t.Fatal("DonateX Stream timed out")
	}

	// 5. Fetta mock (gift metadata + SSE stream)
	fettaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ft-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/v1/donations/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			fmt.Fprint(w, ": ping\n\ndata: {\"id\":\"ft-sse-1\",\"donorName\":\"FettaFan\",\"amount\":700,\"currency\":\"RUB\",\"isGift\":true,\"giftName\":\"Crown\",\"giftImageUrl\":\"https://cdn.fetta.app/crown.png\",\"giftPrice\":700}\n\n")
			if fl != nil {
				fl.Flush()
			}
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"id":"ft-1","donorName":"FettaRest","amount":200,"currency":"USD","isGift":true,"giftName":"Star","giftImageUrl":"https://cdn.fetta.app/star.png","giftPrice":200}]}`))
	}))
	defer fettaServer.Close()

	ft := &fettaConnector{}
	ftCfg := ProviderConfig{APIBaseURL: fettaServer.URL, StreamURL: fettaServer.URL + "/api/v1/donations/stream"}
	ftItems, _, err := ft.FetchRecent(ctx, fettaServer.Client(), ftCfg, "ft-tok", 1)
	if err != nil || len(ftItems) != 1 || !ftItems[0].IsGift || ftItems[0].GiftName != "Star" || ftItems[0].GiftImageURL != "https://cdn.fetta.app/star.png" {
		t.Fatalf("Fetta FetchRecent = %+v err=%v", ftItems, err)
	}
	ftGot := make(chan Donation, 1)
	ftCtx, ftCancel := context.WithCancel(ctx)
	go func() {
		_ = ft.Stream(ftCtx, fettaServer.Client(), ftCfg, "ft-tok", func() {}, func(d Donation) { ftGot <- d; ftCancel() })
	}()
	select {
	case d := <-ftGot:
		if d.ExternalID != "ft-sse-1" || !d.IsGift || d.GiftName != "Crown" || d.GiftPrice != 700 {
			t.Fatalf("Fetta Stream = %+v", d)
		}
	case <-ctx.Done():
		t.Fatal("Fetta Stream timed out")
	}

	// SanitizeError strips raw secret and query params and clamps to 160 runes.
	longErr := errors.New("GET https://donatepay.ru/api?access_token=mysecret123&x=1 failed with mysecret123 " + strings.Repeat("ё", 200))
	sanitized := SanitizeError(longErr, "mysecret123")
	if strings.Contains(sanitized, "mysecret123") || len([]rune(sanitized)) > 160 {
		t.Fatalf("SanitizeError failed: %q (runes=%d)", sanitized, len([]rune(sanitized)))
	}
}

func TestStreamDropTriggersFallbackPollingAndReconnect(t *testing.T) {
	db := openTestDB(t)
	bus := new(events.Bus)
	ch, unsub := bus.Subscribe()
	defer unsub()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var fetchCount atomic.Int32
	stub := &stubConnector{
		id:    ProviderFetta,
		label: "Fetta",
		fetchFn: func(_ context.Context, _ int) ([]Donation, bool, error) {
			n := fetchCount.Add(1)
			if n >= 2 {
				// Return a new donation during fallback polling.
				return []Donation{{Provider: ProviderFetta, ExternalID: "poll-1", DonorName: "Polled", Amount: 333, Currency: "RUB", Message: "via poll"}}, false, nil
			}
			return nil, false, nil
		},
		streamFn: func(ctx context.Context, onConnected func(), _ func(Donation)) error {
			onConnected()
			if fetchCount.Load() < 2 {
				return errors.New("simulated stream drop")
			}
			<-ctx.Done()
			return ctx.Err()
		},
	}

	svc := NewService(ctx, db, bus, nil, Options{
		Connectors:           map[string]Connector{ProviderFetta: stub},
		FallbackPollInterval: 30 * time.Millisecond,
		StreamRetryInterval:  120 * time.Millisecond,
	})
	enabled := true
	tok := "fetta-tok"
	if _, err := svc.Store().SaveProvider(ctx, ProviderUpdateRequest{
		Provider: ProviderFetta,
		Enabled:  &enabled,
		Token:    &tok,
	}); err != nil {
		t.Fatal(err)
	}
	svc.Start()

	var sawPolling, sawPolledDonation, sawReconnected bool
	deadline := time.After(3 * time.Second)
	for !(sawPolling && sawPolledDonation && sawReconnected) {
		select {
		case ev := <-ch:
			if ev.Topic == "donation" && strings.Contains(ev.Data, "poll-1") {
				sawPolledDonation = true
			}
			if ev.Topic == "donations.status" {
				var snap StatusSnapshot
				if json.Unmarshal([]byte(ev.Data), &snap) == nil {
					for _, p := range snap.Providers {
						if p.Provider == ProviderFetta {
							if p.State == StatePolling {
								sawPolling = true
							}
							if p.State == StateConnected && stub.streamCalls.Load() >= 2 {
								sawReconnected = true
							}
						}
					}
				}
			}
		case <-deadline:
			t.Fatalf("timed out: polling=%v polledDonation=%v reconnected=%v streamCalls=%d fetchCalls=%d",
				sawPolling, sawPolledDonation, sawReconnected, stub.streamCalls.Load(), stub.fetchCalls.Load())
		}
	}
}

func TestTwitchChannelEventSubMapsAllEventTypesToBus(t *testing.T) {
	db := openTestDB(t)
	bus := new(events.Bus)
	ch, unsub := bus.Subscribe()
	defer unsub()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var mu sync.Mutex
	var subTypes []string
	helix := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		subTypes = append(subTypes, req.Type)
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"data":[{"status":"enabled"}]}`))
	}))
	defer helix.Close()

	var sendOnce sync.Once
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"metadata":{"message_id":"w1","message_type":"session_welcome","message_timestamp":"2026-12-31T10:00:00Z"},"payload":{"session":{"id":"sess-1","keepalive_timeout_seconds":30}}}`))

		sendOnce.Do(func() {
			time.Sleep(150 * time.Millisecond)
			frames := []struct {
				id, subType, evJSON string
			}{
				{"m-online", "stream.online", `{"id":"st1","broadcaster_user_login":"host","broadcaster_user_name":"Host"}`},
				{"m-offline", "stream.offline", `{"broadcaster_user_login":"host","broadcaster_user_name":"Host"}`},
				{"m-follow", "channel.follow", `{"user_login":"f1","user_name":"Follower1"}`},
				// Duplicate message_id should be ignored.
				{"m-follow", "channel.follow", `{"user_login":"f1","user_name":"Follower1"}`},
				{"m-sub", "channel.subscribe", `{"user_login":"s1","user_name":"Sub1","tier":"1000","is_gift":false}`},
				// Gift single sub row skipped so channel.subscription.gift handles summary cleanly.
				{"m-sub-gift-skip", "channel.subscribe", `{"user_login":"g1","user_name":"Recip","tier":"1000","is_gift":true}`},
				{"m-resub", "channel.subscription.message", `{"user_login":"r1","user_name":"Resub1","tier":"2000","cumulative_months":12,"message":{"text":"yay"}}`},
				{"m-gift", "channel.subscription.gift", `{"user_login":"g0","user_name":"Gifter","tier":"1000","total":5,"is_anonymous":false}`},
				{"m-raid", "channel.raid", `{"from_broadcaster_user_login":"raider","from_broadcaster_user_name":"Raider","viewers":77}`},
				{"m-cheer", "channel.cheer", `{"user_login":"b1","user_name":"Cheerer","bits":500,"message":"cheer500","is_anonymous":false}`},
				{"m-redemp", "channel.channel_points_custom_reward_redemption.add", `{"id":"red-1","user_login":"u1","user_name":"User1","user_input":"read me","reward":{"id":"rw-1","title":"TTS"}}`},
			}
			for _, f := range frames {
				frame := fmt.Sprintf(`{"metadata":{"message_id":%q,"message_type":"notification","message_timestamp":"2026-12-31T10:01:00Z","subscription_type":%q,"subscription_version":"1"},"payload":{"event":%s}}`, f.id, f.subType, f.evJSON)
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(frame))
			}
		})
		<-r.Context().Done()
	}))
	defer wsServer.Close()

	auth := &fakeAuth{}
	svc := NewService(ctx, db, bus, auth, Options{
		WSURL:            "ws" + strings.TrimPrefix(wsServer.URL, "http"),
		SubscriptionsURL: helix.URL,
		HTTPClient:       helix.Client(),
	})
	svc.Start()

	// Verify scopeless session subscribes only to stream.online, stream.offline, channel.raid.
	_, topicsNoScope, _, missingNoScope := buildTwitchSubscriptions(twitch.Session{Active: true, UserID: "42", Scopes: []string{twitch.ScopeReadChat}})
	if len(topicsNoScope) != 3 || len(missingNoScope) != 4 {
		t.Fatalf("scopeless topics = %v missing=%v", topicsNoScope, missingNoScope)
	}

	// Activate full-scope session.
	auth.SetSession(twitch.Session{
		Active:   true,
		ClientID: "cid",
		UserID:   "42",
		Login:    "host",
		Scopes: []string{
			twitch.ScopeReadChat,
			twitch.ScopeReadFollowers,
			twitch.ScopeReadSubs,
			twitch.ScopeReadBits,
			twitch.ScopeReadRedemptions,
		},
	})

	seenEvents := map[string]int{}
	var seenRedemption bool
	deadline := time.After(3 * time.Second)
	for !(len(seenEvents) >= 9 && seenRedemption) {
		select {
		case ev := <-ch:
			switch ev.Topic {
			case "channel.event":
				var ce ChannelEvent
				if json.Unmarshal([]byte(ev.Data), &ce) == nil {
					seenEvents[ce.Type]++
				}
			case "channel.redemption":
				var rev RedemptionEvent
				if json.Unmarshal([]byte(ev.Data), &rev) == nil && rev.ID == "red-1" && rev.RewardTitle == "TTS" {
					seenRedemption = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for Twitch events: seenEvents=%v seenRedemption=%v", seenEvents, seenRedemption)
		}
	}

	for _, wantType := range []string{EventStreamOnline, EventStreamOffline, EventFollow, EventSub, EventResub, EventGiftSub, EventRaid, EventBits, EventRedemption} {
		if seenEvents[wantType] != 1 {
			t.Fatalf("event %q count = %d, want 1 (all=%v)", wantType, seenEvents[wantType], seenEvents)
		}
	}
	mu.Lock()
	gotSubs := slices.Clone(subTypes)
	mu.Unlock()
	if len(gotSubs) != 9 {
		t.Fatalf("subscribed topics = %v (len=%d), want 9", gotSubs, len(gotSubs))
	}
	_, ec, _ := svc.Store().Counts(ctx)
	if ec != 9 {
		t.Fatalf("channel_events rows = %d, want 9", ec)
	}
}

func TestHTTPProvidersImportAndTestSimulator(t *testing.T) {
	db := openTestDB(t)
	bus := new(events.Bus)
	ch, unsub := bus.Subscribe()
	defer unsub()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	stub := &stubConnector{
		id:    ProviderDonateX,
		label: "DonateX",
		fetchFn: func(_ context.Context, page int) ([]Donation, bool, error) {
			if page > 1 {
				return nil, false, nil
			}
			return []Donation{
				{Provider: ProviderDonateX, ExternalID: "imp-1", DonorName: "Hist", Amount: 1000, Currency: "RUB", IsGift: true, GiftName: "Sword"},
			}, false, nil
		},
	}

	mux := http.NewServeMux()
	svc := Register(ctx, mux, db, bus, nil, Options{
		Connectors: map[string]Connector{ProviderDonateX: stub},
	})

	// Fresh database must return default RUB without error before any PUT.
	fw := httptest.NewRecorder()
	mux.ServeHTTP(fw, httptest.NewRequest(http.MethodGet, "/donations/providers", nil))
	if fw.Code != http.StatusOK || !strings.Contains(fw.Body.String(), `"baseCurrency":"RUB"`) {
		t.Fatalf("fresh GET /donations/providers = %d: %s", fw.Code, fw.Body.String())
	}

	// Configure base currency + provider token (must NOT leak in JSON or SQLite outside Windows).
	body := `{"baseCurrency":"USD","providers":[{"provider":"donatex","enabled":false,"token":"secret-dx-api-key"}]}`
	pw := httptest.NewRecorder()
	mux.ServeHTTP(pw, httptest.NewRequest(http.MethodPut, "/donations/providers", bytes.NewBufferString(body)))
	if pw.Code != http.StatusOK {
		t.Fatalf("PUT /donations/providers = %d: %s", pw.Code, pw.Body.String())
	}
	if strings.Contains(pw.Body.String(), "secret-dx-api-key") {
		t.Fatalf("secret leaked in HTTP response: %s", pw.Body.String())
	}
	if !strings.Contains(pw.Body.String(), `"baseCurrency":"USD"`) || !strings.Contains(pw.Body.String(), `"tokenConfigured":true`) {
		t.Fatalf("unexpected providers response: %s", pw.Body.String())
	}
	var rawSealed string
	if err := db.QueryRow(`SELECT secret_sealed FROM donation_providers WHERE provider = ?`, ProviderDonateX).Scan(&rawSealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rawSealed, "secret-dx-api-key") {
		t.Fatalf("plaintext secret written to SQLite!")
	}

	// Historical import stores donation with zero live alert broadcasts.
	iw := httptest.NewRecorder()
	mux.ServeHTTP(iw, httptest.NewRequest(http.MethodPost, "/donations/import", strings.NewReader(`{"provider":"donatex","maxPages":3}`)))
	if iw.Code != http.StatusOK || !strings.Contains(iw.Body.String(), `"inserted":1`) {
		t.Fatalf("POST /donations/import = %d: %s", iw.Code, iw.Body.String())
	}

	// Drain non-donation status events.
drainLoop:
	for {
		select {
		case ev := <-ch:
			if ev.Topic == "donation" {
				t.Fatalf("import should not publish live donation event: %s", ev.Data)
			}
		default:
			break drainLoop
		}
	}

	// Trigger test gift donation & test redemption via simulator.
	tw := httptest.NewRecorder()
	mux.ServeHTTP(tw, httptest.NewRequest(http.MethodPost, "/donations/test", strings.NewReader(`{"type":"donation","user":"<b>xss</b>","amount":95,"currency":"RUB","isGift":true,"giftName":"Star"}`)))
	if tw.Code != http.StatusAccepted || !strings.Contains(tw.Body.String(), `"isTest":true`) || !strings.Contains(tw.Body.String(), `"isGift":true`) {
		t.Fatalf("POST /donations/test (donation) = %d: %s", tw.Code, tw.Body.String())
	}
	rw := httptest.NewRecorder()
	mux.ServeHTTP(rw, httptest.NewRequest(http.MethodPost, "/donations/test", strings.NewReader(`{"type":"redemption","user":"Viewer","title":"TTS","message":"hi"}`)))
	if rw.Code != http.StatusAccepted || !strings.Contains(rw.Body.String(), `"isTest":true`) {
		t.Fatalf("POST /donations/test (redemption) = %d: %s", rw.Code, rw.Body.String())
	}

	var sawTestDonation, sawTestRedemption bool
	timeout := time.After(time.Second)
	for !(sawTestDonation && sawTestRedemption) {
		select {
		case ev := <-ch:
			if ev.Topic == "donation" && strings.Contains(ev.Data, `"isTest":true`) && strings.Contains(ev.Data, `"amountBase":1`) {
				sawTestDonation = true
			}
			if ev.Topic == "channel.redemption" && strings.Contains(ev.Data, `"rewardTitle":"TTS"`) {
				sawTestRedemption = true
			}
		case <-timeout:
			t.Fatalf("timed out waiting for test bus events: donation=%v redemption=%v", sawTestDonation, sawTestRedemption)
		}
	}

	// Recent endpoint exposes both donations and channel events without raw secrets.
	gw := httptest.NewRecorder()
	mux.ServeHTTP(gw, httptest.NewRequest(http.MethodGet, "/donations/recent?limit=10", nil))
	if gw.Code != http.StatusOK || !strings.Contains(gw.Body.String(), `"imp-1"`) || !strings.Contains(gw.Body.String(), `"redemption"`) {
		t.Fatalf("GET /donations/recent = %d: %s", gw.Code, gw.Body.String())
	}

	// Ensure status returns counts accurately.
	st := svc.Status(ctx)
	if st.DonationCount != 2 || st.ChannelEventCount != 1 {
		t.Fatalf("Status counts = %d/%d, want 2/1", st.DonationCount, st.ChannelEventCount)
	}
}
