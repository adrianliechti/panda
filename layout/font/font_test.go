package font

import (
	"math"
	"testing"
)

func TestFontsParse(t *testing.T) {
	for c := Sans; c <= Mono; c++ {
		for _, w := range []int{400, 700} {
			for _, it := range []bool{false, true} {
				f, _ := Face(c, w, it)
				if err := f.Err(); err != nil {
					t.Fatal(f.Name(), err)
				}
				if f.SFNT().NumGlyphs() < 500 || !f.HasGlyph('A') || !f.HasGlyph('é') {
					t.Errorf("%s: %d glyphs", f.Name(), f.SFNT().NumGlyphs())
				}
			}
		}
	}
}

// Widths and line heights Chrome reports for the same fonts (loaded as web
// fonts) and strings: kerning is on, line metrics are rounded.
func TestChromeMetrics(t *testing.T) {
	const s = "Hello, World! AVATAR Te"
	sans, _ := Face(Sans, 400, false)
	bold, _ := Face(Sans, 700, false)
	serif, _ := Face(Serif, 400, false)
	mono, _ := Face(Mono, 400, false)
	for _, tc := range []struct {
		f    *Font
		text string
		size float64
		want float64
	}{
		{sans, s, 16, 175.171875},
		{sans, s, 10, 109.484375},
		{sans, s, 32, 350.34375},
		{bold, s, 16, 186.0625},
		{serif, s, 16, 170.25},
		{mono, s, 16, 220.84375},
		{sans, "AV", 100, 125.984375},
		{sans, "To", 100, 105.625},
		{sans, "A", 100, 66.703125},
	} {
		got := tc.f.Measure(tc.text, tc.size)
		if math.Abs(got-tc.want) > 1.0/64 {
			t.Errorf("%s %q @%v: %v, want %v", tc.f.Name(), tc.text, tc.size, got, tc.want)
		}
	}
	for _, tc := range []struct {
		f           *Font
		size        float64
		line, ascDe float64
	}{
		{sans, 16, 18, 17}, {sans, 18, 21, 20}, {sans, 10, 11, 11}, {sans, 12, 14, 14}, {sans, 32, 37, 36},
		{serif, 16, 18, 17}, {serif, 12, 15, 14}, {mono, 16, 18, 18}, {mono, 18, 20, 20},
	} {
		m := tc.f.Metrics(tc.size)
		if m.LineHeight != tc.line || m.Ascent+m.Descent != tc.ascDe {
			t.Errorf("%s @%v: line %v (%v+%v), want %v / %v", tc.f.Name(), tc.size, m.LineHeight, m.Ascent, m.Descent, tc.line, tc.ascDe)
		}
	}
}

func TestClassOf(t *testing.T) {
	for _, tc := range []struct {
		fams []string
		want Class
	}{
		{nil, Serif},
		{[]string{"Arial"}, Sans},
		{[]string{"\"Segoe UI\"", "Roboto"}, Sans},
		{[]string{"Georgia", "serif"}, Serif},
		{[]string{"Menlo", "monospace"}, Mono},
		{[]string{"SomeWebFont"}, Sans},
		{[]string{"SomeWebFont", "serif"}, Serif},
		{[]string{"Source Serif Pro"}, Serif},
		{[]string{"IBM Plex Mono"}, Mono},
	} {
		if got := ClassOf(tc.fams); got != tc.want {
			t.Errorf("%v: %v, want %v", tc.fams, got, tc.want)
		}
	}
}

func BenchmarkMeasure(b *testing.B) {
	f, _ := Face(Sans, 400, false)
	const s = "The quick brown fox jumps over the lazy dog. AVATAR To"
	b.SetBytes(int64(len(s)))
	for i := 0; i < b.N; i++ {
		f.Measure(s, 16)
	}
}
