package paint

import (
	"image/color"
	"testing"
)

// TestInsetShades checks the dark and light sides of inset and outset
// borders against Chromium's (screenshots of 10px outset borders).
func TestInsetShades(t *testing.T) {
	for _, tc := range []struct{ c, dark, light [3]uint8 }{
		{[3]uint8{0, 0, 0}, [3]uint8{84, 84, 84}, [3]uint8{168, 168, 168}},
		{[3]uint8{32, 32, 32}, [3]uint8{116, 116, 116}, [3]uint8{200, 200, 200}},
		{[3]uint8{33, 33, 33}, [3]uint8{0, 0, 0}, [3]uint8{117, 117, 117}},
		{[3]uint8{60, 0, 0}, [3]uint8{144, 0, 0}, [3]uint8{229, 0, 0}},
		{[3]uint8{0, 54, 0}, [3]uint8{0, 0, 0}, [3]uint8{0, 138, 0}},
		{[3]uint8{40, 30, 20}, [3]uint8{124, 93, 62}, [3]uint8{208, 156, 104}},
		{[3]uint8{10, 10, 100}, [3]uint8{18, 18, 184}, [3]uint8{25, 25, 255}},
		{[3]uint8{0, 0, 200}, [3]uint8{0, 0, 116}, [3]uint8{0, 0, 255}},
		{[3]uint8{100, 40, 40}, [3]uint8{15, 6, 6}, [3]uint8{184, 73, 73}},
		{[3]uint8{200, 100, 50}, [3]uint8{116, 58, 29}, [3]uint8{255, 127, 63}},
		{[3]uint8{128, 128, 128}, [3]uint8{44, 44, 44}, [3]uint8{212, 212, 212}},
		{[3]uint8{235, 235, 235}, [3]uint8{151, 151, 151}, [3]uint8{255, 255, 255}},
		{[3]uint8{236, 236, 236}, [3]uint8{152, 152, 152}, [3]uint8{236, 236, 236}},
		{[3]uint8{238, 238, 238}, [3]uint8{154, 154, 154}, [3]uint8{238, 238, 238}}, // an iframe's default border
		{[3]uint8{245, 230, 230}, [3]uint8{161, 151, 151}, [3]uint8{255, 240, 240}},
		{[3]uint8{220, 250, 250}, [3]uint8{146, 166, 166}, [3]uint8{220, 250, 250}},
		{[3]uint8{255, 255, 255}, [3]uint8{171, 171, 171}, [3]uint8{255, 255, 255}},
	} {
		c := color.NRGBA{tc.c[0], tc.c[1], tc.c[2], 255}
		dark, light := insetShades(c)
		if want := (color.NRGBA{tc.dark[0], tc.dark[1], tc.dark[2], 255}); dark != want {
			t.Errorf("%v: dark %v, want %v", tc.c, dark, want)
		}
		if want := (color.NRGBA{tc.light[0], tc.light[1], tc.light[2], 255}); light != want {
			t.Errorf("%v: light %v, want %v", tc.c, light, want)
		}
	}
}
