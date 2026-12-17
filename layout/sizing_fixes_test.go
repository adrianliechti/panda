package layout_test

import "testing"

// TestContentKeywordMinMax: min-content, max-content and fit-content in
// min-width and max-width resolve from the box's content, for blocks and
// for flex items' min and max main sizes (min-height in a column: the
// content height). Two floats make the content 150px wide at min-content
// and 190px at max-content. The expected values are Chrome's.
func TestContentKeywordMinMax(t *testing.T) {
	d := lay(t, `<style>body { margin: 0 } div { display: flow-root }
		.a { float: left; width: 150px; height: 10px } .b { float: left; width: 40px; height: 10px }</style>
		<div style="display:flex;width:100px"><div id=f1 style="min-width:max-content"><i class=a></i><i class=b></i></div><div id=f2 style="width:50px;height:10px;flex:none"></div></div>
		<div style="display:flex;width:400px"><div id=f3 style="flex:1 0 0;max-width:min-content"><i class=a></i><i class=b></i></div></div>
		<div style="display:flex;width:100px"><div id=f4 style="min-width:fit-content;padding:0 5px"><i class=a></i><i class=b></i></div></div>
		<div id=b1 style="width:20px;min-width:max-content"><i class=a></i><i class=b></i></div>
		<div id=b2 style="width:300px;max-width:min-content;padding-left:10px"><i class=a></i><i class=b></i></div>
		<div id=b3 style="width:10px;min-width:fit-content"><i class=a></i><i class=b></i></div>
		<div style="width:170px"><div id=b4 style="max-width:fit-content"><i class=a></i><i class=b></i></div></div>
		<div style="display:flex;flex-direction:column;width:300px"><div id=c1 style="max-width:max-content"><i class=a></i><i class=b></i></div></div>
		<div style="display:flex;flex-direction:column;height:30px;width:300px"><div id=c2 style="min-height:min-content"><div style="height:50px"></div></div></div>
		<div id=b5 style="width:100px;min-width:max-content;max-width:200px"><i class=a></i><i class=b></i></div>
		<div id=b6 style="width:300px;max-width:min-content;min-width:170px"><i class=a></i><i class=b></i></div>`)
	d.rect("f1", 0, 0, 190, 10)
	d.rect("f2", 190, 0, 50, 10)
	d.rect("f3", 0, 10, 150, 20)
	d.rect("f4", 0, 30, 160, 20)
	d.rect("b1", 0, 50, 190, 10)
	d.rect("b2", 0, 60, 160, 20)
	d.rect("b3", 0, 80, 190, 10)
	d.rect("b4", 0, 90, 170, 20)
	d.rect("c1", 0, 110, 190, 10)
	d.rect("c2", 0, 120, 300, 50)
	d.rect("b5", 0, 150, 190, 10)
	d.rect("b6", 0, 160, 170, 20) // the minimum wins
}
