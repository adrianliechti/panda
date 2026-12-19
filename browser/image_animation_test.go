package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/gif"
	"testing"
	"time"
)

// One URL used as a foreground and a background, sampled by three
// independent consumers. Advancing the clock must not require a relayout.
func TestAnimatedImages(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(160, 100)
	red, blue := color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255}
	pal := color.Palette{red, blue}
	a := image.NewPaletted(image.Rect(0, 0, 2, 2), pal)
	b := image.NewPaletted(a.Rect, pal)
	for i := range b.Pix {
		b.Pix[i] = 1
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{Image: []*image.Paletted{a, b}, Delay: []int{6000, 6000}, LoopCount: -1}); err != nil {
		t.Fatal(err)
	}
	src := "data:image/gif;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	loadHTML(t, p, `<!doctype html><body style="margin:0"><img style="display:block;width:20px;height:20px" src="`+src+`"><div style="width:20px;height:20px;background:url('`+src+`')"></div>`)
	r := p.NewRenderer(nil)
	cp := p.NewCompositor(nil)
	w := newTestWindow(t)
	for _, want := range []color.RGBA{red, blue} {
		check := func(name string, m *image.RGBA) {
			t.Helper()
			for _, y := range []int{10, 30} {
				if got := m.RGBAAt(10, y); got != want {
					t.Errorf("%s y=%d got %v want %v", name, y, got, want)
				}
			}
		}
		shot, err := p.ScreenshotImage(context.Background(), ScreenshotOptions{})
		if err != nil {
			t.Fatal(err)
		}
		check("screenshot", shot)
		f, err := r.Render(RenderOptions{Live: true})
		if err != nil {
			t.Fatal(err)
		}
		check("viewport", f.Image)
		frame, err := cp.Frame(CompositeOptions{Live: true})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(frame)
		check("tiles", w.compose(0, 0))
		if steady, err := cp.Frame(CompositeOptions{Live: true}); err != nil || steady.Changed() {
			t.Fatalf("unchanged frame repainted, err=%v", err)
		}
		if err := p.Do(func(c *Context) {
			for _, play := range c.lyState().animations {
				play.start = play.start.Add(-time.Minute)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
}
