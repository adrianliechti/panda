package browser

import (
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/adrianliechti/scout/paint"
)

func TestCanvasDrawsBlobImage(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tile := image.NewRGBA(image.Rect(0, 0, 2, 1))
	red, blue := color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}
	tile.SetRGBA(0, 0, red)
	tile.SetRGBA(1, 0, blue)
	data, err := paint.EncodeBytes(tile, "png", 0)
	if err != nil {
		t.Fatal(err)
	}
	content := `<body style="margin:0"><canvas id="surface" width="10" height="4"></canvas><script>
		const bitmap = new Image(), canvas = document.querySelector("canvas"), g = canvas.getContext("2d");
		const bytes = Uint8Array.from(atob("` + base64.StdEncoding.EncodeToString(data) + `"), c => c.charCodeAt(0));
		bitmap.onload = () => {
			URL.revokeObjectURL(bitmap.src);
			document.title = bitmap.naturalWidth + "x" + bitmap.naturalHeight;
			g.imageSmoothingEnabled = false;
			g.drawImage(bitmap, 0, 0);
			g.translate(1, 0);
			g.drawImage(bitmap, 1, 0, 1, 1, 2, 0, 4, 3);
			g.clearRect(3, 0, 1, 1);
			g.resetTransform();
			g.drawImage(canvas, 0, 0, 2, 1, 1, 3, 2, 1);
		};
		bitmap.src = URL.createObjectURL(new Blob([bytes], {type:"image/png"}));
	</script>`
	if err := p.SetContent(ctx, content); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `document.title`); got != "2x1" {
		t.Fatalf("loaded blob dimensions = %q, want 2x1", got)
	}
	screenshot := func() *image.RGBA {
		t.Helper()
		img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Selector: "#surface"})
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	img := screenshot()
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	for pos, want := range map[image.Point]color.RGBA{
		{0, 0}: red, {1, 0}: blue, {3, 0}: blue, {4, 0}: white,
		{4, 1}: blue, {6, 2}: blue, {7, 2}: white, {1, 3}: red, {2, 3}: blue,
	} {
		if got := img.RGBAAt(pos.X, pos.Y); got != want {
			t.Errorf("pixel %v = %v, want %v", pos, got, want)
		}
	}
	eval(t, p, `canvas.setAttribute("width", canvas.width)`)
	if got := screenshot().RGBAAt(0, 0); got != white {
		t.Errorf("pixel after resetting canvas width = %v, want %v", got, white)
	}
}
