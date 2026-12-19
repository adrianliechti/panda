package paint

import (
	"image"
	"image/color"
	"testing"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// diffPixels counts the pixels of a and b that differ by more than tol in
// a channel, and returns the largest difference.
func diffPixels(a, b *image.RGBA, tol int) (n, worst int) {
	if a.Bounds() != b.Bounds() {
		return a.Bounds().Dx() * a.Bounds().Dy(), 255
	}
	for i := range a.Pix {
		d := int(a.Pix[i]) - int(b.Pix[i])
		if d < 0 {
			d = -d
		}
		worst = max(worst, d)
		if d > tol {
			n++
		}
	}
	return n, worst
}

func TestPaintIntoMatchesPaint(t *testing.T) {
	root, s := layouttest.Parse(smokePage)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 600, ViewportHeight: 400})
	for _, scale := range []float64{1, 2} {
		opt := Options{Scale: scale}
		want := Paint(tree, opt)

		// in parallel bands
		par := opt
		par.Parallel = 4
		got := Paint(tree, par)
		if n, worst := diffPixels(want, got, 2); n > 0 {
			t.Errorf("scale %v parallel: %d pixels differ (worst %d)", scale, n, worst)
		}

		// in pieces, over an image holding something else
		img := image.NewRGBA(want.Bounds())
		for i := range img.Pix {
			img.Pix[i] = 0x80
		}
		b := img.Bounds()
		for _, r := range []image.Rectangle{
			image.Rect(0, 0, b.Dx(), b.Dy()/3),
			image.Rect(0, b.Dy()/3, b.Dx()/2, b.Dy()),
			image.Rect(b.Dx()/2, b.Dy()/3, b.Dx(), b.Dy()*2/3+7),
			image.Rect(b.Dx()/2, b.Dy()*2/3+7, b.Dx(), b.Dy()),
		} {
			PaintInto(img, r, tree, opt)
		}
		if n, worst := diffPixels(want, img, 2); n > 0 {
			t.Errorf("scale %v in pieces: %d pixels differ (worst %d)", scale, n, worst)
		}
	}
}

func TestPaintIntoLeavesTheRest(t *testing.T) {
	root, s := layouttest.Parse(smokePage)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 600, ViewportHeight: 400})
	img := image.NewRGBA(image.Rect(0, 0, 600, 400))
	marker := color.RGBA{1, 2, 3, 4}
	for y := 0; y < 400; y++ {
		for x := 0; x < 600; x++ {
			img.SetRGBA(x, y, marker)
		}
	}
	r := image.Rect(100, 50, 300, 150)
	PaintInto(img, r, tree, Options{Parallel: 3})
	for y := 0; y < 400; y++ {
		for x := 0; x < 600; x++ {
			inside := image.Pt(x, y).In(r)
			if got := img.RGBAAt(x, y); (got == marker) == inside {
				t.Fatalf("pixel %d,%d inside=%v: %v", x, y, inside, got)
			}
		}
	}
}

func TestSize(t *testing.T) {
	root, s := layouttest.Parse(smokePage)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 600, ViewportHeight: 400})
	if w, h := Size(tree, Options{Scale: 1.5}); w != 900 || h != 600 {
		t.Errorf("size %dx%d", w, h)
	}
}

func BenchmarkPaintParallel(b *testing.B) {
	root, s := layouttest.Parse(smokePage)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 600, ViewportHeight: 400})
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Paint(tree, Options{Scale: 2, Parallel: 4})
	}
}
