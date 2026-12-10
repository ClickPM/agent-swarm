package web

import (
	"regexp"
	"strings"
	"testing"
)

func TestPixelPrecisionRenderingInvariants(t *testing.T) {
	styleStart := strings.Index(IndexHTML, "<style>")
	styleEnd := strings.Index(IndexHTML, "</style>")
	if styleStart < 0 || styleEnd <= styleStart {
		t.Fatal("missing <style> block in index.html")
	}
	css := IndexHTML[styleStart:styleEnd]

	// 1. No fractional font sizes (.5px) anywhere in CSS.
	fracFont := regexp.MustCompile(`\b(?:10|11|12|13|14|15)\.5px\b`)
	if matches := fracFont.FindAllString(css, -1); len(matches) > 0 {
		t.Fatalf("found fractional font sizes in CSS: %v", matches)
	}

	// 2. Explicit CJK hinting fallbacks, font-synthesis guard, and crisp font smoothing.
	for _, needle := range []string{
		`"PingFang SC"`,
		`"Microsoft YaHei UI"`,
		`font-synthesis:none`,
		`-webkit-font-smoothing:antialiased`,
		`-moz-osx-font-smoothing:grayscale`,
		`@media (max-resolution:1.5dppx)`,
	} {
		if !strings.Contains(css, needle) {
			t.Errorf("CSS missing pixel-precision rule: %s", needle)
		}
	}

	// 3. 1:1 SVG viewBox-to-CSS pixel sizing (no 14px/15px downscaling of 16x16 icons).
	for _, needle := range []string{
		`.lay svg{width:16px;height:16px;display:block}`,
		`.search svg{flex:none;width:16px;height:16px;display:block}`,
		`.send svg{width:16px;height:16px;display:block}`,
		`.pin svg{flex:none;width:16px;height:16px;margin-top:2px;color:var(--warn);display:block}`,
		`.tsel svg{flex:none;width:12px;height:12px;color:var(--fg-2);display:block}`,
		`.ssum .chev{width:12px;height:12px;`,
	} {
		if !strings.Contains(css, needle) {
			t.Errorf("CSS missing 1:1 SVG sizing rule: %s", needle)
		}
	}

	// 4. Zero subpixel transforms, fractional bar widths, or mismatched chip/tag heights.
	for _, forbidden := range []string{
		`transform:translateX(-50%)`,
		`width:2.5px`,
		`inset 0 0 0 1.5px`,
		`height:19px`,
	} {
		if strings.Contains(css, forbidden) {
			t.Errorf("CSS still contains subpixel/misaligned rule: %s", forbidden)
		}
	}
	if !strings.Contains(css, `.chip{`) || !strings.Contains(css, `height:22px`) || !strings.Contains(css, `.tag{display:inline-flex;align-items:center;height:22px;`) {
		t.Error("expected .chip and .tag to share exact 22px integer height")
	}

	// 5. Graph integer snapping & visibilitychange pause.
	for _, needle := range []string{
		`Math.round(13 + Math.min(11, Math.sqrt(g.deg[id] || 0) * 2.6))`,
		`Math.round(P.x)`,
		`Math.round(P.y)`,
		`visibilitychange`,
	} {
		if !strings.Contains(IndexHTML, needle) {
			t.Errorf("index.html missing runtime pixel-precision guard: %s", needle)
		}
	}
}
