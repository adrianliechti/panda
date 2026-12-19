package layout_test

import (
	"testing"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// A sticky box moves with the viewport's scroll position (Tree.Scroll),
// within its containing block (Chrome's values).
func TestStickyScroll(t *testing.T) {
	d := lay(t, `<body style="margin:0"><div id=h style="position:sticky;top:10px;height:50px"></div><div style="height:2000px"></div></body>`)
	d.rect("h", 0, 10, 800, 50)
	if !d.tree.Scroll(0, 500) {
		t.Fatal("Scroll: no sticky boxes")
	}
	d.rect("h", 0, 510, 800, 50)
	d.tree.Scroll(0, 3000) // the body ends at 2050
	d.rect("h", 0, 2000, 800, 50)
	if lay(t, `<div style="position:relative;top:10px">x</div>`).tree.Scroll(0, 100) {
		t.Error("Scroll: a tree without sticky boxes depends on the scroll position")
	}
}

// Inline content is painted once, in the inline phase of its (pseudo)
// stacking context: that of a positioned inline box, and the text of a
// float (whose text runs share its style) in a float.
func TestInlinePaintedOnce(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want int
	}{
		{`<p>a <span style="position:relative;top:1px">text <b>bold</b></span></p>`, 5}, // "a ", span, "text ", b, "bold"
		{`<div style="float:left"><div style="float:left">text <b>bold</b></div></div>`, 3},
	} {
		root, s := layouttest.Parse(tc.src)
		tree := layout.Layout(root, s, layout.Options{ViewportWidth: 800, ViewportHeight: 600})
		n := 0
		for _, it := range tree.DisplayList() {
			if it.Kind == layout.ItemText || it.Kind == layout.ItemInline {
				n++
			}
		}
		if n != tc.want {
			t.Errorf("%s: %d inline and text items, want %d", tc.src, n, tc.want)
		}
	}
}

// Clearance in flex and grid items, whose layouts the cache keeps: the
// same geometry with and without it, and Chrome's.
func TestClearanceCached(t *testing.T) {
	defer layout.SetCache(true)
	const src = `<body style="margin:0"><div style="display:flex;flex-direction:column">
		<div id=i1><div style="float:left;width:100px;height:40px"></div><div style="clear:both"></div></div>
		<div style="display:grid"><div id=i2><div style="float:right;width:10px;height:30px"></div><div style="clear:right"></div><p style="margin:5px 0">x</p></div></div>
		</div></body>`
	var geo [2]string
	for i, on := range []bool{false, true} {
		layout.SetCache(on)
		d := lay(t, src)
		d.rect("i1", 0, 0, 800, 40)
		d.eq("i2 height", d.find("i2").H, 58) // 30, then p and its margins
		geo[i] = d.tree.Geometry()
	}
	if geo[0] != geo[1] {
		t.Error("the layout differs with the cache")
	}
}
