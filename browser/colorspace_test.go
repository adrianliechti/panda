package browser

import (
	"math"
	"testing"
)

func TestColorConversions(t *testing.T) {
	near := func(got, want [3]float64, tol float64) bool {
		for k := range got {
			if math.Abs(got[k]-want[k]) > tol {
				return false
			}
		}
		return true
	}
	cases := []struct {
		src, dst *colorSpace
		in, want [3]float64
	}{
		{csSRGB, csP3, [3]float64{1, 0, 0}, [3]float64{0.9175, 0.2003, 0.1386}},
		{csP3, csSRGB, [3]float64{1, 0, 0}, [3]float64{1.0931, -0.2267, -0.1501}},
		{csSRGB, csSRGBLinear, [3]float64{0.5, 0.5, 0.5}, [3]float64{0.2140, 0.2140, 0.2140}},
		{csSRGB, csP3Linear, [3]float64{1, 1, 1}, [3]float64{1, 1, 1}},
	}
	for _, c := range cases {
		if got := newColorXform(c.src, c.dst).apply(c.in); !near(got, c.want, 0.0005) {
			t.Errorf("%s → %s of %v = %v, want %v", c.src.name, c.dst.name, c.in, got, c.want)
		}
	}
	css := []struct {
		s    string
		cs   *colorSpace
		want [4]float64
	}{
		{"red", csSRGB, [4]float64{1, 0, 0, 1}},
		{"color(display-p3 1 0 0 / 0.5)", csP3, [4]float64{1, 0, 0, 0.5}},
		{"color(srgb 0.3 0.5 0.7)", csSRGB, [4]float64{0.3, 0.5, 0.7, 1}},
		{"color(srgb-linear 2 -0.5 0.25)", csSRGBLinear, [4]float64{2, -0.5, 0.25, 1}},
		{"lab(50% 0 0)", csSRGB, [4]float64{0.4663, 0.4663, 0.4663, 1}},
		{"oklab(1 0 0)", csSRGB, [4]float64{1, 1, 1, 1}},
		{"oklch(0.628 0.2577 29.23)", csSRGB, [4]float64{1, 0, 0, 1}},
		{"color(xyz-d65 0.9505 1 1.089)", csSRGB, [4]float64{1, 1, 1, 1}},
	}
	for _, c := range css {
		got, ok := cssColorIn(c.s, c.cs)
		if !ok || !near([3]float64{got[0], got[1], got[2]}, [3]float64{c.want[0], c.want[1], c.want[2]}, 0.002) || math.Abs(got[3]-c.want[3]) > 1e-9 {
			t.Errorf("cssColorIn(%q) = %v %v, want %v", c.s, got, ok, c.want)
		}
	}
	// ICC profiles of the predefined spaces read back as the same spaces.
	for _, cs := range []*colorSpace{csSRGB, csP3, csSRGBLinear} {
		got := parseICC(iccProfile(cs))
		if got == nil || !got.near(cs) {
			t.Errorf("ICC profile of %s doesn't round-trip", cs.name)
		}
	}
	for _, f := range []float32{0, 1, -0.5, 2, 0.3, 65504, 1e-6} {
		if h := halfToFloat(floatToHalf(f)); math.Abs(float64(h-f)) > math.Abs(float64(f))/1000+1e-7 {
			t.Errorf("half round trip of %v = %v", f, h)
		}
	}
}
