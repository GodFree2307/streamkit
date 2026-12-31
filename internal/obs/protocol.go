package obs

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"
)

const (
	opHello           = 0
	opIdentify        = 1
	opIdentified      = 2
	opEvent           = 5
	opRequest         = 6
	opRequestResponse = 7

	closeCodeAuthFailed = 4009

	// General (1) | Scenes (4) | Inputs (8) | Outputs (64) | SceneItems (128) = 205
	defaultEventSubscriptions = 1 | 4 | 8 | 64 | 128

	obsReadLimitBytes = 4 << 20
)

type RequestError struct {
	RequestType string
	Code        int
	Comment     string
}

func (e *RequestError) Error() string {
	if e.Comment != "" {
		return fmt.Sprintf("obs %s failed (code %d): %s", e.RequestType, e.Code, e.Comment)
	}
	return fmt.Sprintf("obs %s failed (code %d)", e.RequestType, e.Code)
}

type HelloInfo struct {
	OBSWebSocketVersion string
	RPCVersion          int
	NegotiatedRPC       int
}

type obsEnvelope struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d"`
}

type helloPayload struct {
	OBSWebSocketVersion string `json:"obsWebSocketVersion"`
	RPCVersion          int    `json:"rpcVersion"`
	Authentication      *struct {
		Challenge string `json:"challenge"`
		Salt      string `json:"salt"`
	} `json:"authentication"`
}

type identifyPayload struct {
	RPCVersion         int    `json:"rpcVersion"`
	Authentication     string `json:"authentication,omitempty"`
	EventSubscriptions int    `json:"eventSubscriptions"`
}

type identifiedPayload struct {
	NegotiatedRPCVersion int `json:"negotiatedRpcVersion"`
}

type eventPayload struct {
	EventType string          `json:"eventType"`
	EventData json.RawMessage `json:"eventData"`
}

type requestPayload struct {
	RequestType string `json:"requestType"`
	RequestID   string `json:"requestId"`
	RequestData any    `json:"requestData,omitempty"`
}

type requestResponsePayload struct {
	RequestType   string `json:"requestType"`
	RequestID     string `json:"requestId"`
	RequestStatus struct {
		Result  bool   `json:"result"`
		Code    int    `json:"code"`
		Comment string `json:"comment"`
	} `json:"requestStatus"`
	ResponseData json.RawMessage `json:"responseData"`
}

// ComputeAuth calculates the OBS WebSocket v5 authentication string:
// secret = base64(sha256(password + salt))
// auth   = base64(sha256(secret + challenge))
func ComputeAuth(password, salt, challenge string) string {
	secretHash := sha256.Sum256([]byte(password + salt))
	secret := base64.StdEncoding.EncodeToString(secretHash[:])
	authHash := sha256.Sum256([]byte(secret + challenge))
	return base64.StdEncoding.EncodeToString(authHash[:])
}

type Client struct {
	conn    *websocket.Conn
	onEvent func(eventType string, eventData json.RawMessage)
	done    chan struct{}
	closeFn sync.Once
	writeMu sync.Mutex
	nextID  atomic.Uint64

	pendingMu sync.Mutex
	pending   map[string]chan requestResponsePayload
	closed    bool
}

func DialAndIdentify(
	ctx context.Context,
	wsURL string,
	password string,
	onEvent func(eventType string, eventData json.RawMessage),
) (*Client, HelloInfo, error) {
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{"obswebsocket.json"},
	})
	if err != nil {
		return nil, HelloInfo{}, err
	}
	conn.SetReadLimit(obsReadLimitBytes)

	_, rawHello, err := conn.Read(ctx)
	if err != nil {
		_ = conn.CloseNow()
		return nil, HelloInfo{}, mapCloseErr(err)
	}
	var env obsEnvelope
	if err := json.Unmarshal(rawHello, &env); err != nil || env.Op != opHello {
		_ = conn.CloseNow()
		return nil, HelloInfo{}, errors.New("expected OBS WebSocket v5 Hello frame")
	}
	var hello helloPayload
	if err := json.Unmarshal(env.D, &hello); err != nil {
		_ = conn.CloseNow()
		return nil, HelloInfo{}, errors.New("invalid OBS Hello payload")
	}

	identify := identifyPayload{
		RPCVersion:         1,
		EventSubscriptions: defaultEventSubscriptions,
	}
	if hello.Authentication != nil && hello.Authentication.Challenge != "" {
		if password == "" {
			_ = conn.CloseNow()
			return nil, HelloInfo{}, ErrAuthFailed
		}
		identify.Authentication = ComputeAuth(password, hello.Authentication.Salt, hello.Authentication.Challenge)
	}
	idData, err := json.Marshal(identify)
	if err != nil {
		_ = conn.CloseNow()
		return nil, HelloInfo{}, err
	}
	idFrame, err := json.Marshal(obsEnvelope{Op: opIdentify, D: idData})
	if err != nil {
		_ = conn.CloseNow()
		return nil, HelloInfo{}, err
	}
	if err := conn.Write(ctx, websocket.MessageText, idFrame); err != nil {
		_ = conn.CloseNow()
		return nil, HelloInfo{}, mapCloseErr(err)
	}

	_, rawIdentified, err := conn.Read(ctx)
	if err != nil {
		_ = conn.CloseNow()
		return nil, HelloInfo{}, mapCloseErr(err)
	}
	var idEnv obsEnvelope
	if err := json.Unmarshal(rawIdentified, &idEnv); err != nil || idEnv.Op != opIdentified {
		_ = conn.CloseNow()
		return nil, HelloInfo{}, errors.New("expected OBS WebSocket v5 Identified frame")
	}
	var identified identifiedPayload
	if err := json.Unmarshal(idEnv.D, &identified); err != nil {
		_ = conn.CloseNow()
		return nil, HelloInfo{}, errors.New("invalid OBS Identified payload")
	}
	if identified.NegotiatedRPCVersion < 1 {
		_ = conn.CloseNow()
		return nil, HelloInfo{}, fmt.Errorf("unsupported OBS RPC version %d", identified.NegotiatedRPCVersion)
	}

	c := &Client{
		conn:    conn,
		onEvent: onEvent,
		done:    make(chan struct{}),
		pending: make(map[string]chan requestResponsePayload),
	}
	go c.readLoop()
	return c, HelloInfo{
		OBSWebSocketVersion: hello.OBSWebSocketVersion,
		RPCVersion:          hello.RPCVersion,
		NegotiatedRPC:       identified.NegotiatedRPCVersion,
	}, nil
}

func mapCloseErr(err error) error {
	if websocket.CloseStatus(err) == closeCodeAuthFailed {
		return ErrAuthFailed
	}
	return err
}

func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) Close() error {
	var err error
	c.closeFn.Do(func() {
		c.failPending()
		err = c.conn.Close(websocket.StatusNormalClosure, "bye")
	})
	return err
}

func (c *Client) failPending() {
	c.pendingMu.Lock()
	c.closed = true
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.pendingMu.Unlock()
}

func (c *Client) readLoop() {
	defer close(c.done)
	defer c.failPending()

	for {
		_, data, err := c.conn.Read(context.Background())
		if err != nil {
			return
		}
		var env obsEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		switch env.Op {
		case opRequestResponse:
			var resp requestResponsePayload
			if json.Unmarshal(env.D, &resp) != nil || resp.RequestID == "" {
				continue
			}
			c.pendingMu.Lock()
			ch, ok := c.pending[resp.RequestID]
			if ok {
				delete(c.pending, resp.RequestID)
			}
			c.pendingMu.Unlock()
			if ok {
				ch <- resp
				close(ch)
			}
		case opEvent:
			if c.onEvent == nil {
				continue
			}
			var ev eventPayload
			if json.Unmarshal(env.D, &ev) != nil || ev.EventType == "" {
				continue
			}
			c.onEvent(ev.EventType, ev.EventData)
		}
	}
}

func (c *Client) Call(ctx context.Context, requestType string, requestData any, out any) error {
	id := strconv.FormatUint(c.nextID.Add(1), 10)
	ch := make(chan requestResponsePayload, 1)

	c.pendingMu.Lock()
	if c.closed {
		c.pendingMu.Unlock()
		return ErrNotConnected
	}
	c.pending[id] = ch
	c.pendingMu.Unlock()

	cleanup := func() {
		c.pendingMu.Lock()
		if _, ok := c.pending[id]; ok {
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
	}

	reqBody, err := json.Marshal(requestPayload{
		RequestType: requestType,
		RequestID:   id,
		RequestData: requestData,
	})
	if err != nil {
		cleanup()
		return err
	}
	frame, err := json.Marshal(obsEnvelope{Op: opRequest, D: reqBody})
	if err != nil {
		cleanup()
		return err
	}

	c.writeMu.Lock()
	err = c.conn.Write(ctx, websocket.MessageText, frame)
	c.writeMu.Unlock()
	if err != nil {
		cleanup()
		return err
	}

	select {
	case <-ctx.Done():
		cleanup()
		return ctx.Err()
	case <-c.done:
		cleanup()
		return ErrNotConnected
	case resp, ok := <-ch:
		if !ok {
			return ErrNotConnected
		}
		if !resp.RequestStatus.Result {
			return &RequestError{
				RequestType: requestType,
				Code:        resp.RequestStatus.Code,
				Comment:     resp.RequestStatus.Comment,
			}
		}
		if out != nil && len(resp.ResponseData) > 0 {
			return json.Unmarshal(resp.ResponseData, out)
		}
		return nil
	}
}

type VersionResponse struct {
	OBSVersion          string `json:"obsVersion"`
	OBSWebSocketVersion string `json:"obsWebSocketVersion"`
	RPCVersion          int    `json:"rpcVersion"`
}

func (c *Client) GetVersion(ctx context.Context) (VersionResponse, error) {
	var res VersionResponse
	err := c.Call(ctx, "GetVersion", nil, &res)
	return res, err
}

type SceneListResponse struct {
	CurrentProgramSceneName string `json:"currentProgramSceneName"`
	Scenes                  []struct {
		SceneName  string `json:"sceneName"`
		SceneIndex int    `json:"sceneIndex"`
	} `json:"scenes"`
}

func (c *Client) GetSceneList(ctx context.Context) (SceneListResponse, error) {
	var res SceneListResponse
	err := c.Call(ctx, "GetSceneList", nil, &res)
	return res, err
}

func (c *Client) GetStreamStatus(ctx context.Context) (bool, error) {
	var res struct {
		OutputActive bool `json:"outputActive"`
	}
	err := c.Call(ctx, "GetStreamStatus", nil, &res)
	return res.OutputActive, err
}

func (c *Client) SetCurrentProgramScene(ctx context.Context, sceneName string) error {
	return c.Call(ctx, "SetCurrentProgramScene", map[string]any{
		"sceneName": sceneName,
	}, nil)
}

func (c *Client) StopStream(ctx context.Context) error {
	return c.Call(ctx, "StopStream", nil, nil)
}

func (c *Client) CreateInput(ctx context.Context, sceneName, inputName, inputKind string, settings map[string]any, enabled bool) (int, error) {
	var res struct {
		SceneItemID int `json:"sceneItemId"`
	}
	err := c.Call(ctx, "CreateInput", map[string]any{
		"sceneName":        sceneName,
		"inputName":        inputName,
		"inputKind":        inputKind,
		"inputSettings":    settings,
		"sceneItemEnabled": enabled,
	}, &res)
	return res.SceneItemID, err
}

func (c *Client) SetInputSettings(ctx context.Context, inputName string, settings map[string]any, overlay bool) error {
	return c.Call(ctx, "SetInputSettings", map[string]any{
		"inputName":     inputName,
		"inputSettings": settings,
		"overlay":       overlay,
	}, nil)
}

func (c *Client) GetSceneItemID(ctx context.Context, sceneName, sourceName string) (int, error) {
	var res struct {
		SceneItemID int `json:"sceneItemId"`
	}
	err := c.Call(ctx, "GetSceneItemId", map[string]any{
		"sceneName":  sceneName,
		"sourceName": sourceName,
	}, &res)
	return res.SceneItemID, err
}

func (c *Client) CreateSceneItem(ctx context.Context, sceneName, sourceName string, enabled bool) (int, error) {
	var res struct {
		SceneItemID int `json:"sceneItemId"`
	}
	err := c.Call(ctx, "CreateSceneItem", map[string]any{
		"sceneName":        sceneName,
		"sourceName":       sourceName,
		"sceneItemEnabled": enabled,
	}, &res)
	return res.SceneItemID, err
}

func (c *Client) SetSceneItemEnabled(ctx context.Context, sceneName string, sceneItemID int, enabled bool) error {
	return c.Call(ctx, "SetSceneItemEnabled", map[string]any{
		"sceneName":        sceneName,
		"sceneItemId":      sceneItemID,
		"sceneItemEnabled": enabled,
	}, nil)
}

func (c *Client) PressInputPropertiesButton(ctx context.Context, inputName, propertyName string) error {
	return c.Call(ctx, "PressInputPropertiesButton", map[string]any{
		"inputName":    inputName,
		"propertyName": propertyName,
	}, nil)
}
