package browser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/layout/font"
)

// Web fonts (css-fonts-4): the @font-face rules of a document's style
// sheets declare faces by family. A font-family list that names such a
// family resolves to a composite font (font.NewComposite): the faces the
// font matching algorithm picks for the element's weight, style and
// stretch (§5.2), one segment per unicode-range, then the embedded font
// the list maps to. A variable face is instanced at the element's weight
// and width; a face without the weight or slant asked for is emboldened
// or slanted when painted.
//
// Layout asks for a face the first time it sets a character of its
// ranges. With Options.LoadFonts the page fetches it then, as Chrome does,
// and the document's load event waits for it. Otherwise faces are fetched
// when something paints the page (screenshots, the compositor and the
// renderer), like images. A face that loads changes the fonts: the
// document's layout styles are made anew and it is laid out again.
//
// As in Chrome, @font-face rules in shadow roots are ignored. local()
// sources match no font (scout has no system fonts), and the face goes on
// to its next source.

type fontsState struct {
	read       bool // the rules were read, at the cascade's cssVersion
	cssVersion int
	rules      []fontRuleKey              // the rules the faces were read from
	families   map[string][]*webFace      // by ASCII-lowercased family name
	comps      map[fontCompKey]*font.Font // composites by what they resolve
	loads      map[string]*fontLoad       // by URL, kept across rule changes

	// mu guards the faces' state: layout and painting goroutines ask for
	// faces (want)
	mu     sync.Mutex
	wanted []*webFace
	posted bool // a task starting the wanted faces is queued
}

type fontRuleKey struct {
	r   *cssRule
	ver int
}

type fontCompKey struct {
	families string
	weight   int
	style    string
	stretch  float64
	synth    string
}

const (
	faceUnloaded = iota
	faceWanted   // asked for, not started
	faceLoading
	faceLoaded
	faceFailed
)

const (
	styleNormal = iota
	styleItalic
	styleOblique
)

// webFace is a face an @font-face rule declares.
type webFace struct {
	family     string
	srcs       []fontSrc
	weight     [2]float64
	weightAuto bool // no font-weight: a variable face's own range
	style      int
	stretch    [2]float64 // percent
	ranges     []font.Range
	referrer   string

	state int // under fontsState.mu
	src   int // the source tried
	font  *font.Font
	load  *fontLoad
}

type fontSrc struct {
	url   *url.URL // nil: local()
	local string
}

// fontLoad is the download of a font file, shared by the faces whose
// source it is.
type fontLoad struct {
	url  *url.URL
	done chan struct{} // closed when font or err is set
	font *font.Font
	err  error
}

func (l *fontLoad) finished() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

func (c *Context) fontsState() *fontsState {
	if c.webFonts == nil {
		c.webFonts = &fontsState{loads: map[string]*fontLoad{}}
	}
	return c.webFonts
}

// fontsRefresh reads the document's @font-face rules again when they
// changed, before a layout.
func (c *Context) fontsRefresh(st *cssState) {
	if c.doc == nil {
		return
	}
	fs := c.fontsState()
	if fs.read && fs.cssVersion == st.version {
		return
	}
	fs.read, fs.cssVersion = true, st.version
	sc := c.cssScopeFor(c.doc)
	if sc == nil || len(sc.fontFaces) == 0 && len(fs.rules) == 0 {
		return
	}
	same := len(sc.fontFaces) == len(fs.rules)
	for i := 0; same && i < len(sc.fontFaces); i++ {
		r := sc.fontFaces[i]
		same = fs.rules[i].r == r && r.decls != nil && fs.rules[i].ver == r.decls.version
	}
	if same {
		return
	}
	fs.rules = fs.rules[:0]
	fs.families = map[string][]*webFace{}
	for _, r := range sc.fontFaces {
		if r.decls == nil {
			continue
		}
		fs.rules = append(fs.rules, fontRuleKey{r, r.decls.version})
		if f := c.parseFontFace(r); f != nil {
			k := fontKey(f.family)
			fs.families[k] = append(fs.families[k], f)
		}
	}
	fs.mu.Lock()
	for _, faces := range fs.families {
		for _, f := range faces {
			c.fontResume(f)
		}
	}
	fs.mu.Unlock()
	c.fontsChanged()
}

// fontResume gives a new face the state of its sources' downloads: a
// font another face of the same source loaded is loaded.
func (c *Context) fontResume(f *webFace) {
	fs := c.webFonts
	for ; f.src < len(f.srcs); f.src++ {
		s := f.srcs[f.src]
		if s.url == nil || !c.fontFetchable(s.url) {
			continue
		}
		l := fs.loads[s.url.String()]
		switch {
		case l == nil:
			return
		case !l.finished():
			f.state, f.load = faceLoading, l
			return
		case l.font != nil:
			f.state, f.font = faceLoaded, l.font
			return
		}
	}
	f.state = faceFailed
}

// fontsChanged notes that the faces or their fonts changed: the layout
// styles are made anew, the layout computed anew.
func (c *Context) fontsChanged() {
	if fs := c.webFonts; fs != nil {
		fs.comps = nil
	}
	ly := c.lyState()
	ly.styles = map[*html.Node]lyEntry{}
	ly.pseudo = map[cssStyleKey]lyEntry{}
	c.layoutChanged()
}

// fontKey is a family name as families match: ASCII case-insensitively.
func fontKey(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return strings.Map(func(r rune) rune {
				if r >= 'A' && r <= 'Z' {
					return r + 'a' - 'A'
				}
				return r
			}, s)
		}
	}
	return s
}

func descriptor(r *cssRule, name string) string {
	for _, d := range r.decls.decls {
		if strings.EqualFold(d.name, name) {
			return strings.TrimSpace(d.value)
		}
	}
	return ""
}

// parseFontFace reads an @font-face rule, nil when it declares no face
// (no family or no source).
func (c *Context) parseFontFace(r *cssRule) *webFace {
	f := &webFace{weight: [2]float64{400, 400}, stretch: [2]float64{100, 100}}
	if f.family = fontFamilyName(descriptor(r, "font-family")); f.family == "" {
		return nil
	}
	var base *url.URL
	if r.sheet != nil {
		base = r.sheet.baseURL()
		if r.sheet.hasHref {
			f.referrer = r.sheet.href
		}
	}
	if base == nil {
		base = c.baseURL()
	}
	if f.referrer == "" && c.url != nil {
		f.referrer = c.url.String()
	}
	f.srcs = parseFontSrc(descriptor(r, "src"), base)
	if len(f.srcs) == 0 {
		return nil
	}
	if v := descriptor(r, "font-weight"); v == "" || strings.EqualFold(v, "auto") {
		f.weightAuto = true
	} else if w, ok := parseFontRange(v, fontWeightValue); ok {
		f.weight = w
	} else {
		return nil
	}
	switch fields := strings.Fields(strings.ToLower(descriptor(r, "font-style"))); {
	case len(fields) == 0, fields[0] == "normal", fields[0] == "auto":
	case fields[0] == "italic":
		f.style = styleItalic
	case fields[0] == "oblique":
		f.style = styleOblique
	default:
		return nil
	}
	if v := descriptor(r, "font-stretch"); v != "" && !strings.EqualFold(v, "auto") {
		s, ok := parseFontRange(v, fontStretchValue)
		if !ok {
			return nil
		}
		f.stretch = s
	}
	if v := descriptor(r, "unicode-range"); v != "" {
		f.ranges = parseUnicodeRange(v)
		if len(f.ranges) == 0 {
			return nil
		}
	}
	return f
}

// fontFamilyName reads the family name of a font-family descriptor: a
// string, or identifiers joined by single spaces.
func fontFamilyName(v string) string {
	vals := cssTrimWS(cssParseComponents(v))
	if len(vals) == 1 && vals[0].isToken(tkString) {
		return vals[0].tok.value
	}
	var parts []string
	for _, x := range vals {
		switch {
		case x.isWS():
		case x.isToken(tkIdent):
			parts = append(parts, x.tok.value)
		default:
			return ""
		}
	}
	if len(parts) == 1 {
		switch fontKey(parts[0]) {
		case "serif", "sans-serif", "monospace", "cursive", "fantasy", "system-ui", "math", "emoji", "fangsong",
			"ui-serif", "ui-sans-serif", "ui-monospace", "ui-rounded", "inherit", "initial", "unset", "default":
			return "" // generic families and CSS-wide keywords are no family names
		}
	}
	return strings.Join(parts, " ")
}

// fontFormats are the font formats scout reads, as format() names them.
var fontFormats = map[string]bool{
	"woff2": true, "woff": true, "truetype": true, "opentype": true, "collection": true,
	"woff2-variations": true, "woff-variations": true, "truetype-variations": true, "opentype-variations": true,
}

// parseFontSrc reads the sources of a src descriptor that scout can use,
// in order: url()s resolved against base, and local()s.
func parseFontSrc(v string, base *url.URL) []fontSrc {
	var out []fontSrc
	for _, item := range cssSplitCommas(cssParseComponents(v)) {
		item = cssTrimWS(item)
		if len(item) == 0 {
			continue
		}
		var s fontSrc
		ok := true
		switch x := item[0]; {
		case x.isToken(tkURL):
			s.url = resolveFontURL(x.tok.value, base)
			ok = s.url != nil
		case x.fn && strings.EqualFold(x.tok.value, "url"):
			args := cssTrimWS(x.children)
			ok = len(args) == 1 && args[0].isToken(tkString)
			if ok {
				s.url = resolveFontURL(args[0].tok.value, base)
				ok = s.url != nil
			}
		case x.fn && strings.EqualFold(x.tok.value, "local"):
			s.local = fontFamilyName(cssSerializeValues(x.children))
			out = append(out, s)
			continue
		default:
			ok = false
		}
		for _, x := range item[1:] {
			if !ok {
				break
			}
			switch {
			case x.isWS():
			case x.fn && strings.EqualFold(x.tok.value, "format"):
				// format("woff2") or format(woff2): scout reads one of them
				known := false
				for _, a := range cssSplitCommas(x.children) {
					if a = cssTrimWS(a); len(a) == 1 && (a[0].isToken(tkString) || a[0].isToken(tkIdent)) &&
						fontFormats[fontKey(a[0].tok.value)] {
						known = true
					}
				}
				ok = known
			case x.fn && strings.EqualFold(x.tok.value, "tech"):
				// tech(): every technology must be one scout has
				for _, a := range cssSplitCommas(x.children) {
					if a = cssTrimWS(a); len(a) != 1 || !a[0].isToken(tkIdent) {
						ok = false
						continue
					}
					switch fontKey(a[0].tok.value) {
					case "variations", "features-opentype":
					default:
						ok = false
					}
				}
			default:
				ok = false
			}
		}
		if ok {
			out = append(out, s)
		}
	}
	return out
}

func resolveFontURL(ref string, base *url.URL) *url.URL {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	u, err := url.Parse(ref)
	if err != nil {
		return nil
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	return u
}

func fontWeightValue(v string) (float64, bool) {
	switch fontKey(v) {
	case "normal":
		return 400, true
	case "bold":
		return 700, true
	}
	w, err := strconv.ParseFloat(v, 64)
	return w, err == nil && w >= 1 && w <= 1000
}

var stretchKeywords = map[string]float64{
	"ultra-condensed": 50, "extra-condensed": 62.5, "condensed": 75, "semi-condensed": 87.5, "normal": 100,
	"semi-expanded": 112.5, "expanded": 125, "extra-expanded": 150, "ultra-expanded": 200,
}

func fontStretchValue(v string) (float64, bool) {
	if s, ok := stretchKeywords[fontKey(v)]; ok {
		return s, true
	}
	if p, ok := strings.CutSuffix(v, "%"); ok {
		s, err := strconv.ParseFloat(p, 64)
		return s, err == nil && s >= 0
	}
	return 0, false
}

// parseFontRange reads a descriptor of one value or two (a range).
func parseFontRange(v string, value func(string) (float64, bool)) ([2]float64, bool) {
	fields := strings.Fields(v)
	if len(fields) == 0 || len(fields) > 2 {
		return [2]float64{}, false
	}
	a, ok := value(fields[0])
	if !ok {
		return [2]float64{}, false
	}
	b := a
	if len(fields) == 2 {
		if b, ok = value(fields[1]); !ok {
			return [2]float64{}, false
		}
	}
	return [2]float64{min(a, b), max(a, b)}, true
}

// parseUnicodeRange reads a unicode-range descriptor: U+26, U+0-7F,
// U+4?? (css-fonts-4 §4.5). An invalid range drops the descriptor.
func parseUnicodeRange(v string) []font.Range {
	var out []font.Range
	for _, item := range strings.Split(v, ",") {
		item = strings.ReplaceAll(strings.TrimSpace(item), " ", "")
		if len(item) < 3 || item[0] != 'U' && item[0] != 'u' || item[1] != '+' {
			return nil
		}
		item = item[2:]
		lo, hi, isRange := strings.Cut(item, "-")
		var r font.Range
		if strings.Contains(lo, "?") {
			if isRange || len(lo) > 6 {
				return nil
			}
			a, errA := strconv.ParseUint(strings.ReplaceAll(lo, "?", "0"), 16, 32)
			b, errB := strconv.ParseUint(strings.ReplaceAll(lo, "?", "F"), 16, 32)
			if errA != nil || errB != nil || strings.Contains(strings.TrimRight(lo, "?"), "?") {
				return nil
			}
			r = font.Range{Lo: rune(a), Hi: rune(b)}
		} else {
			a, err := strconv.ParseUint(lo, 16, 32)
			if err != nil || len(lo) > 6 {
				return nil
			}
			r = font.Range{Lo: rune(a), Hi: rune(a)}
			if isRange {
				b, err := strconv.ParseUint(hi, 16, 32)
				if err != nil || len(hi) > 6 {
					return nil
				}
				r.Hi = rune(b)
			}
		}
		if r.Hi > 0x10ffff {
			r.Hi = 0x10ffff
		}
		if r.Lo > r.Hi {
			continue // an empty range
		}
		out = append(out, r)
	}
	return out
}

// fontRequest is the request of a font file: a CORS request without
// cookies to other origins (credentials mode same-origin).
func (c *Context) fontRequest(u *url.URL, referrer string) resourceRequest {
	r := resourceRequest{url: u, typ: "Font", loaderID: c.loaderID, referrer: referrer, dest: "font", mode: "cors",
		initiator: c.siteURL(), headers: http.Header{"Accept": {"*/*"}}, client: c}
	if o := c.origin(); o != urlOrigin(u) && u.Scheme != "data" {
		r.headers.Set("Origin", o)
		r.noCookie = true
	}
	return r
}

func (c *Context) fontFetchable(u *url.URL) bool {
	switch u.Scheme {
	case "http", "https", "data", "blob":
		return true
	case "file":
		return c.page != nil && c.page.b.opts.AllowFileURLs
	}
	return false
}

// fontAllowed reports whether a response passes the CORS check of a font
// request: one from another origin must allow the document's.
func fontAllowed(c *Context, res *resourceResponse) bool {
	u := res.url
	if u == nil || u.Scheme != "http" && u.Scheme != "https" {
		return true
	}
	o := c.origin()
	if urlOrigin(u) == o {
		return true
	}
	a := strings.TrimSpace(res.headers.Get("Access-Control-Allow-Origin"))
	return a == "*" || a == o
}

// fontCacheKey keys a font file in the browser's cache (a data: URL by
// its hash).
func fontCacheKey(u *url.URL) string {
	s := u.String()
	if len(s) > 512 {
		h := sha256.Sum256([]byte(s))
		return "sha256:" + hex.EncodeToString(h[:])
	}
	return s
}

// maxCachedFonts bounds the fonts a browser keeps between documents.
const maxCachedFonts = 64

// fontCache keeps the fonts the browser's pages loaded, by URL.
type fontCache struct {
	mu    sync.Mutex
	m     map[string]*font.Font
	order []string
}

func (fc *fontCache) get(k string) *font.Font {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.m[k]
}

func (fc *fontCache) put(k string, f *font.Font) {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	if fc.m == nil {
		fc.m = map[string]*font.Font{}
	}
	if _, ok := fc.m[k]; ok {
		return
	}
	if len(fc.order) >= maxCachedFonts {
		delete(fc.m, fc.order[0])
		fc.order = fc.order[1:]
	}
	fc.m[k] = f
	fc.order = append(fc.order, k)
}

// maxFontFile bounds the size of a font file.
const maxFontFile = 32 << 20

// fontFetch starts downloading and decoding a font file.
func (c *Context) fontFetch(u *url.URL, referrer string, eager bool) *fontLoad {
	l := &fontLoad{url: u, done: make(chan struct{})}
	p := c.page
	key := fontCacheKey(u)
	if p == nil {
		l.err = errors.New("font: no page")
		close(l.done)
		return l
	}
	if f := p.b.fonts.get(key); f != nil {
		l.font = f
		close(l.done)
		return l
	}
	req := c.fontRequest(u, referrer)
	delayed := eager && c.delayLoad()
	if eager {
		p.requestStarted()
	}
	timeout := p.resourceTimeout()
	go func() {
		defer close(l.done)
		defer p.post(func() {
			if eager {
				p.requestFinished()
			}
			if delayed {
				defer c.undelayLoad()
			}
			if !c.disposed {
				c.fontLoaded(l)
			}
		})
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		go func() {
			select {
			case <-p.closed:
				cancel()
			case <-ctx.Done():
			}
		}()
		res, err := p.doRequest(ctx, req)
		switch {
		case err != nil:
			l.err = err
		case res.status == 0 || res.status >= 400:
			l.err = errors.New("font: HTTP " + strconv.Itoa(res.status))
		case !fontAllowed(c, res):
			l.err = errors.New("font: blocked by CORS")
		case len(res.body) > maxFontFile:
			l.err = errors.New("font: file too large")
		default:
			l.font, l.err = font.Parse(res.body)
			if l.font != nil {
				p.b.fonts.put(key, l.font)
			}
		}
		if p.b.log != nil && l.err != nil {
			p.b.log.Debug("font", "url", u.String(), "err", l.err)
		}
	}()
	return l
}

// want returns the function a composite calls to ask for face f: it
// queues the face, and with Options.LoadFonts a task that starts it.
func (c *Context) fontWant(f *webFace) func() {
	fs, p := c.webFonts, c.page
	eager := p != nil && p.b.opts.LoadFonts
	return func() {
		fs.mu.Lock()
		if f.state != faceUnloaded {
			fs.mu.Unlock()
			return
		}
		f.state = faceWanted
		fs.wanted = append(fs.wanted, f)
		post := eager && !fs.posted
		if post {
			fs.posted = true
		}
		fs.mu.Unlock()
		if post {
			p.post(func() {
				if !c.disposed {
					c.fontsStart(true)
				}
			})
		}
	}
}

// fontsAfterLayout starts loading the faces a layout asked for, with
// LoadFonts: before the load event, which waits for them.
func (c *Context) fontsAfterLayout() {
	fs := c.webFonts
	if fs == nil || c.page == nil || !c.page.b.opts.LoadFonts {
		return
	}
	fs.mu.Lock()
	n := len(fs.wanted)
	fs.mu.Unlock()
	if n > 0 {
		c.fontsStart(true)
	}
}

// fontsStart starts loading the faces layout or painting asked for, and
// returns the downloads in progress.
func (c *Context) fontsStart(eager bool) []*fontLoad {
	fs := c.webFonts
	if fs == nil {
		return nil
	}
	fs.mu.Lock()
	wanted := fs.wanted
	fs.wanted, fs.posted = nil, false
	changed := false
	for _, f := range wanted {
		if f.state == faceWanted && c.fontStart(f, eager) {
			changed = true
		}
	}
	var out []*fontLoad
	for _, faces := range fs.families {
		for _, f := range faces {
			if f.state == faceLoading && f.load != nil && !slices.Contains(out, f.load) {
				out = append(out, f.load)
			}
		}
	}
	fs.mu.Unlock()
	if changed {
		c.fontsChanged()
	}
	return out
}

// fontStart loads face f from its next source that scout can use,
// reporting whether it settled (loaded or failed) at once. fs.mu is
// held.
func (c *Context) fontStart(f *webFace, eager bool) bool {
	fs := c.webFonts
	for ; f.src < len(f.srcs); f.src++ {
		s := f.srcs[f.src]
		if s.url == nil || !c.fontFetchable(s.url) {
			continue
		}
		k := s.url.String()
		l := fs.loads[k]
		if l == nil {
			l = c.fontFetch(s.url, f.referrer, eager)
			fs.loads[k] = l
		}
		if !l.finished() {
			f.state, f.load = faceLoading, l
			return false
		}
		if l.font != nil {
			f.state, f.font, f.load = faceLoaded, l.font, nil
			return true
		}
	}
	f.state, f.load = faceFailed, nil
	return true
}

// fontLoaded completes the faces a download was for: loaded, or on to
// their next source.
func (c *Context) fontLoaded(l *fontLoad) {
	fs := c.webFonts
	if fs == nil {
		return
	}
	changed := false
	fs.mu.Lock()
	for _, faces := range fs.families {
		for _, f := range faces {
			if f.state != faceLoading || f.load != l {
				continue
			}
			changed = true
			if l.font != nil {
				f.state, f.font, f.load = faceLoaded, l.font, nil
				continue
			}
			f.src++
			c.fontStart(f, c.page != nil && c.page.b.opts.LoadFonts)
		}
	}
	fs.mu.Unlock()
	if changed {
		c.fontsChanged()
	}
}

// fontsSettle applies the downloads that finished (their completion
// tasks may still be queued), and reports whether others are in
// progress.
func (c *Context) fontsSettle(loads []*fontLoad) {
	for _, l := range loads {
		if l.finished() {
			c.fontLoaded(l)
		}
	}
}

// webFont returns the composite font of a font-family list that names a
// web font family, nil when none applies. style and stretch are computed
// font-style and font-stretch values, synthesis font-synthesis.
func (c *Context) webFont(families []string, weight int, style, stretch, synthesis string) *font.Font {
	fs := c.webFonts
	if fs == nil || len(fs.families) == 0 || len(families) == 0 {
		return nil
	}
	named := false
	for _, name := range families {
		if _, ok := fs.families[fontKey(name)]; ok {
			named = true
			break
		}
	}
	if !named {
		return nil
	}
	k := fontCompKey{strings.Join(families, "\x00"), weight, style, 0, synthesis}
	k.stretch, _ = fontStretchValue(strings.TrimSpace(stretch))
	if k.stretch == 0 {
		k.stretch = 100
	}
	if f, ok := fs.comps[k]; ok {
		return f
	}
	wantStyle := styleNormal
	switch st := strings.ToLower(strings.TrimSpace(style)); {
	case st == "italic":
		wantStyle = styleItalic
	case strings.HasPrefix(st, "oblique"):
		wantStyle = styleOblique
	}
	synthBold, synthStyle := true, true
	if s := strings.ToLower(synthesis); s != "" {
		synthBold, synthStyle = strings.Contains(s, "weight"), strings.Contains(s, "style")
	}
	var segs []font.Segment
	seen := map[string]bool{}
	fs.mu.Lock()
	for _, name := range families {
		key := fontKey(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		faces, ok := fs.families[key]
		if !ok {
			if font.Known(name) {
				break // the embedded fallback stands for it
			}
			continue
		}
		matched := matchFaces(faces, float64(weight), wantStyle, k.stretch)
		// the last rule defined is the first checked (§4.5)
		for i := len(matched) - 1; i >= 0; i-- {
			f := matched[i]
			if f.state == faceFailed {
				continue
			}
			s := font.Segment{Ranges: f.ranges}
			if f.state == faceLoaded {
				s.Font = c.fontInstance(f, float64(weight), k.stretch)
			} else {
				s.Load = c.fontWant(f)
			}
			s.Bold = synthBold && weight >= 600 && !fontReaches(f, 600)
			s.Oblique = synthStyle && wantStyle != styleNormal && f.style == styleNormal
			segs = append(segs, s)
		}
	}
	fs.mu.Unlock()
	var comp *font.Font
	if len(segs) > 0 {
		fb, obl := font.Lookup(families, weight, wantStyle != styleNormal)
		comp = font.NewComposite(segs, fb, obl)
	}
	if fs.comps == nil {
		fs.comps = map[fontCompKey]*font.Font{}
	}
	fs.comps[k] = comp
	return comp
}

// fontReaches reports whether face f sets text at weight w or bolder:
// its weight range, or its font's weight axis or weight when the rule
// left the weight to the font. fs.mu is held.
func fontReaches(f *webFace, w float64) bool {
	if f.weightAuto && f.font != nil {
		for _, a := range f.font.Axes() {
			if a.Tag == "wght" {
				return a.Max >= w
			}
		}
		return f.font.Bold()
	}
	return f.weight[1] >= w
}

// fontInstance returns the font of a loaded face for a weight and width:
// a variable font instanced at them, clamped to the face's ranges.
func (c *Context) fontInstance(f *webFace, weight, stretch float64) *font.Font {
	axes := f.font.Axes()
	if len(axes) == 0 {
		return f.font
	}
	coords := map[string]float64{}
	for _, a := range axes {
		switch a.Tag {
		case "wght":
			lo, hi := f.weight[0], f.weight[1]
			if f.weightAuto {
				lo, hi = a.Min, a.Max
			}
			coords["wght"] = min(max(weight, lo), hi)
		case "wdth":
			coords["wdth"] = min(max(stretch, f.stretch[0]), f.stretch[1])
		}
	}
	return f.font.Instance(coords)
}

// matchFaces returns the faces of a family the font matching algorithm
// picks for a weight, style and stretch (css-fonts-4 §5.2 step 4): those
// nearest in stretch, then style, then weight.
func matchFaces(faces []*webFace, weight float64, style int, stretch float64) []*webFace {
	faces = nearest(faces, func(f *webFace) float64 { return stretchDistance(f.stretch, stretch) })
	faces = nearest(faces, func(f *webFace) float64 { return styleDistance(f.style, style) })
	return nearest(faces, func(f *webFace) float64 { return weightDistance(f.weight, weight) })
}

func nearest(faces []*webFace, dist func(*webFace) float64) []*webFace {
	best := math.Inf(1)
	for _, f := range faces {
		best = min(best, dist(f))
	}
	var out []*webFace
	for _, f := range faces {
		if dist(f) == best {
			out = append(out, f)
		}
	}
	return out
}

// stretchDistance orders stretch ranges for a desired width: ranges that
// hold it, then narrower ones (wider for widths over 100%), nearest
// first, then the others.
func stretchDistance(r [2]float64, want float64) float64 {
	switch {
	case want >= r[0] && want <= r[1]:
		return 0
	case want <= 100 && r[1] < want, want > 100 && r[0] > want:
		return math.Min(math.Abs(want-r[1]), math.Abs(r[0]-want))
	}
	return 1e4 + math.Min(math.Abs(want-r[1]), math.Abs(r[0]-want))
}

// styleDistance orders styles: italic wants italic, then oblique, then
// normal; oblique wants oblique, italic, normal; normal wants normal,
// oblique, italic.
func styleDistance(have, want int) float64 {
	order := [3][3]int{
		styleNormal:  {styleNormal, styleOblique, styleItalic},
		styleItalic:  {styleItalic, styleOblique, styleNormal},
		styleOblique: {styleOblique, styleItalic, styleNormal},
	}
	return float64(slices.Index(order[want][:], have))
}

// weightDistance orders weight ranges for a desired weight: between 400
// and 500, heavier ones up to 500, then lighter ones, then heavier ones;
// below 400 lighter ones first; above 500 heavier ones first, nearest
// first.
func weightDistance(r [2]float64, want float64) float64 {
	if want >= r[0] && want <= r[1] {
		return 0
	}
	heavier, lighter := r[0]-want, want-r[1] // one of them is positive
	switch {
	case want >= 400 && want <= 500:
		if heavier > 0 && r[0] <= 500 {
			return heavier
		}
		if lighter > 0 {
			return 1e4 + lighter
		}
		return 2e4 + heavier
	case want < 400:
		if lighter > 0 {
			return lighter
		}
		return 1e4 + heavier
	}
	if heavier > 0 {
		return heavier
	}
	return 1e4 + lighter
}

// fontsPending starts loading the faces c's document and its frames
// asked for and returns the downloads in progress, for painting.
func (c *Context) fontsPending() []*fontLoad {
	var out []*fontLoad
	var walk func(c *Context, depth int)
	walk = func(c *Context, depth int) {
		for _, l := range c.fontsStart(false) {
			if !slices.Contains(out, l) {
				out = append(out, l)
			}
		}
		if depth+1 >= maxPaintedFrameDepth {
			return
		}
		for _, f := range c.childFrames() {
			if f.ctx != nil && !f.ctx.disposed && c.lyBox(f.element) != nil {
				walk(f.ctx, depth+1)
			}
		}
	}
	walk(c, 0)
	return out
}

// fontsSettleAll applies the finished downloads to c's document and its
// frames.
func (c *Context) fontsSettleAll(loads []*fontLoad) {
	var walk func(c *Context, depth int)
	walk = func(c *Context, depth int) {
		c.fontsSettle(loads)
		if depth+1 >= maxPaintedFrameDepth {
			return
		}
		for _, f := range c.childFrames() {
			if f.ctx != nil && !f.ctx.disposed {
				walk(f.ctx, depth+1)
			}
		}
	}
	walk(c, 0)
}

// waitFonts waits until the downloads finish or ctx is done.
func waitFonts(ctx context.Context, loads []*fontLoad) {
	for _, l := range loads {
		select {
		case <-l.done:
		case <-ctx.Done():
			return
		}
	}
}
