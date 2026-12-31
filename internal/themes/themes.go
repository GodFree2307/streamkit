package themes

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	maxArchiveBytes    = 10 << 20
	maxExtractedBytes  = 10 << 20
	maxSingleFileBytes = 2 << 20
	maxThemeFiles      = 64
	maxManifestBytes   = 64 << 10
	maxFolderReqBytes  = 4096
	maxThemeNameRunes  = 60
	maxThemeDescRunes  = 200
)

var (
	ErrInvalidTheme    = errors.New("invalid theme")
	ErrThemeExists     = errors.New("theme already exists")
	ErrThemeNotFound   = errors.New("theme not found")
	ErrBuiltInTheme    = errors.New("built-in theme cannot be modified")
	ErrArchiveTooLarge = errors.New("theme archive exceeds size limit")

	validSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

	builtInThemes = []Theme{
		{ID: "classic", Name: "Классическая", Description: "Полупрозрачные карточки сообщений", BuiltIn: true},
		{ID: "compact", Name: "Компактная", Description: "Плотные строки без лишних отступов", BuiltIn: true},
		{ID: "bubbles", Name: "Пузыри", Description: "Скруглённые сообщения с акцентом", BuiltIn: true},
		{ID: "ticker", Name: "Бегущая строка", Description: "Горизонтальная лента в одну строку", BuiltIn: true},
	}

	builtInSet = func() map[string]Theme {
		m := make(map[string]Theme, len(builtInThemes))
		for _, t := range builtInThemes {
			m[t.ID] = t
		}
		return m
	}()

	allowedExts = map[string]bool{
		".html":  true,
		".css":   true,
		".js":    true,
		".json":  true,
		".svg":   true,
		".png":   true,
		".jpg":   true,
		".jpeg":  true,
		".webp":  true,
		".gif":   true,
		".woff":  true,
		".woff2": true,
		".ttf":   true,
		".otf":   true,
		".txt":   true,
		".md":    true,
	}
)

type Theme struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Entry       string `json:"entry,omitempty"`
	BuiltIn     bool   `json:"builtIn"`
}

type manifest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Entry       string `json:"entry"`
}

type Store struct {
	dir        string
	builtIn    []Theme
	builtInSet map[string]Theme
	mu         sync.RWMutex
}

// NewStore manages built-in and custom chat themes rooted at dir.
func NewStore(dir string) *Store {
	return NewStoreWithBuiltIns(dir, builtInThemes)
}

// NewStoreWithBuiltIns manages built-in and custom overlay themes for an isolated namespace rooted at dir.
func NewStoreWithBuiltIns(dir string, builtIns []Theme) *Store {
	cloned := slices.Clone(builtIns)
	lookup := make(map[string]Theme, len(cloned))
	for _, t := range cloned {
		lookup[t.ID] = t
	}
	return &Store{
		dir:        dir,
		builtIn:    cloned,
		builtInSet: lookup,
	}
}

func BuiltIn() []Theme {
	return slices.Clone(builtInThemes)
}

func (s *Store) List() ([]Theme, error) {
	out := slices.Clone(s.builtIn)
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
		return nil, err
	}
	var custom []Theme
	for _, entry := range entries {
		slug := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(slug, ".") || !validSlug.MatchString(slug) {
			continue
		}
		if _, reserved := s.builtInSet[slug]; reserved {
			continue
		}
		t, err := s.readCustomThemeLocked(slug)
		if err != nil {
			continue
		}
		custom = append(custom, t)
	}
	sort.Slice(custom, func(i, j int) bool {
		return custom[i].ID < custom[j].ID
	})
	return append(out, custom...), nil
}

func (s *Store) Get(id string) (Theme, bool) {
	if t, ok := s.builtInSet[id]; ok {
		return t, true
	}
	if !validSlug.MatchString(id) {
		return Theme{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, err := s.readCustomThemeLocked(id)
	if err != nil {
		return Theme{}, false
	}
	return t, true
}

func (s *Store) Exists(id string) bool {
	_, ok := s.Get(id)
	return ok
}

func (s *Store) readCustomThemeLocked(slug string) (Theme, error) {
	dir := filepath.Join(s.dir, slug)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return Theme{}, ErrThemeNotFound
	}
	m, err := readManifest(dir)
	if err != nil {
		return Theme{}, err
	}
	entry := m.Entry
	if entry == "" {
		entry = "index.html"
	}
	entryInfo, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(entry)))
	if err != nil || !entryInfo.Mode().IsRegular() {
		return Theme{}, ErrInvalidTheme
	}
	name := m.Name
	if name == "" {
		name = slug
	}
	return Theme{
		ID:          slug,
		Name:        name,
		Description: m.Description,
		Entry:       entry,
		BuiltIn:     false,
	}, nil
}

func readManifest(dir string) (manifest, error) {
	manifestPath := filepath.Join(dir, "theme.json")
	info, err := os.Lstat(manifestPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return manifest{Entry: "index.html"}, nil
		}
		return manifest{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxManifestBytes {
		return manifest{}, ErrInvalidTheme
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return manifest{}, err
	}
	var m manifest
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return manifest{}, fmt.Errorf("%w: invalid theme.json", ErrInvalidTheme)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return manifest{}, fmt.Errorf("%w: invalid theme.json", ErrInvalidTheme)
	}
	if m.Name != "" {
		name, ok := cleanLabel(m.Name, maxThemeNameRunes)
		if !ok {
			return manifest{}, fmt.Errorf("%w: invalid manifest name", ErrInvalidTheme)
		}
		m.Name = name
	}
	if m.Description != "" {
		desc, ok := cleanLabel(m.Description, maxThemeDescRunes)
		if !ok {
			return manifest{}, fmt.Errorf("%w: invalid manifest description", ErrInvalidTheme)
		}
		m.Description = desc
	}
	if m.Entry == "" {
		m.Entry = "index.html"
	} else {
		segs, ok := validateRawRelPath(m.Entry, false)
		if !ok || strings.ToLower(path.Ext(segs[len(segs)-1])) != ".html" {
			return manifest{}, fmt.Errorf("%w: invalid manifest entry", ErrInvalidTheme)
		}
		m.Entry = strings.Join(segs, "/")
	}
	return m, nil
}

func (s *Store) validateTargetSlug(slug string) error {
	if !validSlug.MatchString(slug) {
		return fmt.Errorf("%w: invalid slug", ErrInvalidTheme)
	}
	if _, reserved := s.builtInSet[slug]; reserved {
		return fmt.Errorf("%w: slug %q is reserved", ErrBuiltInTheme, slug)
	}
	return nil
}

func validateRawRelPath(raw string, allowTrailingSlash bool) ([]string, bool) {
	if raw == "" || strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') || strings.ContainsRune(raw, ':') {
		return nil, false
	}
	if strings.HasPrefix(raw, "/") {
		return nil, false
	}
	trimmed := raw
	if allowTrailingSlash {
		trimmed = strings.TrimSuffix(raw, "/")
	} else if strings.HasSuffix(raw, "/") {
		return nil, false
	}
	if trimmed == "" {
		return nil, false
	}
	parts := strings.Split(trimmed, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return nil, false
		}
	}
	return parts, true
}

func cleanLabel(raw string, maxRunes int) (string, bool) {
	s := strings.TrimSpace(raw)
	if utf8.RuneCountInString(s) > maxRunes {
		return "", false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return s, true
}

func copyLimitedFile(dstPath string, src io.Reader, total *int64) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return err
	}
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(dst, io.LimitReader(src, maxSingleFileBytes+1))
	closeErr := dst.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if n > maxSingleFileBytes {
		return fmt.Errorf("%w: single file exceeds %d bytes", ErrArchiveTooLarge, maxSingleFileBytes)
	}
	*total += n
	if *total > maxExtractedBytes {
		return fmt.Errorf("%w: theme exceeds %d bytes", ErrArchiveTooLarge, maxExtractedBytes)
	}
	return nil
}

func finalizeStage(s *Store, stageDir, slug, displayName string) (Theme, error) {
	m, err := readManifest(stageDir)
	if err != nil {
		return Theme{}, err
	}
	entry := m.Entry
	if entry == "" {
		entry = "index.html"
	}
	entryInfo, err := os.Lstat(filepath.Join(stageDir, filepath.FromSlash(entry)))
	if err != nil || !entryInfo.Mode().IsRegular() {
		return Theme{}, fmt.Errorf("%w: missing entry file %s", ErrInvalidTheme, entry)
	}
	name := m.Name
	if displayName != "" {
		cleaned, ok := cleanLabel(displayName, maxThemeNameRunes)
		if !ok {
			return Theme{}, fmt.Errorf("%w: invalid theme name", ErrInvalidTheme)
		}
		name = cleaned
	}
	if name == "" {
		name = slug
	}

	dest := filepath.Join(s.dir, slug)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Lstat(dest); err == nil {
		return Theme{}, ErrThemeExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return Theme{}, err
	}
	if err := os.Rename(stageDir, dest); err != nil {
		return Theme{}, err
	}
	return Theme{
		ID:          slug,
		Name:        name,
		Description: m.Description,
		Entry:       entry,
		BuiltIn:     false,
	}, nil
}

// ImportZIP validates and extracts a custom theme ZIP archive safely.
func (s *Store) ImportZIP(slug, displayName string, r io.ReaderAt, size int64) (Theme, error) {
	if err := s.validateTargetSlug(slug); err != nil {
		return Theme{}, err
	}
	if size <= 0 || size > maxArchiveBytes {
		return Theme{}, ErrArchiveTooLarge
	}
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return Theme{}, fmt.Errorf("%w: invalid zip archive", ErrInvalidTheme)
	}

	type zipEntry struct {
		file *zip.File
		segs []string
	}
	var files []zipEntry
	for _, f := range zr.File {
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			return Theme{}, fmt.Errorf("%w: symlinks are not allowed", ErrInvalidTheme)
		}
		segs, ok := validateRawRelPath(f.Name, true)
		if !ok {
			return Theme{}, fmt.Errorf("%w: unsafe path %q", ErrInvalidTheme, f.Name)
		}
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			continue
		}
		if !mode.IsRegular() && mode.Type() != 0 {
			return Theme{}, fmt.Errorf("%w: unsupported file type %q", ErrInvalidTheme, f.Name)
		}
		files = append(files, zipEntry{file: f, segs: segs})
	}
	if len(files) == 0 {
		return Theme{}, fmt.Errorf("%w: archive has no files", ErrInvalidTheme)
	}
	if len(files) > maxThemeFiles {
		return Theme{}, fmt.Errorf("%w: too many files (max %d)", ErrInvalidTheme, maxThemeFiles)
	}

	// Strip a single common wrapper directory after all raw paths have been validated.
	stripPrefix := true
	first := files[0].segs[0]
	for _, entry := range files {
		if len(entry.segs) < 2 || entry.segs[0] != first {
			stripPrefix = false
			break
		}
	}

	seen := make(map[string]struct{}, len(files))
	for i := range files {
		if stripPrefix {
			files[i].segs = files[i].segs[1:]
		}
		rel := strings.Join(files[i].segs, "/")
		key := strings.ToLower(rel)
		if _, dup := seen[key]; dup {
			return Theme{}, fmt.Errorf("%w: duplicate path %q", ErrInvalidTheme, rel)
		}
		seen[key] = struct{}{}
		ext := strings.ToLower(path.Ext(files[i].segs[len(files[i].segs)-1]))
		if !allowedExts[ext] {
			return Theme{}, fmt.Errorf("%w: disallowed file extension %q", ErrInvalidTheme, ext)
		}
	}

	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return Theme{}, err
	}
	stageDir, err := os.MkdirTemp(s.dir, ".staging-*")
	if err != nil {
		return Theme{}, err
	}
	defer os.RemoveAll(stageDir)

	var total int64
	for _, entry := range files {
		rc, err := entry.file.Open()
		if err != nil {
			return Theme{}, fmt.Errorf("%w: unreadable zip entry", ErrInvalidTheme)
		}
		dst := filepath.Join(stageDir, filepath.Join(entry.segs...))
		err = copyLimitedFile(dst, rc, &total)
		_ = rc.Close()
		if err != nil {
			return Theme{}, err
		}
	}
	return finalizeStage(s, stageDir, slug, displayName)
}

// ImportFolder validates and copies a local theme directory safely without following symlinks.
func (s *Store) ImportFolder(slug, displayName, folderPath string) (Theme, error) {
	if err := s.validateTargetSlug(slug); err != nil {
		return Theme{}, err
	}
	cleanRoot := filepath.Clean(strings.TrimSpace(folderPath))
	if cleanRoot == "" || cleanRoot == "." || !filepath.IsAbs(cleanRoot) {
		return Theme{}, fmt.Errorf("%w: folderPath must be an absolute path", ErrInvalidTheme)
	}
	rootInfo, err := os.Lstat(cleanRoot)
	if err != nil {
		return Theme{}, fmt.Errorf("%w: folder not accessible", ErrInvalidTheme)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return Theme{}, fmt.Errorf("%w: folderPath must be a regular directory", ErrInvalidTheme)
	}

	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return Theme{}, err
	}
	stageDir, err := os.MkdirTemp(s.dir, ".staging-*")
	if err != nil {
		return Theme{}, err
	}
	defer os.RemoveAll(stageDir)

	var (
		fileCount int
		total     int64
		walk      func(srcDir string, segs []string) error
	)
	walk = func(srcDir string, segs []string) error {
		entries, err := os.ReadDir(srcDir)
		if err != nil {
			return fmt.Errorf("%w: cannot read directory", ErrInvalidTheme)
		}
		for _, entry := range entries {
			name := entry.Name()
			if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '\x00') {
				return fmt.Errorf("%w: invalid file name", ErrInvalidTheme)
			}
			full := filepath.Join(srcDir, name)
			info, err := os.Lstat(full)
			if err != nil {
				return fmt.Errorf("%w: cannot stat entry", ErrInvalidTheme)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: symlinks are not allowed", ErrInvalidTheme)
			}
			nextSegs := append(append([]string{}, segs...), name)
			if info.IsDir() {
				if err := walk(full, nextSegs); err != nil {
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%w: unsupported file type", ErrInvalidTheme)
			}
			fileCount++
			if fileCount > maxThemeFiles {
				return fmt.Errorf("%w: too many files (max %d)", ErrInvalidTheme, maxThemeFiles)
			}
			ext := strings.ToLower(path.Ext(name))
			if !allowedExts[ext] {
				return fmt.Errorf("%w: disallowed file extension %q", ErrInvalidTheme, ext)
			}
			src, err := os.Open(full)
			if err != nil {
				return fmt.Errorf("%w: cannot open file", ErrInvalidTheme)
			}
			dst := filepath.Join(stageDir, filepath.Join(nextSegs...))
			err = copyLimitedFile(dst, src, &total)
			_ = src.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}

	if err := walk(cleanRoot, nil); err != nil {
		return Theme{}, err
	}
	if fileCount == 0 {
		return Theme{}, fmt.Errorf("%w: folder has no files", ErrInvalidTheme)
	}
	return finalizeStage(s, stageDir, slug, displayName)
}

func (s *Store) Delete(slug string) error {
	if err := s.validateTargetSlug(slug); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	target := filepath.Join(s.dir, slug)
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrThemeNotFound
		}
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return ErrThemeNotFound
	}
	return os.RemoveAll(target)
}

func deriveSlug(filename string) string {
	base := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	base = strings.ToLower(strings.TrimSpace(base))
	var b strings.Builder
	prevDash := false
	for _, r := range base {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case r == '-' || r == '_' || r == ' ':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 40 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func writeThemeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrArchiveTooLarge):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	case errors.Is(err, ErrThemeExists):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrThemeNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrBuiltInTheme), errors.Is(err, ErrInvalidTheme):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, "Theme operation failed", http.StatusInternalServerError)
	}
}

type folderImportRequest struct {
	Slug       string `json:"slug"`
	Name       string `json:"name"`
	FolderPath string `json:"folderPath"`
}

func Register(mux *http.ServeMux, store *Store, onDelete func(ctx context.Context, slug string)) {
	RegisterNamespace(mux, "/themes", "/themes/chat", store, onDelete)
}

func RegisterNamespace(mux *http.ServeMux, apiPrefix, assetPrefix string, store *Store, onDelete func(ctx context.Context, slug string)) {
	apiPrefix = strings.TrimRight(apiPrefix, "/")
	assetPrefix = strings.TrimRight(assetPrefix, "/")

	mux.HandleFunc("GET "+apiPrefix, func(w http.ResponseWriter, r *http.Request) {
		list, err := store.List()
		if err != nil {
			http.Error(w, "Could not list themes", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"themes": list})
	})

	mux.HandleFunc("POST "+apiPrefix, func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		var (
			created Theme
			err     error
		)
		switch mediaType {
		case "multipart/form-data":
			r.Body = http.MaxBytesReader(w, r.Body, maxArchiveBytes+64*1024)
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					http.Error(w, ErrArchiveTooLarge.Error(), http.StatusRequestEntityTooLarge)
					return
				}
				http.Error(w, "Invalid multipart upload", http.StatusBadRequest)
				return
			}
			file, header, ferr := r.FormFile("file")
			if ferr != nil {
				http.Error(w, "Missing theme ZIP file", http.StatusBadRequest)
				return
			}
			defer file.Close()
			tmp, terr := os.CreateTemp("", "osd-theme-*.zip")
			if terr != nil {
				http.Error(w, "Could not buffer upload", http.StatusInternalServerError)
				return
			}
			tmpPath := tmp.Name()
			defer os.Remove(tmpPath)
			written, cerr := io.Copy(tmp, io.LimitReader(file, maxArchiveBytes+1))
			closeErr := tmp.Close()
			if cerr != nil || closeErr != nil {
				http.Error(w, "Could not buffer upload", http.StatusInternalServerError)
				return
			}
			if written > maxArchiveBytes {
				http.Error(w, ErrArchiveTooLarge.Error(), http.StatusRequestEntityTooLarge)
				return
			}
			zf, oerr := os.Open(tmpPath)
			if oerr != nil {
				http.Error(w, "Could not open buffered upload", http.StatusInternalServerError)
				return
			}
			defer zf.Close()
			slug := strings.TrimSpace(r.FormValue("slug"))
			if slug == "" {
				slug = deriveSlug(header.Filename)
			}
			name := r.FormValue("name")
			created, err = store.ImportZIP(slug, name, zf, written)
		case "application/json":
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFolderReqBytes))
			decoder.DisallowUnknownFields()
			var req folderImportRequest
			if derr := decoder.Decode(&req); derr != nil {
				http.Error(w, "Invalid folder import request", http.StatusBadRequest)
				return
			}
			var extra any
			if derr := decoder.Decode(&extra); !errors.Is(derr, io.EOF) {
				http.Error(w, "Invalid folder import request", http.StatusBadRequest)
				return
			}
			slug := strings.TrimSpace(req.Slug)
			if slug == "" {
				slug = deriveSlug(req.FolderPath)
			}
			created, err = store.ImportFolder(slug, req.Name, req.FolderPath)
		default:
			http.Error(w, "Unsupported content type", http.StatusUnsupportedMediaType)
			return
		}
		if err != nil {
			writeThemeError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(created)
	})

	mux.HandleFunc("DELETE "+apiPrefix+"/{slug}", func(w http.ResponseWriter, r *http.Request) {
		slug := r.PathValue("slug")
		if err := store.Delete(slug); err != nil {
			writeThemeError(w, err)
			return
		}
		if onDelete != nil {
			onDelete(r.Context(), slug)
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET "+assetPrefix+"/{slug}/{path...}", func(w http.ResponseWriter, r *http.Request) {
		slug := r.PathValue("slug")
		if err := store.validateTargetSlug(slug); err != nil {
			http.Error(w, "Not found", http.StatusNotFound)
			return
		}
		relRaw := r.PathValue("path")
		segs, ok := validateRawRelPath(relRaw, false)
		if !ok {
			http.Error(w, "Not found", http.StatusNotFound)
			return
		}
		root, err := os.OpenRoot(filepath.Join(store.dir, slug))
		if err != nil {
			http.Error(w, "Not found", http.StatusNotFound)
			return
		}
		defer root.Close()
		f, err := root.Open(strings.Join(segs, "/"))
		if err != nil {
			http.Error(w, "Not found", http.StatusNotFound)
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			http.Error(w, "Not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self' 'unsafe-inline' https://static-cdn.jtvnw.net https://cdn.7tv.app https://cdn.betterttv.net https://cdn.frankerfacez.com; connect-src 'none'; form-action 'none'; base-uri 'self'")
		http.ServeContent(w, r, info.Name(), info.ModTime(), f)
	})
}
