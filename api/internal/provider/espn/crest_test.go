package espn

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// crest draws a filled disc on a transparent square, like a club badge.
func crest(c color.Color) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 40; x++ {
			if dx, dy := x-20, y-20; dx*dx+dy*dy < 18*18 {
				img.Set(x, y, c)
			}
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

func TestTooDark(t *testing.T) {
	cases := []struct {
		name string
		c    color.Color
		want bool
	}{
		{"navy, lost on a dark page", color.NRGBA{19, 34, 87, 255}, true},
		{"black", color.NRGBA{0, 0, 0, 255}, true},
		{"club red stays as it is", color.NRGBA{200, 16, 46, 255}, false},
		{"royal blue", color.NRGBA{0, 60, 220, 255}, false},
		{"white", color.NRGBA{255, 255, 255, 255}, false},
	}
	for _, c := range cases {
		if got := tooDark(crest(c.c)); got != c.want {
			t.Errorf("%s: tooDark = %v, want %v", c.name, got, c.want)
		}
	}
	if tooDark([]byte("not a png")) {
		t.Error("unreadable image must not be treated as dark")
	}
	if tooDark(crest(color.NRGBA{0, 0, 0, 0})) {
		t.Error("fully transparent image must not be treated as dark")
	}
}
