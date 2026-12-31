package obs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const manualDockInstructions = "OBS → Док-панели → Пользовательские док-панели браузера: добавьте указанное название и URL вручную."

type obsDockEntry struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

func DefaultOBSConfigDir() string {
	dir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(dir) == "" {
		return ""
	}
	return filepath.Join(dir, "obs-studio")
}

// RegisterCustomDock updates [General] ExtraBrowserDocks in OBS global.ini atomically
// when the config file exists, or returns friendly manual instructions otherwise.
func RegisterCustomDock(configDir, title, targetURL string) (AddDockResult, error) {
	cleanTitle := clampRunes(title, maxTitleRunes)
	if cleanTitle == "" || hasControlChar(cleanTitle) {
		return AddDockResult{}, fmt.Errorf("%w: invalid dock title", ErrInvalidInput)
	}
	cleanURL, err := ResolveOverlayURL(DefaultWidgetBaseURL, targetURL)
	if err != nil {
		return AddDockResult{}, err
	}
	res := AddDockResult{
		Title:        cleanTitle,
		URL:          cleanURL,
		Instructions: manualDockInstructions,
	}
	dir := strings.TrimSpace(configDir)
	if dir == "" {
		dir = DefaultOBSConfigDir()
	}
	if dir == "" {
		return res, nil
	}
	iniPath := filepath.Join(dir, "global.ini")
	res.ConfigPath = iniPath
	raw, err := os.ReadFile(iniPath)
	if err != nil {
		if os.IsNotExist(err) {
			return res, nil
		}
		return res, nil
	}

	lineEnding := "\n"
	if strings.Contains(string(raw), "\r\n") {
		lineEnding = "\r\n"
	}
	normalized := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	sectionStart := -1
	sectionEnd := len(lines)
	dockLineIdx := -1
	existingJSON := ""

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if sectionStart >= 0 {
				sectionEnd = i
				break
			}
			if strings.EqualFold(trimmed, "[General]") {
				sectionStart = i
			}
			continue
		}
		if sectionStart >= 0 && strings.HasPrefix(trimmed, "ExtraBrowserDocks=") {
			dockLineIdx = i
			existingJSON = strings.TrimSpace(strings.TrimPrefix(trimmed, "ExtraBrowserDocks="))
		}
	}

	var docks []obsDockEntry
	if existingJSON != "" {
		_ = json.Unmarshal([]byte(existingJSON), &docks)
	}
	updatedExisting := false
	for i := range docks {
		if strings.EqualFold(strings.TrimSpace(docks[i].Title), cleanTitle) {
			docks[i].Title = cleanTitle
			docks[i].URL = cleanURL
			updatedExisting = true
			break
		}
	}
	if !updatedExisting {
		docks = append(docks, obsDockEntry{Title: cleanTitle, URL: cleanURL})
	}
	encoded, err := json.Marshal(docks)
	if err != nil {
		return res, err
	}
	newLine := "ExtraBrowserDocks=" + string(encoded)

	switch {
	case dockLineIdx >= 0:
		lines[dockLineIdx] = newLine
	case sectionStart >= 0:
		insertAt := sectionEnd
		for insertAt > sectionStart+1 && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
		updated := make([]string, 0, len(lines)+1)
		updated = append(updated, lines[:insertAt]...)
		updated = append(updated, newLine)
		updated = append(updated, lines[insertAt:]...)
		lines = updated
	default:
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			lines = append(lines, "")
		}
		lines = append(lines, "[General]", newLine)
	}

	content := strings.Join(lines, lineEnding)
	tmpFile, err := os.CreateTemp(dir, ".global.ini.osd-*")
	if err != nil {
		return res, err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.WriteString(content); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return res, err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return res, err
	}
	if err := os.Rename(tmpPath, iniPath); err != nil {
		_ = os.Remove(tmpPath)
		return res, err
	}

	res.AppliedToConfig = true
	res.RequiresRestart = true
	res.Instructions = "Док-панель записана в global.ini. Перезапустите OBS, чтобы она появилась в меню «Док-панели»."
	return res, nil
}
