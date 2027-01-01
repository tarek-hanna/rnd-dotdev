package web

import (
	"fmt"
	"strings"

	"rsc.io/qr"
)

const qrQuietZone = 2

// RenderTerminalQR encodes content as a compact UTF-8 half-block QR code
// suitable for terminal display, including a quiet zone on all sides.
func RenderTerminalQR(content string) (string, error) {
	if strings.TrimSpace(content) == "" {
		return "", fmt.Errorf("qr content cannot be empty")
	}
	code, err := qr.Encode(content, qr.L)
	if err != nil {
		return "", fmt.Errorf("encode qr code: %w", err)
	}

	total := code.Size + 2*qrQuietZone
	isDark := func(x, y int) bool {
		qx := x - qrQuietZone
		qy := y - qrQuietZone
		if qx < 0 || qy < 0 || qx >= code.Size || qy >= code.Size {
			return false
		}
		return code.Black(qx, qy)
	}

	var b strings.Builder
	for y := 0; y < total; y += 2 {
		for x := 0; x < total; x++ {
			top := isDark(x, y)
			bottom := y+1 < total && isDark(x, y+1)
			switch {
			case top && bottom:
				b.WriteRune('█')
			case top && !bottom:
				b.WriteRune('▀')
			case !top && bottom:
				b.WriteRune('▄')
			default:
				b.WriteRune(' ')
			}
		}
		if y+2 < total {
			b.WriteByte('\n')
		}
	}
	return b.String(), nil
}

// RenderSVGQR encodes content as a self-contained inline <svg> QR code string
// with a viewBox, crisp edges, and no external scripts or references.
func RenderSVGQR(content string) (string, error) {
	if strings.TrimSpace(content) == "" {
		return "", fmt.Errorf("qr content cannot be empty")
	}
	code, err := qr.Encode(content, qr.L)
	if err != nil {
		return "", fmt.Errorf("encode qr code: %w", err)
	}

	total := code.Size + 2*qrQuietZone
	var pathData strings.Builder
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				fmt.Fprintf(&pathData, "M%d %dh1v1h-1z", x+qrQuietZone, y+qrQuietZone)
			}
		}
	}

	var b strings.Builder
	fmt.Fprintf(
		&b,
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" role="img" aria-label="Pairing QR code" shape-rendering="crispEdges">`,
		total,
		total,
	)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#ffffff"/>`, total, total)
	fmt.Fprintf(&b, `<path fill="#000000" d="%s"/>`, pathData.String())
	b.WriteString(`</svg>`)
	return b.String(), nil
}
