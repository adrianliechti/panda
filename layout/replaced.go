package layout

import (
	"math"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// Replaced elements (CSS 2.1 §10.3.2, §10.6.2) and form controls, sized
// like Chrome's defaults: text fields by their size attribute and the
// font's average character width, textareas by cols and rows, checkboxes
// 13x13 and so on.

// natural returns the natural content size of a replaced element; hasW
// and hasH say which dimensions it has, ratio its aspect ratio (0: none).
func (lc *lctx) natural(b *Box, cbW float64) (w, h float64, hasW, hasH bool, ratio float64) {
	st := b.Style
	n := b.Node
	if st.HasNatural {
		w, h = st.NaturalW, st.NaturalH
		if h > 0 {
			ratio = w / h
		}
		return w, h, true, true, ratio
	}
	attrPx := func(k string) (float64, bool) {
		v := strings.TrimSpace(attr(n, k))
		v = strings.TrimSuffix(v, "px")
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0 {
			return 0, false
		}
		return f, true
	}
	if n == nil {
		return 300, 150, true, true, 2
	}
	if n.Namespace == "svg" {
		var vbRatio float64
		if vb := strings.Fields(strings.ReplaceAll(attr(n, "viewBox"), ",", " ")); len(vb) == 4 {
			vw, _ := strconv.ParseFloat(vb[2], 64)
			vh, _ := strconv.ParseFloat(vb[3], 64)
			if vw > 0 && vh > 0 {
				vbRatio = vw / vh
			}
		}
		aw, okW := attrPx("width")
		ah, okH := attrPx("height")
		switch {
		case okW && okH:
			return aw, ah, true, true, ratioOf(aw, ah)
		case okW:
			if vbRatio > 0 {
				return aw, aw / vbRatio, true, true, vbRatio
			}
			return aw, 150, true, false, 0
		case okH:
			if vbRatio > 0 {
				return ah * vbRatio, ah, true, true, vbRatio
			}
			return 300, ah, false, true, 0
		case vbRatio > 0:
			return 0, 0, false, false, vbRatio
		}
		return 300, 150, false, false, 0
	}
	switch n.Data {
	case "img":
		aw, okW := attrPx("width")
		ah, okH := attrPx("height")
		if okW && okH {
			return aw, ah, true, true, ratioOf(aw, ah)
		}
		if alt := attr(n, "alt"); alt != "" {
			m := lc.metrics(st)
			return lc.measureText(alt, st) + 16, m.lh, true, true, 0
		}
		if okW {
			return aw, 0, true, false, 0
		}
		if okH {
			return 0, ah, false, true, 0
		}
		return 0, 0, true, true, 0
	case "canvas":
		aw, okW := attrPx("width")
		ah, okH := attrPx("height")
		if !okW {
			aw = 300
		}
		if !okH {
			ah = 150
		}
		return aw, ah, true, true, ratioOf(aw, ah)
	case "video":
		return 300, 150, true, true, 2
	case "audio":
		return 300, 54, true, true, 0
	case "iframe", "embed", "object", "frame":
		return 300, 150, true, true, 0
	case "meter":
		return 80, 16, true, true, 0
	case "progress":
		return 160, 16, true, true, 0
	case "textarea":
		m := lc.metrics(st)
		avg, _ := lc.charWidths(st)
		avg = math.Round(avg)
		cols := intAttr(n, "cols", 20)
		rows := intAttr(n, "rows", 2)
		return float64(cols)*avg + 16, float64(rows) * m.lh, true, true, 0
	case "select":
		m := lc.metrics(st)
		wmax := 0.0
		walkOptions(n, func(o *html.Node) {
			wmax = math.Max(wmax, lc.measureText(collapseSpace(textContent(o)), st))
		})
		size := intAttr(n, "size", 0)
		if hasAttr(n, "multiple") && size == 0 {
			size = 4
		}
		if size > 1 {
			// Chrome's list box options: line-height normal, at least
			// 1.2em (in 1/64 px), and 1px of padding below
			row := math.Max(m.f.Metrics(m.size).LineHeight, math.Floor(1.2*m.size*64)/64) + 1
			return wmax + 4, float64(size) * row, true, true, 0
		}
		if !st.MenuList {
			// appearance: none: the text on a line box, no arrow
			return math.Ceil(wmax), m.lh, true, true, 0
		}
		// Chrome's menu list (Mac): 16px beside the text for the arrow
		// and padding, and a line of the font's ascent and descent with
		// 1px above and below
		return math.Ceil(wmax) + 16, m.asc + m.desc + 2, true, true, 0
	case "input":
		return lc.inputSize(b)
	}
	return 300, 150, true, true, 0
}

func ratioOf(w, h float64) float64 {
	if w > 0 && h > 0 {
		return w / h
	}
	return 0
}

func intAttr(n *html.Node, k string, def int) int {
	v, err := strconv.Atoi(strings.TrimSpace(attr(n, k)))
	if err != nil || v <= 0 {
		return def
	}
	return v
}

func walkOptions(n *html.Node, f func(*html.Node)) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		if c.Data == "option" {
			f(c)
		} else if c.Data == "optgroup" {
			walkOptions(c, f)
		}
	}
}

func textContent(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.TextNode {
				sb.WriteString(c.Data)
			} else {
				walk(c)
			}
		}
	}
	walk(n)
	return sb.String()
}

func collapseSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

// charWidths returns the average and maximum character widths text
// fields size by, as Blink takes them from the font: its OS/2 average
// character width (the width of "0" when it has none) and its bounding
// box width.
func (lc *lctx) charWidths(st *Style) (avg, max float64) {
	m := lc.metrics(st)
	fm := m.f.Metrics(m.size)
	avg = fm.AvgCharWidth
	if avg <= 0 {
		avg = m.f.Advance('0', m.size)
	}
	return avg, fm.MaxCharWidth
}

func (lc *lctx) inputSize(b *Box) (w, h float64, hasW, hasH bool, ratio float64) {
	n, st := b.Node, b.Style
	m := lc.metrics(st)
	typ := strings.ToLower(strings.TrimSpace(attr(n, "type")))
	switch typ {
	case "checkbox", "radio":
		return 13, 13, true, true, 1
	case "range":
		return 129, 16, true, true, 0
	case "color":
		return 44, 23, true, true, 0
	case "image":
		return 0, 0, true, true, 0
	case "file":
		// Chrome: room for 34 digits, or the button and its label
		bw := lc.measureText("Choose File", st) + 16
		w := math.Max(34*m.f.Advance('0', m.size), bw+4+lc.measureText("No file chosen", st))
		return math.Ceil(w), m.lh + 6, true, true, 0
	case "submit", "reset", "button":
		label := st.ControlText
		if label == "" && !hasAttr(n, "value") {
			switch typ {
			case "submit":
				label = "Submit"
			case "reset":
				label = "Reset"
			}
		}
		return lc.measureText(label, st), m.lh, true, true, 0
	}
	if f, fields := DateFieldFormat(typ); f != "" {
		// Chrome's date and time fields: the fields (1px padding each
		// side), then the picker indicator
		return math.Ceil((lc.measureText(f, st)+2*float64(fields)+2.188*m.size+4.82)*64) / 64, math.Max(m.lh, 1.3*m.size), true, true, 0
	}
	avg, maxc := lc.charWidths(st)
	avg, maxc = math.Round(avg), math.Round(maxc)
	size := intAttr(n, "size", 20)
	cw := math.Ceil(avg*float64(size)*64)/64 + (maxc - avg)
	if maxc <= 0 {
		cw = avg * float64(size)
	}
	return cw, m.lh, true, true, 0
}

// DateFieldFormat returns the placeholder Chrome shows in an empty date or
// time input of type typ (en-US) and its number of fields; "" for other
// types.
func DateFieldFormat(typ string) (string, int) {
	switch typ {
	case "date":
		return "mm/dd/yyyy", 3
	case "datetime-local":
		return "mm/dd/yyyy, --:-- --", 6
	case "month":
		return "--------- ----", 2
	case "week":
		return "Week --, ----", 2
	case "time":
		return "--:-- --", 3
	}
	return "", 0
}

// controlBaseline reports whether a replaced element aligns by its text
// (text fields, selects, buttons) rather than its bottom edge.
func controlBaseline(b *Box) bool {
	n := b.Node
	if n == nil || n.Namespace != "" {
		return false
	}
	switch n.Data {
	case "select":
		return true
	case "input":
		switch strings.ToLower(attr(n, "type")) {
		case "checkbox", "radio", "range", "image", "color":
			return false
		}
		return true
	}
	return false
}

func (lc *lctx) replacedIntrinsicW(b *Box) float64 {
	nw, _, hasW, _, ratio := lc.natural(b, -1)
	if ratio <= 0 && b.Style.AspectRatio > 0 {
		ratio = b.Style.AspectRatio
	}
	// a definite height and a ratio give the width (CSS 2.1 §10.3.2)
	if h, ok := lc.replacedDefiniteH(b); ok && ratio > 0 {
		return h * ratio
	}
	if hasW {
		return nw
	}
	if ratio > 0 {
		return 0
	}
	return 300
}

// replacedDefiniteH returns the content height of a replaced box when it
// is definite before layout: a length, or a percentage of a parent with a
// fixed height (an <img style="height:100%"> in a 28px link), clamped by
// min- and max-height.
func (lc *lctx) replacedDefiniteH(b *Box) (float64, bool) {
	st := b.Style
	bpV := func(s *Style) float64 {
		return s.Border[Top] + s.Border[Bottom] + s.Padding[Top].Or(0, 0) + s.Padding[Bottom].Or(0, 0)
	}
	cbH := -1.0
	if p := b.Parent; p != nil && p.Style != nil && st.Height.HasPct() {
		if ph, ok := p.Style.Height.Resolve(-1); ok {
			if p.Style.BoxSizing == BorderBox {
				ph -= bpV(p.Style)
			}
			cbH = math.Max(0, ph)
		}
	}
	h, ok := st.Height.Resolve(cbH)
	if !ok {
		return 0, false
	}
	if st.BoxSizing == BorderBox {
		h -= bpV(st)
	}
	toContent := func(v float64) float64 {
		if st.BoxSizing == BorderBox {
			return v - bpV(st)
		}
		return v
	}
	if v, ok := st.MaxHeight.Resolve(cbH); ok {
		h = math.Min(h, toContent(v))
	}
	if v, ok := st.MinHeight.Resolve(cbH); ok {
		h = math.Max(h, toContent(v))
	}
	return math.Max(0, h), true
}

func (lc *lctx) layoutReplaced(b *Box, c cons) {
	st := b.Style
	nw, nh, hasW, hasH, ratio := lc.natural(b, c.cbW)
	if st.AspectRatio > 0 {
		ratio = st.AspectRatio
	}
	var cw, ch float64
	w, wok := b.specW(c.cbW)
	h, hok := b.specH(c.cbH)
	if c.w >= 0 {
		w, wok = c.w, true
	}
	if c.h >= 0 {
		h, hok = c.h, true
	}
	if wok {
		cw = w - b.bpH()
	}
	if hok {
		ch = h - b.bpV()
	}
	switch {
	case wok && hok:
	case wok:
		switch {
		case ratio > 0:
			ch = cw / ratio
		case hasH:
			ch = nh
		default:
			ch = 150
		}
	case hok:
		switch {
		case ratio > 0:
			cw = ch * ratio
		case hasW:
			cw = nw
		default:
			cw = 300
		}
	default:
		switch {
		case hasW && hasH:
			cw, ch = nw, nh
		case hasW && ratio > 0:
			cw, ch = nw, nw/ratio
		case hasH && ratio > 0:
			cw, ch = nh*ratio, nh
		case ratio > 0:
			avail := c.cbW
			if c.shrink && c.availW > 0 {
				avail = c.availW
			}
			if avail < 0 {
				avail = 300
			}
			cw = math.Max(0, avail-b.mH()-b.bpH())
			ch = cw / ratio
		default:
			cw, ch = nw, nh
			if !hasW {
				cw = 300
			}
			if !hasH {
				ch = 150
			}
		}
	}
	bw := b.clampW(math.Max(0, cw)+b.bpH(), c.cbW)
	bh := b.clampH(math.Max(0, ch)+b.bpV(), c.cbH)
	// an auto size follows the other one's used (clamped) size
	if !hok && ratio > 0 && bw != cw+b.bpH() && st.MaxHeight.Kind == LengthNone && st.MinHeight.Kind != LengthFixed {
		bh = b.clampH((bw-b.bpH())/ratio+b.bpV(), c.cbH)
	} else if !wok && hok && ratio > 0 && bh != ch+b.bpV() && st.MaxWidth.Kind == LengthNone && st.MinWidth.Kind != LengthFixed {
		bw = b.clampW((bh-b.bpV())*ratio+b.bpH(), c.cbW)
	}
	b.W, b.H = bw, bh
	if !b.inlineLevel && c.w < 0 && c.cbW >= 0 && !c.shrink {
		ml, mr := st.Margin[Left].IsAuto(), st.Margin[Right].IsAuto()
		free := c.cbW - b.W - b.mH()
		switch {
		case ml && mr && free > 0:
			b.Margin[Left] += free / 2
			b.Margin[Right] += free / 2
		case ml:
			b.Margin[Left] += free
		case !mr:
			webkitShift(b, free)
		}
	}
	b.hasBaseline = false
	if controlBaseline(b) {
		m := lc.metrics(st)
		inner := b.H - b.bpV()
		a, _ := m.leading()
		top := b.Border[Top] + b.Padding[Top] + math.Max(0, (inner-m.lh)/2)
		b.baseline, b.hasBaseline = top+a, true
		b.firstBL, b.hasFirstBL = b.baseline, true
	} else if n := b.Node; n != nil && n.Namespace == "" && n.Data == "input" && strings.EqualFold(strings.TrimSpace(attr(n, "type")), "color") {
		// Chrome: the bottom of the color swatch, 4px above the content
		// box's end
		b.baseline, b.hasBaseline = b.H-b.Border[Bottom]-b.Padding[Bottom]-4, true
		b.firstBL, b.hasFirstBL = b.baseline, true
	}
}
