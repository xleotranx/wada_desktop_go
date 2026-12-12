package terminal

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	maxScrollback   = 10000
	maxSnapshotRows = 2000
)

type parseState uint8

const (
	stateGround parseState = iota
	stateEsc
	stateCSI
	stateOSC
	stateOSCEsc
)

// VTBuffer is a concurrency-safe headless ANSI/VT terminal screen & 10,000-line
// scrollback buffer supporting screen capture and atomic reconnect snapshots.
type VTBuffer struct {
	mu         sync.Mutex
	cols       int
	rows       int
	cx         int
	cy         int
	altScreen  bool
	screen     [][]rune
	mainSave   [][]rune
	mainCX     int
	mainCY     int
	scrollback []string

	state   parseState
	csiBuf  strings.Builder
	utf8Buf []byte
}

func NewVTBuffer(cols, rows int) *VTBuffer {
	c, r := normalizeSize(cols, rows)
	b := &VTBuffer{cols: c, rows: r}
	b.screen = makeGrid(c, r)
	return b
}

func makeGrid(cols, rows int) [][]rune {
	g := make([][]rune, rows)
	for i := range g {
		g[i] = make([]rune, cols)
		blank(g[i])
	}
	return g
}

func blank(row []rune) {
	for i := range row {
		row[i] = ' '
	}
}

func trimGridRow(row []rune) string {
	for len(row) > 0 && row[len(row)-1] == ' ' {
		row = row[:len(row)-1]
	}
	return string(row)
}

func (b *VTBuffer) Write(p []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()

	data := p
	if len(b.utf8Buf) > 0 {
		data = append(append([]byte{}, b.utf8Buf...), p...)
		b.utf8Buf = nil
	}

	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 && !utf8.FullRune(data) && len(data) < utf8.UTFMax {
			b.utf8Buf = append([]byte{}, data...)
			return
		}
		data = data[size:]
		b.stepRune(r)
	}
}

func (b *VTBuffer) stepRune(r rune) {
	switch b.state {
	case stateGround:
		switch r {
		case 0x1b:
			b.state = stateEsc
		case '\r':
			b.cx = 0
		case '\n', '\v', '\f':
			b.lineFeed()
		case '\b':
			if b.cx > 0 {
				b.cx--
			}
		case '\t':
			next := ((b.cx / 8) + 1) * 8
			if next >= b.cols {
				next = b.cols - 1
			}
			b.cx = next
		default:
			if r >= 0x20 {
				b.putRune(r)
			}
		}
	case stateEsc:
		switch r {
		case '[':
			b.csiBuf.Reset()
			b.state = stateCSI
		case ']':
			b.state = stateOSC
		default:
			b.state = stateGround
		}
	case stateCSI:
		if r >= 0x40 && r <= 0x7e {
			seq := b.csiBuf.String()
			b.state = stateGround
			b.execCSI(seq, r)
		} else {
			b.csiBuf.WriteRune(r)
		}
	case stateOSC:
		switch r {
		case 0x07:
			b.state = stateGround
		case 0x1b:
			b.state = stateOSCEsc
		}
	case stateOSCEsc:
		if r == '\\' {
			b.state = stateGround
		} else if r != 0x1b {
			b.state = stateOSC
		}
	}
}

func (b *VTBuffer) putRune(r rune) {
	if b.cx >= b.cols {
		b.cx = 0
		b.lineFeed()
	}
	b.screen[b.cy][b.cx] = r
	b.cx++
}

func (b *VTBuffer) lineFeed() {
	if b.cy < b.rows-1 {
		b.cy++
		return
	}
	if !b.altScreen {
		b.scrollback = append(b.scrollback, trimGridRow(b.screen[0]))
		if len(b.scrollback) > maxScrollback {
			b.scrollback = b.scrollback[len(b.scrollback)-maxScrollback:]
		}
	}
	last := b.screen[0]
	copy(b.screen, b.screen[1:])
	blank(last)
	b.screen[b.rows-1] = last
}

func (b *VTBuffer) execCSI(seq string, cmd rune) {
	private := strings.HasPrefix(seq, "?")
	paramStr := strings.TrimPrefix(seq, "?")
	params := parseCSIParams(paramStr)
	p0 := 0
	if len(params) > 0 {
		p0 = params[0]
	}

	switch cmd {
	case 'A':
		n := max(1, p0)
		b.cy = max(0, b.cy-n)
	case 'B':
		n := max(1, p0)
		b.cy = min(b.rows-1, b.cy+min(n, b.rows))
	case 'C':
		n := max(1, p0)
		b.cx = min(b.cols-1, b.cx+min(n, b.cols))
	case 'D':
		n := max(1, p0)
		b.cx = max(0, b.cx-n)
	case 'G':
		col := max(1, p0) - 1
		b.cx = min(b.cols-1, col)
	case 'H', 'f':
		row := max(1, p0) - 1
		col := 0
		if len(params) > 1 {
			col = max(1, params[1]) - 1
		}
		b.cy = min(b.rows-1, row)
		b.cx = min(b.cols-1, col)
	case 'J', 'K':
		row := b.screen[b.cy]
		switch p0 {
		case 0:
			blank(row[b.cx:])
			if cmd == 'J' {
				for _, r := range b.screen[b.cy+1:] {
					blank(r)
				}
			}
		case 1:
			blank(row[:min(b.cx+1, b.cols)])
			if cmd == 'J' {
				for _, r := range b.screen[:b.cy] {
					blank(r)
				}
			}
		case 2, 3:
			if cmd == 'J' {
				for _, r := range b.screen {
					blank(r)
				}
				if p0 == 3 {
					b.scrollback = nil
				}
			} else if p0 == 2 {
				blank(row)
			}
		}
	case 'h':
		if private && slices.Contains(params, 1049) && !b.altScreen {
			b.mainSave = b.screen
			b.mainCX, b.mainCY = b.cx, b.cy
			b.altScreen = true
			b.screen = makeGrid(b.cols, b.rows)
			b.cx, b.cy = 0, 0
		}
	case 'l':
		if private && slices.Contains(params, 1049) && b.altScreen {
			b.altScreen = false
			b.screen = fitGrid(b.mainSave, b.cols, b.rows)
			b.mainSave = nil
			b.cx = min(b.mainCX, b.cols-1)
			b.cy = min(b.mainCY, b.rows-1)
		}
	}
}

func parseCSIParams(s string) []int {
	if s == "" {
		return nil
	}
	var out []int
	for part := range strings.SplitSeq(s, ";") {
		v, err := strconv.Atoi(part)
		if err != nil {
			v = 0
		}
		out = append(out, v)
	}
	return out
}

// Resize updates buffer dimensions while preserving top-aligned screen content.
func (b *VTBuffer) Resize(cols, rows int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	c, r := normalizeSize(cols, rows)
	if c == b.cols && r == b.rows {
		return
	}
	b.cols, b.rows = c, r
	b.screen = fitGrid(b.screen, c, r)
	b.cx = min(b.cx, c-1)
	b.cy = min(b.cy, r-1)
}

// fitGrid copies grid, whatever its shape, into a new cols x rows grid.
func fitGrid(grid [][]rune, cols, rows int) [][]rune {
	next := makeGrid(cols, rows)
	for y := 0; y < min(rows, len(grid)); y++ {
		copy(next[y], grid[y])
	}
	return next
}

// CaptureText returns up to lastLines lines of plain terminal text (scrollback + active screen).
func (b *VTBuffer) CaptureText(lastLines int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if lastLines <= 0 {
		lastLines = 200
	}

	history := b.scrollback
	if b.altScreen {
		history = nil
	}
	end := len(b.screen)
	for end > b.cy+1 && trimGridRow(b.screen[end-1]) == "" {
		end--
	}
	// Take the suffix before allocating or converting rows to strings.
	start := max(0, len(history)+end-lastLines)
	lines := make([]string, 0, len(history)+end-start)
	if start < len(history) {
		lines = append(lines, history[start:]...)
	}
	for _, row := range b.screen[max(0, start-len(history)):end] {
		lines = append(lines, trimGridRow(row))
	}
	return strings.Join(lines, "\n")
}

// Snapshot emits an ANSI replay frame restoring scrollback, active screen, and cursor position.
func (b *VTBuffer) Snapshot() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()

	var buf bytes.Buffer
	if b.altScreen {
		buf.WriteString("\x1b[?1049h")
	}
	buf.WriteString("\x1b[2J\x1b[H")
	if !b.altScreen {
		for _, line := range b.scrollback[max(0, len(b.scrollback)-maxSnapshotRows):] {
			buf.WriteString(line)
			buf.WriteString("\r\n")
		}
	}
	// Replay blank rows too so history scrolls completely off the screen.
	for y, row := range b.screen {
		if y > 0 {
			buf.WriteString("\r\n")
		}
		buf.WriteString(trimGridRow(row))
	}
	fmt.Fprintf(&buf, "\x1b[%d;%dH", b.cy+1, b.cx+1)
	return buf.Bytes()
}
