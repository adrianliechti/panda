package browser

import (
	"context"
	"fmt"
	"image/color"
	"testing"
	"time"
)

// TestDefaultFormControls checks Chrome's default control boxes (UA style
// sheet and intrinsic sizes, as Chromium lays them out with the same
// fonts) and their native look, which an author border gives up.
func TestDefaultFormControls(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><body style="margin:0">
<div><input id=t> <button id=b>Click me</button> <select id=s><option>Two longer</option></select></div>
<div><textarea id=ta></textarea> <input type=checkbox id=cb> <input type=file id=f></div>
<div><input id=red style="border:1px solid red"> <input type=date id=d value="2024-05-06"></div>`); err != nil {
		t.Fatal(err)
	}
	rects := map[string]string{
		"t":   "185x21",
		"b":   "67x21",
		"s":   "84x19", // Mac Chrome's menu list: 16px beside the text
		"ta":  "182x36",
		"cb":  "13x13",
		"f":   "253x21",
		"red": "183x19",
		"d":   "125x21",
	}
	for id, want := range rects {
		got := eval(t, p, `(() => { const r = document.getElementById('`+id+`').getBoundingClientRect(); return Math.round(r.width) + 'x' + Math.round(r.height) })()`)
		if got != want {
			t.Errorf("#%s: %s, want %s", id, got, want)
		}
	}
	if got := eval(t, p, `(() => { const s = getComputedStyle(document.getElementById('t')); return [s.borderTopWidth, s.borderTopStyle, s.paddingLeft, s.backgroundColor, s.appearance].join() })()`); got != "2px,inset,2px,rgb(255, 255, 255),auto" {
		t.Errorf("input style: %s", got)
	}
	if got := eval(t, p, `(() => { const s = getComputedStyle(document.getElementById('b')); return [s.boxSizing, s.paddingLeft, s.backgroundColor, s.textAlign].join() })()`); got != "border-box,6px,rgb(239, 239, 239),center" {
		t.Errorf("button style: %s", got)
	}

	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	at := func(id string, dx, dy float64) color.RGBA {
		var x, y float64
		p.Do(func(c *Context) {
			v, _ := c.Evaluate(`(() => { const r = document.getElementById('` + id + `').getBoundingClientRect(); return r.x + ',' + r.y })()`)
			fmt.Sscanf(v.String(), "%g,%g", &x, &y)
		})
		return img.RGBAAt(int(x+dx), int(y+dy))
	}
	gray := color.RGBA{118, 118, 118, 255}
	// native: a 1px gray line, the rest of the 2px border is the fill
	if c := at("t", 0, 10); c != gray {
		t.Errorf("input border pixel %v, want %v", c, gray)
	}
	if c := at("t", 1, 10); c != (color.RGBA{255, 255, 255, 255}) {
		t.Errorf("input inner border pixel %v, want white", c)
	}
	if c := at("b", 0, 10); c != gray {
		t.Errorf("button border pixel %v, want %v", c, gray)
	}
	if c := at("b", 3, 10); c != (color.RGBA{239, 239, 239, 255}) {
		t.Errorf("button fill pixel %v", c)
	}
	// author border: CSS painting
	if c := at("red", 0, 10); c != (color.RGBA{255, 0, 0, 255}) {
		t.Errorf("author border pixel %v, want red", c)
	}
}
