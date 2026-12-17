package qr

import (
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

// RenderHalfBlock returns a compact Unicode half-block QR code for terminal display.
// Uses dark foreground on light background blocks so iOS Camera scans reliably on both
// dark and light terminal themes.
func RenderHalfBlock(content string) (string, error) {
	q, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return "", err
	}
	q.DisableBorder = false
	bm := q.Bitmap()
	if len(bm) == 0 {
		return "", nil
	}

	const (
		reset = "\033[0m"
		// Explicit black-on-white ANSI palette ensures scannability regardless of terminal theme.
		bw = "\033[30;47m"
	)

	var sb strings.Builder
	rows := len(bm)
	cols := len(bm[0])

	for y := 0; y < rows; y += 2 {
		sb.WriteString("  ")
		sb.WriteString(bw)
		for x := 0; x < cols; x++ {
			top := bm[y][x]
			bot := false
			if y+1 < rows {
				bot = bm[y+1][x]
			}
			switch {
			case top && bot:
				sb.WriteRune('█')
			case top && !bot:
				sb.WriteRune('▀')
			case !top && bot:
				sb.WriteRune('▄')
			default:
				sb.WriteRune(' ')
			}
		}
		sb.WriteString(reset)
		sb.WriteByte('\n')
	}
	return sb.String(), nil
}
