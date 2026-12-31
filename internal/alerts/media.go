package alerts

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const (
	MaxMediaFileBytes = 15 << 20
	MaxMediaFiles     = 100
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
	if cleaned[0] < 'a' || cleaned[0] > 'z' {
		if cleaned[0] < '0' || cleaned[0] > '9' {
			cleaned = kind + "-" + cleaned
		}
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

func contentTypeForExt(ext string) string {
	switch strings.ToLower(ext) {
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
	case ".flac":
		return "audio/flac"
	case ".m4a":
		return "audio/mp4"
	default:
		if ct := mime.TypeByExtension(ext); ct != "" {
			return ct
		}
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
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || !IsValidMediaName(name) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		out = append(out, MediaFile{
			Name:        name,
			URL:         "/alerts/media/" + name,
			Kind:        MediaKindForExt(ext),
			SizeBytes:   info.Size(),
			ContentType: contentTypeForExt(ext),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *MediaStore) SaveUpload(origFilename string, r io.Reader) (MediaFile, error) {
	if strings.Contains(origFilename, "..") || strings.ContainsAny(origFilename, "/\\") && filepath.Base(origFilename) == "" {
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
	if copyErr != nil || closeErr != nil {
		cleanup()
		return MediaFile{}, ErrInvalidMedia
	}
	if written == 0 {
		cleanup()
		return MediaFile{}, ErrInvalidMedia
	}
	if written > MaxMediaFileBytes {
		cleanup()
		return MediaFile{}, ErrMediaTooLarge
	}
	finalPath := filepath.Join(m.dir, finalName)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		cleanup()
		return MediaFile{}, err
	}
	ext := strings.ToLower(filepath.Ext(finalName))
	return MediaFile{
		Name:        finalName,
		URL:         "/alerts/media/" + finalName,
		Kind:        kind,
		SizeBytes:   written,
		ContentType: contentTypeForExt(ext),
	}, nil
}

func (m *MediaStore) Delete(name string) error {
	if !IsValidMediaName(name) {
		return ErrMediaNotFound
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
	if err := root.Remove(name); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrMediaNotFound
		}
		return err
	}
	return nil
}

func (m *MediaStore) ServeHTTPFile(w http.ResponseWriter, r *http.Request, name string) {
	if !IsValidMediaName(name) {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	m.mu.RLock()
	root, err := os.OpenRoot(m.dir)
	m.mu.RUnlock()
	if err != nil {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	defer root.Close()
	f, err := root.Open(name)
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
	w.Header().Set("Content-Type", contentTypeForExt(filepath.Ext(info.Name())))
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}
