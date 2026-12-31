package themes

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildZIP(t *testing.T, entries []struct {
	name string
	body []byte
	mode os.FileMode
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.mode != 0 {
			hdr.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestThemesBuiltInsImportServeAndDelete(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "themes", "chat")
	store := NewStore(dir)
	mux := http.NewServeMux()
	var deletedSlug string
	Register(mux, store, func(_ context.Context, slug string) {
		deletedSlug = slug
	})

	// Built-in themes listed by default.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/themes", nil))
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /themes status=%d cache=%q", w.Code, w.Header().Get("Cache-Control"))
	}
	var listResp struct {
		Themes []Theme `json:"themes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Themes) != 4 {
		t.Fatalf("expected 4 built-ins, got %+v", listResp.Themes)
	}

	// Upload a single-folder-wrapped ZIP via multipart POST /themes.
	archive := buildZIP(t, []struct {
		name string
		body []byte
		mode os.FileMode
	}{
		{name: "wrapper/theme.json", body: []byte(`{"name":"Neon","description":"Test neon","entry":"main.html"}`)},
		{name: "wrapper/main.html", body: []byte(`<!doctype html><h1>neon</h1>`)},
		{name: "wrapper/style.css", body: []byte(`body { color: #abf2d0; }`)},
	})
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("slug", "neon-theme")
	part, err := mw.CreateFormFile("file", "neon.zip")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(archive)
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/themes", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rw := httptest.NewRecorder()
	mux.ServeHTTP(rw, req)
	if rw.Code != http.StatusCreated {
		t.Fatalf("POST zip status=%d body=%s", rw.Code, rw.Body.String())
	}
	var created Theme
	if err := json.Unmarshal(rw.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID != "neon-theme" || created.Name != "Neon" || created.Entry != "main.html" || created.BuiltIn {
		t.Fatalf("unexpected created theme: %+v", created)
	}

	// Duplicate slug rejected with 409.
	var dupBody bytes.Buffer
	dmw := multipart.NewWriter(&dupBody)
	_ = dmw.WriteField("slug", "neon-theme")
	dp, _ := dmw.CreateFormFile("file", "neon.zip")
	_, _ = dp.Write(archive)
	_ = dmw.Close()
	dreq := httptest.NewRequest(http.MethodPost, "/themes", &dupBody)
	dreq.Header.Set("Content-Type", dmw.FormDataContentType())
	drw := httptest.NewRecorder()
	mux.ServeHTTP(drw, dreq)
	if drw.Code != http.StatusConflict {
		t.Fatalf("duplicate status=%d, want 409", drw.Code)
	}

	// Serving custom theme sets CSP and no-store.
	sw := httptest.NewRecorder()
	mux.ServeHTTP(sw, httptest.NewRequest(http.MethodGet, "/themes/chat/neon-theme/main.html", nil))
	if sw.Code != http.StatusOK {
		t.Fatalf("GET theme asset status=%d body=%s", sw.Code, sw.Body.String())
	}
	csp := sw.Header().Get("Content-Security-Policy")
	for _, want := range []string{"connect-src 'none'", "https://static-cdn.jtvnw.net", "https://cdn.7tv.app", "https://cdn.betterttv.net", "https://cdn.frankerfacez.com"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("CSP %q missing %q", csp, want)
		}
	}
	if sw.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing no-store header: %q", sw.Header().Get("Cache-Control"))
	}

	// Import valid flat folder via JSON POST /themes.
	srcFolder := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcFolder, "index.html"), []byte(`<!doctype html>folder`), 0o600); err != nil {
		t.Fatal(err)
	}
	jbody, _ := json.Marshal(map[string]string{"slug": "local-flat", "name": "Local", "folderPath": srcFolder})
	jreq := httptest.NewRequest(http.MethodPost, "/themes", bytes.NewReader(jbody))
	jreq.Header.Set("Content-Type", "application/json")
	jw := httptest.NewRecorder()
	mux.ServeHTTP(jw, jreq)
	if jw.Code != http.StatusCreated {
		t.Fatalf("POST folder status=%d body=%s", jw.Code, jw.Body.String())
	}

	// Built-in theme deletion rejected.
	bw := httptest.NewRecorder()
	mux.ServeHTTP(bw, httptest.NewRequest(http.MethodDelete, "/themes/classic", nil))
	if bw.Code != http.StatusBadRequest {
		t.Fatalf("DELETE classic status=%d, want 400", bw.Code)
	}

	// Delete custom theme triggers onDelete hook.
	dw := httptest.NewRecorder()
	mux.ServeHTTP(dw, httptest.NewRequest(http.MethodDelete, "/themes/neon-theme", nil))
	if dw.Code != http.StatusNoContent || deletedSlug != "neon-theme" {
		t.Fatalf("DELETE neon-theme status=%d hook=%q", dw.Code, deletedSlug)
	}
}

func TestThemesRejectsUnsafeArchivesAndSymlinks(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "themes", "chat"))

	cases := []struct {
		name    string
		slug    string
		entries []struct {
			name string
			body []byte
			mode os.FileMode
		}
		wantErr error
	}{
		{
			name: "path traversal",
			slug: "bad-trav",
			entries: []struct {
				name string
				body []byte
				mode os.FileMode
			}{{name: "../escape.html", body: []byte("x")}},
			wantErr: ErrInvalidTheme,
		},
		{
			name: "absolute path",
			slug: "bad-abs",
			entries: []struct {
				name string
				body []byte
				mode os.FileMode
			}{{name: "/etc/passwd.html", body: []byte("x")}},
			wantErr: ErrInvalidTheme,
		},
		{
			name: "windows backslash traversal",
			slug: "bad-win",
			entries: []struct {
				name string
				body []byte
				mode os.FileMode
			}{{name: `..\escape.html`, body: []byte("x")}},
			wantErr: ErrInvalidTheme,
		},
		{
			name: "symlink entry",
			slug: "bad-link",
			entries: []struct {
				name string
				body []byte
				mode os.FileMode
			}{{name: "index.html", body: []byte("/etc/passwd"), mode: os.ModeSymlink | 0o777}},
			wantErr: ErrInvalidTheme,
		},
		{
			name: "disallowed extension",
			slug: "bad-ext",
			entries: []struct {
				name string
				body []byte
				mode os.FileMode
			}{
				{name: "index.html", body: []byte("ok")},
				{name: "payload.exe", body: []byte("mz")},
			},
			wantErr: ErrInvalidTheme,
		},
		{
			name: "missing index",
			slug: "bad-index",
			entries: []struct {
				name string
				body []byte
				mode os.FileMode
			}{{name: "style.css", body: []byte("body{}")}},
			wantErr: ErrInvalidTheme,
		},
		{
			name: "reserved slug",
			slug: "classic",
			entries: []struct {
				name string
				body []byte
				mode os.FileMode
			}{{name: "index.html", body: []byte("hi")}},
			wantErr: ErrBuiltInTheme,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := buildZIP(t, tc.entries)
			_, err := store.ImportZIP(tc.slug, "", bytes.NewReader(data), int64(len(data)))
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}

	// Too many files (>64).
	many := make([]struct {
		name string
		body []byte
		mode os.FileMode
	}, maxThemeFiles+1)
	for i := range many {
		many[i] = struct {
			name string
			body []byte
			mode os.FileMode
		}{name: "f" + string(rune('a'+i%26)) + string(rune('0'+i/26)) + ".html", body: []byte("x")}
	}
	many[0].name = "index.html"
	manyData := buildZIP(t, many)
	if _, err := store.ImportZIP("too-many", "", bytes.NewReader(manyData), int64(len(manyData))); !errors.Is(err, ErrInvalidTheme) {
		t.Fatalf("too many files err = %v, want ErrInvalidTheme", err)
	}

	// Zip bomb exceeding 10 MiB uncompressed limit (6 files x 1.9 MiB zeros = 11.4 MiB).
	chunk := make([]byte, (19<<20)/10) // ~1.9 MiB each
	bomb := make([]struct {
		name string
		body []byte
		mode os.FileMode
	}, 6)
	for i := range bomb {
		bomb[i] = struct {
			name string
			body []byte
			mode os.FileMode
		}{name: "p" + string(rune('0'+i)) + ".txt", body: chunk}
	}
	bomb[0].name = "index.html"
	bombData := buildZIP(t, bomb)
	if len(bombData) >= maxArchiveBytes {
		t.Fatalf("bomb compressed size unexpectedly large: %d", len(bombData))
	}
	if _, err := store.ImportZIP("bomb", "", bytes.NewReader(bombData), int64(len(bombData))); !errors.Is(err, ErrArchiveTooLarge) {
		t.Fatalf("zip bomb err = %v, want ErrArchiveTooLarge", err)
	}

	// Local folder containing a symlink is rejected.
	linkDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(linkDir, "index.html"), []byte("ok"), 0o600)
	if err := os.Symlink("/etc/passwd", filepath.Join(linkDir, "secret.txt")); err == nil {
		if _, err := store.ImportFolder("folder-link", "", linkDir); !errors.Is(err, ErrInvalidTheme) {
			t.Fatalf("folder symlink err = %v, want ErrInvalidTheme", err)
		}
	}

	// Ensure no staging directories or invalid themes leaked onto disk.
	entries, _ := os.ReadDir(store.dir)
	for _, e := range entries {
		t.Errorf("unexpected leftover theme entry: %s", e.Name())
	}
}

func TestCustomNamespaceIsolatesBuiltInsAndServesAssets(t *testing.T) {
	goalBuiltIns := []Theme{
		{ID: "classic", Name: "Классическая", BuiltIn: true},
		{ID: "neon", Name: "Неон", BuiltIn: true},
	}
	store := NewStoreWithBuiltIns(filepath.Join(t.TempDir(), "goal"), goalBuiltIns)
	mux := http.NewServeMux()
	var deletedSlug string
	RegisterNamespace(mux, "/goal/themes", "/themes/goal", store, func(_ context.Context, slug string) {
		deletedSlug = slug
	})

	// Goal namespace reserves "neon" but allows "bubbles" (which is only reserved in chat).
	if err := store.validateTargetSlug("neon"); !errors.Is(err, ErrBuiltInTheme) {
		t.Fatalf("expected neon reserved in goal namespace, got %v", err)
	}
	zipData := buildZIP(t, []struct {
		name string
		body []byte
		mode os.FileMode
	}{
		{name: "index.html", body: []byte("<html>goal theme</html>")},
	})
	created, err := store.ImportZIP("bubbles", "Goal Bubbles", bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil || created.ID != "bubbles" {
		t.Fatalf("ImportZIP bubbles in goal namespace = %+v, %v", created, err)
	}

	gw := httptest.NewRecorder()
	mux.ServeHTTP(gw, httptest.NewRequest(http.MethodGet, "/goal/themes", nil))
	if gw.Code != http.StatusOK || !strings.Contains(gw.Body.String(), `"bubbles"`) || !strings.Contains(gw.Body.String(), `"neon"`) {
		t.Fatalf("GET /goal/themes = %d %s", gw.Code, gw.Body.String())
	}

	aw := httptest.NewRecorder()
	mux.ServeHTTP(aw, httptest.NewRequest(http.MethodGet, "/themes/goal/bubbles/index.html", nil))
	if aw.Code != http.StatusOK || aw.Body.String() != "<html>goal theme</html>" || aw.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET /themes/goal/bubbles/index.html = %d body=%q headers=%v", aw.Code, aw.Body.String(), aw.Header())
	}

	dw := httptest.NewRecorder()
	mux.ServeHTTP(dw, httptest.NewRequest(http.MethodDelete, "/goal/themes/bubbles", nil))
	if dw.Code != http.StatusNoContent || deletedSlug != "bubbles" {
		t.Fatalf("DELETE /goal/themes/bubbles = %d deletedSlug=%q", dw.Code, deletedSlug)
	}
}
