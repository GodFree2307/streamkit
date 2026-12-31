package credits

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type MediaStore struct {
	dir string
	mu  sync.RWMutex
}

func NewMediaStore(dir string) *MediaStore {
	return &MediaStore{dir: dir}
}

func sanitizeMediaFilename(orig string) (string, string, error) {
	base := filepath.Base(strings.TrimSpace(orig))
	ext := strings.ToLower(filepath.Ext(base))
	kind := MediaKindForExt(ext)
	if kind == "" {
		return "", "", ErrInvalidMedia
	}
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(stem) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.':
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == ' ':
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
		if b.Len() >= 48 {
			break
		}
	}
	cleaned := strings.Trim(b.String(), "-._")
	if cleaned == "" {
		cleaned = kind
	}
	if (cleaned[0] < 'a' || cleaned[0] > 'z') && (cleaned[0] < '0' || cleaned[0] > '9') {
		cleaned = kind + "-" + cleaned
	}
	name := cleaned + ext
	if !IsValidMediaName(name) {
		var buf [4]byte
		_, _ = rand.Read(buf[:])
		name = kind + "-" + hex.EncodeToString(buf[:]) + ext
	}
	return name, kind, nil
}

func uniqueMediaName(dir, candidate string) string {
	if _, err := os.Stat(filepath.Join(dir, candidate)); errors.Is(err, os.ErrNotExist) {
		return candidate
	}
	ext := filepath.Ext(candidate)
	stem := strings.TrimSuffix(candidate, ext)
	if len(stem) > 36 {
		stem = stem[:36]
	}
	var buf [3]byte
	_, _ = rand.Read(buf[:])
	return stem + "-" + hex.EncodeToString(buf[:]) + ext
}

func contentTypeForMedia(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".webm":
		return "video/webm"
	case ".mp4":
		return "video/mp4"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".ogg":
		return "audio/ogg"
	default:
		return "application/octet-stream"
	}
}

func (m *MediaStore) List() ([]MediaFile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []MediaFile{}, nil
		}
		return nil, err
	}
	out := make([]MediaFile, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || !IsValidMediaName(name) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, MediaFile{
			Name:      name,
			URL:       "/credits/media/" + name,
			Kind:      MediaKindForExt(filepath.Ext(name)),
			SizeBytes: info.Size(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *MediaStore) SaveUpload(origFilename string, r io.Reader) (MediaFile, error) {
	if strings.Contains(origFilename, "..") {
		return MediaFile{}, ErrInvalidMedia
	}
	candidate, kind, err := sanitizeMediaFilename(origFilename)
	if err != nil {
		return MediaFile{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return MediaFile{}, err
	}
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return MediaFile{}, err
	}
	count := 0
	for _, e := range entries {
		if !e.IsDir() && IsValidMediaName(e.Name()) {
			count++
		}
	}
	if count >= MaxMediaFiles {
		return MediaFile{}, ErrMediaTooLarge
	}
	finalName := uniqueMediaName(m.dir, candidate)
	tmp, err := os.CreateTemp(m.dir, ".upload-*.tmp")
	if err != nil {
		return MediaFile{}, err
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	written, copyErr := io.Copy(tmp, io.LimitReader(r, MaxMediaFileBytes+1))
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil || written == 0 {
		cleanup()
		return MediaFile{}, ErrInvalidMedia
	}
	if written > MaxMediaFileBytes {
		cleanup()
		return MediaFile{}, ErrMediaTooLarge
	}
	if err := os.Rename(tmpPath, filepath.Join(m.dir, finalName)); err != nil {
		cleanup()
		return MediaFile{}, err
	}
	return MediaFile{
		Name:      finalName,
		URL:       "/credits/media/" + finalName,
		Kind:      kind,
		SizeBytes: written,
	}, nil
}

func (m *MediaStore) Delete(name string) error {
	clean := strings.ToLower(strings.TrimSpace(name))
	if !IsValidMediaName(clean) {
		return ErrInvalidMedia
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrMediaNotFound
		}
		return err
	}
	defer root.Close()
	if err := root.Remove(clean); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrMediaNotFound
		}
		return err
	}
	return nil
}

func (m *MediaStore) ServeFile(w http.ResponseWriter, r *http.Request, name string) {
	clean := strings.ToLower(strings.TrimSpace(name))
	if !IsValidMediaName(clean) {
		http.Error(w, "invalid media name", http.StatusBadRequest)
		return
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	f, err := root.Open(clean)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentTypeForMedia(clean))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, clean, info.ModTime(), f)
}

// DecodeImage safely loads a background PNG/JPEG/GIF image via os.OpenRoot for recap export.
func (m *MediaStore) DecodeImage(name string) image.Image {
	clean := strings.ToLower(strings.TrimSpace(name))
	if !IsValidMediaName(clean) {
		return nil
	}
	ext := filepath.Ext(clean)
	if ext != ".png" && ext != ".jpg" && ext != ".jpeg" && ext != ".gif" {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	f, err := root.Open(clean)
	if err != nil {
		return nil
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil
	}
	return img
}
