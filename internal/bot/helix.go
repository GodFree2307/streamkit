package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/twitch"
)

const (
	defaultMessagesURL = "https://api.twitch.tv/helix/chat/messages"
	defaultStreamsURL  = "https://api.twitch.tv/helix/streams"
)

var errNotAuthorized = errors.New("missing twitch authorization")

type sessionSource interface {
	Session() twitch.Session
	AccessToken(ctx context.Context) (string, error)
	RefreshToken(ctx context.Context) (string, error)
	OnChange(fn func(twitch.Session)) func()
}

type helixClient struct {
	auth        sessionSource
	client      *http.Client
	messagesURL string
	streamsURL  string
	streamTTL   time.Duration
	now         func() time.Time

	mu            sync.Mutex
	cachedChannel string
	cachedInfo    StreamInfo
	cachedUntil   time.Time
}

func newHelixClient(auth sessionSource, opts Options) *helixClient {
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	msgURL := opts.MessagesURL
	if msgURL == "" {
		msgURL = defaultMessagesURL
	}
	streamURL := opts.StreamsURL
	if streamURL == "" {
		streamURL = defaultStreamsURL
	}
	ttl := opts.StreamCacheTTL
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	now := opts.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &helixClient{
		auth:        auth,
		client:      client,
		messagesURL: msgURL,
		streamsURL:  streamURL,
		streamTTL:   ttl,
		now:         now,
	}
}

func (h *helixClient) doWithAuth(ctx context.Context, build func(token, clientID string) (*http.Request, error)) (*http.Response, error) {
	if h.auth == nil {
		return nil, errNotAuthorized
	}
	s := h.auth.Session()
	if !s.Active || s.ClientID == "" {
		return nil, twitch.ErrNotConnected
	}
	for attempt := 0; attempt < 2; attempt++ {
		var (
			token string
			err   error
		)
		if attempt == 0 {
			token, err = h.auth.AccessToken(ctx)
		} else {
			token, err = h.auth.RefreshToken(ctx)
		}
		if err != nil {
			return nil, err
		}
		req, err := build(token, s.ClientID)
		if err != nil {
			return nil, err
		}
		resp, err := h.client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			resp.Body.Close()
			continue
		}
		return resp, nil
	}
	return nil, errors.New("twitch authorization failed")
}

func (h *helixClient) SendChatMessage(ctx context.Context, broadcasterID, senderID, message, replyToID string) (string, error) {
	payload := map[string]string{
		"broadcaster_id": broadcasterID,
		"sender_id":      senderID,
		"message":        message,
	}
	if replyToID != "" {
		payload["reply_parent_message_id"] = replyToID
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	resp, err := h.doWithAuth(ctx, func(token, clientID string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.messagesURL, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Client-Id", clientID)
		req.Header.Set("Content-Type", "application/json")
		return req, nil
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("helix chat/messages HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Data []struct {
			MessageID  string `json:"message_id"`
			IsSent     *bool  `json:"is_sent"`
			DropReason *struct {
				Message string `json:"message"`
			} `json:"drop_reason"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return "", err
	}
	if len(parsed.Data) == 0 {
		return "", nil
	}
	item := parsed.Data[0]
	if item.IsSent != nil && !*item.IsSent {
		reason := "message dropped by Twitch"
		if item.DropReason != nil && strings.TrimSpace(item.DropReason.Message) != "" {
			reason = item.DropReason.Message
		}
		return "", errors.New(reason)
	}
	return item.MessageID, nil
}

func (h *helixClient) StreamInfo(ctx context.Context, broadcasterID string) (StreamInfo, error) {
	if h.auth == nil || broadcasterID == "" {
		return StreamInfo{}, nil
	}
	now := h.now()
	h.mu.Lock()
	if h.cachedChannel == broadcasterID && now.Before(h.cachedUntil) {
		info := h.cachedInfo
		h.mu.Unlock()
		return info, nil
	}
	h.mu.Unlock()

	target := h.streamsURL + "?user_id=" + url.QueryEscape(broadcasterID)
	resp, err := h.doWithAuth(ctx, func(token, clientID string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Client-Id", clientID)
		return req, nil
	})
	if err != nil {
		return StreamInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return StreamInfo{}, fmt.Errorf("helix streams HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Data []struct {
			StartedAt   string `json:"started_at"`
			ViewerCount int    `json:"viewer_count"`
			Title       string `json:"title"`
			GameName    string `json:"game_name"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&parsed); err != nil {
		return StreamInfo{}, err
	}
	var info StreamInfo
	if len(parsed.Data) > 0 {
		s := parsed.Data[0]
		started, _ := time.Parse(time.RFC3339, s.StartedAt)
		info = StreamInfo{
			Live:        true,
			StartedAt:   started.UTC(),
			ViewerCount: s.ViewerCount,
			Title:       s.Title,
			GameName:    s.GameName,
		}
	}
	h.mu.Lock()
	h.cachedChannel = broadcasterID
	h.cachedInfo = info
	h.cachedUntil = now.Add(h.streamTTL)
	h.mu.Unlock()
	return info, nil
}
