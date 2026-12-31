package tray

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

var ErrUnsupported = errors.New("system tray unsupported on this OS")

type Config struct {
	URL         string
	Tooltip     string
	OpenBrowser bool
	OnQuit      func()
}

type Status struct {
	Supported        bool `json:"supported"`
	AutostartEnabled bool `json:"autostartEnabled"`
}

// ValidateBrowserURL ensures only loopback HTTP or HTTPS URLs can be passed to the OS browser handler.
func ValidateBrowserURL(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\r\n\t\x00") {
		return errors.New("invalid browser URL")
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil {
		return errors.New("invalid browser URL")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := strings.ToLower(u.Hostname())
		if host == "127.0.0.1" || host == "localhost" {
			return nil
		}
		return errors.New("http browser URL must point to loopback")
	default:
		return errors.New("unsupported browser URL scheme")
	}
}

// OpenURL opens a validated loopback HTTP or HTTPS URL in the user's default browser.
func OpenURL(raw string) error {
	if err := ValidateBrowserURL(raw); err != nil {
		return err
	}
	return openBrowser(raw)
}

func currentStatus() Status {
	enabled, err := AutostartEnabled()
	if err != nil {
		enabled = false
	}
	return Status{
		Supported:        Supported(),
		AutostartEnabled: enabled,
	}
}

// RegisterRoutes exposes read/write tray autostart endpoints on mux.
func RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /app/tray", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(currentStatus())
	})

	mux.HandleFunc("PUT /app/tray", func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var req struct {
			AutostartEnabled *bool `json:"autostartEnabled"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil || req.AutostartEnabled == nil {
			http.Error(w, "Invalid tray payload", http.StatusBadRequest)
			return
		}
		var extra any
		if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
			http.Error(w, "Invalid tray payload", http.StatusBadRequest)
			return
		}
		if err := SetAutostart(*req.AutostartEnabled); err != nil {
			if errors.Is(err, ErrUnsupported) {
				http.Error(w, err.Error(), http.StatusNotImplemented)
				return
			}
			http.Error(w, "Could not update autostart setting", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(currentStatus())
	})
}
