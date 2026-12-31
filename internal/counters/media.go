package counters

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type AudioStore struct {
	dir string
	mu  sync.RWMutex
}

func NewAudioStore(dir string) *AudioStore {
	return &AudioStore{dir: dir}
}

func sanitizeAudioFilename(orig string) (string, error) {
	base := filepath.Base(strings.TrimSpace(orig))
	ext := strings.ToLower(filepath.Ext(base))
	if ext != ".mp3" && ext != ".wav" && ext != ".ogg" {
		return "", ErrInvalidAudio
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
		cleaned = "sound"
	}
	if (cleaned[0] < 'a' || cleaned[0] > 'z') && (cleaned[0] < '0' || cleaned[0] > '9') {
		cleaned = "sound-" + cleaned
	}
	name := cleaned + ext
	if !IsValidAudioName(name) {
		var buf [4]byte
		_, _ = rand.Read(buf[:])
		name = "sound-" + hex.EncodeToString(buf[:]) + ext
	}
	return name, nil
}

func uniqueAudioName(dir, candidate string) string {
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

func contentTypeForAudio(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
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

func (a *AudioStore) List() ([]AudioFile, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []AudioFile{}, nil
		}
		return nil, err
	}
	out := make([]AudioFile, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || !IsValidAudioName(name) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, AudioFile{
			Name:      name,
			URL:       "/counters/audio/" + name,
			SizeBytes: info.Size(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (a *AudioStore) SaveUpload(origFilename string, r io.Reader) (AudioFile, error) {
	if strings.Contains(origFilename, "..") {
		return AudioFile{}, ErrInvalidAudio
	}
	candidate, err := sanitizeAudioFilename(origFilename)
	if err != nil {
		return AudioFile{}, err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		return AudioFile{}, err
	}
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return AudioFile{}, err
	}
	count := 0
	for _, e := range entries {
		if !e.IsDir() && IsValidAudioName(e.Name()) {
			count++
		}
	}
	if count >= MaxAudioFiles {
		return AudioFile{}, ErrAudioTooLarge
	}

	finalName := uniqueAudioName(a.dir, candidate)
	tmp, err := os.CreateTemp(a.dir, ".upload-*.tmp")
	if err != nil {
		return AudioFile{}, err
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }

	written, copyErr := io.Copy(tmp, io.LimitReader(r, MaxAudioFileBytes+1))
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil || written == 0 {
		cleanup()
		return AudioFile{}, ErrInvalidAudio
	}
	if written > MaxAudioFileBytes {
		cleanup()
		return AudioFile{}, ErrAudioTooLarge
	}
	if err := os.Rename(tmpPath, filepath.Join(a.dir, finalName)); err != nil {
		cleanup()
		return AudioFile{}, err
	}
	return AudioFile{
		Name:      finalName,
		URL:       "/counters/audio/" + finalName,
		SizeBytes: written,
	}, nil
}

func (a *AudioStore) Delete(name string) error {
	clean := strings.ToLower(strings.TrimSpace(name))
	if !IsValidAudioName(clean) {
		return ErrInvalidAudio
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	root, err := os.OpenRoot(a.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrAudioNotFound
		}
		return err
	}
	defer root.Close()
	if err := root.Remove(clean); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrAudioNotFound
		}
		return err
	}
	return nil
}

func (a *AudioStore) ServeFile(w http.ResponseWriter, r *http.Request, name string) {
	clean := strings.ToLower(strings.TrimSpace(name))
	if !IsValidAudioName(clean) {
		http.Error(w, "invalid audio name", http.StatusBadRequest)
		return
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	root, err := os.OpenRoot(a.dir)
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
	w.Header().Set("Content-Type", contentTypeForAudio(clean))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, clean, info.ModTime(), f)
}
