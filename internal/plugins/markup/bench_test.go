package markup

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/native"
)

func benchMarks() []mark {
	marks := make([]mark, 0, 50)
	for i := range 50 {
		x := float32(i%10) / 10 * 0.4
		y := float32(i/10) / 10 * 0.4
		m := mark{ID: uint64(i + 1), Kind: kind(i % 6), A: point{x, y}, B: point{x + 0.05, y + 0.05}, Ink: i % 5}
		if m.Kind == pen {
			m.Points = []point{{x, y}, {x + 0.02, y + 0.01}, {x + 0.05, y + 0.05}}
		}
		marks = append(marks, m)
	}
	return marks
}

func BenchmarkMarkAtBoxes(b *testing.B) {
	p := &Plugin{marks: benchMarks()}
	v := viewport{K: 1, W: 1000, H: 800, CW: 1000, CH: 800}
	b.ReportAllocs()
	for b.Loop() {
		if p.markAt(v, 950, 750) >= 0 {
			b.Fatal("unexpected hit")
		}
	}
}

func BenchmarkPaintMarks(b *testing.B) {
	marks := benchMarks()
	b.ReportAllocs()
	for b.Loop() {
		ui.Render(func(c *ui.Context) {
			pal := native.PaletteFor(c)
			ui.Box(c).Size(800, 600).Draw(func(p *ui.Painter, r ui.Rect) {
				for range 50 {
					paintMarks(p, pal, marks, r, 1000, 800)
				}
			})
		}, 800, 600, 1)
	}
}

func BenchmarkDownscale(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 1600, 1000))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = uint8(i)
		img.Pix[i+1] = uint8(i >> 3)
		img.Pix[i+2] = 200
		img.Pix[i+3] = 255
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = downscale(img, 800, 500)
	}
}

func BenchmarkExtendPen(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		m := mark{Points: []point{{0.5, 0.5}}}
		for i := range 2000 {
			m = m.extended(point{0.5 + float32(i)/4000, 0.5})
		}
	}
}
