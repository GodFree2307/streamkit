package credits

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"
)

func DimensionsForRatio(ratio string) (w, h int, filename string, err error) {
	switch strings.TrimSpace(ratio) {
	case Ratio4x5:
		return 1080, 1350, "stream-recap-4x5.png", nil
	case Ratio1x1:
		return 1080, 1080, "stream-recap-1x1.png", nil
	case Ratio9x16:
		return 1080, 1920, "stream-recap-9x16.png", nil
	default:
		return 0, 0, "", fmt.Errorf("%w: ratio must be 4:5, 1:1, or 9:16", ErrInvalidInput)
	}
}

func parseHexRGBA(hex string, fallback color.RGBA) color.RGBA {
	s := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(s) != 6 {
		return fallback
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return fallback
	}
	return color.RGBA{
		R: uint8(v >> 16),
		G: uint8((v >> 8) & 0xFF),
		B: uint8(v & 0xFF),
		A: 255,
	}
}

func fillRect(dst *image.RGBA, x0, y0, x1, y1 int, col color.RGBA) {
	b := dst.Bounds()
	if x0 < b.Min.X {
		x0 = b.Min.X
	}
	if y0 < b.Min.Y {
		y0 = b.Min.Y
	}
	if x1 > b.Max.X {
		x1 = b.Max.X
	}
	if y1 > b.Max.Y {
		y1 = b.Max.Y
	}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			blendPixel(dst, x, y, col)
		}
	}
}

func drawBorder(dst *image.RGBA, x0, y0, x1, y1, thickness int, col color.RGBA) {
	fillRect(dst, x0, y0, x1, y0+thickness, col)
	fillRect(dst, x0, y1-thickness, x1, y1, col)
	fillRect(dst, x0, y0, x0+thickness, y1, col)
	fillRect(dst, x1-thickness, y0, x1, y1, col)
}

func drawCoverImage(dst *image.RGBA, src image.Image) {
	sb := src.Bounds()
	db := dst.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dw, dh := db.Dx(), db.Dy()
	if sw <= 0 || sh <= 0 || dw <= 0 || dh <= 0 {
		return
	}
	srcAspect := float64(sw) / float64(sh)
	dstAspect := float64(dw) / float64(dh)
	var cropW, cropH float64
	if srcAspect > dstAspect {
		cropH = float64(sh)
		cropW = cropH * dstAspect
	} else {
		cropW = float64(sw)
		cropH = cropW / dstAspect
	}
	ox := float64(sb.Min.X) + (float64(sw)-cropW)/2
	oy := float64(sb.Min.Y) + (float64(sh)-cropH)/2
	for y := 0; y < dh; y++ {
		sy := int(oy + (float64(y)/float64(dh))*cropH)
		if sy >= sb.Max.Y {
			sy = sb.Max.Y - 1
		}
		for x := 0; x < dw; x++ {
			sx := int(ox + (float64(x)/float64(dw))*cropW)
			if sx >= sb.Max.X {
				sx = sb.Max.X - 1
			}
			r, g, b, _ := src.At(sx, sy).RGBA()
			dst.SetRGBA(x, y, color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 255})
		}
	}
}

// RenderRecapPNG builds a shareable stream recap PNG in 4:5, 1:1, or 9:16 aspect ratio.
func RenderRecapPNG(ratio string, cfg Settings, data CreditsData, bgImg image.Image) ([]byte, string, error) {
	w, h, filename, err := DimensionsForRatio(ratio)
	if err != nil {
		return nil, "", err
	}
	bgCol := parseHexRGBA(cfg.BgColor, color.RGBA{20, 19, 26, 255})
	accent := parseHexRGBA(cfg.AccentColor, color.RGBA{171, 242, 208, 255})
	textCol := parseHexRGBA(cfg.TextColor, color.RGBA{242, 239, 248, 255})
	muted := color.RGBA{
		R: uint8((uint16(textCol.R)*65 + uint16(bgCol.R)*35) / 100),
		G: uint8((uint16(textCol.G)*65 + uint16(bgCol.G)*35) / 100),
		B: uint8((uint16(textCol.B)*65 + uint16(bgCol.B)*35) / 100),
		A: 255,
	}

	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	if bgImg != nil {
		drawCoverImage(canvas, bgImg)
		dim := cfg.BgDim
		if dim < 0 {
			dim = 0
		} else if dim > 95 {
			dim = 95
		}
		fillRect(canvas, 0, 0, w, h, color.RGBA{bgCol.R, bgCol.G, bgCol.B, uint8(dim * 255 / 100)})
	} else {
		for y := 0; y < h; y++ {
			t := float64(y) / float64(h)
			r := uint8(float64(bgCol.R)*(1-t*0.35) + float64(accent.R)*0.08*(1-t))
			g := uint8(float64(bgCol.G)*(1-t*0.35) + float64(accent.G)*0.08*(1-t))
			b := uint8(float64(bgCol.B)*(1-t*0.35) + float64(accent.B)*0.08*(1-t))
			for x := 0; x < w; x++ {
				canvas.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
			}
		}
	}

	// Outer accent bar & inner card border.
	fillRect(canvas, 0, 0, w, 14, accent)
	pad := 56
	drawBorder(canvas, pad, pad, w-pad, h-pad, 2, color.RGBA{accent.R, accent.G, accent.B, 90})

	// Header.
	curY := pad + 48
	drawTextCentered(canvas, w/2, curY, data.HeaderTitle, 7, w-pad*2-48, accent)
	curY += 7*7 + 22
	if data.Subtitle != "" {
		drawTextCentered(canvas, w/2, curY, data.Subtitle, 3, w-pad*2-48, muted)
		curY += 7*3 + 28
	}

	// Summary stats strip (4 cards).
	statsItems := [][2]string{
		{"ДОНАТЫ", formatNum(data.Stats.TotalDonated) + " ₽"},
		{"ДОНАТЕРОВ", strconv.Itoa(data.Stats.DonorCount)},
		{"САБОВ", strconv.Itoa(data.Stats.SubCount)},
		{"СООБЩЕНИЙ", strconv.Itoa(data.Stats.MessageCount)},
	}
	gridW := w - pad*2 - 48
	gap := 16
	cardW := (gridW - gap*3) / 4
	cardH := 98
	cardX0 := pad + 24
	for i, st := range statsItems {
		cx := cardX0 + i*(cardW+gap)
		fillRect(canvas, cx, curY, cx+cardW, curY+cardH, color.RGBA{255, 255, 255, 16})
		drawBorder(canvas, cx, curY, cx+cardW, curY+cardH, 1, color.RGBA{accent.R, accent.G, accent.B, 80})
		drawTextCentered(canvas, cx+cardW/2, curY+18, st[0], 2, cardW-16, muted)
		drawTextCentered(canvas, cx+cardW/2, curY+52, st[1], 3, cardW-16, textCol)
	}
	curY += cardH + 40

	// Multi-column contributor sections.
	footerTop := h - pad - 72
	cols := 2
	if ratio == Ratio9x16 {
		cols = 2
	}
	colW := (gridW - gap) / cols
	colY := []int{curY, curY}
	maxItemsPerSec := 5
	if ratio == Ratio9x16 {
		maxItemsPerSec = 8
	} else if ratio == Ratio1x1 {
		maxItemsPerSec = 4
	}

	for _, sec := range data.Sections {
		if len(sec.Items) == 0 {
			continue
		}
		targetCol := 0
		if colY[1] < colY[0] {
			targetCol = 1
		}
		items := sec.Items
		if len(items) > maxItemsPerSec {
			items = items[:maxItemsPerSec]
		}
		boxH := 56 + len(items)*36 + 16
		if colY[targetCol]+boxH > footerTop {
			continue
		}
		bx := cardX0 + targetCol*(colW+gap)
		by := colY[targetCol]
		fillRect(canvas, bx, by, bx+colW, by+boxH, color.RGBA{255, 255, 255, 12})
		fillRect(canvas, bx, by, bx+colW, by+4, accent)
		drawText(canvas, bx+20, by+20, truncateToWidth(sec.Title, 3, colW-40), 3, accent)
		iy := by + 58
		for _, item := range items {
			line := item.Name
			if item.Detail != "" {
				line = item.Name + " - " + item.Detail
			}
			drawText(canvas, bx+20, iy, truncateToWidth(line, 2, colW-40), 2, textCol)
			iy += 34
		}
		colY[targetCol] += boxH + 20
	}

	// Footer.
	fillRect(canvas, cardX0, footerTop-10, w-cardX0, footerTop-8, color.RGBA{accent.R, accent.G, accent.B, 90})
	footer := data.FooterText
	if footer == "" {
		footer = "OPEN STREAM DASHBOARD"
	}
	drawTextCentered(canvas, w/2, footerTop+12, footer, 3, gridW, muted)

	var buf bytes.Buffer
	if err := png.Encode(&buf, canvas); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), filename, nil
}
