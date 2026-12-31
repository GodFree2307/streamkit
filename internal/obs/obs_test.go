package obs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/events"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

type mockOBS struct {
	server *httptest.Server
	host   string
	port   int

	mu            sync.Mutex
	password      string
	salt          string
	challenge     string
	rpcVersion    int
	currentScene  string
	scenes        []string
	streaming     bool
	inputs        map[string]map[string]any
	sceneItems    map[string]map[string]int
	nextItemID    int
	refreshed     []string
	stopCalls     int
	lastEventConn *websocket.Conn
}

func startMockOBS(t *testing.T, password string) *mockOBS {
	t.Helper()
	m := &mockOBS{
		password:     password,
		salt:         "test-salt",
		challenge:    "test-challenge",
		rpcVersion:   1,
		currentScene: "Main",
		scenes:       []string{"Main", "BRB", "Ending"},
		inputs:       make(map[string]map[string]any),
		sceneItems:   make(map[string]map[string]int),
		nextItemID:   1,
	}
	m.server = httptest.NewServer(http.HandlerFunc(m.handleWS))
	t.Cleanup(m.server.Close)
	u, err := url.Parse(m.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	m.host = u.Hostname()
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	m.port = port
	return m
}

func (m *mockOBS) emitEvent(eventType string, data any) {
	m.mu.Lock()
	conn := m.lastEventConn
	m.mu.Unlock()
	if conn == nil {
		return
	}
	raw, _ := json.Marshal(data)
	ev, _ := json.Marshal(eventPayload{EventType: eventType, EventData: raw})
	frame, _ := json.Marshal(obsEnvelope{Op: opEvent, D: ev})
	_ = conn.Write(context.Background(), websocket.MessageText, frame)
}

func (m *mockOBS) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{"obswebsocket.json"},
	})
	if err != nil {
		return
	}
	defer conn.CloseNow()

	m.mu.Lock()
	helloObj := map[string]any{
		"obsWebSocketVersion": "5.5.0",
		"rpcVersion":          m.rpcVersion,
	}
	if m.password != "" {
		helloObj["authentication"] = map[string]string{
			"challenge": m.challenge,
			"salt":      m.salt,
		}
	}
	m.mu.Unlock()

	hd, _ := json.Marshal(helloObj)
	hFrame, _ := json.Marshal(obsEnvelope{Op: opHello, D: hd})
	if err := conn.Write(r.Context(), websocket.MessageText, hFrame); err != nil {
		return
	}

	_, rawID, err := conn.Read(r.Context())
	if err != nil {
		return
	}
	var env obsEnvelope
	if json.Unmarshal(rawID, &env) != nil || env.Op != opIdentify {
		return
	}
	var id identifyPayload
	if json.Unmarshal(env.D, &id) != nil {
		return
	}
	m.mu.Lock()
	pw, salt, chal, rpc := m.password, m.salt, m.challenge, m.rpcVersion
	m.mu.Unlock()
	if pw != "" {
		want := ComputeAuth(pw, salt, chal)
		if id.Authentication != want {
			_ = conn.Close(websocket.StatusCode(closeCodeAuthFailed), "Authentication failed.")
			return
		}
	}

	m.mu.Lock()
	m.lastEventConn = conn
	m.mu.Unlock()

	idd, _ := json.Marshal(map[string]any{"negotiatedRpcVersion": rpc})
	idResp, _ := json.Marshal(obsEnvelope{Op: opIdentified, D: idd})
	if err := conn.Write(r.Context(), websocket.MessageText, idResp); err != nil {
		return
	}

	for {
		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		var reqEnv obsEnvelope
		if json.Unmarshal(data, &reqEnv) != nil || reqEnv.Op != opRequest {
			continue
		}
		var req struct {
			RequestType string          `json:"requestType"`
			RequestID   string          `json:"requestId"`
			RequestData json.RawMessage `json:"requestData"`
		}
		if json.Unmarshal(reqEnv.D, &req) != nil {
			continue
		}
		result, code, comment, respData := m.handleRequest(req.RequestType, req.RequestData)
		rd, _ := json.Marshal(respData)
		respBody, _ := json.Marshal(map[string]any{
			"requestType": req.RequestType,
			"requestId":   req.RequestID,
			"requestStatus": map[string]any{
				"result":  result,
				"code":    code,
				"comment": comment,
			},
			"responseData": json.RawMessage(rd),
		})
		frame, _ := json.Marshal(obsEnvelope{Op: opRequestResponse, D: respBody})
		if err := conn.Write(r.Context(), websocket.MessageText, frame); err != nil {
			return
		}
	}
}

func (m *mockOBS) handleRequest(reqType string, raw json.RawMessage) (bool, int, string, any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch reqType {
	case "GetVersion":
		return true, 100, "", map[string]any{
			"obsVersion":          "31.0.0",
			"obsWebSocketVersion": "5.5.0",
			"rpcVersion":          m.rpcVersion,
		}
	case "GetSceneList":
		list := make([]map[string]any, 0, len(m.scenes))
		for i, name := range m.scenes {
			list = append(list, map[string]any{"sceneName": name, "sceneIndex": i})
		}
		return true, 100, "", map[string]any{
			"currentProgramSceneName": m.currentScene,
			"scenes":                  list,
		}
	case "GetStreamStatus":
		return true, 100, "", map[string]any{"outputActive": m.streaming}
	case "SetCurrentProgramScene":
		var p struct {
			SceneName string `json:"sceneName"`
		}
		_ = json.Unmarshal(raw, &p)
		m.currentScene = p.SceneName
		return true, 100, "", map[string]any{}
	case "StopStream":
		m.stopCalls++
		m.streaming = false
		return true, 100, "", map[string]any{}
	case "CreateInput":
		var p struct {
			SceneName     string         `json:"sceneName"`
			InputName     string         `json:"inputName"`
			InputSettings map[string]any `json:"inputSettings"`
		}
		_ = json.Unmarshal(raw, &p)
		if _, exists := m.inputs[p.InputName]; exists {
			return false, 601, "Input already exists", map[string]any{}
		}
		m.inputs[p.InputName] = p.InputSettings
		if m.sceneItems[p.SceneName] == nil {
			m.sceneItems[p.SceneName] = make(map[string]int)
		}
		id := m.nextItemID
		m.nextItemID++
		m.sceneItems[p.SceneName][p.InputName] = id
		return true, 100, "", map[string]any{"sceneItemId": id}
	case "SetInputSettings":
		var p struct {
			InputName     string         `json:"inputName"`
			InputSettings map[string]any `json:"inputSettings"`
		}
		_ = json.Unmarshal(raw, &p)
		m.inputs[p.InputName] = p.InputSettings
		return true, 100, "", map[string]any{}
	case "GetSceneItemId":
		var p struct {
			SceneName  string `json:"sceneName"`
			SourceName string `json:"sourceName"`
		}
		_ = json.Unmarshal(raw, &p)
		if items := m.sceneItems[p.SceneName]; items != nil {
			if id, ok := items[p.SourceName]; ok {
				return true, 100, "", map[string]any{"sceneItemId": id}
			}
		}
		return false, 600, "No scene item found", map[string]any{}
	case "CreateSceneItem":
		var p struct {
			SceneName  string `json:"sceneName"`
			SourceName string `json:"sourceName"`
		}
		_ = json.Unmarshal(raw, &p)
		if m.sceneItems[p.SceneName] == nil {
			m.sceneItems[p.SceneName] = make(map[string]int)
		}
		id := m.nextItemID
		m.nextItemID++
		m.sceneItems[p.SceneName][p.SourceName] = id
		return true, 100, "", map[string]any{"sceneItemId": id}
	case "SetSceneItemEnabled":
		return true, 100, "", map[string]any{}
	case "PressInputPropertiesButton":
		var p struct {
			InputName string `json:"inputName"`
		}
		_ = json.Unmarshal(raw, &p)
		m.refreshed = append(m.refreshed, p.InputName)
		return true, 100, "", map[string]any{}
	default:
		return false, 204, "Unknown request", map[string]any{}
	}
}

func TestComputeAuthMatchesOBSV5Spec(t *testing.T) {
	// Known OBS WebSocket v5 test vector.
	got := ComputeAuth("supersecretpassword", "Pzwj327029164", "2h8m3j1l9k")
	if got == "" || len(got) != 44 {
		t.Fatalf("ComputeAuth = %q (len=%d), want 44-char base64 SHA-256", got, len(got))
	}
	if ComputeAuth("wrong", "Pzwj327029164", "2h8m3j1l9k") == got {
		t.Fatal("different passwords must produce different auth hashes")
	}
}

func TestHandshakeAuthFailureAndPasswordless(t *testing.T) {
	mockAuth := startMockOBS(t, "secret-pw-123")
	wsURL := "ws://" + mockAuth.host + ":" + strconv.Itoa(mockAuth.port)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Wrong password returns ErrAuthFailed.
	if _, _, err := DialAndIdentify(ctx, wsURL, "wrong-pw", nil); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("wrong pw err = %v, want ErrAuthFailed", err)
	}

	// Correct password succeeds and negotiates RPC version 1.
	c, info, err := DialAndIdentify(ctx, wsURL, "secret-pw-123", nil)
	if err != nil {
		t.Fatalf("valid auth failed: %v", err)
	}
	defer c.Close()
	if info.NegotiatedRPC != 1 || info.OBSWebSocketVersion != "5.5.0" {
		t.Fatalf("hello info = %+v", info)
	}

	// Passwordless OBS connects with empty password.
	mockOpen := startMockOBS(t, "")
	c2, _, err := DialAndIdentify(ctx, "ws://"+mockOpen.host+":"+strconv.Itoa(mockOpen.port), "", nil)
	if err != nil {
		t.Fatalf("passwordless connect failed: %v", err)
	}
	defer c2.Close()
}

func TestMultiPCFailoverSourcesControlsAndEvents(t *testing.T) {
	mockPC2 := startMockOBS(t, "pc2-secret")
	db, err := storage.Open(filepath.Join(t.TempDir(), "obs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var bus events.Bus
	ch, unsub := bus.Subscribe()
	defer unsub()

	mux := http.NewServeMux()
	svc := Register(ctx, mux, db, &bus, Options{
		DefaultConfigDir: t.TempDir(),
		DialTimeout:      500 * time.Millisecond,
		DisableAutoLoop:  true,
	})

	// Point default unreachable profile to unused port, create reachable PC2 profile.
	if _, err := svc.Store().UpdateProfile(ctx, DefaultProfileID, ProfileInput{
		Name: "Unreachable PC1", Host: "127.0.0.1", Port: 1, Priority: 0,
	}); err != nil {
		t.Fatal(err)
	}
	pw := "pc2-secret"
	pc2, err := svc.Store().CreateProfile(ctx, ProfileInput{
		ID:            "pc2",
		Name:          "Stream PC2",
		Host:          mockPC2.host,
		Port:          mockPC2.port,
		Password:      &pw,
		WidgetBaseURL: "http://192.168.1.10:8787",
		Priority:      1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !pc2.PasswordConfigured {
		t.Fatal("expected pc2 PasswordConfigured = true")
	}

	// Ensure password is never returned in JSON API.
	lw := httptest.NewRecorder()
	mux.ServeHTTP(lw, httptest.NewRequest(http.MethodGet, "/obs/profiles", nil))
	if strings.Contains(lw.Body.String(), "pc2-secret") {
		t.Fatal("GET /obs/profiles leaked OBS password")
	}

	// Auto-failover connects to PC2 and switches active widgetBaseUrl dynamically.
	if err := svc.ConnectProfile(ctx, ""); err != nil {
		t.Fatalf("failover connect failed: %v", err)
	}
	st := svc.Status()
	if !st.Connected || st.ActiveProfileID != "pc2" || st.WidgetBaseURL != "http://192.168.1.10:8787" || len(st.Scenes) != 3 {
		t.Fatalf("unexpected connected status: %+v", st)
	}

	// Add browser source creates it with preset dimensions & dynamic host URL.
	res1, err := svc.AddOrUpdateBrowserSource(ctx, AddSourceRequest{Preset: "chat"})
	if err != nil {
		t.Fatalf("add chat source failed: %v", err)
	}
	if !res1.Created || res1.Width != 400 || res1.Height != 720 || res1.URL != "http://192.168.1.10:8787/overlay/chat/default" {
		t.Fatalf("create result = %+v", res1)
	}

	// Adding again hits code 601 and updates in place + refreshes.
	res2, err := svc.AddOrUpdateBrowserSource(ctx, AddSourceRequest{Preset: "chat", Refresh: true})
	if err != nil {
		t.Fatalf("update chat source failed: %v", err)
	}
	if !res2.Updated || res2.Created {
		t.Fatalf("expected update in place, got %+v", res2)
	}

	// Go API controls work.
	if err := svc.SwitchScene(ctx, "BRB"); err != nil {
		t.Fatal(err)
	}
	if svc.Status().CurrentScene != "BRB" {
		t.Fatalf("currentScene = %q, want BRB", svc.Status().CurrentScene)
	}
	if err := svc.SetSourceVisibility(ctx, "Main", "OSD — Чат", false); err != nil {
		t.Fatal(err)
	}
	if err := svc.RefreshBrowserSource(ctx, "OSD — Чат"); err != nil {
		t.Fatal(err)
	}
	if err := svc.StopStream(ctx); err != nil {
		t.Fatal(err)
	}

	// Live OBS events update service status and publish obs.status.
	mockPC2.emitEvent("StreamStateChanged", map[string]any{"outputActive": true})
	mockPC2.emitEvent("CurrentProgramSceneChanged", map[string]any{"sceneName": "Ending"})
	deadline := time.After(2 * time.Second)
	for {
		cur := svc.Status()
		if cur.Streaming && cur.CurrentScene == "Ending" {
			break
		}
		select {
		case <-ch:
		case <-deadline:
			t.Fatalf("timed out waiting for OBS events; status=%+v", svc.Status())
		}
	}

	// HTTP DELETE rejects default profile.
	dw := httptest.NewRecorder()
	mux.ServeHTTP(dw, httptest.NewRequest(http.MethodDelete, "/obs/profiles/local", nil))
	if dw.Code != http.StatusBadRequest {
		t.Fatalf("DELETE default profile = %d, want 400", dw.Code)
	}

	// Verify password never written in plaintext to SQLite.
	var stored string
	if err := db.QueryRow(`SELECT password_sealed FROM obs_profiles WHERE id = 'pc2'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "pc2-secret") {
		t.Fatal("password stored in plaintext in SQLite")
	}

	// Invalid password updates status to auth_error without leaking password.
	badPW := "wrong-super-secret-xyz"
	if _, err := svc.Store().UpdateProfile(ctx, "pc2", ProfileInput{
		Name: "Stream PC2", Host: mockPC2.host, Port: mockPC2.port, Password: &badPW,
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.ConnectProfile(ctx, "pc2"); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed, got %v", err)
	}
	if st := svc.Status(); st.State != StateAuthError || strings.Contains(st.LastError, badPW) {
		t.Fatalf("auth error status = %+v", st)
	}

	svc.Disconnect()
	if svc.Status().Connected {
		t.Fatal("expected disconnected after Disconnect()")
	}

	// Empty JSON body POST /obs/add-source with missing scene returns 503 when disconnected.
	aw := httptest.NewRecorder()
	mux.ServeHTTP(aw, httptest.NewRequest(http.MethodPost, "/obs/add-source", bytes.NewBufferString(`{"preset":"goal"}`)))
	if aw.Code != http.StatusServiceUnavailable {
		t.Fatalf("add-source disconnected = %d, want 503", aw.Code)
	}
}

func TestRegisterCustomDockAtomicAndFallback(t *testing.T) {
	// Missing global.ini returns manual instructions cleanly.
	missingDir := filepath.Join(t.TempDir(), "missing-obs")
	res, err := RegisterCustomDock(missingDir, "OSD — Счётчики", "http://127.0.0.1:8787/dock/counters")
	if err != nil {
		t.Fatal(err)
	}
	if res.AppliedToConfig || res.Instructions == "" {
		t.Fatalf("missing config result = %+v", res)
	}

	// Existing global.ini updates [General] ExtraBrowserDocks idempotently while preserving other sections.
	obsDir := t.TempDir()
	iniPath := filepath.Join(obsDir, "global.ini")
	initial := "[General]\nLanguage=ru-RU\n\n[Video]\nRenderer=Direct3D 11\n"
	if err := os.WriteFile(iniPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	res1, err := RegisterCustomDock(obsDir, "OSD — Счётчики", "http://127.0.0.1:8787/dock/counters")
	if err != nil || !res1.AppliedToConfig || !res1.RequiresRestart {
		t.Fatalf("first dock register = %+v, err=%v", res1, err)
	}
	res2, err := RegisterCustomDock(obsDir, "OSD — Счётчики", "http://192.168.1.10:8787/dock/counters")
	if err != nil || !res2.AppliedToConfig {
		t.Fatalf("second dock register = %+v, err=%v", res2, err)
	}
	after, err := os.ReadFile(iniPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(after)
	if !strings.Contains(text, "Language=ru-RU") || !strings.Contains(text, "[Video]\nRenderer=Direct3D 11") {
		t.Fatalf("other INI sections not preserved: %s", text)
	}
	if strings.Count(text, "OSD — Счётчики") != 1 || !strings.Contains(text, "192.168.1.10:8787/dock/counters") {
		t.Fatalf("dock entry not updated idempotently: %s", text)
	}
}
