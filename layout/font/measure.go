package font

import "unicode/utf8"

// Run measures text set in one font at one size, character by character
// or cluster by cluster, kerning each glyph against the one before it.
//
// Cluster and GlyphCluster also join characters into the font's
// ligatures; Next and Glyph take one character and never do.
type Run struct {
	f     *Font
	scale float64
	size  float64
	// LetterSpacing is added after every character, WordSpacing after
	// every space (CSS letter-spacing and word-spacing).
	LetterSpacing, WordSpacing float64
	// Ligatures are the ligature features Cluster applies, DefaultFeatures
	// from NewRun. (Browsers turn the optional ones, Liga and Clig, off
	// under letter spacing unless font-feature-settings turns them on;
	// the caller decides.)
	Ligatures Features
	prev      uint16
}

// NewRun starts measuring text in f at size px.
func (f *Font) NewRun(size float64) Run {
	f.load()
	return Run{f: f, size: size, scale: size / f.upem, Ligatures: DefaultFeatures}
}

// Font returns the run's font.
func (r *Run) Font() *Font { return r.f }

// Size returns the run's font size in px.
func (r *Run) Size() float64 { return r.size }

// Break ends kerning: the next rune isn't kerned against the previous one.
func (r *Run) Break() { r.prev = 0 }

// Ligating reports whether the run may join characters into ligatures:
// the font has some of its features.
func (r *Run) Ligating() bool {
	if r.f.lig == nil || r.Ligatures == 0 {
		return false
	}
	for i := range r.f.lig.lookups {
		for _, ft := range r.f.lig.lookups[i].feats {
			if ft&r.Ligatures != 0 {
				return true
			}
		}
	}
	return false
}

// Next returns the advance of c, including its kerning against the
// previous rune and letter and word spacing.
func (r *Run) Next(c rune) float64 {
	gi := r.f.glyph(c)
	if gi.g == 0 {
		r.prev = 0
		w := Fallback(c) * r.size
		if w == 0 {
			return 0
		}
		return w + r.LetterSpacing
	}
	adv := float64(gi.adv)
	if r.prev != 0 && len(r.f.kern.subs) > 0 {
		adv += float64(r.f.kern.kern(r.prev, gi.g))
	}
	r.prev = gi.g
	w := adv * r.scale
	w += r.LetterSpacing
	if c == ' ' || c == 0xa0 {
		w += r.WordSpacing
	}
	return w
}

// Cluster measures the cluster that starts s (which isn't empty): its
// first character, or the characters a ligature joins (never past the end
// of s, nor across a space or tab). It returns the cluster's length in
// bytes and its advance, kerning and spacing included (a ligature's
// letter spacing once, as Chrome spaces clusters).
func (r *Run) Cluster(s string) (n int, w float64) {
	c, n := rune(s[0]), 1
	if c >= utf8.RuneSelf {
		c, n = utf8.DecodeRuneInString(s)
	}
	gi := r.f.glyph(c)
	if t := r.f.lig; t != nil && r.Ligatures != 0 && int(gi.g) < len(t.role) && t.role[gi.g]&roleFirst != 0 {
		if u := r.ligature(s, gi); u.n > 0 {
			kern, adv := r.ligatureAdvance(u)
			return u.n, kern + adv
		}
	}
	// (Next, inlined by hand: most text takes this path)
	if gi.g == 0 {
		r.prev = 0
		if w = Fallback(c) * r.size; w == 0 {
			return n, 0
		}
		return n, w + r.LetterSpacing
	}
	adv := float64(gi.adv)
	if r.prev != 0 && len(r.f.kern.subs) > 0 {
		adv += float64(r.f.kern.kern(r.prev, gi.g))
	}
	r.prev = gi.g
	w = adv*r.scale + r.LetterSpacing
	if c == ' ' || c == 0xa0 {
		w += r.WordSpacing
	}
	return n, w
}

// GlyphCluster is Cluster for drawing: it returns the cluster's glyph
// (0 for a character the font lacks), its length in bytes, its kerning
// against the glyph before (drawn at the pen position plus kern) and its
// advance.
func (r *Run) GlyphCluster(s string) (g uint16, n int, kern, adv float64) {
	c, n := rune(s[0]), 1
	if c >= utf8.RuneSelf {
		c, n = utf8.DecodeRuneInString(s)
	}
	if t := r.f.lig; t != nil && r.Ligatures != 0 {
		if gi := r.f.glyph(c); int(gi.g) < len(t.role) && t.role[gi.g]&roleFirst != 0 {
			if u := r.ligature(s, gi); u.n > 0 {
				kern, adv := r.ligatureAdvance(u)
				return u.g, u.n, kern, adv
			}
		}
	}
	g, kern, adv = r.Glyph(c)
	return g, n, kern, adv
}

// maxLigatureWindow bounds the characters shaped together to find the
// ligature at a position.
const maxLigatureWindow = 16

// ligature returns the ligature that starts s, whose first character has
// the glyph gi, one some ligature starts with (n 0 for none). The run's
// lookups are applied in order, each over the characters from there that
// some ligature has, as HarfBuzz applies them to a whole text: the text
// before s ends no ligature inside s (s starts a cluster), and no
// ligature crosses a character no ligature has.
func (r *Run) ligature(s string, gi glyphInfo) ligUnit {
	t := r.f.lig
	c, _ := utf8.DecodeRuneInString(s)
	sc := scriptOf(c)
	var buf [maxLigatureWindow]ligUnit
	u := buf[:0]
	for i := 0; i < len(s) && len(u) < len(buf); {
		cr, cn := rune(s[i]), 1
		if cr >= utf8.RuneSelf {
			cr, cn = utf8.DecodeRuneInString(s[i:])
		}
		if i > 0 {
			if cr == ' ' || cr == '\t' {
				break
			}
			gi = r.f.glyph(cr)
			if gi.g == 0 || int(gi.g) >= len(t.role) || t.role[gi.g] == 0 {
				break
			}
		}
		u = append(u, ligUnit{g: gi.g, adv: gi.adv, n: cn, chars: 1})
		i += cn
	}
	first := u[0].g
	for i := range t.lookups {
		if lk := &t.lookups[i]; lk.feats[sc]&r.Ligatures != 0 {
			u = lk.apply(u)
		}
	}
	if u[0].chars == 1 && u[0].g == first {
		return ligUnit{}
	}
	return u[0]
}

// ligatureAdvance kerns a ligature's glyph against the glyph before it
// and returns its kerning and advance.
func (r *Run) ligatureAdvance(u ligUnit) (kern, adv float64) {
	if r.prev != 0 && len(r.f.kern.subs) > 0 {
		kern = float64(r.f.kern.kern(r.prev, u.g)) * r.scale
	}
	r.prev = u.g
	return kern, float64(u.adv)*r.scale + r.LetterSpacing
}

// Kern returns the kerning between two runes at size px.
func (f *Font) Kern(a, b rune, size float64) float64 {
	f.load()
	ga, gb := f.glyph(a).g, f.glyph(b).g
	if ga == 0 || gb == 0 {
		return 0
	}
	return float64(f.kern.kern(ga, gb)) * size / f.upem
}

// Advance returns the advance of a single rune at size px (no kerning).
func (f *Font) Advance(c rune, size float64) float64 {
	f.load()
	gi := f.glyph(c)
	if gi.g == 0 {
		return Fallback(c) * size
	}
	return float64(gi.adv) * size / f.upem
}

// Measure returns the width of s at size px, with the font's default
// ligatures.
func (f *Font) Measure(s string, size float64) float64 {
	r := f.NewRun(size)
	w := 0.0
	for i := 0; i < len(s); {
		n, cw := r.Cluster(s[i:])
		w += cw
		i += n
	}
	return w
}

// Fallback returns the advance in em of a rune no embedded font has:
// zero for invisible and combining characters, an em for East Asian wide
// ones (CJK, Hangul, Kana, emoji), a little over half an em otherwise.
func Fallback(c rune) float64 {
	switch {
	case IsZeroWidth(c):
		return 0
	case IsWide(c):
		return 1
	}
	return 0.55
}

// IsZeroWidth reports whether c renders with no advance: format and
// combining characters, variation selectors.
func IsZeroWidth(c rune) bool {
	switch {
	case c < 0x20, c >= 0x7f && c < 0xa0:
		return c != '\t'
	case c == 0xad, c >= 0x200b && c <= 0x200f, c >= 0x2028 && c <= 0x202e, c >= 0x2060 && c <= 0x206f,
		c == 0xfeff, c >= 0xfe00 && c <= 0xfe0f, c >= 0xe0100 && c <= 0xe01ef, c >= 0xe0000 && c <= 0xe007f:
		return true
	case c >= 0x300 && c <= 0x36f, c >= 0x1ab0 && c <= 0x1aff, c >= 0x1dc0 && c <= 0x1dff,
		c >= 0x20d0 && c <= 0x20ff, c >= 0xfe20 && c <= 0xfe2f:
		return true
	}
	return false
}

// IsWide reports whether c is an East Asian wide or fullwidth character
// (or an emoji), set an em wide.
func IsWide(c rune) bool {
	switch {
	case c < 0x1100:
		return false
	case c <= 0x115f, c >= 0x2e80 && c <= 0xa4cf && c != 0x303f, c >= 0xac00 && c <= 0xd7a3,
		c >= 0xf900 && c <= 0xfaff, c >= 0xfe30 && c <= 0xfe4f, c >= 0xff00 && c <= 0xff60,
		c >= 0xffe0 && c <= 0xffe6, c >= 0x1f300 && c <= 0x1f64f, c >= 0x1f900 && c <= 0x1f9ff,
		c >= 0x1f680 && c <= 0x1f6ff, c >= 0x2600 && c <= 0x27bf, c >= 0x1fa70 && c <= 0x1faff,
		c >= 0x20000 && c <= 0x3fffd:
		return true
	}
	return false
}

// IsCJK reports whether c is an ideograph or kana, characters between which
// a line may break.
func IsCJK(c rune) bool {
	return c >= 0x2e80 && c <= 0x9fff && c != 0x303f || c >= 0xf900 && c <= 0xfaff ||
		c >= 0xff00 && c <= 0xff60 || c >= 0x20000 && c <= 0x3fffd || c >= 0xac00 && c <= 0xd7a3
}

// Glyph returns the glyph of c with its kerning against the previous rune
// and its advance (letter and word spacing included), advancing the run:
// the glyph is drawn at the pen position plus kern. g is 0 for a rune the
// font lacks.
func (r *Run) Glyph(c rune) (g uint16, kern, adv float64) {
	gi := r.f.glyph(c)
	if gi.g == 0 {
		r.prev = 0
		w := Fallback(c) * r.size
		if w == 0 {
			return 0, 0, 0
		}
		return 0, 0, w + r.LetterSpacing
	}
	if r.prev != 0 && len(r.f.kern.subs) > 0 {
		kern = float64(r.f.kern.kern(r.prev, gi.g)) * r.scale
	}
	r.prev = gi.g
	adv = float64(gi.adv)*r.scale + r.LetterSpacing
	if c == ' ' || c == 0xa0 {
		adv += r.WordSpacing
	}
	return gi.g, kern, adv
}
