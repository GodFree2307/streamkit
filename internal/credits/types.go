package credits

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/bot"
)

const (
	SecDonors       = "donors"
	SecSubscribers  = "subscribers"
	SecGiftGivers   = "gift_givers"
	SecCheerers     = "cheerers"
	SecRaiders      = "raiders"
	SecFollowers    = "followers"
	SecTopChatters  = "top_chatters"
	SecFirstChatter = "first_chatter"
	SecModerators   = "moderators"
	SecAchievements = "achievements"
	SecGachaLeaders = "gacha_leaders"

	WindowStream = "stream"
	WindowToday  = "today"
	WindowAll    = "all"

	PlaybackScroll = "scroll"
	PlaybackPaged  = "paged"

	ScrollDuration = "duration"
	ScrollSpeed    = "speed"

	FontSystem  = "system"
	FontSerif   = "serif"
	FontMono    = "mono"
	FontDisplay = "display"

	Ratio4x5  = "4:5"
	Ratio1x1  = "1:1"
	Ratio9x16 = "9:16"

	MaxMediaFileBytes  = 25 << 20
	MaxMediaFiles      = 50
	maxCustomSections  = 20
	maxCustomItems     = 100
	maxExcludedUsers   = 200
	maxTitleRunes      = 100
	maxSubtitleRunes   = 180
	maxFooterRunes     = 180
	maxItemRunes       = 80
	maxSceneNameRunes  = 120
	maxSectionTitleLen = 80
)

var (
	ErrInvalidInput  = errors.New("invalid input")
	ErrInvalidMedia  = errors.New("invalid media file")
	ErrMediaTooLarge = errors.New("media file exceeds limit")
	ErrMediaNotFound = errors.New("media file not found")

	validHexRE   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	validSlugRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	validMediaRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}\.(png|jpg|jpeg|gif|webp|webm|mp4|mp3|wav|ogg)$`)

	builtInSectionOrder = []string{
		SecDonors,
		SecSubscribers,
		SecGiftGivers,
		SecCheerers,
		SecRaiders,
		SecFollowers,
		SecTopChatters,
		SecFirstChatter,
		SecModerators,
		SecAchievements,
		SecGachaLeaders,
	}

	builtInSectionTitles = map[string]string{
		SecDonors:       "Донатеры",
		SecSubscribers:  "Подписчики",
		SecGiftGivers:   "Дарители подписок",
		SecCheerers:     "Битсы",
		SecRaiders:      "Рейдеры",
		SecFollowers:    "Фолловеры",
		SecTopChatters:  "Топ чата",
		SecFirstChatter: "Первый в чате",
		SecModerators:   "Модераторы",
		SecAchievements: "Достижения",
		SecGachaLeaders: "Лидеры гачи",
	}

	validSortBy = map[string]bool{
		"metric": true,
		"name":   true,
		"recent": true,
	}

	validFonts = map[string]bool{
		FontSystem:  true,
		FontSerif:   true,
		FontMono:    true,
		FontDisplay: true,
	}
)

type BotChecker interface {
	IsBot(login string) bool
}

// ExtraSectionProvider supplies Phase 4 sections (achievements, gacha_leaders).
type ExtraSectionProvider interface {
	CreditsSection(ctx context.Context, sectionID string, since time.Time, limit int) []CreditItem
}

type SectionConfig struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Enabled bool   `json:"enabled"`
	Limit   int    `json:"limit"`
	SortBy  string `json:"sortBy"`
	Order   int    `json:"order"`
}

type CustomSection struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Items   []string `json:"items"`
	Enabled bool     `json:"enabled"`
	Order   int      `json:"order"`
}

type Settings struct {
	Window                string          `json:"window"`
	HeaderTitle           string          `json:"headerTitle"`
	Subtitle              string          `json:"subtitle"`
	FooterText            string          `json:"footerText"`
	PlaybackMode          string          `json:"playbackMode"`
	ScrollMode            string          `json:"scrollMode"`
	DurationSeconds       int             `json:"durationSeconds"`
	SpeedPxPerSec         int             `json:"speedPxPerSec"`
	PageSeconds           int             `json:"pageSeconds"`
	Columns               int             `json:"columns"`
	FontFamily            string          `json:"fontFamily"`
	AccentColor           string          `json:"accentColor"`
	TextColor             string          `json:"textColor"`
	BgColor               string          `json:"bgColor"`
	BgMedia               string          `json:"bgMedia"`
	BgDim                 int             `json:"bgDim"`
	MusicMedia            string          `json:"musicMedia"`
	MusicVolume           int             `json:"musicVolume"`
	ExcludeBots           bool            `json:"excludeBots"`
	ExcludedUsers         []string        `json:"excludedUsers"`
	TriggerCommand        string          `json:"triggerCommand"`
	TriggerRole           string          `json:"triggerRole"`
	TriggerOBSScene       string          `json:"triggerObsScene"`
	TriggerOnSourceActive bool            `json:"triggerOnSourceActive"`
	Sections              []SectionConfig `json:"sections"`
	CustomSections        []CustomSection `json:"customSections"`
}

type CreditItem struct {
	Name   string  `json:"name"`
	Detail string  `json:"detail,omitempty"`
	Metric float64 `json:"-"`
	At     string  `json:"-"`
}

type CompiledSection struct {
	ID    string       `json:"id"`
	Title string       `json:"title"`
	Items []CreditItem `json:"items"`
}

type CreditsStats struct {
	TotalDonated  float64 `json:"totalDonated"`
	DonorCount    int     `json:"donorCount"`
	SubCount      int     `json:"subCount"`
	FollowerCount int     `json:"followerCount"`
	RaidCount     int     `json:"raidCount"`
	MessageCount  int     `json:"messageCount"`
}

type CreditsData struct {
	Window      string            `json:"window"`
	Since       string            `json:"since,omitempty"`
	CompiledAt  string            `json:"compiledAt"`
	HeaderTitle string            `json:"headerTitle"`
	Subtitle    string            `json:"subtitle"`
	FooterText  string            `json:"footerText"`
	Sections    []CompiledSection `json:"sections"`
	Stats       CreditsStats      `json:"stats"`
	BgMediaURL  string            `json:"bgMediaUrl,omitempty"`
	BgMediaKind string            `json:"bgMediaKind,omitempty"`
	MusicURL    string            `json:"musicUrl,omitempty"`
}

type MediaFile struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Kind      string `json:"kind"`
	SizeBytes int64  `json:"sizeBytes"`
}

type ExportRequest struct {
	Ratio  string `json:"ratio"`
	Window string `json:"window,omitempty"`
}

type PlayEvent struct {
	Settings Settings    `json:"settings"`
	Data     CreditsData `json:"data"`
	Trigger  string      `json:"trigger"`
	FiredAt  string      `json:"firedAt"`
}

func DefaultSections() []SectionConfig {
	out := make([]SectionConfig, 0, len(builtInSectionOrder))
	for i, id := range builtInSectionOrder {
		limit := 25
		if id == SecFirstChatter {
			limit = 1
		}
		out = append(out, SectionConfig{
			ID:      id,
			Title:   builtInSectionTitles[id],
			Enabled: true,
			Limit:   limit,
			SortBy:  "metric",
			Order:   i,
		})
	}
	return out
}

func DefaultSettings() Settings {
	return Settings{
		Window:                WindowStream,
		HeaderTitle:           "СПАСИБО ЗА СТРИМ!",
		Subtitle:              "Все, кто был сегодня с нами",
		FooterText:            "Увидимся на следующем эфире",
		PlaybackMode:          PlaybackScroll,
		ScrollMode:            ScrollDuration,
		DurationSeconds:       45,
		SpeedPxPerSec:         60,
		PageSeconds:           6,
		Columns:               2,
		FontFamily:            FontSystem,
		AccentColor:           "#abf2d0",
		TextColor:             "#f2eff8",
		BgColor:               "#14131a",
		BgMedia:               "",
		BgDim:                 55,
		MusicMedia:            "",
		MusicVolume:           50,
		ExcludeBots:           true,
		ExcludedUsers:         []string{},
		TriggerCommand:        "!credits",
		TriggerRole:           string(bot.RoleModerator),
		TriggerOBSScene:       "",
		TriggerOnSourceActive: true,
		Sections:              DefaultSections(),
		CustomSections:        []CustomSection{},
	}
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func clampRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func MediaKindForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return "image"
	case ".webm", ".mp4":
		return "video"
	case ".mp3", ".wav", ".ogg":
		return "audio"
	default:
		return ""
	}
}

func IsValidMediaName(name string) bool {
	return validMediaRE.MatchString(name)
}

func MediaURLFor(name string) (url, kind string) {
	clean := strings.ToLower(strings.TrimSpace(name))
	if !IsValidMediaName(clean) {
		return "", ""
	}
	return "/credits/media/" + clean, MediaKindForExt(filepath.Ext(clean))
}

func normalizeHex(raw, fallback string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return fallback, nil
	}
	if !validHexRE.MatchString(s) {
		return "", fmt.Errorf("%w: invalid color %q", ErrInvalidInput, raw)
	}
	return s, nil
}

func NormalizeWindow(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case WindowToday:
		return WindowToday
	case WindowAll:
		return WindowAll
	default:
		return WindowStream
	}
}

func NormalizeSettings(in Settings) (Settings, error) {
	def := DefaultSettings()
	out := in
	out.Window = NormalizeWindow(out.Window)

	out.HeaderTitle = clampRunes(out.HeaderTitle, maxTitleRunes)
	if out.HeaderTitle == "" {
		out.HeaderTitle = def.HeaderTitle
	}
	out.Subtitle = clampRunes(out.Subtitle, maxSubtitleRunes)
	out.FooterText = clampRunes(out.FooterText, maxFooterRunes)
	if hasControlChar(out.HeaderTitle) || hasControlChar(out.Subtitle) || hasControlChar(out.FooterText) {
		return Settings{}, fmt.Errorf("%w: control chars in header/footer", ErrInvalidInput)
	}

	out.PlaybackMode = strings.ToLower(strings.TrimSpace(out.PlaybackMode))
	if out.PlaybackMode != PlaybackPaged {
		out.PlaybackMode = PlaybackScroll
	}
	out.ScrollMode = strings.ToLower(strings.TrimSpace(out.ScrollMode))
	if out.ScrollMode != ScrollSpeed {
		out.ScrollMode = ScrollDuration
	}
	if out.DurationSeconds <= 0 {
		out.DurationSeconds = def.DurationSeconds
	}
	if out.DurationSeconds < 5 || out.DurationSeconds > 600 {
		return Settings{}, fmt.Errorf("%w: durationSeconds must be 5..600", ErrInvalidInput)
	}
	if out.SpeedPxPerSec <= 0 {
		out.SpeedPxPerSec = def.SpeedPxPerSec
	}
	if out.SpeedPxPerSec < 10 || out.SpeedPxPerSec > 400 {
		return Settings{}, fmt.Errorf("%w: speedPxPerSec must be 10..400", ErrInvalidInput)
	}
	if out.PageSeconds <= 0 {
		out.PageSeconds = def.PageSeconds
	}
	if out.PageSeconds < 2 || out.PageSeconds > 60 {
		return Settings{}, fmt.Errorf("%w: pageSeconds must be 2..60", ErrInvalidInput)
	}
	if out.Columns <= 0 {
		out.Columns = def.Columns
	}
	if out.Columns > 4 {
		out.Columns = 4
	}
	out.FontFamily = strings.ToLower(strings.TrimSpace(out.FontFamily))
	if !validFonts[out.FontFamily] {
		out.FontFamily = FontSystem
	}

	var err error
	if out.AccentColor, err = normalizeHex(out.AccentColor, def.AccentColor); err != nil {
		return Settings{}, err
	}
	if out.TextColor, err = normalizeHex(out.TextColor, def.TextColor); err != nil {
		return Settings{}, err
	}
	if out.BgColor, err = normalizeHex(out.BgColor, def.BgColor); err != nil {
		return Settings{}, err
	}

	out.BgMedia = strings.ToLower(strings.TrimSpace(out.BgMedia))
	if out.BgMedia != "" {
		if !IsValidMediaName(out.BgMedia) || MediaKindForExt(filepath.Ext(out.BgMedia)) == "audio" {
			return Settings{}, fmt.Errorf("%w: invalid bgMedia", ErrInvalidInput)
		}
	}
	if out.BgDim < 0 {
		out.BgDim = 0
	}
	if out.BgDim > 95 {
		out.BgDim = 95
	}

	out.MusicMedia = strings.ToLower(strings.TrimSpace(out.MusicMedia))
	if out.MusicMedia != "" {
		if !IsValidMediaName(out.MusicMedia) || MediaKindForExt(filepath.Ext(out.MusicMedia)) != "audio" {
			return Settings{}, fmt.Errorf("%w: invalid musicMedia", ErrInvalidInput)
		}
	}
	if out.MusicVolume < 0 {
		out.MusicVolume = 0
	}
	if out.MusicVolume > 100 {
		out.MusicVolume = 100
	}

	if len(out.ExcludedUsers) > maxExcludedUsers {
		return Settings{}, fmt.Errorf("%w: too many excludedUsers", ErrInvalidInput)
	}
	seenEx := make(map[string]struct{}, len(out.ExcludedUsers))
	cleanEx := make([]string, 0, len(out.ExcludedUsers))
	for _, u := range out.ExcludedUsers {
		cu := strings.ToLower(strings.TrimPrefix(clampRunes(u, maxItemRunes), "@"))
		if cu == "" || hasControlChar(cu) {
			continue
		}
		if _, ok := seenEx[cu]; ok {
			continue
		}
		seenEx[cu] = struct{}{}
		cleanEx = append(cleanEx, cu)
	}
	out.ExcludedUsers = cleanEx

	out.TriggerCommand = strings.TrimSpace(out.TriggerCommand)
	if out.TriggerCommand != "" {
		norm, ok := bot.ValidTrigger(out.TriggerCommand)
		if !ok {
			return Settings{}, fmt.Errorf("%w: invalid triggerCommand", ErrInvalidInput)
		}
		out.TriggerCommand = norm
	}
	if strings.TrimSpace(out.TriggerRole) == "" {
		out.TriggerRole = def.TriggerRole
	} else {
		r := bot.Role(strings.ToLower(strings.TrimSpace(out.TriggerRole)))
		if !bot.ValidRole(r) {
			return Settings{}, fmt.Errorf("%w: invalid triggerRole", ErrInvalidInput)
		}
		out.TriggerRole = string(r)
	}
	out.TriggerOBSScene = clampRunes(out.TriggerOBSScene, maxSceneNameRunes)
	if hasControlChar(out.TriggerOBSScene) {
		return Settings{}, fmt.Errorf("%w: invalid triggerObsScene", ErrInvalidInput)
	}

	// Merge provided section overrides onto defaults so all 11 built-ins are always present.
	byID := make(map[string]SectionConfig, len(builtInSectionOrder))
	for _, s := range DefaultSections() {
		byID[s.ID] = s
	}
	for _, s := range out.Sections {
		id := strings.ToLower(strings.TrimSpace(s.ID))
		base, ok := byID[id]
		if !ok {
			continue
		}
		base.Enabled = s.Enabled
		t := clampRunes(s.Title, maxSectionTitleLen)
		if t != "" && !hasControlChar(t) {
			base.Title = t
		}
		if s.Limit <= 0 {
			base.Limit = 25
		} else if s.Limit > 200 {
			base.Limit = 200
		} else {
			base.Limit = s.Limit
		}
		sb := strings.ToLower(strings.TrimSpace(s.SortBy))
		if validSortBy[sb] {
			base.SortBy = sb
		}
		base.Order = s.Order
		byID[id] = base
	}
	sections := make([]SectionConfig, 0, len(byID))
	for _, s := range byID {
		sections = append(sections, s)
	}
	sort.SliceStable(sections, func(i, j int) bool {
		if sections[i].Order != sections[j].Order {
			return sections[i].Order < sections[j].Order
		}
		return sections[i].ID < sections[j].ID
	})
	out.Sections = sections

	if len(out.CustomSections) > maxCustomSections {
		return Settings{}, fmt.Errorf("%w: too many custom sections", ErrInvalidInput)
	}
	customs := make([]CustomSection, 0, len(out.CustomSections))
	for i, cs := range out.CustomSections {
		title := clampRunes(cs.Title, maxSectionTitleLen)
		if title == "" || hasControlChar(title) {
			continue
		}
		id := strings.ToLower(strings.TrimSpace(cs.ID))
		if !validSlugRE.MatchString(id) {
			id = fmt.Sprintf("custom-%d", i+1)
		}
		items := make([]string, 0, len(cs.Items))
		for _, item := range cs.Items {
			ci := clampRunes(item, maxItemRunes)
			if ci == "" || hasControlChar(ci) {
				continue
			}
			items = append(items, ci)
			if len(items) >= maxCustomItems {
				break
			}
		}
		customs = append(customs, CustomSection{
			ID:      id,
			Title:   title,
			Items:   items,
			Enabled: cs.Enabled,
			Order:   cs.Order,
		})
	}
	sort.SliceStable(customs, func(i, j int) bool {
		return customs[i].Order < customs[j].Order
	})
	out.CustomSections = customs
	return out, nil
}
