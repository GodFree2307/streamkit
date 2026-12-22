package twitch

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
	"golang.org/x/oauth2"
)

const (
	Callback  = "/twitch/callback"
	scope     = "user:read:chat"
	issuer    = "https://id.twitch.tv/oauth2"
	clientKey = "twitch.client"
	tokenKey  = "twitch.session"
)

var validID = regexp.MustCompile(`^[a-zA-Z0-9]{10,64}$`)

type auth struct {
	mu                  sync.Mutex
	db                  *sql.DB
	client              *http.Client
	panel               string
	config              oauth2.Config
	state, verifier     string
	deadline, nextCheck time.Time
	token               *oauth2.Token
	login, problem      string
}

func Register(ctx context.Context, mux *http.ServeMux, db *sql.DB, address string) {
	a := newAuth(db, address)
	if err := a.restore(ctx); err != nil {
		a.problem = "storage"
	}
	mux.HandleFunc("GET /twitch/status", a.status)
	mux.HandleFunc("POST /twitch/login", a.start)
	mux.HandleFunc("GET "+Callback, a.callback)
	mux.HandleFunc("POST /twitch/logout", a.logout)
	go a.monitor(ctx)
}

func newAuth(db *sql.DB, address string) *auth {
	_, port, _ := net.SplitHostPort(address)
	return &auth{
		db: db, panel: "http://" + address + "/",
		client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		config: oauth2.Config{
			RedirectURL: "http://localhost:" + port + Callback,
			Scopes:      []string{scope},
			Endpoint:    oauth2.Endpoint{AuthURL: issuer + "/authorize", TokenURL: issuer + "/token", AuthStyle: oauth2.AuthStyleInParams},
		},
	}
}

func (a *auth) status(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"clientId": a.config.ClientID, "login": a.login, "problem": a.problem, "session": a.token != nil})
}

func (a *auth) back(w http.ResponseWriter, r *http.Request, result string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, a.panel+"#"+result, http.StatusSeeOther)
}

func (a *auth) start(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	id := r.PostFormValue("clientId")
	a.mu.Lock()
	defer a.mu.Unlock()
	if !validID.MatchString(id) || a.token != nil {
		a.back(w, r, "invalid")
		return
	}
	if err := storage.Set(r.Context(), a.db, clientKey, id); err != nil {
		a.back(w, r, "storage")
		return
	}
	a.config.ClientID = id
	a.state = rand.Text()
	a.verifier = oauth2.GenerateVerifier()
	a.deadline = time.Now().Add(10 * time.Minute)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, a.config.AuthCodeURL(a.state, oauth2.S256ChallengeOption(a.verifier), oauth2.SetAuthURLParam("force_verify", "true")), http.StatusSeeOther)
}

func (a *auth) callback(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	q := r.URL.Query()
	if r.Method != http.MethodGet || a.state == "" || q.Get("state") != a.state || time.Now().After(a.deadline) {
		a.back(w, r, "expired")
		return
	}
	verifier := a.verifier
	a.state, a.verifier = "", ""
	if q.Get("error") != "" || q.Get("code") == "" {
		a.back(w, r, "denied")
		return
	}
	ctx := context.WithValue(r.Context(), oauth2.HTTPClient, a.client)
	token, err := a.config.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(verifier))
	if err != nil || token.RefreshToken == "" {
		a.back(w, r, "exchange")
		return
	}
	a.token = token
	a.check(ctx)
	if a.token != nil && a.save(ctx) != nil {
		a.problem = "storage"
	}
	a.back(w, r, a.problem)
}

func (a *auth) logout(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	token := a.token
	if err := a.clear(r.Context()); err != nil {
		a.back(w, r, "storage")
		return
	}
	if token != nil {
		resp, err := a.client.PostForm(issuer+"/revoke", url.Values{"client_id": {a.config.ClientID}, "token": {token.AccessToken}})
		if err != nil {
			a.back(w, r, "local")
			return
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			a.back(w, r, "local")
			return
		}
	}
	a.back(w, r, "logout")
}

func (a *auth) clear(ctx context.Context) error {
	if err := storage.Set(ctx, a.db, tokenKey, ""); err != nil {
		return err
	}
	a.state, a.verifier, a.login, a.problem = "", "", "", ""
	a.token = nil
	return nil
}

func (a *auth) restore(ctx context.Context) error {
	id, err := storage.Get(ctx, a.db, clientKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	a.config.ClientID = id
	saved, err := storage.Get(ctx, a.db, tokenKey)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && saved == "") {
		return nil
	}
	if err != nil {
		return err
	}
	token, err := unseal(saved)
	if err != nil {
		return err
	}
	a.token = token
	return nil
}

func (a *auth) monitor(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		a.mu.Lock()
		if a.token != nil && !time.Now().Before(a.nextCheck) {
			a.check(context.WithValue(ctx, oauth2.HTTPClient, a.client))
		}
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// check runs under mu so only one refresh can consume a rotating refresh token.
func (a *auth) check(ctx context.Context) {
	a.login = ""
	a.problem = "network"
	a.nextCheck = time.Time{}
	for attempt := 0; attempt < 2; attempt++ {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/validate", nil)
		req.Header.Set("Authorization", "OAuth "+a.token.AccessToken)
		resp, err := a.client.Do(req)
		if err != nil {
			return
		}
		var user struct {
			ClientID string `json:"client_id"`
			Login    string
			Scopes   []string
		}
		if resp.StatusCode == http.StatusOK {
			err = json.NewDecoder(resp.Body).Decode(&user)
		}
		resp.Body.Close()
		if err != nil {
			return
		}
		if resp.StatusCode == http.StatusOK && user.ClientID == a.config.ClientID && user.Login != "" && slices.Contains(user.Scopes, scope) {
			a.login = user.Login
			a.nextCheck = time.Now().Add(59 * time.Minute)
			if !a.token.Expiry.IsZero() && a.token.Expiry.Before(a.nextCheck) {
				a.nextCheck = a.token.Expiry
			}
			a.problem = ""
			return
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusUnauthorized {
			return
		}
		if resp.StatusCode == http.StatusOK || attempt > 0 {
			break
		}
		refreshed, err := a.config.TokenSource(ctx, &oauth2.Token{RefreshToken: a.token.RefreshToken}).Token()
		if err != nil {
			var e *oauth2.RetrieveError
			if errors.As(err, &e) && (e.Response.StatusCode == 400 || e.Response.StatusCode == 401) {
				break
			}
			return
		}
		a.token = refreshed
		if err := a.save(ctx); err != nil {
			a.problem = "storage"
			return
		}
	}
	if err := a.clear(ctx); err != nil {
		a.problem = "storage"
		return
	}
	a.problem = "expired"
}

func (a *auth) save(ctx context.Context) error {
	saved, err := seal(a.token)
	if err != nil || saved == "" {
		return err
	}
	return storage.Set(ctx, a.db, tokenKey, saved)
}
