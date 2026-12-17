package layout

import (
	"strconv"
	"strings"

	"golang.org/x/net/html"
	hatom "golang.org/x/net/html/atom"
)

// Box tree construction (CSS 2.1 §9.2, css-display-3): boxes for elements,
// text runs and generated content; blockification of flex/grid items,
// floats and absolutely positioned boxes; anonymous block boxes around
// inline runs among blocks (splitting inlines that contain blocks);
// anonymous table parts.

type builder struct {
	t       *Tree
	s       Styler
	ft      FlatTree
	ps      PseudoStyler
	buf     []*html.Node
	counter map[*html.Node]int
}

func (bd *builder) children(n *html.Node) []*html.Node {
	if bd.ft != nil {
		return bd.ft.Children(n, nil)
	}
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, c)
	}
	return out
}

func (bd *builder) build(root *html.Node) *Box {
	st := bd.s.Style(root)
	if st == nil || st.Display == DisplayNone {
		return nil
	}
	if st.Display == DisplayContents {
		c := *st
		c.Display = DisplayBlock
		st = &c
	}
	b := bd.newBox(root, st, nil)
	if b == nil {
		return nil
	}
	b.inlineLevel = false
	b.bfcRoot = true
	bd.fill(b, root, st)
	return b
}

func isReplacedTag(n *html.Node) bool {
	if n.Namespace == "svg" {
		return n.Data == "svg"
	}
	if n.Namespace != "" {
		return false
	}
	switch n.DataAtom {
	case hatom.Img, hatom.Video, hatom.Canvas, hatom.Iframe, hatom.Embed, hatom.Input, hatom.Textarea, hatom.Select,
		hatom.Meter, hatom.Progress, hatom.Audio, hatom.Frame:
		return true
	case hatom.Object:
		return hasAttr(n, "data") || hasAttr(n, "width")
	}
	return false
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key && a.Namespace == "" {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key && a.Namespace == "" {
			return true
		}
	}
	return false
}

func isTag(n *html.Node, tag string) bool {
	return n != nil && n.Type == html.ElementNode && n.Namespace == "" && n.Data == tag
}

// newBox makes the box of element n; parent is the box it goes into.
func (bd *builder) newBox(n *html.Node, st *Style, parent *Box) *Box {
	if n.Namespace == "svg" && n.Data != "svg" {
		return nil // SVG content outside an <svg> renders nothing
	}
	b := &Box{Node: n, Style: st}
	disp := st.Display
	blockify := parent == nil || st.isOutOfFlow() || st.Float != FloatNone || parent.blockifiesItems()
	if blockify {
		disp = blockified(disp)
	}
	switch {
	case isReplacedTag(n) || st.ContentImage != "":
		b.kind = kReplaced
		b.inlineLevel = disp.IsInlineLevel()
		if disp.isTablePart() || disp == DisplayFlex || disp == DisplayGrid || disp == DisplayTable {
			b.inlineLevel = false
		}
	case isTag(n, "br"):
		b.kind = kBreak
		b.inlineLevel = true
		if parent.blockifiesItems() {
			b.kind = kBlock
			b.inlineLevel = false
		}
	default:
		switch disp {
		case DisplayInline:
			b.kind = kInline
			b.inlineLevel = true
			if isTag(n, "button") || n.Namespace == "" && (n.DataAtom == hatom.Input) {
				b.kind = kBlock // buttons are inline-blocks
			}
		case DisplayInlineBlock:
			b.kind, b.inlineLevel = kBlock, true
		case DisplayFlex:
			b.kind = kFlex
		case DisplayInlineFlex:
			b.kind, b.inlineLevel = kFlex, true
		case DisplayGrid:
			b.kind = kGrid
		case DisplayInlineGrid:
			b.kind, b.inlineLevel = kGrid, true
		case DisplayTable:
			b.kind = kTable
		case DisplayInlineTable:
			b.kind, b.inlineLevel = kTable, true
		case DisplayTableRowGroup, DisplayTableHeaderGroup, DisplayTableFooterGroup:
			b.kind = kRowGroup
		case DisplayTableRow:
			b.kind = kRow
		case DisplayTableCell:
			b.kind = kCell
		case DisplayTableColumn, DisplayTableColumnGroup:
			b.kind = kColumn
		default: // block, list-item, flow-root, table-caption
			b.kind = kBlock
		}
	}
	b.bfcRoot = b.kind != kBlock && b.kind != kInline || b.inlineLevel || st.Float != FloatNone ||
		st.isOutOfFlow() || st.Display == DisplayFlowRoot || st.clips() || st.Contain != 0 || disp == DisplayTableCaption ||
		b.kind == kCell || (parent != nil && (parent.kind == kFlex || parent.kind == kGrid)) ||
		b.kind == kBlock && isTag(n, "button") // a button lays out its content on its own
	if b.kind == kInline {
		b.bfcRoot = false
	}
	if _, ok := bd.t.boxes[n]; !ok {
		bd.t.boxes[n] = b
	}
	return b
}

// blockifiesItems reports whether b is a flex or grid container, whose
// children are blockified; a legacy -webkit-box keeps them as they are
// and wraps its inline-level ones (fixupItems).
func (b *Box) blockifiesItems() bool {
	return b != nil && (b.kind == kGrid || b.kind == kFlex && !b.Style.LegacyBox)
}

// blockified returns the block-level equivalent of a display (css-display-3
// §2.7).
func blockified(d Display) Display {
	switch d {
	case DisplayInline, DisplayInlineBlock:
		return DisplayBlock
	case DisplayInlineFlex:
		return DisplayFlex
	case DisplayInlineGrid:
		return DisplayGrid
	case DisplayInlineTable:
		return DisplayTable
	case DisplayTableRowGroup, DisplayTableHeaderGroup, DisplayTableFooterGroup, DisplayTableRow,
		DisplayTableCell, DisplayTableColumn, DisplayTableColumnGroup, DisplayTableCaption:
		return DisplayBlock
	}
	return d
}

// fill adds the boxes of n's children (and generated content) to b and
// fixes up the child list for b's formatting context.
func (bd *builder) fill(b *Box, n *html.Node, st *Style) {
	if b.kind == kReplaced || b.kind == kBreak {
		return
	}
	if st.Display == DisplayListItem && b.kind == kBlock {
		bd.marker(b, n, st)
	}
	bd.pseudo(b, n, "before")
	bd.addChildren(b, n, st)
	bd.pseudo(b, n, "after")
	bd.fixup(b)
}

func (bd *builder) addChildren(b *Box, n *html.Node, st *Style) {
	for _, c := range bd.children(n) {
		switch c.Type {
		case html.TextNode:
			if c.Data == "" {
				continue
			}
			t := &Box{Node: c, Style: st, kind: kText, inlineLevel: true}
			if _, ok := bd.t.boxes[c]; !ok {
				bd.t.boxes[c] = t
			}
			b.add(t)
		case html.ElementNode:
			cs := bd.s.Style(c)
			if cs == nil || cs.Display == DisplayNone {
				continue
			}
			if cs.Display == DisplayContents && !isReplacedTag(c) {
				bd.pseudo(b, c, "before")
				bd.addChildren(b, c, cs)
				bd.pseudo(b, c, "after")
				continue
			}
			cb := bd.newBox(c, cs, b)
			if cb == nil {
				continue
			}
			b.add(cb)
			bd.fill(cb, c, cs)
		}
	}
}

func (bd *builder) pseudo(b *Box, n *html.Node, which string) {
	if bd.ps == nil {
		return
	}
	st := bd.ps.PseudoStyle(n, which)
	if st == nil || st.Display == DisplayNone || st.Display == DisplayContents && st.Content == "" {
		return
	}
	pb := &Box{Node: n, Style: st, Pseudo: which}
	disp := st.Display
	if st.isOutOfFlow() || st.Float != FloatNone || b.blockifiesItems() {
		disp = blockified(disp)
	}
	switch disp {
	case DisplayInline, DisplayContents:
		pb.kind, pb.inlineLevel = kInline, true
	case DisplayInlineBlock:
		pb.kind, pb.inlineLevel, pb.bfcRoot = kBlock, true, true
	case DisplayFlex, DisplayInlineFlex:
		pb.kind, pb.inlineLevel, pb.bfcRoot = kFlex, disp == DisplayInlineFlex, true
	case DisplayGrid, DisplayInlineGrid:
		pb.kind, pb.inlineLevel, pb.bfcRoot = kGrid, disp == DisplayInlineGrid, true
	case DisplayTable, DisplayInlineTable:
		// (the clearfix's ::after { display: table }: an empty table
		// never collapses through)
		pb.kind, pb.inlineLevel, pb.bfcRoot = kTable, disp == DisplayInlineTable, true
	default:
		pb.kind = kBlock
		pb.bfcRoot = st.isOutOfFlow() || st.Float != FloatNone || st.clips() || st.Contain != 0 || b.kind == kFlex || b.kind == kGrid
	}
	if st.Content != "" {
		pb.add(&Box{Style: st, kind: kText, inlineLevel: true, text: &textData{generated: st.Content}})
	}
	if pb.kind != kInline {
		bd.fixup(pb)
	}
	b.add(pb)
}

// marker adds a list item's marker: an inline text box for an inside
// marker, painting data for an outside one.
func (bd *builder) marker(b *Box, n *html.Node, st *Style) {
	text := ""
	if bd.ps != nil {
		if ms := bd.ps.PseudoStyle(n, "marker"); ms != nil && ms.Content != "" {
			text = ms.Content
		}
	}
	if text == "" {
		text = bd.markerText(n, st)
	}
	if text == "" {
		return
	}
	if st.ListStylePosition == ListInside {
		ms := Inherit(st)
		tb := &Box{Style: ms, kind: kText, inlineLevel: true, text: &textData{generated: text + " "}}
		ib := &Box{Node: n, Style: ms, Pseudo: "marker", kind: kInline, inlineLevel: true}
		ib.add(tb)
		b.add(ib)
		return
	}
	b.Marker = &Marker{Text: text, Style: st}
	switch st.ListStyleType {
	case "disc", "":
		b.Marker.Bullet = '•'
	case "circle":
		b.Marker.Bullet = '◦'
	case "square":
		b.Marker.Bullet = '▪'
	}
}

func (bd *builder) markerText(n *html.Node, st *Style) string {
	typ := st.ListStyleType
	if typ == "none" {
		return ""
	}
	switch typ {
	case "disc", "":
		return "•"
	case "circle":
		return "◦"
	case "square":
		return "▪"
	case "disclosure-closed":
		return "▸"
	case "disclosure-open":
		return "▾"
	}
	if strings.HasPrefix(typ, "\"") || strings.HasPrefix(typ, "'") {
		return strings.Trim(typ, "\"'")
	}
	v := bd.ordinal(n)
	var s string
	switch typ {
	case "lower-alpha", "lower-latin":
		s = alpha(v, 'a')
	case "upper-alpha", "upper-latin":
		s = alpha(v, 'A')
	case "lower-roman":
		s = strings.ToLower(roman(v))
	case "upper-roman":
		s = roman(v)
	case "decimal-leading-zero":
		s = strconv.Itoa(v)
		if v >= 0 && v < 10 {
			s = "0" + s
		}
	default:
		s = strconv.Itoa(v)
	}
	return s + "."
}

// ordinal returns a list item's number: <ol start>, reversed and <li value>.
func (bd *builder) ordinal(n *html.Node) int {
	list := n.Parent
	if bd.counter == nil {
		bd.counter = map[*html.Node]int{}
	}
	reversed := list != nil && isTag(list, "ol") && hasAttr(list, "reversed")
	next, ok := bd.counter[list]
	if !ok {
		next = 1
		if list != nil && isTag(list, "ol") {
			if reversed {
				next = 0
				for c := list.FirstChild; c != nil; c = c.NextSibling {
					if isTag(c, "li") {
						next++
					}
				}
			}
			if s, err := strconv.Atoi(strings.TrimSpace(attr(list, "start"))); err == nil {
				next = s
			}
		}
	}
	if isTag(n, "li") {
		if v, err := strconv.Atoi(strings.TrimSpace(attr(n, "value"))); err == nil {
			next = v
		}
	}
	if reversed {
		bd.counter[list] = next - 1
	} else {
		bd.counter[list] = next + 1
	}
	return next
}

func alpha(v int, base rune) string {
	if v <= 0 {
		return strconv.Itoa(v)
	}
	var out []rune
	for v > 0 {
		v--
		out = append([]rune{base + rune(v%26)}, out...)
		v /= 26
	}
	return string(out)
}

func roman(v int) string {
	if v <= 0 || v >= 4000 {
		return strconv.Itoa(v)
	}
	vals := []int{1000, 900, 500, 400, 100, 90, 50, 40, 10, 9, 5, 4, 1}
	syms := []string{"M", "CM", "D", "CD", "C", "XC", "L", "XL", "X", "IX", "V", "IV", "I"}
	var sb strings.Builder
	for i, x := range vals {
		for v >= x {
			sb.WriteString(syms[i])
			v -= x
		}
	}
	return sb.String()
}

// fixup restructures b's children for its formatting context.
func (bd *builder) fixup(b *Box) {
	switch b.kind {
	case kFlex, kGrid:
		bd.fixupItems(b)
	case kTable:
		bd.fixupTable(b)
	case kRowGroup:
		bd.fixupRowGroup(b)
	case kRow:
		bd.fixupRow(b)
	case kBlock, kCell:
		bd.fixupBlock(b)
	case kInline:
		// inline children are fine; blocks inside are split out by the
		// enclosing block container's fixup
	}
}

func isWhitespaceText(b *Box) bool {
	if b.kind != kText {
		return false
	}
	if b.Style.WhiteSpace != WhiteSpaceNormal && b.Style.WhiteSpace != WhiteSpaceNowrap {
		if b.Style.WhiteSpace == WhiteSpacePreLine {
			return strings.Trim(b.textString(), " \t") == ""
		}
		return b.textString() == ""
	}
	return strings.Trim(b.textString(), " \t\n\r\f") == ""
}

func (b *Box) textString() string {
	if b.text != nil && b.text.generated != "" {
		return b.text.generated
	}
	if b.Node != nil {
		return b.Node.Data
	}
	return ""
}

func (b *Box) isBlockLevelInFlow() bool {
	return !b.inlineLevel && b.kind != kText && b.kind != kBreak && !b.Style.isOutOfFlow() && b.Style.Float == FloatNone
}

func containsBlock(b *Box) bool {
	for _, c := range b.Children {
		if c.isBlockLevelInFlow() && c.kind != kColumn {
			return true
		}
		if c.kind == kInline && containsBlock(c) {
			return true
		}
	}
	return false
}

func (b *Box) isTablePart() bool {
	switch b.kind {
	case kRowGroup, kRow, kCell, kColumn:
		return true
	}
	return b.Style.Display == DisplayTableCaption && b.Parent != nil && b.Parent.kind == kTable
}

func (bd *builder) fixupBlock(b *Box) {
	// Stray table parts get an anonymous table.
	bd.wrapTableParts(b)
	hasBlock := false
	for _, c := range b.Children {
		if c.isBlockLevelInFlow() || c.kind == kInline && containsBlock(c) {
			hasBlock = true
			break
		}
	}
	if !hasBlock {
		b.inlineFC = len(b.Children) > 0
		return
	}
	old := b.Children
	b.Children = make([]*Box, 0, len(old))
	var run []*Box
	flush := func() {
		content := false
		for _, c := range run {
			if !isWhitespaceText(c) && c.inFlowInline() {
				content = true
				break
			}
		}
		if !content {
			for _, c := range run { // floats and positioned boxes stay
				if c.kind != kText {
					b.add(c)
				}
			}
			run = run[:0]
			return
		}
		a := &Box{Style: Inherit(b.Style), kind: kBlock, anonymous: true, inlineFC: true}
		a.Style.Display = DisplayBlock
		for _, c := range run {
			a.add(c)
		}
		b.add(a)
		run = run[:0]
	}
	var place func(c *Box)
	place = func(c *Box) {
		switch {
		case c.isBlockLevelInFlow():
			flush()
			b.add(c)
		case c.kind == kInline && containsBlock(c):
			for _, p := range splitInline(c) {
				if p.isBlockLevelInFlow() {
					flush()
					b.add(p)
				} else {
					run = append(run, p)
				}
			}
		default:
			run = append(run, c)
		}
	}
	for _, c := range old {
		place(c)
	}
	flush()
}

// inFlowInline reports whether a box in an inline run is in-flow content.
func (b *Box) inFlowInline() bool {
	return b.Style == nil || !(b.Style.isOutOfFlow() || b.Style.Float != FloatNone) || b.kind == kText
}

// splitInline splits an inline box containing block-level boxes into
// inline pieces (continuations sharing its element) and the blocks.
func splitInline(ib *Box) []*Box {
	var out []*Box
	cur := ib
	first := true
	children := ib.origChildren()
	newPiece := func() {
		c := &Box{Node: ib.Node, Style: ib.Style, Pseudo: ib.Pseudo, kind: kInline, inlineLevel: true, cont: ib}
		cur = c
	}
	out = append(out, cur)
	for _, c := range children {
		switch {
		case c.isBlockLevelInFlow():
			out = append(out, c)
			newPiece()
			out = append(out, cur)
			first = false
		case c.kind == kInline && containsBlock(c):
			for _, p := range splitInline(c) {
				if p.isBlockLevelInFlow() {
					out = append(out, p)
					newPiece()
					out = append(out, cur)
				} else {
					cur.add(p)
				}
			}
		default:
			cur.add(c)
		}
	}
	_ = first
	var pieces []*Box
	for _, p := range out {
		if p.kind == kInline && (p == ib || p.cont == ib) {
			pieces = append(pieces, p)
		}
	}
	for i, p := range pieces {
		p.noStart = i > 0
		p.noEnd = i < len(pieces)-1
	}
	return out
}

func (b *Box) origChildren() []*Box {
	ch := make([]*Box, len(b.Children))
	copy(ch, b.Children)
	b.Children = b.Children[:0]
	return ch
}

func (bd *builder) wrapTableParts(b *Box) {
	need := false
	for _, c := range b.Children {
		if c.kind == kRowGroup || c.kind == kRow || c.kind == kCell || c.kind == kColumn {
			need = true
			break
		}
	}
	if !need {
		return
	}
	old := b.Children
	b.Children = nil
	var tbl *Box
	for _, c := range old {
		if c.kind == kRowGroup || c.kind == kRow || c.kind == kCell || c.kind == kColumn ||
			tbl != nil && isWhitespaceText(c) {
			if tbl == nil {
				tbl = &Box{Style: Inherit(b.Style), kind: kTable, anonymous: true, bfcRoot: true}
				tbl.Style.Display = DisplayTable
				b.add(tbl)
			}
			tbl.add(c)
			continue
		}
		if tbl != nil {
			bd.fixupTable(tbl)
			tbl = nil
		}
		b.add(c)
	}
	if tbl != nil {
		bd.fixupTable(tbl)
	}
}

func (bd *builder) fixupItems(b *Box) {
	old := b.Children
	b.Children = make([]*Box, 0, len(old))
	var run []*Box
	flush := func() {
		if len(run) == 0 {
			return
		}
		content := false
		for _, c := range run {
			if !isWhitespaceText(c) {
				content = true
			}
		}
		if content {
			a := &Box{Style: Inherit(b.Style), kind: kBlock, anonymous: true, inlineFC: true, bfcRoot: true}
			a.Style.Display = DisplayBlock
			for _, c := range run {
				a.add(c)
			}
			if b.Style.LegacyBox {
				bd.fixupBlock(a) // its inlines may hold blocks
			}
			b.add(a)
		}
		run = run[:0]
	}
	for _, c := range old {
		// A -webkit-box doesn't blockify its children: in Chrome a run of
		// inline-level ones (and text) is one anonymous item, as in a
		// block container.
		if c.kind == kText || b.Style.LegacyBox && c.inlineLevel && !c.isOutOfFlow() {
			run = append(run, c)
			continue
		}
		flush()
		if c.kind == kInline { // a blockified generated box
			c.kind = kBlock
			c.inlineLevel = false
			c.bfcRoot = true
			bd.fixupBlock(c)
		}
		c.inlineLevel = false
		c.bfcRoot = true
		b.add(c)
	}
	flush()
	if b.Style.LegacyBox {
		// as Chrome lays out a -webkit-box's children: -webkit-box-flex is
		// their grow and shrink factor, the ordinal group their order
		for _, c := range b.Children {
			s := *c.Style
			s.FlexGrow, s.FlexShrink, s.Order = s.BoxFlex, s.BoxFlex, s.BoxOrdinal
			s.AlignSelf = AlignAuto
			c.Style = &s
		}
	}
}

func (bd *builder) fixupTable(b *Box) {
	old := b.Children
	b.Children = nil
	var rows *Box // anonymous row group for stray rows/cells
	for _, c := range old {
		switch {
		case c.kind == kRowGroup || c.kind == kColumn || c.Style.Display == DisplayTableCaption:
			rows = nil
			b.add(c)
		case c.kind == kRow || c.kind == kCell || !isWhitespaceText(c) && c.kind != kText || c.kind == kText && !isWhitespaceText(c):
			if c.Style.isOutOfFlow() {
				b.add(c)
				continue
			}
			if rows == nil {
				rows = &Box{Style: Inherit(b.Style), kind: kRowGroup, anonymous: true}
				rows.Style.Display = DisplayTableRowGroup
				b.add(rows)
			}
			rows.add(c)
		}
	}
	for _, c := range b.Children {
		if c.kind == kRowGroup && c.anonymous {
			bd.fixupRowGroup(c)
		}
	}
}

func (bd *builder) fixupRowGroup(b *Box) {
	old := b.Children
	b.Children = nil
	var row *Box
	for _, c := range old {
		if c.kind == kRow {
			row = nil
			b.add(c)
			continue
		}
		if isWhitespaceText(c) {
			continue
		}
		if row == nil {
			row = &Box{Style: Inherit(b.Style), kind: kRow, anonymous: true}
			row.Style.Display = DisplayTableRow
			b.add(row)
		}
		row.add(c)
	}
	for _, c := range b.Children {
		if c.anonymous {
			bd.fixupRow(c)
		}
	}
}

func (bd *builder) fixupRow(b *Box) {
	old := b.Children
	b.Children = nil
	var cell *Box
	for _, c := range old {
		if c.kind == kCell {
			cell = nil
			b.add(c)
			continue
		}
		if isWhitespaceText(c) && cell == nil {
			continue
		}
		if cell == nil {
			cell = &Box{Style: Inherit(b.Style), kind: kCell, anonymous: true, bfcRoot: true}
			cell.Style.Display = DisplayTableCell
			b.add(cell)
		}
		cell.add(c)
	}
	for _, c := range b.Children {
		if c.anonymous {
			bd.fixupBlock(c)
		}
	}
}
