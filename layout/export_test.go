package layout

import (
	"fmt"
	"strings"
)

// SetCache turns the layout cache on or off.
func SetCache(on bool) { noCache = !on }

// Layouts returns how many times boxes were laid out for t (layouts the
// cache answered not counted).
func (t *Tree) Layouts() int { return t.lc.layouts }

// Geometry describes every box of t: its kind, document position, size,
// edges, scrollable overflow, lines and fragments.
func (t *Tree) Geometry() string {
	var sb strings.Builder
	var walk func(b *Box, depth int)
	walk = func(b *Box, depth int) {
		name := b.Kind()
		if b.Node != nil {
			name += " " + b.Node.Data
		}
		fmt.Fprintf(&sb, "%*s%s %.3f,%.3f %.3fx%.3f m%v p%v s%.3fx%.3f\n", depth, "", name, b.ax, b.ay, b.W, b.H, b.Margin, b.Padding, b.ScrollW, b.ScrollH)
		for _, l := range b.Lines {
			fmt.Fprintf(&sb, "%*s  line %.3f,%.3f %.3fx%.3f bl %.3f\n", depth, "", l.X, l.Y, l.W, l.H, l.Baseline)
		}
		for _, f := range b.Frags {
			fmt.Fprintf(&sb, "%*s  frag %.3f,%.3f %.3fx%.3f bl %.3f %q\n", depth, "", f.X, f.Y, f.W, f.H, f.Baseline, f.Text)
		}
		for _, ch := range b.Children {
			walk(ch, depth+1)
		}
	}
	if t.Root != nil {
		walk(t.Root, 0)
	}
	return sb.String()
}
