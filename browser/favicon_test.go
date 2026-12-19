package browser

import (
	"context"
	"image/color"
	"testing"
)

func TestFaviconAndICO(t *testing.T) {
	_, p := newTestPage(t)
	// One opaque red 1x1 DIB image.
	const src = "data:image/x-icon;base64,AAABAAEAAQEAAAEAIAAwAAAAFgAAACgAAAABAAAAAgAAAAEAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAP//AAAAAA=="
	loadHTML(t, p, `<!doctype html><link rel="shortcut ICON" sizes="32x32" href="`+src+`"><link rel=icon sizes=16x16 href="https://example.org/small.png"><body style="margin:0"><img style="display:block;width:32px;height:32px" src="`+src+`">`)
	var url string
	if err := p.Do(func(c *Context) { url = c.FaviconURL() }); err != nil {
		t.Fatal(err)
	}
	if url != src {
		t.Fatalf("icon URL %q", url)
	}
	icon, err := p.LoadFavicon(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	want := color.RGBA{255, 0, 0, 255}
	if c := icon.RGBAAt(16, 16); c != want {
		t.Errorf("tab icon %v", c)
	}
	shot, err := p.ScreenshotImage(context.Background(), ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if c := shot.RGBAAt(16, 16); c != want {
		t.Errorf("inline icon %v", c)
	}
	if got := eval(t, p, "document.images[0].naturalWidth"); got != "1" {
		t.Errorf("naturalWidth %q", got)
	}
}
