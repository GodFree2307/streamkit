package donatestats

import (
	"math"
	"time"
)

type TriggerFire struct {
	Kind         string
	Title        string
	Message      string
	OverlayFlash bool
	Sound        string
	SendChat     bool
	DurationMs   int
}

func biggestEntry(rows []DonationRow, currency string, cur Curation) (float64, string) {
	var (
		best    float64
		bestNom string
	)
	for _, r := range rows {
		canon, _, isAnon, isHidden := ResolveDonor(r.DonorName, cur, "Аноним")
		if isHidden || isAnon {
			continue
		}
		amt := rowAmountInCurrency(r, currency)
		if amt > best {
			best = amt
			bestNom = canon
		}
	}
	return round2(best), bestNom
}

func topLeader(rows []DonationRow, currency string, cur Curation) (key, name string, total float64) {
	totals := make(map[string]float64)
	names := make(map[string]string)
	for _, r := range rows {
		canon, k, isAnon, isHidden := ResolveDonor(r.DonorName, cur, "Аноним")
		if isHidden || isAnon || k == "" {
			continue
		}
		totals[k] = round2(totals[k] + rowAmountInCurrency(r, currency))
		if _, ok := names[k]; !ok {
			names[k] = canon
		}
	}
	for k, v := range totals {
		if v > total || (v == total && key != "" && names[k] < names[key]) {
			key = k
			name = names[k]
			total = v
		}
	}
	return key, name, total
}

func EvaluateDonationTriggers(beforeRows, afterRows []DonationRow, incoming DonationRow, cfg AnnouncementSettings, cur Curation) []TriggerFire {
	if !cfg.IncludeGifts && incoming.IsGift {
		return nil
	}
	beforeTotal, _, _ := totalsForRows(beforeRows, cfg.Currency, cur, "Аноним")
	afterTotal, _, _ := totalsForRows(afterRows, cfg.Currency, cur, "Аноним")
	incomingAmt := rowAmountInCurrency(incoming, cfg.Currency)
	canonUser, _, _, _ := ResolveDonor(incoming.DonorName, cur, "Аноним")

	formattedAmt := FormatCurrency(incomingAmt, cfg.Currency, cfg.CurrencyFormat)
	formattedTotal := FormatCurrency(afterTotal, cfg.Currency, cfg.CurrencyFormat)

	fires := make([]TriggerFire, 0, 4)

	if cfg.Step.Enabled && cfg.Step.StepAmount > 0 && (cfg.Step.OverlayFlash || cfg.Step.SendChat) {
		prevStep := int(math.Floor(beforeTotal / cfg.Step.StepAmount))
		currStep := int(math.Floor(afterTotal / cfg.Step.StepAmount))
		if currStep > prevStep {
			vars := map[string]string{
				"user":     canonUser,
				"amount":   formattedAmt,
				"total":    formattedTotal,
				"step":     FormatCurrency(cfg.Step.StepAmount, cfg.Currency, cfg.CurrencyFormat),
				"previous": FormatCurrency(float64(prevStep)*cfg.Step.StepAmount, cfg.Currency, cfg.CurrencyFormat),
			}
			fires = append(fires, TriggerFire{
				Kind:         FlashStep,
				Title:        "Новый рубеж донатов",
				Message:      ExpandTemplate(cfg.Step.Template, vars),
				OverlayFlash: cfg.Step.OverlayFlash,
				Sound:        cfg.Step.Sound,
				SendChat:     cfg.Step.SendChat,
				DurationMs:   cfg.FlashDurationMs,
			})
		}
	}

	if cfg.Target.Enabled && cfg.Target.TargetAmount > 0 && (cfg.Target.OverlayFlash || cfg.Target.SendChat) {
		if beforeTotal < cfg.Target.TargetAmount && afterTotal >= cfg.Target.TargetAmount {
			vars := map[string]string{
				"user":     canonUser,
				"amount":   formattedAmt,
				"total":    formattedTotal,
				"target":   FormatCurrency(cfg.Target.TargetAmount, cfg.Currency, cfg.CurrencyFormat),
				"previous": FormatCurrency(beforeTotal, cfg.Currency, cfg.CurrencyFormat),
			}
			fires = append(fires, TriggerFire{
				Kind:         FlashTarget,
				Title:        "Цель достигнута!",
				Message:      ExpandTemplate(cfg.Target.Template, vars),
				OverlayFlash: cfg.Target.OverlayFlash,
				Sound:        cfg.Target.Sound,
				SendChat:     cfg.Target.SendChat,
				DurationMs:   cfg.FlashDurationMs,
			})
		}
	}

	if cfg.Record.Enabled && (cfg.Record.OverlayFlash || cfg.Record.SendChat) {
		_, _, isAnon, isHidden := ResolveDonor(incoming.DonorName, cur, "Аноним")
		if !isAnon && !isHidden {
			beforeBiggest, prevRecordUser := biggestEntry(beforeRows, cfg.Currency, cur)
			if beforeBiggest > 0 && incomingAmt > beforeBiggest {
				vars := map[string]string{
					"user":         canonUser,
					"amount":       formattedAmt,
					"total":        formattedTotal,
					"previous":     FormatCurrency(beforeBiggest, cfg.Currency, cfg.CurrencyFormat),
					"previousUser": prevRecordUser,
				}
				fires = append(fires, TriggerFire{
					Kind:         FlashRecord,
					Title:        "Новый рекорд доната!",
					Message:      ExpandTemplate(cfg.Record.Template, vars),
					OverlayFlash: cfg.Record.OverlayFlash,
					Sound:        cfg.Record.Sound,
					SendChat:     cfg.Record.SendChat,
					DurationMs:   cfg.FlashDurationMs,
				})
			}
		}
	}

	if cfg.NewLeader.Enabled && (cfg.NewLeader.OverlayFlash || cfg.NewLeader.SendChat) {
		prevKey, prevName, prevTotal := topLeader(beforeRows, cfg.Currency, cur)
		currKey, currName, currTotal := topLeader(afterRows, cfg.Currency, cur)
		if prevKey != "" && currKey != "" && currKey != prevKey {
			vars := map[string]string{
				"user":          currName,
				"amount":        formattedAmt,
				"total":         FormatCurrency(currTotal, cfg.Currency, cfg.CurrencyFormat),
				"previous":      prevName,
				"previousTotal": FormatCurrency(prevTotal, cfg.Currency, cfg.CurrencyFormat),
			}
			fires = append(fires, TriggerFire{
				Kind:         FlashNewLeader,
				Title:        "Новый лидер топа!",
				Message:      ExpandTemplate(cfg.NewLeader.Template, vars),
				OverlayFlash: cfg.NewLeader.OverlayFlash,
				Sound:        cfg.NewLeader.Sound,
				SendChat:     cfg.NewLeader.SendChat,
				DurationMs:   cfg.FlashDurationMs,
			})
		}
	}

	return fires
}

func BuildTestFlash(kind string, cfg AnnouncementSettings, now time.Time) FlashEvent {
	var title, message, sound string
	switch kind {
	case FlashStep:
		title = "Новый рубеж донатов"
		sound = cfg.Step.Sound
		message = ExpandTemplate(cfg.Step.Template, map[string]string{
			"user":     "Алиса",
			"amount":   FormatCurrency(500, cfg.Currency, cfg.CurrencyFormat),
			"total":    FormatCurrency(cfg.Step.StepAmount, cfg.Currency, cfg.CurrencyFormat),
			"step":     FormatCurrency(cfg.Step.StepAmount, cfg.Currency, cfg.CurrencyFormat),
			"previous": FormatCurrency(0, cfg.Currency, cfg.CurrencyFormat),
		})
	case FlashTarget:
		title = "Цель достигнута!"
		sound = cfg.Target.Sound
		message = ExpandTemplate(cfg.Target.Template, map[string]string{
			"user":     "Алиса",
			"amount":   FormatCurrency(1500, cfg.Currency, cfg.CurrencyFormat),
			"total":    FormatCurrency(cfg.Target.TargetAmount, cfg.Currency, cfg.CurrencyFormat),
			"target":   FormatCurrency(cfg.Target.TargetAmount, cfg.Currency, cfg.CurrencyFormat),
			"previous": FormatCurrency(math.Max(0, cfg.Target.TargetAmount-1500), cfg.Currency, cfg.CurrencyFormat),
		})
	case FlashNewLeader:
		title = "Новый лидер топа!"
		sound = cfg.NewLeader.Sound
		message = ExpandTemplate(cfg.NewLeader.Template, map[string]string{
			"user":          "Алиса",
			"amount":        FormatCurrency(1500, cfg.Currency, cfg.CurrencyFormat),
			"total":         FormatCurrency(2500, cfg.Currency, cfg.CurrencyFormat),
			"previous":      "Боб",
			"previousTotal": FormatCurrency(2000, cfg.Currency, cfg.CurrencyFormat),
		})
	case FlashSummary:
		title = "Итоги стрима"
		sound = "chime"
		message = ExpandTemplate(cfg.SummaryTemplate, map[string]string{
			"donors":  "4",
			"total":   FormatCurrency(4200, cfg.Currency, cfg.CurrencyFormat),
			"count":   "7",
			"top":     "Алиса (" + FormatCurrency(2000, cfg.Currency, cfg.CurrencyFormat) + ")",
			"biggest": "Алиса (" + FormatCurrency(1500, cfg.Currency, cfg.CurrencyFormat) + ")",
			"date":    now.UTC().In(ResolveLocation(cfg.Timezone)).Format("02.01.2006"),
		})
	default:
		kind = FlashRecord
		title = "Новый рекорд доната!"
		sound = cfg.Record.Sound
		message = ExpandTemplate(cfg.Record.Template, map[string]string{
			"user":         "Алиса",
			"amount":       FormatCurrency(1500, cfg.Currency, cfg.CurrencyFormat),
			"total":        FormatCurrency(3200, cfg.Currency, cfg.CurrencyFormat),
			"previous":     FormatCurrency(500, cfg.Currency, cfg.CurrencyFormat),
			"previousUser": "Боб",
		})
	}
	return FlashEvent{
		ID:         randomID("fls"),
		Kind:       kind,
		Title:      title,
		Message:    message,
		Sound:      sound,
		DurationMs: cfg.FlashDurationMs,
		CreatedAt:  now.UTC().Format(time.RFC3339),
	}
}
