package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	appVersion      = "dev"
	releaseRepo     = "GodFree2307/streamkit"
	releasesBaseURL = "https://api.github.com"
)

var faviconICO = buildFaviconICO()

func buildFaviconICO() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	bg := color.NRGBA{R: 0x10, G: 0x10, B: 0x14, A: 0xff}
	fg := color.NRGBA{R: 0xab, G: 0xf2, B: 0xd0, A: 0xff}
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.SetNRGBA(x, y, bg)
		}
	}
	for y := 2; y <= 13; y++ {
		for x := 2; x <= 13; x++ {
			if x == 2 || x == 13 || y == 2 || y == 13 {
				img.SetNRGBA(x, y, fg)
			}
		}
	}
	for y := 5; y <= 9; y++ {
		for x := 5; x <= 10; x++ {
			img.SetNRGBA(x, y, fg)
		}
	}
	img.SetNRGBA(6, 10, fg)
	img.SetNRGBA(6, 7, bg)
	img.SetNRGBA(7, 7, bg)
	img.SetNRGBA(8, 7, bg)
	img.SetNRGBA(9, 7, bg)

	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	pngData := pngBuf.Bytes()

	var ico bytes.Buffer
	ico.Write([]byte{0, 0, 1, 0, 1, 0})
	ico.Write([]byte{16, 16, 0, 0})
	_ = binary.Write(&ico, binary.LittleEndian, uint16(1))
	_ = binary.Write(&ico, binary.LittleEndian, uint16(32))
	_ = binary.Write(&ico, binary.LittleEndian, uint32(len(pngData)))
	_ = binary.Write(&ico, binary.LittleEndian, uint32(22))
	ico.Write(pngData)
	return ico.Bytes()
}

func parseSemver(raw string) ([3]int, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if s == "" || s == "dev" {
		return [3]int{}, false
	}
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var v [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		v[i] = n
	}
	return v, true
}

func isNewerVersion(current, latest string) bool {
	cur, ok1 := parseSemver(current)
	lat, ok2 := parseSemver(latest)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < 3; i++ {
		if lat[i] != cur[i] {
			return lat[i] > cur[i]
		}
	}
	return false
}

type appInfo struct {
	Version         string `json:"version"`
	LatestVersion   string `json:"latestVersion,omitempty"`
	LatestURL       string `json:"latestUrl,omitempty"`
	UpdateAvailable bool   `json:"updateAvailable"`
}

func newAppInfoHandler(client *http.Client) http.HandlerFunc {
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Second}
	}
	var (
		mu       sync.Mutex
		cached   appInfo
		cachedAt time.Time
	)
	const cacheTTL = 6 * time.Hour

	return func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if !cachedAt.IsZero() && time.Since(cachedAt) < cacheTTL && cached.Version == appVersion {
			resp := cached
			mu.Unlock()
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		mu.Unlock()

		info := appInfo{Version: appVersion}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		endpoint := strings.TrimRight(releasesBaseURL, "/") + "/repos/" + releaseRepo + "/releases/latest"
		if req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil); err == nil {
			req.Header.Set("Accept", "application/vnd.github+json")
			req.Header.Set("User-Agent", "open-stream-dashboard")
			if resp, err := client.Do(req); err == nil {
				if resp.StatusCode == http.StatusOK {
					var rel struct {
						TagName string `json:"tag_name"`
						HTMLURL string `json:"html_url"`
					}
					if json.NewDecoder(resp.Body).Decode(&rel) == nil {
						if isNewerVersion(appVersion, rel.TagName) && strings.HasPrefix(rel.HTMLURL, "https://github.com/") {
							info.LatestVersion = rel.TagName
							info.LatestURL = rel.HTMLURL
							info.UpdateAvailable = true
						}
					}
				}
				resp.Body.Close()
			}
		}

		mu.Lock()
		cached = info
		cachedAt = time.Now()
		mu.Unlock()

		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(info)
	}
}
