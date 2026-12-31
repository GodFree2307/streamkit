package tts

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/storage"
)

const (
	defaultYandexURL       = "https://tts.api.cloud.yandex.net/speech/v1/tts:synthesize"
	defaultVoicesBaseURL   = "https://huggingface.co/rhasspy/piper-voices/resolve/main"
	defaultPiperWinArchive = "https://github.com/rhasspy/piper/releases/download/2023.11.14-2/piper_windows_amd64.zip"
	defaultPiperLinArchive = "https://github.com/rhasspy/piper/releases/download/2023.11.14-2/piper_linux_x86_64.tar.gz"

	maxAudioBytes   = 15 << 20
	maxYandexBytes  = 10 << 20
	maxModelBytes   = 150 << 20
	maxArchiveBytes = 120 << 20
	maxExtractBytes = 250 << 20
	synthTimeout    = 25 * time.Second
)

var (
	voiceIDPattern       = regexp.MustCompile(`^[a-z]{2}_[A-Z]{2}-[a-z0-9_]+-[a-z]+$`)
	allowedDownloadHosts = map[string]bool{
		"huggingface.co":                       true,
		"cdn-lfs.huggingface.co":               true,
		"cdn-lfs-us-1.huggingface.co":          true,
		"cdn-lfs-eu-1.huggingface.co":          true,
		"us.gcp.cdn.hf.co":                     true,
		"github.com":                           true,
		"objects.githubusercontent.com":        true,
		"release-assets.githubusercontent.com": true,
	}
)

type SynthesizeRequest struct {
	Text      string
	Settings  Settings
	YandexKey string
}

type SynthesizeResult struct {
	Audio       []byte
	ContentType string
	Duration    time.Duration
}

type Engine interface {
	ID() string
	Name() string
	Synthesize(ctx context.Context, req SynthesizeRequest) (SynthesizeResult, error)
}

type VoiceInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Language      string `json:"language"`
	SizeLabel     string `json:"sizeLabel"`
	License       string `json:"license"`
	LicenseNotice string `json:"licenseNotice,omitempty"`
	RelPath       string `json:"-"`
	Installed     bool   `json:"installed"`
}

type YandexVoiceInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var piperCatalog = []VoiceInfo{
	{
		ID:        "ru_RU-irina-medium",
		Name:      "Ирина (женский)",
		Language:  "ru",
		SizeLabel: "~63 МБ",
		License:   "MIT",
		RelPath:   "ru/ru_RU/irina/medium/ru_RU-irina-medium",
	},
	{
		ID:        "ru_RU-denis-medium",
		Name:      "Денис (мужской)",
		Language:  "ru",
		SizeLabel: "~63 МБ",
		License:   "MIT",
		RelPath:   "ru/ru_RU/denis/medium/ru_RU-denis-medium",
	},
	{
		ID:        "ru_RU-dmitri-medium",
		Name:      "Дмитрий (мужской)",
		Language:  "ru",
		SizeLabel: "~63 МБ",
		License:   "MIT",
		RelPath:   "ru/ru_RU/dmitri/medium/ru_RU-dmitri-medium",
	},
	{
		ID:            "ru_RU-ruslan-medium",
		Name:          "Руслан (мужской)",
		Language:      "ru",
		SizeLabel:     "~63 МБ",
		License:       "CC BY-NC-SA 4.0",
		LicenseNotice: "Только некоммерческое использование с указанием автора (CC BY-NC-SA 4.0).",
		RelPath:       "ru/ru_RU/ruslan/medium/ru_RU-ruslan-medium",
	},
	{
		ID:        "en_US-lessac-medium",
		Name:      "Lessac (female, EN)",
		Language:  "en",
		SizeLabel: "~63 МБ",
		License:   "MIT",
		RelPath:   "en/en_US/lessac/medium/en_US-lessac-medium",
	},
}

var yandexVoices = []YandexVoiceInfo{
	{ID: "alena", Name: "Алёна"},
	{ID: "filipp", Name: "Филипп"},
	{ID: "ermil", Name: "Ермил"},
	{ID: "jane", Name: "Джейн"},
	{ID: "omazh", Name: "Омаж"},
	{ID: "zahar", Name: "Захар"},
}

func validVoiceID(id string) bool {
	return voiceIDPattern.MatchString(id)
}

func lookupPiperVoice(id string) (VoiceInfo, bool) {
	for _, v := range piperCatalog {
		if v.ID == id {
			return v, true
		}
	}
	return VoiceInfo{}, false
}

// parseWAVDuration reads RIFF/WAVE header chunks and returns audio playback duration.
func parseWAVDuration(data []byte) time.Duration {
	if len(data) < 44 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return 0
	}
	var (
		byteRate uint32
		dataSize uint32
	)
	off := 12
	for off+8 <= len(data) {
		chunkID := string(data[off : off+4])
		chunkSize := binary.LittleEndian.Uint32(data[off+4 : off+8])
		off += 8
		if chunkID == "fmt " && chunkSize >= 16 && off+16 <= len(data) {
			byteRate = binary.LittleEndian.Uint32(data[off+8 : off+12])
		} else if chunkID == "data" {
			dataSize = chunkSize
			if uint64(off)+uint64(dataSize) > uint64(len(data)) {
				dataSize = uint32(len(data) - off)
			}
			break
		}
		if chunkSize == 0 || uint64(off)+uint64(chunkSize) > uint64(len(data)) {
			break
		}
		off += int(chunkSize)
		if chunkSize%2 == 1 {
			off++
		}
	}
	if byteRate == 0 || dataSize == 0 {
		return 0
	}
	secs := float64(dataSize) / float64(byteRate)
	return time.Duration(secs * float64(time.Second))
}

func checkDownloadURL(raw string, allowInsecure bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid download URL")
	}
	if allowInsecure {
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, fmt.Errorf("unsupported URL scheme")
		}
		return u, nil
	}
	if u.Scheme != "https" || u.User != nil {
		return nil, fmt.Errorf("download URL must use https")
	}
	host := strings.ToLower(u.Hostname())
	if !allowedDownloadHosts[host] {
		return nil, fmt.Errorf("disallowed download host %q", host)
	}
	return u, nil
}

func newDownloadClient(base *http.Client, allowInsecure bool) *http.Client {
	cp := http.Client{Timeout: 5 * time.Minute}
	if base != nil {
		cp.Transport = base.Transport
		if base.Timeout > 0 {
			cp.Timeout = base.Timeout
		}
	}
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 6 {
			return errors.New("too many redirects")
		}
		_, err := checkDownloadURL(req.URL.String(), allowInsecure)
		return err
	}
	return &cp
}

func downloadToFile(ctx context.Context, client *http.Client, targetURL, destPath string, maxBytes int64, allowInsecure bool) error {
	if _, err := checkDownloadURL(targetURL, allowInsecure); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return err
	}
	tmpPath := destPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxBytes+1))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || n > maxBytes {
		_ = os.Remove(tmpPath)
		if n > maxBytes {
			return errors.New("downloaded file exceeds size limit")
		}
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// PiperEngine runs local Piper binary via exec.CommandContext without shell interpolation.
type PiperEngine struct {
	dataDir       string
	voicesBaseURL string
	archiveURL    string
	allowInsecure bool
	httpClient    *http.Client
	installMu     sync.Mutex
}

func newPiperEngine(opts Options) *PiperEngine {
	voicesBase := opts.VoicesBaseURL
	if voicesBase == "" {
		voicesBase = defaultVoicesBaseURL
	}
	archiveURL := opts.PiperArchiveURL
	if archiveURL == "" {
		if runtime.GOOS == "windows" {
			archiveURL = defaultPiperWinArchive
		} else {
			archiveURL = defaultPiperLinArchive
		}
	}
	return &PiperEngine{
		dataDir:       opts.DataDir,
		voicesBaseURL: strings.TrimRight(voicesBase, "/"),
		archiveURL:    archiveURL,
		allowInsecure: opts.AllowInsecureDownloadURLs,
		httpClient:    opts.HTTPClient,
	}
}

func (p *PiperEngine) ID() string   { return EnginePiper }
func (p *PiperEngine) Name() string { return "Piper (офлайн)" }

func (p *PiperEngine) piperDir() string {
	return filepath.Join(p.dataDir, "tts", "piper")
}

func (p *PiperEngine) voicesDir() string {
	return filepath.Join(p.piperDir(), "voices")
}

func (p *PiperEngine) defaultBinaryPath() string {
	name := "piper"
	if runtime.GOOS == "windows" {
		name = "piper.exe"
	}
	return filepath.Join(p.piperDir(), name)
}

func (p *PiperEngine) ResolveBinary(override string) (string, bool) {
	if override != "" {
		if st, err := os.Stat(override); err == nil && !st.IsDir() {
			return override, true
		}
		return "", false
	}
	local := p.defaultBinaryPath()
	if st, err := os.Stat(local); err == nil && !st.IsDir() {
		return local, true
	}
	if found, err := exec.LookPath("piper"); err == nil {
		return found, true
	}
	return "", false
}

func (p *PiperEngine) voicePath(voiceID string) (string, error) {
	if !validVoiceID(voiceID) {
		return "", fmt.Errorf("%w: invalid voice id", ErrInvalid)
	}
	return filepath.Join(p.voicesDir(), voiceID+".onnx"), nil
}

func (p *PiperEngine) ListVoices() []VoiceInfo {
	out := make([]VoiceInfo, len(piperCatalog))
	for i, v := range piperCatalog {
		v.Installed = false
		if onnx, err := p.voicePath(v.ID); err == nil {
			if st, statErr := os.Stat(onnx); statErr == nil && !st.IsDir() {
				v.Installed = true
			}
		}
		out[i] = v
	}
	return out
}

func (p *PiperEngine) InstallVoice(ctx context.Context, voiceID string) (VoiceInfo, error) {
	spec, ok := lookupPiperVoice(voiceID)
	if !ok {
		return VoiceInfo{}, fmt.Errorf("%w: unknown voice %q", ErrInvalid, voiceID)
	}
	p.installMu.Lock()
	defer p.installMu.Unlock()
	client := newDownloadClient(p.httpClient, p.allowInsecure)
	onnxURL := p.voicesBaseURL + "/" + spec.RelPath + ".onnx"
	cfgURL := onnxURL + ".json"
	onnxPath := filepath.Join(p.voicesDir(), spec.ID+".onnx")
	cfgPath := onnxPath + ".json"
	if err := downloadToFile(ctx, client, onnxURL, onnxPath, maxModelBytes, p.allowInsecure); err != nil {
		return VoiceInfo{}, err
	}
	if err := downloadToFile(ctx, client, cfgURL, cfgPath, 4<<20, p.allowInsecure); err != nil {
		_ = os.Remove(onnxPath)
		return VoiceInfo{}, err
	}
	spec.Installed = true
	return spec, nil
}

func (p *PiperEngine) InstallBinary(ctx context.Context) (string, error) {
	p.installMu.Lock()
	defer p.installMu.Unlock()
	client := newDownloadClient(p.httpClient, p.allowInsecure)
	tmpArchive := filepath.Join(p.dataDir, "tts", "piper-download.tmp")
	if err := downloadToFile(ctx, client, p.archiveURL, tmpArchive, maxArchiveBytes, p.allowInsecure); err != nil {
		return "", err
	}
	defer os.Remove(tmpArchive)

	destDir := p.piperDir()
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return "", err
	}
	if strings.HasSuffix(strings.ToLower(p.archiveURL), ".zip") {
		if err := extractZipSafe(tmpArchive, destDir); err != nil {
			return "", err
		}
	} else {
		if err := extractTarGzSafe(tmpArchive, destDir); err != nil {
			return "", err
		}
	}
	bin, ok := p.ResolveBinary("")
	if !ok {
		return "", errors.New("piper binary missing after archive extraction")
	}
	return bin, nil
}

func cleanArchiveMember(name string) (string, bool) {
	norm := strings.ReplaceAll(name, "\\", "/")
	if norm == "" || strings.HasPrefix(norm, "/") || strings.Contains(norm, ":") {
		return "", false
	}
	cleaned := path.Clean(norm)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	// Strip single top-level "piper/" wrapper directory present in official releases.
	if strings.HasPrefix(cleaned, "piper/") {
		cleaned = strings.TrimPrefix(cleaned, "piper/")
	}
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "../") {
		return "", false
	}
	return cleaned, true
}

func extractZipSafe(archivePath, destDir string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()
	var total int64
	for _, f := range zr.File {
		if f.Mode()&os.ModeSymlink != 0 {
			return errors.New("symlink entries are not allowed in archive")
		}
		rel, ok := cleanArchiveMember(f.Name)
		if !ok {
			if strings.HasPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "piper/") && f.FileInfo().IsDir() {
				continue
			}
			return fmt.Errorf("unsafe archive path %q", f.Name)
		}
		target := filepath.Join(destDir, filepath.FromSlash(rel))
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
		if err != nil {
			rc.Close()
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(rc, maxExtractBytes-total+1))
		total += n
		closeErr := out.Close()
		rc.Close()
		if copyErr != nil || closeErr != nil || total > maxExtractBytes {
			_ = os.Remove(target)
			if total > maxExtractBytes {
				return errors.New("archive exceeds extraction size limit")
			}
			if copyErr != nil {
				return copyErr
			}
			return closeErr
		}
	}
	return nil
}

func extractTarGzSafe(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gzr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gzr.Close()
	tr := tar.NewReader(gzr)
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return errors.New("symlink entries are not allowed in archive")
		}
		rel, ok := cleanArchiveMember(hdr.Name)
		if !ok {
			if strings.TrimSuffix(strings.ReplaceAll(hdr.Name, "\\", "/"), "/") == "piper" && hdr.Typeflag == tar.TypeDir {
				continue
			}
			return fmt.Errorf("unsafe archive path %q", hdr.Name)
		}
		target := filepath.Join(destDir, filepath.FromSlash(rel))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			mode := os.FileMode(0o600)
			if hdr.Mode&0o111 != 0 {
				mode = 0o700
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			n, copyErr := io.Copy(out, io.LimitReader(tr, maxExtractBytes-total+1))
			total += n
			closeErr := out.Close()
			if copyErr != nil || closeErr != nil || total > maxExtractBytes {
				_ = os.Remove(target)
				if total > maxExtractBytes {
					return errors.New("archive exceeds extraction size limit")
				}
				if copyErr != nil {
					return copyErr
				}
				return closeErr
			}
		}
	}
	return nil
}

func (p *PiperEngine) Synthesize(ctx context.Context, req SynthesizeRequest) (SynthesizeResult, error) {
	bin, ok := p.ResolveBinary(req.Settings.PiperBinPath)
	if !ok {
		return SynthesizeResult{}, errors.New("Piper не установлен: нажмите «Установить Piper» в настройках TTS")
	}
	modelPath, err := p.voicePath(req.Settings.PiperVoice)
	if err != nil {
		return SynthesizeResult{}, err
	}
	if _, err := os.Stat(modelPath); err != nil {
		return SynthesizeResult{}, fmt.Errorf("голос %s не скачан: нажмите «Скачать голос»", req.Settings.PiperVoice)
	}
	tmp, err := os.CreateTemp("", "osd-piper-*.wav")
	if err != nil {
		return SynthesizeResult{}, err
	}
	outPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(outPath)

	rate := req.Settings.SpeechRate
	if rate < 0.5 || rate > 2.0 {
		rate = 1.0
	}
	lengthScale := strconv.FormatFloat(1.0/rate, 'f', 2, 64)
	runCtx, cancel := context.WithTimeout(ctx, synthTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, "--model", modelPath, "--output_file", outPath, "--length_scale", lengthScale)
	cmd.Stdin = strings.NewReader(req.Text)
	if err := cmd.Run(); err != nil {
		return SynthesizeResult{}, fmt.Errorf("ошибка Piper: %w", err)
	}
	audio, err := readFileLimited(outPath, maxAudioBytes)
	if err != nil {
		return SynthesizeResult{}, err
	}
	return SynthesizeResult{
		Audio:       audio,
		ContentType: "audio/wav",
		Duration:    parseWAVDuration(audio),
	}, nil
}

// VoskEngine is strictly lazy-loaded: zero disk or process work occurs until Synthesize is called.
type VoskEngine struct{}

func (v *VoskEngine) ID() string   { return EngineVosk }
func (v *VoskEngine) Name() string { return "Vosk TTS (офлайн)" }

func (v *VoskEngine) Synthesize(ctx context.Context, req SynthesizeRequest) (SynthesizeResult, error) {
	modelPath := strings.TrimSpace(req.Settings.VoskModelPath)
	if modelPath == "" {
		return SynthesizeResult{}, errors.New("не указан путь к модели Vosk TTS")
	}
	if _, err := os.Stat(modelPath); err != nil {
		return SynthesizeResult{}, errors.New("папка модели Vosk TTS не найдена")
	}
	bin := strings.TrimSpace(req.Settings.VoskBinPath)
	if bin == "" {
		found, err := exec.LookPath("vosk-tts")
		if err != nil {
			return SynthesizeResult{}, errors.New("не найден исполняемый файл vosk-tts (укажите путь в расширенных настройках)")
		}
		bin = found
	} else if st, err := os.Stat(bin); err != nil || st.IsDir() {
		return SynthesizeResult{}, errors.New("указанный файл vosk-tts не найден")
	}

	tmp, err := os.CreateTemp("", "osd-vosk-*.wav")
	if err != nil {
		return SynthesizeResult{}, err
	}
	outPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(outPath)

	runCtx, cancel := context.WithTimeout(ctx, synthTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, "-m", modelPath, "-o", outPath, "-i", req.Text)
	if err := cmd.Run(); err != nil {
		return SynthesizeResult{}, fmt.Errorf("ошибка Vosk TTS: %w", err)
	}
	audio, err := readFileLimited(outPath, maxAudioBytes)
	if err != nil {
		return SynthesizeResult{}, err
	}
	return SynthesizeResult{
		Audio:       audio,
		ContentType: "audio/wav",
		Duration:    parseWAVDuration(audio),
	}, nil
}

// YandexEngine calls Yandex SpeechKit REST API using a BYOK API key (never logged or echoed).
type YandexEngine struct {
	endpoint string
	client   *http.Client
}

func newYandexEngine(opts Options) *YandexEngine {
	ep := opts.YandexURL
	if ep == "" {
		ep = defaultYandexURL
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &YandexEngine{endpoint: ep, client: client}
}

func (y *YandexEngine) ID() string   { return EngineYandex }
func (y *YandexEngine) Name() string { return "Yandex SpeechKit (BYOK)" }

func (y *YandexEngine) Synthesize(ctx context.Context, req SynthesizeRequest) (SynthesizeResult, error) {
	if strings.TrimSpace(req.YandexKey) == "" {
		if !storage.SecretStorageAvailable() {
			return SynthesizeResult{}, errors.New("API-ключ Yandex SpeechKit не задан (вне Windows ключ хранится только в памяти)")
		}
		return SynthesizeResult{}, errors.New("API-ключ Yandex SpeechKit не задан")
	}
	form := url.Values{
		"text":   {req.Text},
		"lang":   {"ru-RU"},
		"voice":  {req.Settings.YandexVoice},
		"speed":  {strconv.FormatFloat(req.Settings.SpeechRate, 'f', 2, 64)},
		"format": {"oggopus"},
	}
	if req.Settings.YandexFolderID != "" {
		form.Set("folderId", req.Settings.YandexFolderID)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, y.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return SynthesizeResult{}, errors.New("ошибка формирования запроса Yandex SpeechKit")
	}
	httpReq.Header.Set("Authorization", "Api-Key "+req.YandexKey)
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := y.client.Do(httpReq)
	if err != nil {
		return SynthesizeResult{}, errors.New("Yandex SpeechKit недоступен")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return SynthesizeResult{}, fmt.Errorf("Yandex SpeechKit HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxYandexBytes+1))
	if err != nil {
		return SynthesizeResult{}, errors.New("ошибка чтения ответа Yandex SpeechKit")
	}
	if len(data) > maxYandexBytes {
		return SynthesizeResult{}, errors.New("ответ Yandex SpeechKit слишком большой")
	}
	// Estimate duration conservatively when ogg/opus container isn't parsed.
	est := estimateTextDuration(req.Text, req.Settings.SpeechRate)
	return SynthesizeResult{
		Audio:       data,
		ContentType: "audio/ogg",
		Duration:    est,
	}, nil
}

// BrowserEngine asks /overlay/tts to speak via Web Speech API (zero downloads).
type BrowserEngine struct{}

func (b *BrowserEngine) ID() string   { return EngineBrowser }
func (b *BrowserEngine) Name() string { return "Встроенный голос браузера" }

func (b *BrowserEngine) Synthesize(_ context.Context, req SynthesizeRequest) (SynthesizeResult, error) {
	return SynthesizeResult{
		Duration: estimateTextDuration(req.Text, req.Settings.SpeechRate),
	}, nil
}

func estimateTextDuration(text string, rate float64) time.Duration {
	if rate <= 0 {
		rate = 1.0
	}
	runes := len([]rune(text))
	secs := (float64(runes) / 13.0) / rate
	if secs < 1.5 {
		secs = 1.5
	}
	if secs > 30 {
		secs = 30
	}
	return time.Duration(secs * float64(time.Second))
}

func readFileLimited(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("synthesized audio exceeds size limit")
	}
	if len(data) == 0 {
		return nil, errors.New("synthesized audio is empty")
	}
	return bytes.Clone(data), nil
}
