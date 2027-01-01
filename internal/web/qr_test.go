package web

import (
	"strings"
	"testing"
)

func TestRenderTerminalQR(t *testing.T) {
	t.Parallel()

	out, err := RenderTerminalQR("http://127.0.0.1:7777/login#code=abc123XYZ")
	if err != nil {
		t.Fatalf("RenderTerminalQR returned error: %v", err)
	}
	if out == "" {
		t.Fatal("expected non-empty terminal QR output")
	}

	// Must contain half-block characters and spaces (quiet zone).
	hasBlock := strings.ContainsAny(out, "▀▄█")
	hasSpace := strings.Contains(out, " ")
	if !hasBlock || !hasSpace {
		t.Fatalf("expected half-block runes and quiet-zone spaces in output:\n%s", out)
	}

	// Every row should have equal rune width.
	lines := strings.Split(out, "\n")
	if len(lines) < 10 {
		t.Fatalf("expected at least 10 terminal rows, got %d", len(lines))
	}
	width := len([]rune(lines[0]))
	for i, line := range lines {
		if w := len([]rune(line)); w != width {
			t.Fatalf("row %d width = %d, want %d", i, w, width)
		}
	}

	// Top row is pure quiet zone (spaces only).
	if strings.TrimSpace(lines[0]) != "" {
		t.Fatalf("expected top quiet-zone row to be blank, got %q", lines[0])
	}
}

func TestRenderTerminalQREmptyError(t *testing.T) {
	t.Parallel()

	if _, err := RenderTerminalQR("   "); err == nil {
		t.Fatal("expected error for empty content")
	}
}

func TestRenderSVGQR(t *testing.T) {
	t.Parallel()

	svg, err := RenderSVGQR("https://my-mac.tailnet.ts.net:8445/login#code=token123")
	if err != nil {
		t.Fatalf("RenderSVGQR returned error: %v", err)
	}
	if !strings.HasPrefix(svg, "<svg ") || !strings.HasSuffix(svg, "</svg>") {
		t.Fatalf("expected valid <svg> wrapper, got: %s", svg)
	}
	if !strings.Contains(svg, `viewBox="0 0 `) {
		t.Fatalf("expected viewBox attribute in SVG: %s", svg)
	}
	if !strings.Contains(svg, `<path fill="#000000" d="M`) {
		t.Fatalf("expected QR path data in SVG: %s", svg)
	}
	// Ensure no scripts or external references exist.
	lower := strings.ToLower(svg)
	for _, forbidden := range []string{"<script", "xlink:href", "href=", "onload"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("SVG must not contain %q", forbidden)
		}
	}
}

func TestRenderSVGQREmptyError(t *testing.T) {
	t.Parallel()

	if _, err := RenderSVGQR(""); err == nil {
		t.Fatal("expected error for empty content")
	}
}
