package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/donations"
)

const maxExternalBodyBytes = 512 << 10

var (
	dataRaisedRE     = regexp.MustCompile(`(?i)data-raised\s*=\s*["']?([0-9]+(?:[.,][0-9]+)?)`)
	jsonRaisedRE     = regexp.MustCompile(`(?i)"(?:raised_amount|current_amount|currentAmount|raised)"\s*:\s*"?([0-9]+(?:[.,][0-9]+)?)"?`)
	jsonTargetRE     = regexp.MustCompile(`(?i)"(?:goal_amount|target_amount|targetAmount|target)"\s*:\s*"?([0-9]+(?:[.,][0-9]+)?)"?`)
	errEmptyExternal = errors.New("не удалось извлечь сумму из внешнего виджета")
)

func parseFlexFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return round2(x), true
	case json.Number:
		f, err := x.Float64()
		return round2(f), err == nil
	case string:
		cleaned := strings.ReplaceAll(strings.TrimSpace(x), ",", ".")
		f, err := strconv.ParseFloat(cleaned, 64)
		return round2(f), err == nil
	default:
		return 0, false
	}
}

func extractFromMap(m map[string]any) (ExternalSnapshot, bool) {
	var (
		snap     ExternalSnapshot
		gotRaise bool
	)
	for _, key := range []string{"raised_amount", "current_amount", "raised", "current", "currentAmount", "amount"} {
		if raw, ok := m[key]; ok {
			if val, ok := parseFlexFloat(raw); ok {
				snap.Raised = val
				gotRaise = true
				break
			}
		}
	}
	for _, key := range []string{"goal_amount", "target_amount", "targetAmount", "target"} {
		if raw, ok := m[key]; ok {
			if val, ok := parseFlexFloat(raw); ok && val > 0 {
				snap.Target = val
				break
			}
		}
	}
	if t, ok := m["title"].(string); ok {
		snap.Title = clampRunes(t, maxTitleRunes)
	}
	if c, ok := m["currency"].(string); ok {
		snap.Currency = strings.ToUpper(strings.TrimSpace(c))
	}
	return snap, gotRaise
}

func parseExternalBody(body []byte) (ExternalSnapshot, error) {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err == nil {
		if snap, ok := extractFromMap(raw); ok {
			return snap, nil
		}
		if nested, ok := raw["data"].(map[string]any); ok {
			if snap, ok := extractFromMap(nested); ok {
				return snap, nil
			}
		}
	}
	var snap ExternalSnapshot
	if m := dataRaisedRE.FindSubmatch(body); len(m) == 2 {
		if v, err := strconv.ParseFloat(strings.ReplaceAll(string(m[1]), ",", "."), 64); err == nil {
			snap.Raised = round2(v)
			if tm := jsonTargetRE.FindSubmatch(body); len(tm) == 2 {
				if tv, err := strconv.ParseFloat(strings.ReplaceAll(string(tm[1]), ",", "."), 64); err == nil && tv > 0 {
					snap.Target = round2(tv)
				}
			}
			return snap, nil
		}
	}
	if m := jsonRaisedRE.FindSubmatch(body); len(m) == 2 {
		if v, err := strconv.ParseFloat(strings.ReplaceAll(string(m[1]), ",", "."), 64); err == nil {
			snap.Raised = round2(v)
			if tm := jsonTargetRE.FindSubmatch(body); len(tm) == 2 {
				if tv, err := strconv.ParseFloat(strings.ReplaceAll(string(tm[1]), ",", "."), 64); err == nil && tv > 0 {
					snap.Target = round2(tv)
				}
			}
			return snap, nil
		}
	}
	return ExternalSnapshot{}, errEmptyExternal
}

// FetchExternalGoal fetches and parses a DonationAlerts or DonateX widget endpoint
// while confining redirects to allowlisted HTTPS hosts (unless allowInsecure is enabled).
func FetchExternalGoal(ctx context.Context, client *http.Client, provider, rawURL string, allowInsecure bool) (ExternalSnapshot, error) {
	validURL, err := ValidateExternalURL(provider, rawURL, allowInsecure)
	if err != nil {
		return ExternalSnapshot{}, errors.New(donations.SanitizeError(err))
	}
	if validURL == "" {
		return ExternalSnapshot{}, errors.New("не указан URL внешнего виджета")
	}
	var baseClient http.Client
	if client != nil {
		baseClient = *client
	}
	baseClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 4 {
			return errors.New("too many redirects")
		}
		if _, err := ValidateExternalURL(provider, req.URL.String(), allowInsecure); err != nil {
			return err
		}
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, validURL, nil)
	if err != nil {
		return ExternalSnapshot{}, errors.New("некорректный URL внешнего виджета")
	}
	req.Header.Set("Accept", "application/json, text/html;q=0.9")
	resp, err := baseClient.Do(req)
	if err != nil {
		return ExternalSnapshot{}, errors.New(donations.SanitizeError(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxExternalBodyBytes))
	if err != nil {
		return ExternalSnapshot{}, errors.New(donations.SanitizeError(err))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ExternalSnapshot{}, fmt.Errorf("HTTP %d от внешнего виджета", resp.StatusCode)
	}
	return parseExternalBody(body)
}
