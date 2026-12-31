package tts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/bot"
	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

const (
	EnginePiper   = "piper"
	EngineVosk    = "vosk"
	EngineYandex  = "yandex"
	EngineBrowser = "browser"

	TriggerAll    = "all"
	TriggerPrefix = "prefix"
	TriggerReward = "reward"

	URLRemove  = "remove"
	URLReplace = "replace"
	URLKeep    = "keep"

	maxPrefixRunes  = 16
	maxRewardRunes  = 80
	maxURLRepRunes  = 40
	maxPathRunes    = 300
	maxReasonRunes  = 120
	maxYandexKeyLen = 256
	maxCooldownSec  = 3600
	maxBans         = 500
)

var (
	ErrInvalid  = errors.New("invalid tts configuration")
	ErrNotFound = errors.New("not found")

	validLogin = regexp.MustCompile(`^[a-z0-9_-]{1,40}$`)
	validIDRe  = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

	validEngines = map[string]bool{
		EnginePiper:   true,
		EngineVosk:    true,
		EngineYandex:  true,
		EngineBrowser: true,
	}
	validTriggers = map[string]bool{
		TriggerAll:    true,
		TriggerPrefix: true,
		TriggerReward: true,
	}
	validURLModes = map[string]bool{
		URLRemove:  true,
		URLReplace: true,
		URLKeep:    true,
	}
)

type Settings struct {
	Enabled             bool     `json:"enabled"`
	Paused              bool     `json:"paused"`
	Engine              string   `json:"engine"`
	TriggerMode         string   `json:"triggerMode"`
	TriggerPrefix       string   `json:"triggerPrefix"`
	RewardTitle         string   `json:"rewardTitle"`
	RewardID            string   `json:"rewardId"`
	AllowedRoles        []string `json:"allowedRoles"`
	MinLength           int      `json:"minLength"`
	MaxLength           int      `json:"maxLength"`
	StripEmotes         bool     `json:"stripEmotes"`
	URLMode             string   `json:"urlMode"`
	URLReplacement      string   `json:"urlReplacement"`
	CooldownGlobal      int      `json:"cooldownGlobal"`
	CooldownUser        int      `json:"cooldownUser"`
	Volume              float64  `json:"volume"`
	SpeechRate          float64  `json:"speechRate"`
	ReadAuthor          bool     `json:"readAuthor"`
	AllowDemo           bool     `json:"allowDemo"`
	PiperVoice          string   `json:"piperVoice"`
	PiperBinPath        string   `json:"piperBinPath"`
	VoskModelPath       string   `json:"voskModelPath"`
	VoskBinPath         string   `json:"voskBinPath"`
	YandexVoice         string   `json:"yandexVoice"`
	YandexFolderID      string   `json:"yandexFolderId"`
	YandexKeyConfigured bool     `json:"yandexKeyConfigured"`
	SecretStorageReady  bool     `json:"secretStorageReady"`
	UpdatedAt           string   `json:"updatedAt,omitempty"`
}

type SettingsUpdate struct {
	Enabled        *bool     `json:"enabled"`
	Paused         *bool     `json:"paused"`
	Engine         *string   `json:"engine"`
	TriggerMode    *string   `json:"triggerMode"`
	TriggerPrefix  *string   `json:"triggerPrefix"`
	RewardTitle    *string   `json:"rewardTitle"`
	RewardID       *string   `json:"rewardId"`
	AllowedRoles   *[]string `json:"allowedRoles"`
	MinLength      *int      `json:"minLength"`
	MaxLength      *int      `json:"maxLength"`
	StripEmotes    *bool     `json:"stripEmotes"`
	URLMode        *string   `json:"urlMode"`
	URLReplacement *string   `json:"urlReplacement"`
	CooldownGlobal *int      `json:"cooldownGlobal"`
	CooldownUser   *int      `json:"cooldownUser"`
	Volume         *float64  `json:"volume"`
	SpeechRate     *float64  `json:"speechRate"`
	ReadAuthor     *bool     `json:"readAuthor"`
	AllowDemo      *bool     `json:"allowDemo"`
	PiperVoice     *string   `json:"piperVoice"`
	PiperBinPath   *string   `json:"piperBinPath"`
	VoskModelPath  *string   `json:"voskModelPath"`
	VoskBinPath    *string   `json:"voskBinPath"`
	YandexVoice    *string   `json:"yandexVoice"`
	YandexFolderID *string   `json:"yandexFolderId"`
	YandexAPIKey   *string   `json:"yandexApiKey"`
	ClearYandexKey bool      `json:"clearYandexKey"`
}

type BanEntry struct {
	Login     string `json:"login"`
	Reason    string `json:"reason"`
	CreatedAt string `json:"createdAt"`
}

func DefaultSettings() Settings {
	return Settings{
		Enabled:            true,
		Paused:             false,
		Engine:             EnginePiper,
		TriggerMode:        TriggerPrefix,
		TriggerPrefix:      "!tts",
		AllowedRoles:       []string{string(bot.RoleEveryone)},
		MinLength:          2,
		MaxLength:          240,
		StripEmotes:        true,
		URLMode:            URLReplace,
		URLReplacement:     "ссылка",
		CooldownGlobal:     3,
		CooldownUser:       15,
		Volume:             0.85,
		SpeechRate:         1.0,
		ReadAuthor:         false,
		AllowDemo:          true,
		PiperVoice:         "ru_RU-irina-medium",
		YandexVoice:        "alena",
		SecretStorageReady: storage.SecretStorageAvailable(),
	}
}

type Store struct {
	db           *sql.DB
	mu           sync.Mutex
	memYandexKey string
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func NormalizeLogin(raw string) (string, bool) {
	login := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
	if !validLogin.MatchString(login) {
		return "", false
	}
	return login, true
}

func cleanLine(raw string, maxRunes int) (string, bool) {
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

func validateSettings(cfg Settings) (Settings, error) {
	cfg.Engine = strings.ToLower(strings.TrimSpace(cfg.Engine))
	if !validEngines[cfg.Engine] {
		return Settings{}, fmt.Errorf("%w: unsupported engine %q", ErrInvalid, cfg.Engine)
	}
	cfg.TriggerMode = strings.ToLower(strings.TrimSpace(cfg.TriggerMode))
	if !validTriggers[cfg.TriggerMode] {
		return Settings{}, fmt.Errorf("%w: unsupported trigger mode %q", ErrInvalid, cfg.TriggerMode)
	}
	prefix := strings.TrimSpace(cfg.TriggerPrefix)
	if prefix == "" || utf8.RuneCountInString(prefix) > maxPrefixRunes || strings.IndexFunc(prefix, unicode.IsSpace) >= 0 {
		return Settings{}, fmt.Errorf("%w: invalid trigger prefix", ErrInvalid)
	}
	for _, r := range prefix {
		if r < 0x20 || r == 0x7f {
			return Settings{}, fmt.Errorf("%w: invalid trigger prefix", ErrInvalid)
		}
	}
	cfg.TriggerPrefix = prefix

	var ok bool
	if cfg.RewardTitle, ok = cleanLine(cfg.RewardTitle, maxRewardRunes); !ok {
		return Settings{}, fmt.Errorf("%w: invalid reward title", ErrInvalid)
	}
	cfg.RewardID = strings.TrimSpace(cfg.RewardID)
	if cfg.RewardID != "" && !validIDRe.MatchString(cfg.RewardID) {
		return Settings{}, fmt.Errorf("%w: invalid reward id", ErrInvalid)
	}

	if len(cfg.AllowedRoles) == 0 {
		return Settings{}, fmt.Errorf("%w: at least one allowed role is required", ErrInvalid)
	}
	seenRoles := make(map[string]bool, len(cfg.AllowedRoles))
	roles := make([]string, 0, len(cfg.AllowedRoles))
	for _, r := range cfg.AllowedRoles {
		role := strings.ToLower(strings.TrimSpace(r))
		if !bot.ValidRole(bot.Role(role)) {
			return Settings{}, fmt.Errorf("%w: invalid role %q", ErrInvalid, r)
		}
		if !seenRoles[role] {
			seenRoles[role] = true
			roles = append(roles, role)
		}
	}
	cfg.AllowedRoles = roles

	if cfg.MinLength < 1 || cfg.MinLength > 200 || cfg.MaxLength < 10 || cfg.MaxLength > 500 || cfg.MinLength > cfg.MaxLength {
		return Settings{}, fmt.Errorf("%w: invalid length bounds", ErrInvalid)
	}
	cfg.URLMode = strings.ToLower(strings.TrimSpace(cfg.URLMode))
	if !validURLModes[cfg.URLMode] {
		return Settings{}, fmt.Errorf("%w: invalid url mode", ErrInvalid)
	}
	if cfg.URLReplacement, ok = cleanLine(cfg.URLReplacement, maxURLRepRunes); !ok {
		return Settings{}, fmt.Errorf("%w: invalid url replacement", ErrInvalid)
	}
	if cfg.CooldownGlobal < 0 || cfg.CooldownGlobal > maxCooldownSec || cfg.CooldownUser < 0 || cfg.CooldownUser > maxCooldownSec {
		return Settings{}, fmt.Errorf("%w: invalid cooldown", ErrInvalid)
	}
	if cfg.Volume < 0 || cfg.Volume > 1 {
		return Settings{}, fmt.Errorf("%w: volume must be between 0 and 1", ErrInvalid)
	}
	if cfg.SpeechRate < 0.5 || cfg.SpeechRate > 2.0 {
		return Settings{}, fmt.Errorf("%w: speechRate must be between 0.5 and 2.0", ErrInvalid)
	}
	cfg.PiperVoice = strings.TrimSpace(cfg.PiperVoice)
	if !validVoiceID(cfg.PiperVoice) {
		return Settings{}, fmt.Errorf("%w: invalid piper voice", ErrInvalid)
	}
	if cfg.PiperBinPath, ok = cleanLine(cfg.PiperBinPath, maxPathRunes); !ok {
		return Settings{}, fmt.Errorf("%w: invalid piper binary path", ErrInvalid)
	}
	if cfg.VoskModelPath, ok = cleanLine(cfg.VoskModelPath, maxPathRunes); !ok {
		return Settings{}, fmt.Errorf("%w: invalid vosk model path", ErrInvalid)
	}
	if cfg.VoskBinPath, ok = cleanLine(cfg.VoskBinPath, maxPathRunes); !ok {
		return Settings{}, fmt.Errorf("%w: invalid vosk binary path", ErrInvalid)
	}
	cfg.YandexVoice = strings.ToLower(strings.TrimSpace(cfg.YandexVoice))
	if cfg.YandexVoice == "" || !validIDRe.MatchString(cfg.YandexVoice) {
		return Settings{}, fmt.Errorf("%w: invalid yandex voice", ErrInvalid)
	}
	if cfg.YandexFolderID, ok = cleanLine(cfg.YandexFolderID, 64); !ok {
		return Settings{}, fmt.Errorf("%w: invalid yandex folder id", ErrInvalid)
	}
	return cfg, nil
}

func (s *Store) ensureSettingsLocked(ctx context.Context) error {
	d := DefaultSettings()
	rolesJSON, _ := json.Marshal(d.AllowedRoles)
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO tts_settings (
			id, enabled, paused, engine, trigger_mode, trigger_prefix,
			reward_title, reward_id, allowed_roles_json, min_length, max_length,
			strip_emotes, url_mode, url_replacement, cooldown_global, cooldown_user,
			volume, speech_rate, read_author, allow_demo, piper_voice, piper_bin_path,
			vosk_model_path, vosk_bin_path, yandex_voice, yandex_folder_id, yandex_key_sealed, updated_at
		) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?)
	`,
		boolToInt(d.Enabled), boolToInt(d.Paused), d.Engine, d.TriggerMode, d.TriggerPrefix,
		d.RewardTitle, d.RewardID, string(rolesJSON), d.MinLength, d.MaxLength,
		boolToInt(d.StripEmotes), d.URLMode, d.URLReplacement, d.CooldownGlobal, d.CooldownUser,
		d.Volume, d.SpeechRate, boolToInt(d.ReadAuthor), boolToInt(d.AllowDemo), d.PiperVoice, d.PiperBinPath,
		d.VoskModelPath, d.VoskBinPath, d.YandexVoice, d.YandexFolderID, time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func (s *Store) getLocked(ctx context.Context) (Settings, string, error) {
	if err := s.ensureSettingsLocked(ctx); err != nil {
		return Settings{}, "", err
	}
	var (
		cfg       Settings
		enabled   int
		paused    int
		rolesJSON string
		stripInt  int
		readAuth  int
		allowDemo int
		sealedKey string
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT enabled, paused, engine, trigger_mode, trigger_prefix,
		       reward_title, reward_id, allowed_roles_json, min_length, max_length,
		       strip_emotes, url_mode, url_replacement, cooldown_global, cooldown_user,
		       volume, speech_rate, read_author, allow_demo, piper_voice, piper_bin_path,
		       vosk_model_path, vosk_bin_path, yandex_voice, yandex_folder_id, yandex_key_sealed, updated_at
		FROM tts_settings WHERE id = 1
	`).Scan(
		&enabled, &paused, &cfg.Engine, &cfg.TriggerMode, &cfg.TriggerPrefix,
		&cfg.RewardTitle, &cfg.RewardID, &rolesJSON, &cfg.MinLength, &cfg.MaxLength,
		&stripInt, &cfg.URLMode, &cfg.URLReplacement, &cfg.CooldownGlobal, &cfg.CooldownUser,
		&cfg.Volume, &cfg.SpeechRate, &readAuth, &allowDemo, &cfg.PiperVoice, &cfg.PiperBinPath,
		&cfg.VoskModelPath, &cfg.VoskBinPath, &cfg.YandexVoice, &cfg.YandexFolderID, &sealedKey, &cfg.UpdatedAt,
	)
	if err != nil {
		return Settings{}, "", err
	}
	cfg.Enabled = enabled != 0
	cfg.Paused = paused != 0
	cfg.StripEmotes = stripInt != 0
	cfg.ReadAuthor = readAuth != 0
	cfg.AllowDemo = allowDemo != 0
	if err := json.Unmarshal([]byte(rolesJSON), &cfg.AllowedRoles); err != nil || len(cfg.AllowedRoles) == 0 {
		cfg.AllowedRoles = []string{string(bot.RoleEveryone)}
	}
	cfg.SecretStorageReady = storage.SecretStorageAvailable()
	cfg.YandexKeyConfigured = sealedKey != "" || s.memYandexKey != ""
	return cfg, sealedKey, nil
}

func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
	if s.db == nil {
		return DefaultSettings(), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, _, err := s.getLocked(ctx)
	return cfg, err
}

func (s *Store) YandexAPIKey(ctx context.Context) (string, error) {
	if s.db == nil {
		return "", nil
	}
	s.mu.Lock()
	mem := s.memYandexKey
	_, sealed, err := s.getLocked(ctx)
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	if mem != "" {
		return mem, nil
	}
	if sealed == "" {
		return "", nil
	}
	return storage.UnsealSecret(sealed)
}

func (s *Store) SaveSettings(ctx context.Context, upd SettingsUpdate) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, sealedKey, err := s.getLocked(ctx)
	if err != nil {
		return Settings{}, err
	}
	if upd.Enabled != nil {
		cur.Enabled = *upd.Enabled
	}
	if upd.Paused != nil {
		cur.Paused = *upd.Paused
	}
	if upd.Engine != nil {
		cur.Engine = *upd.Engine
	}
	if upd.TriggerMode != nil {
		cur.TriggerMode = *upd.TriggerMode
	}
	if upd.TriggerPrefix != nil {
		cur.TriggerPrefix = *upd.TriggerPrefix
	}
	if upd.RewardTitle != nil {
		cur.RewardTitle = *upd.RewardTitle
	}
	if upd.RewardID != nil {
		cur.RewardID = *upd.RewardID
	}
	if upd.AllowedRoles != nil {
		cur.AllowedRoles = slices.Clone(*upd.AllowedRoles)
	}
	if upd.MinLength != nil {
		cur.MinLength = *upd.MinLength
	}
	if upd.MaxLength != nil {
		cur.MaxLength = *upd.MaxLength
	}
	if upd.StripEmotes != nil {
		cur.StripEmotes = *upd.StripEmotes
	}
	if upd.URLMode != nil {
		cur.URLMode = *upd.URLMode
	}
	if upd.URLReplacement != nil {
		cur.URLReplacement = *upd.URLReplacement
	}
	if upd.CooldownGlobal != nil {
		cur.CooldownGlobal = *upd.CooldownGlobal
	}
	if upd.CooldownUser != nil {
		cur.CooldownUser = *upd.CooldownUser
	}
	if upd.Volume != nil {
		cur.Volume = *upd.Volume
	}
	if upd.SpeechRate != nil {
		cur.SpeechRate = *upd.SpeechRate
	}
	if upd.ReadAuthor != nil {
		cur.ReadAuthor = *upd.ReadAuthor
	}
	if upd.AllowDemo != nil {
		cur.AllowDemo = *upd.AllowDemo
	}
	if upd.PiperVoice != nil {
		cur.PiperVoice = *upd.PiperVoice
	}
	if upd.PiperBinPath != nil {
		cur.PiperBinPath = *upd.PiperBinPath
	}
	if upd.VoskModelPath != nil {
		cur.VoskModelPath = *upd.VoskModelPath
	}
	if upd.VoskBinPath != nil {
		cur.VoskBinPath = *upd.VoskBinPath
	}
	if upd.YandexVoice != nil {
		cur.YandexVoice = *upd.YandexVoice
	}
	if upd.YandexFolderID != nil {
		cur.YandexFolderID = *upd.YandexFolderID
	}

	nextSealed := sealedKey
	nextMem := s.memYandexKey
	if upd.ClearYandexKey {
		nextSealed = ""
		nextMem = ""
	} else if upd.YandexAPIKey != nil {
		key := strings.TrimSpace(*upd.YandexAPIKey)
		if key != "" {
			if utf8.RuneCountInString(key) > maxYandexKeyLen {
				return Settings{}, fmt.Errorf("%w: yandex API key too long", ErrInvalid)
			}
			for _, r := range key {
				if r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
					return Settings{}, fmt.Errorf("%w: invalid yandex API key", ErrInvalid)
				}
			}
			if storage.SecretStorageAvailable() {
				sealed, sealErr := storage.SealSecret(key)
				if sealErr != nil {
					return Settings{}, fmt.Errorf("protect yandex API key: %w", sealErr)
				}
				nextSealed = sealed
				nextMem = ""
			} else {
				// Never persist plaintext API keys into SQLite outside Windows DPAPI.
				nextSealed = ""
				nextMem = key
			}
		}
	}

	validated, err := validateSettings(cur)
	if err != nil {
		return Settings{}, err
	}
	rolesJSON, _ := json.Marshal(validated.AllowedRoles)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, `
		UPDATE tts_settings SET
			enabled = ?, paused = ?, engine = ?, trigger_mode = ?, trigger_prefix = ?,
			reward_title = ?, reward_id = ?, allowed_roles_json = ?, min_length = ?, max_length = ?,
			strip_emotes = ?, url_mode = ?, url_replacement = ?, cooldown_global = ?, cooldown_user = ?,
			volume = ?, speech_rate = ?, read_author = ?, allow_demo = ?, piper_voice = ?, piper_bin_path = ?,
			vosk_model_path = ?, vosk_bin_path = ?, yandex_voice = ?, yandex_folder_id = ?, yandex_key_sealed = ?, updated_at = ?
		WHERE id = 1
	`,
		boolToInt(validated.Enabled), boolToInt(validated.Paused), validated.Engine, validated.TriggerMode, validated.TriggerPrefix,
		validated.RewardTitle, validated.RewardID, string(rolesJSON), validated.MinLength, validated.MaxLength,
		boolToInt(validated.StripEmotes), validated.URLMode, validated.URLReplacement, validated.CooldownGlobal, validated.CooldownUser,
		validated.Volume, validated.SpeechRate, boolToInt(validated.ReadAuthor), boolToInt(validated.AllowDemo), validated.PiperVoice, validated.PiperBinPath,
		validated.VoskModelPath, validated.VoskBinPath, validated.YandexVoice, validated.YandexFolderID, nextSealed, now,
	); err != nil {
		return Settings{}, err
	}
	s.memYandexKey = nextMem
	validated.YandexKeyConfigured = nextSealed != "" || nextMem != ""
	validated.SecretStorageReady = storage.SecretStorageAvailable()
	validated.UpdatedAt = now
	return validated, nil
}

func (s *Store) SetPaused(ctx context.Context, paused bool) (Settings, error) {
	return s.SaveSettings(ctx, SettingsUpdate{Paused: &paused})
}

func (s *Store) ListBans(ctx context.Context) ([]BanEntry, error) {
	if s.db == nil {
		return []BanEntry{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT login, reason, created_at FROM tts_bans ORDER BY login ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BanEntry, 0)
	for rows.Next() {
		var b BanEntry
		if err := rows.Scan(&b.Login, &b.Reason, &b.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) IsBanned(ctx context.Context, rawLogin string) bool {
	if s.db == nil {
		return false
	}
	login, ok := NormalizeLogin(rawLogin)
	if !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var found int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM tts_bans WHERE login = ?`, login).Scan(&found)
	return err == nil && found == 1
}

func (s *Store) AddBan(ctx context.Context, rawLogin, rawReason string) (BanEntry, error) {
	login, ok := NormalizeLogin(rawLogin)
	if !ok {
		return BanEntry{}, fmt.Errorf("%w: invalid login", ErrInvalid)
	}
	reason, ok := cleanLine(rawReason, maxReasonRunes)
	if !ok {
		return BanEntry{}, fmt.Errorf("%w: invalid reason", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tts_bans`).Scan(&count); err != nil {
		return BanEntry{}, err
	}
	var exists int
	_ = s.db.QueryRowContext(ctx, `SELECT 1 FROM tts_bans WHERE login = ?`, login).Scan(&exists)
	if exists == 0 && count >= maxBans {
		return BanEntry{}, fmt.Errorf("%w: ban list limit reached", ErrInvalid)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO tts_bans (login, reason, created_at) VALUES (?, ?, ?)
		ON CONFLICT(login) DO UPDATE SET reason = excluded.reason
	`, login, reason, now); err != nil {
		return BanEntry{}, err
	}
	return BanEntry{Login: login, Reason: reason, CreatedAt: now}, nil
}

func (s *Store) DeleteBan(ctx context.Context, rawLogin string) error {
	login, ok := NormalizeLogin(rawLogin)
	if !ok {
		return fmt.Errorf("%w: invalid login", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM tts_bans WHERE login = ?`, login)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
