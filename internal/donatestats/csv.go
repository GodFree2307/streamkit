package donatestats

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
)

func isFormulaPrefix(r rune) bool {
	switch r {
	case '=', '+', '-', '@', '\t', '\r':
		return true
	default:
		return false
	}
}

// SanitizeCSVCell neutralizes spreadsheet formula injection by prefixing cells
// that begin with '=', '+', '-', '@', tab, or CR (even after leading spaces) with a single quote.
func SanitizeCSVCell(s string) string {
	if s == "" {
		return ""
	}
	for _, r := range s {
		if isFormulaPrefix(r) {
			return "'" + s
		}
		if unicode.IsSpace(r) {
			continue
		}
		break
	}
	return s
}

func WriteDonationsCSV(w io.Writer, items []HistoryItem, targetCurrency string) error {
	// Write UTF-8 BOM so spreadsheet software opens Cyrillic text cleanly.
	if _, err := w.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	header := []string{
		"id",
		"created_at",
		"provider",
		"donor_name",
		"canonical_donor",
		"amount",
		"currency",
		"amount_converted",
		"target_currency",
		"message",
		"is_gift",
		"gift_name",
		"excluded",
	}
	if err := cw.Write(header); err != nil {
		return err
	}
	for _, it := range items {
		record := []string{
			SanitizeCSVCell(it.ID),
			SanitizeCSVCell(it.CreatedAt),
			SanitizeCSVCell(it.Provider),
			SanitizeCSVCell(it.DonorName),
			SanitizeCSVCell(it.CanonicalDonor),
			fmt.Sprintf("%.2f", it.Amount),
			SanitizeCSVCell(strings.ToUpper(strings.TrimSpace(it.Currency))),
			fmt.Sprintf("%.2f", it.AmountConverted),
			SanitizeCSVCell(strings.ToUpper(strings.TrimSpace(targetCurrency))),
			SanitizeCSVCell(it.Message),
			strconv.FormatBool(it.IsGift),
			SanitizeCSVCell(it.GiftName),
			strconv.FormatBool(it.Excluded),
		}
		if err := cw.Write(record); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}
