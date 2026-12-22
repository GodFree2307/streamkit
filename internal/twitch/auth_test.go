package twitch

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
	"golang.org/x/oauth2"
)

type transport func(*http.Request) *http.Response

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func begin(t *testing.T) (*auth, url.Values) {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a := newAuth(db, "127.0.0.1:8787")
	req := httptest.NewRequest("POST", "/twitch/login", strings.NewReader("clientId=testclient123"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	a.start(w, req)
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Scheme != "https" || u.Host != "id.twitch.tv" || q.Get("scope") != scope || q.Get("redirect_uri") != "http://localhost:8787/twitch/callback" || q.Get("state") == "" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		t.Fatalf("bad authorization URL: %s", u)
	}
	return a, q
}

func TestLoginRefreshAndDisconnect(t *testing.T) {
	a, q := begin(t)
	expired, revoked := false, false
	a.client.Transport = transport(func(r *http.Request) *http.Response {
		if r.URL.Host != "id.twitch.tv" {
			t.Fatal("unexpected host")
		}
		switch r.URL.Path {
		case "/oauth2/token":
			if r.PostFormValue("client_id") != "testclient123" || r.PostFormValue("client_secret") != "" {
				t.Fatal("expected public client")
			}
			if r.PostFormValue("grant_type") == "refresh_token" {
				if r.PostFormValue("refresh_token") != "private1" {
					t.Fatal("wrong refresh token")
				}
				return response(200, `{"access_token":"secret2","refresh_token":"private2","expires_in":3600}`)
			}
			if r.PostFormValue("code") != "test" || oauth2.S256ChallengeFromVerifier(r.PostFormValue("code_verifier")) != q.Get("code_challenge") {
				t.Fatal("PKCE mismatch")
			}
			return response(200, `{"access_token":"secret1","refresh_token":"private1","expires_in":3600}`)
		case "/oauth2/validate":
			if expired && r.Header.Get("Authorization") == "OAuth secret1" {
				return response(401, "{}")
			}
			return response(200, `{"client_id":"testclient123","login":"tester","scopes":["user:read:chat"]}`)
		case "/oauth2/revoke":
			revoked = r.PostFormValue("token") == "secret2"
			return response(200, "{}")
		}
		t.Fatal("unexpected endpoint")
		return nil
	})
	callback := Callback + "?code=test&state=" + q.Get("state")
	a.callback(httptest.NewRecorder(), httptest.NewRequest("GET", callback, nil))
	w := httptest.NewRecorder()
	a.status(w, httptest.NewRequest("GET", "/twitch/status", nil))
	if s := w.Body.String(); !strings.Contains(s, "tester") || strings.Contains(s, "secret") || strings.Contains(s, "private") {
		t.Fatalf("bad status: %s", s)
	}
	again := httptest.NewRecorder()
	a.callback(again, httptest.NewRequest("GET", callback, nil))
	if !strings.HasSuffix(again.Header().Get("Location"), "#expired") {
		t.Fatal("replayed callback accepted")
	}
	expired = true
	a.check(context.WithValue(t.Context(), oauth2.HTTPClient, a.client))
	if a.login != "tester" || a.token.RefreshToken != "private2" {
		t.Fatal("refresh failed")
	}
	a.logout(httptest.NewRecorder(), httptest.NewRequest("POST", "/twitch/logout", nil))
	if a.token != nil || !revoked || a.login != "" {
		t.Fatal("session still active")
	}
}

func TestCallbackRejectsWrongStateTimeoutAndDenial(t *testing.T) {
	for _, reason := range []string{"wrong", "timeout", "denied"} {
		t.Run(reason, func(t *testing.T) {
			a, q := begin(t)
			a.client.Transport = transport(func(*http.Request) *http.Response { t.Fatal("unexpected token exchange"); return nil })
			state := q.Get("state")
			params := "code=test"
			want := "#expired"
			switch reason {
			case "wrong":
				state = "forged"
			case "timeout":
				a.deadline = time.Now().Add(-time.Minute)
			case "denied":
				params = "error=access_denied"
				want = "#denied"
			}
			w := httptest.NewRecorder()
			a.callback(w, httptest.NewRequest("GET", Callback+"?"+params+"&state="+state, nil))
			if !strings.HasSuffix(w.Header().Get("Location"), want) || a.token != nil {
				t.Fatal("invalid callback accepted")
			}
		})
	}
}
