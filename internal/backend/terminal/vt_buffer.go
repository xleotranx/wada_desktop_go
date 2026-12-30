package terminal

import (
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
	csiBuf  []byte
	utf8Buf []byte
	rowEnds []int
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

func trimmedEnd(row []rune) int {
	end := len(row)
	for end > 0 && row[end-1] == ' ' {
		end--
	}
	return end
}

func rowAllSpaces(row []rune) bool {
	for _, r := range row {
		if r != ' ' {
			return false
		}
	}
	return true
}

func (b *VTBuffer) Write(p []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()

	data := p
	if len(b.utf8Buf) > 0 {
		b.utf8Buf = append(b.utf8Buf, p...)
		data = b.utf8Buf
		b.utf8Buf = b.utf8Buf[:0]
	}

	for len(data) > 0 {
		if b.state == stateGround {
			i := 0
			for i < len(data) && data[i] >= 0x20 && data[i] < 0x7f {
				b.putRune(rune(data[i]))
				i++
			}
			if i > 0 {
				data = data[i:]
				continue
			}
		}
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 && !utf8.FullRune(data) && len(data) < utf8.UTFMax {
			b.utf8Buf = append(b.utf8Buf, data...)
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
			b.csiBuf = b.csiBuf[:0]
			b.state = stateCSI
		case ']':
			b.state = stateOSC
		default:
			b.state = stateGround
		}
	case stateCSI:
		if r >= 0x40 && r <= 0x7e {
			seq := b.csiBuf
			b.state = stateGround
			b.execCSI(seq, r)
			b.csiBuf = seq[:0]
		} else {
			b.csiBuf = utf8.AppendRune(b.csiBuf, r)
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
		b.scrollback = append(b.scrollback, string(b.screen[0][:trimmedEnd(b.screen[0])]))
		if len(b.scrollback) > maxScrollback {
			b.scrollback = b.scrollback[len(b.scrollback)-maxScrollback:]
		}
	}
	last := b.screen[0]
	copy(b.screen, b.screen[1:])
	blank(last)
	b.screen[b.rows-1] = last
}

func (b *VTBuffer) execCSI(seq []byte, cmd rune) {
	private := len(seq) > 0 && seq[0] == '?'
	if private {
		seq = seq[1:]
	}
	p0 := csiParamAt(seq, 0)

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
		col := max(1, csiParamAt(seq, 1)) - 1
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
		if private && csiContainsParam(seq, 1049) && !b.altScreen {
			b.mainSave = b.screen
			b.mainCX, b.mainCY = b.cx, b.cy
			b.altScreen = true
			b.screen = makeGrid(b.cols, b.rows)
			b.cx, b.cy = 0, 0
		}
	case 'l':
		if private && csiContainsParam(seq, 1049) && b.altScreen {
			b.altScreen = false
			b.screen = fitGrid(b.mainSave, b.cols, b.rows)
			b.mainSave = nil
			b.cx = min(b.mainCX, b.cols-1)
			b.cy = min(b.mainCY, b.rows-1)
		}
	}
}

// csiParamAt returns parameter idx of a parameter byte sequence, 0 when it is
// missing or not a positive integer.
func csiParamAt(seq []byte, idx int) int {
	cur := 0
	for i := 0; ; i++ {
		start := cur
		for cur < len(seq) && seq[cur] != ';' {
			cur++
		}
		if i == idx {
			v, _ := parseInt(seq[start:cur])
			return v
		}
		if cur >= len(seq) {
			return 0
		}
		cur++ // ';'
	}
}

func parseInt(b []byte) (int, bool) {
	if len(b) == 0 {
		return 0, false
	}
	neg := false
	i := 0
	if b[0] == '+' || b[0] == '-' {
		neg = b[0] == '-'
		i++
		if i == len(b) {
			return 0, false
		}
	}
	v := 0
	maxInt := int(^uint(0) >> 1)
	for ; i < len(b); i++ {
		c := b[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		d := int(c - '0')
		if v > (maxInt-d)/10 {
			return 0, false
		}
		v = v*10 + d
	}
	if neg {
		return -v, true
	}
	return v, true
}

func csiContainsParam(seq []byte, want int) bool {
	cur := 0
	for {
		start := cur
		for cur < len(seq) && seq[cur] != ';' {
			cur++
		}
		if v, ok := parseInt(seq[start:cur]); ok && v == want {
			return true
		}
		if cur >= len(seq) {
			return false
		}
		cur++
	}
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
	for end > b.cy+1 && rowAllSpaces(b.screen[end-1]) {
		end--
	}
	// Take the suffix before converting rows to a string.
	start := max(0, len(history)+end-lastLines)
	histFrom := min(start, len(history))
	screenFrom := max(0, start-len(history))

	rows := b.screen[screenFrom:end]
	if cap(b.rowEnds) < len(rows) {
		b.rowEnds = make([]int, len(rows))
	}
	ends := b.rowEnds[:len(rows)]
	size := 0
	for _, line := range history[histFrom:] {
		size += len(line) + 1
	}
	for i, row := range rows {
		ends[i] = trimmedEnd(row)
		size += ends[i] + 1 // one byte per cell for ASCII; non-ASCII grows as needed
	}
	var sb strings.Builder
	if size > 0 {
		sb.Grow(size)
	}
	first := true
	writeLine := func() {
		if !first {
			sb.WriteByte('\n')
		}
		first = false
	}
	for _, line := range history[histFrom:] {
		writeLine()
		sb.WriteString(line)
	}
	for i, row := range rows {
		writeLine()
		for _, r := range row[:ends[i]] {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// Snapshot emits an ANSI replay frame restoring scrollback, active screen, and cursor position.
func (b *VTBuffer) Snapshot() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()

	size := 8 // "\x1b[2J\x1b[H"
	if b.altScreen {
		size += 8 // "\x1b[?1049h"
	}
	histStart := 0
	if !b.altScreen {
		if len(b.scrollback) > maxSnapshotRows {
			histStart = len(b.scrollback) - maxSnapshotRows
		}
		for _, line := range b.scrollback[histStart:] {
			size += len(line) + 2
		}
	}
	if cap(b.rowEnds) < len(b.screen) {
		b.rowEnds = make([]int, len(b.screen))
	}
	ends := b.rowEnds[:len(b.screen)]
	for y, row := range b.screen {
		if y > 0 {
			size += 2
		}
		ends[y] = trimmedEnd(row)
		size += ends[y]
	}
	size += 12 // cursor position

	out := make([]byte, 0, size)
	if b.altScreen {
		out = append(out, "\x1b[?1049h"...)
	}
	out = append(out, "\x1b[2J\x1b[H"...)
	if !b.altScreen {
		for _, line := range b.scrollback[histStart:] {
			out = append(out, line...)
			out = append(out, '\r', '\n')
		}
	}
	// Replay blank rows too so history scrolls completely off the screen.
	for y, row := range b.screen {
		if y > 0 {
			out = append(out, '\r', '\n')
		}
		for _, r := range row[:ends[y]] {
			out = utf8.AppendRune(out, r)
		}
	}
	out = append(out, "\x1b["...)
	out = strconv.AppendInt(out, int64(b.cy+1), 10)
	out = append(out, ';')
	out = strconv.AppendInt(out, int64(b.cx+1), 10)
	out = append(out, 'H')
	return out
}
