package obs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

type Store struct {
	db  *sql.DB
	now func() time.Time

	mu         sync.Mutex
	memSecrets map[string]string
}

func NewStore(db *sql.DB, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{
		db:         db,
		now:        now,
		memSecrets: make(map[string]string),
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func randomID(prefix string) string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return prefix + "-" + hex.EncodeToString(buf[:])
}

func (s *Store) EnsureDefault(ctx context.Context) error {
	if s.db == nil {
		return nil
	}
	now := s.now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO obs_profiles (
			id, name, host, port, use_tls, password_sealed, widget_base_url,
			obs_config_dir, priority, enabled, auto_connect, created_at, updated_at
		) VALUES (?, ?, ?, ?, 0, '', '', '', 0, 1, 1, ?, ?)`,
		DefaultProfileID, DefaultProfileName, DefaultHost, DefaultPort, now, now,
	)
	return err
}

func (s *Store) scanProfile(scanner interface{ Scan(...any) error }) (Profile, string, error) {
	var (
		p                            Profile
		useTLS, enabled, autoConnect int
		passwordSealed               string
	)
	err := scanner.Scan(
		&p.ID, &p.Name, &p.Host, &p.Port, &useTLS, &passwordSealed,
		&p.WidgetBaseURL, &p.OBSConfigDir, &p.Priority, &enabled, &autoConnect,
		&p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return Profile{}, "", err
	}
	p.UseTLS = useTLS != 0
	p.Enabled = enabled != 0
	p.AutoConnect = autoConnect != 0
	p.SecretStorageReady = storage.SecretStorageAvailable()
	return p, passwordSealed, nil
}

const selectProfileCols = `id, name, host, port, use_tls, password_sealed, widget_base_url, obs_config_dir, priority, enabled, auto_connect, created_at, updated_at`

func (s *Store) ListProfiles(ctx context.Context) ([]Profile, error) {
	if s.db == nil {
		return []Profile{{
			ID:                 DefaultProfileID,
			Name:               DefaultProfileName,
			Host:               DefaultHost,
			Port:               DefaultPort,
			Enabled:            true,
			AutoConnect:        true,
			SecretStorageReady: storage.SecretStorageAvailable(),
		}}, nil
	}
	if err := s.EnsureDefault(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+selectProfileCols+`
		FROM obs_profiles
		ORDER BY priority ASC, CASE WHEN id = ? THEN 0 ELSE 1 END, created_at ASC`,
		DefaultProfileID,
	)
	if err != nil {
		return nil, err
	}
	type rawEntry struct {
		p      Profile
		sealed string
	}
	rawList := make([]rawEntry, 0)
	for rows.Next() {
		p, sealed, err := s.scanProfile(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		rawList = append(rawList, rawEntry{p: p, sealed: sealed})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	// Lock only after releasing the single SQLite connection to avoid AB-BA deadlocks.
	s.mu.Lock()
	out := make([]Profile, 0, len(rawList))
	for _, entry := range rawList {
		entry.p.PasswordConfigured = entry.sealed != "" || s.memSecrets[entry.p.ID] != ""
		out = append(out, entry.p)
	}
	s.mu.Unlock()
	return out, nil
}

func (s *Store) GetProfile(ctx context.Context, id string) (Profile, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if !validProfileIDRE.MatchString(id) {
		return Profile{}, ErrProfileNotFound
	}
	if s.db == nil {
		if id == DefaultProfileID {
			return Profile{
				ID:                 DefaultProfileID,
				Name:               DefaultProfileName,
				Host:               DefaultHost,
				Port:               DefaultPort,
				Enabled:            true,
				AutoConnect:        true,
				SecretStorageReady: storage.SecretStorageAvailable(),
			}, nil
		}
		return Profile{}, ErrProfileNotFound
	}
	if id == DefaultProfileID {
		if err := s.EnsureDefault(ctx); err != nil {
			return Profile{}, err
		}
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+selectProfileCols+` FROM obs_profiles WHERE id = ?`, id)
	p, sealed, err := s.scanProfile(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, ErrProfileNotFound
	}
	if err != nil {
		return Profile{}, err
	}
	s.mu.Lock()
	p.PasswordConfigured = sealed != "" || s.memSecrets[p.ID] != ""
	s.mu.Unlock()
	return p, nil
}

func (s *Store) CreateProfile(ctx context.Context, in ProfileInput) (Profile, error) {
	id := strings.ToLower(strings.TrimSpace(in.ID))
	if id == "" {
		id = randomID("obs")
	}
	p, err := NormalizeProfile(id, in, nil)
	if err != nil {
		return Profile{}, err
	}
	now := s.now().UTC().Format(time.RFC3339)
	p.CreatedAt = now
	p.UpdatedAt = now
	p.SecretStorageReady = storage.SecretStorageAvailable()

	var (
		sealed    string
		memSecret string
	)
	if in.Password != nil && strings.TrimSpace(*in.Password) != "" {
		raw := strings.TrimSpace(*in.Password)
		if storage.SecretStorageAvailable() {
			sealed, err = storage.SealSecret(raw)
			if err != nil {
				return Profile{}, err
			}
		} else {
			// Never persist plaintext OBS passwords outside Windows DPAPI.
			memSecret = raw
		}
	}

	if s.db != nil {
		if err := s.EnsureDefault(ctx); err != nil {
			return Profile{}, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		var count int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM obs_profiles`).Scan(&count); err != nil {
			return Profile{}, err
		}
		if count >= MaxProfiles {
			return Profile{}, ErrInvalidProfile
		}
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM obs_profiles WHERE id = ?`, p.ID).Scan(&exists); err != nil {
			return Profile{}, err
		}
		if exists > 0 {
			return Profile{}, ErrProfileExists
		}
		if _, err := s.db.ExecContext(ctx, `
			INSERT INTO obs_profiles (
				id, name, host, port, use_tls, password_sealed, widget_base_url,
				obs_config_dir, priority, enabled, auto_connect, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ID, p.Name, p.Host, p.Port, boolToInt(p.UseTLS), sealed, p.WidgetBaseURL,
			p.OBSConfigDir, p.Priority, boolToInt(p.Enabled), boolToInt(p.AutoConnect), now, now,
		); err != nil {
			return Profile{}, err
		}
		if memSecret != "" {
			s.memSecrets[p.ID] = memSecret
		}
		p.PasswordConfigured = sealed != "" || memSecret != ""
		return p, nil
	}
	s.mu.Lock()
	if memSecret != "" {
		s.memSecrets[p.ID] = memSecret
	}
	p.PasswordConfigured = sealed != "" || memSecret != ""
	s.mu.Unlock()
	return p, nil
}

func (s *Store) UpdateProfile(ctx context.Context, id string, in ProfileInput) (Profile, error) {
	existing, err := s.GetProfile(ctx, id)
	if err != nil {
		return Profile{}, err
	}
	updated, err := NormalizeProfile(existing.ID, in, &existing)
	if err != nil {
		return Profile{}, err
	}
	now := s.now().UTC().Format(time.RFC3339)
	updated.UpdatedAt = now
	updated.SecretStorageReady = storage.SecretStorageAvailable()

	if s.db == nil {
		return updated, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var currentSealed string
	if err := s.db.QueryRowContext(ctx, `SELECT password_sealed FROM obs_profiles WHERE id = ?`, existing.ID).Scan(&currentSealed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Profile{}, ErrProfileNotFound
		}
		return Profile{}, err
	}
	newSealed := currentSealed
	updateMem := false
	newMem := ""
	switch {
	case in.ClearPassword:
		newSealed = ""
		updateMem = true
	case in.Password != nil && strings.TrimSpace(*in.Password) != "":
		raw := strings.TrimSpace(*in.Password)
		if storage.SecretStorageAvailable() {
			sealed, err := storage.SealSecret(raw)
			if err != nil {
				return Profile{}, err
			}
			newSealed = sealed
			updateMem = true
		} else {
			newSealed = ""
			updateMem = true
			newMem = raw
		}
	}

	if _, err := s.db.ExecContext(ctx, `
		UPDATE obs_profiles SET
			name = ?, host = ?, port = ?, use_tls = ?, password_sealed = ?,
			widget_base_url = ?, obs_config_dir = ?, priority = ?,
			enabled = ?, auto_connect = ?, updated_at = ?
		WHERE id = ?`,
		updated.Name, updated.Host, updated.Port, boolToInt(updated.UseTLS), newSealed,
		updated.WidgetBaseURL, updated.OBSConfigDir, updated.Priority,
		boolToInt(updated.Enabled), boolToInt(updated.AutoConnect), now, existing.ID,
	); err != nil {
		return Profile{}, err
	}
	if updateMem {
		if newMem == "" {
			delete(s.memSecrets, existing.ID)
		} else {
			s.memSecrets[existing.ID] = newMem
		}
	}
	updated.PasswordConfigured = newSealed != "" || s.memSecrets[existing.ID] != ""
	return updated, nil
}

func (s *Store) DeleteProfile(ctx context.Context, id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == DefaultProfileID {
		return ErrCannotDeleteDefault
	}
	if !validProfileIDRE.MatchString(id) {
		return ErrProfileNotFound
	}
	if s.db == nil {
		return ErrProfileNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM obs_profiles WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrProfileNotFound
	}
	delete(s.memSecrets, id)
	return nil
}

func (s *Store) ProfilePassword(ctx context.Context, id string) string {
	s.mu.Lock()
	if mem := s.memSecrets[id]; mem != "" {
		s.mu.Unlock()
		return mem
	}
	s.mu.Unlock()
	if s.db == nil || !storage.SecretStorageAvailable() {
		return ""
	}
	var sealed string
	if err := s.db.QueryRowContext(ctx, `SELECT password_sealed FROM obs_profiles WHERE id = ?`, id).Scan(&sealed); err != nil || sealed == "" {
		return ""
	}
	plain, err := storage.UnsealSecret(sealed)
	if err != nil {
		return ""
	}
	return plain
}
