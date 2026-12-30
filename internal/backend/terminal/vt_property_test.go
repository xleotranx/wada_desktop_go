package terminal

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func BenchmarkCaptureText(b *testing.B) {
	vt := NewVTBuffer(120, 40)
	vt.Write([]byte(strings.Repeat("build output\r\n", maxScrollback+40)))
	vt.Write([]byte("ready"))
	for _, tc := range []struct {
		name  string
		lines int
	}{{"last", 1}, {"tail", 10}, {"default", 0}} {
		b.Run(tc.name, func(b *testing.B) {
			for b.Loop() {
				vt.CaptureText(tc.lines)
			}
		})
	}
}

// aff8eeb, 24d06d8: resize during an alternate session must fit the saved grid.
func FuzzVTBuffer(f *testing.F) {
	f.Add(uint8(1), uint8(6), uint8(0), uint8(1), 1)
	f.Add(uint8(8), uint8(3), uint8(2), uint8(1), 10)
	f.Add(uint8(1), uint8(1), uint8(12), uint8(4), 0)
	f.Fuzz(func(t *testing.T, w, h, n, split uint8, limit int) {
		cols, rows := 1+int(w%48), 1+int(h%20)
		vt := NewVTBuffer(9, 4)
		vt.Write([]byte("old\r\ntext\r\nabc\r\ndef\r\nghi"))
		vt.Write([]byte("\x1b[?1049h"))
		vt.Resize(cols, rows)
		vt.Write([]byte("temp\x1b[?1049l"))
		if len(vt.screen) != rows || vt.altScreen {
			t.Fatal("main screen not restored")
		}
		for _, row := range vt.screen {
			if len(row) != cols {
				t.Fatal("wrong row width")
			}
		}
		vt.Write([]byte(fmt.Sprintf("\x1b[2;2H\x1b[%dB\x1b[%dC!", math.MaxInt, math.MaxInt)))
		if vt.screen[rows-1][cols-1] != '!' {
			t.Fatal("cursor did not saturate")
		}
		vt.Write([]byte("\x1b[2J\x1b[H"))
		data := []byte(strings.Repeat("é\r\n", int(n)) + "x")
		for len(data) > 0 {
			k := min(len(data), int(split)+1)
			vt.Write(data[:k])
			data = data[k:]
		}
		// Reference capture materializes every line before truncation.
		lines := slices.Clone(vt.scrollback)
		for _, row := range vt.screen[:vt.cy+1] {
			lines = append(lines, strings.TrimRight(string(row), " "))
		}
		count := limit
		if count <= 0 {
			count = 200
		}
		if got, want := vt.CaptureText(limit), strings.Join(lines[max(0, len(lines)-count):], "\n"); got != want {
			t.Fatalf("got %q want %q", got, want)
		}
		replay := NewVTBuffer(cols, rows)
		replay.Write(vt.Snapshot())
		// A line retained from a wider screen wraps at the new width.
		var history []string
		for _, line := range vt.scrollback {
			row := []rune(line)
			for len(row) > cols {
				history = append(history, string(row[:cols]))
				row = row[cols:]
			}
			history = append(history, string(row))
		}
		if !slices.Equal(replay.scrollback, history) || !reflect.DeepEqual(replay.screen, vt.screen) {
			t.Fatal("snapshot shifted visible rows or history")
		}
	})
}
