package terminal

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestScreenSkipsCharsetAndStringSequences(t *testing.T) {
	for _, chunk := range []int{1, 2, 3, 8, 80} {
		t.Run(fmt.Sprint(chunk), func(t *testing.T) { checkScreenSkipsCharsetAndStringSequences(t, chunk) })
	}
}

func checkScreenSkipsCharsetAndStringSequences(t *testing.T, chunk int) {
	s := newScreen(40, 5)
	// tput sgr0 / ncurses reset, a DCS string, an APC string, ESC # 8 and
	// ESC % G must leave no text behind.
	raw := []byte("a\x1b(Bb\x1b)0c\x1bP1$r0m\x1b\\d\x1b_hidden\x1b\\e\x1b#8\x1b%Gf\x1b[0m")
	for len(raw) > 0 {
		n := min(len(raw), chunk)
		s.Write(raw[:n])
		raw = raw[n:]
	}
	if got := s.Line(0); got != "abcdef" {
		t.Fatalf("line = %q, want %q", got, "abcdef")
	}
}

func TestScreenSaveRestoreCursorAndReverseIndex(t *testing.T) {
	for _, offset := range []int{0, 1, 4} {
		t.Run(fmt.Sprint(offset), func(t *testing.T) { checkScreenSaveRestoreCursorAndReverseIndex(t, offset) })
	}
}

func checkScreenSaveRestoreCursorAndReverseIndex(t *testing.T, offset int) {
	s := newScreen(10, 3)
	prefix := strings.Repeat("x", offset)
	s.Write([]byte(prefix + "ab\x1b7cd\x1b8X"))
	if got := s.Line(0); got != prefix+"abXd" {
		t.Fatalf("line = %q, want abXd", got)
	}
	s.Write([]byte("\x1b[1;1H\x1bMtop"))
	if got := s.Lines(); got[0] != "top" || got[1] != prefix+"abXd" {
		t.Fatalf("lines after reverse index = %q", got)
	}
}

func TestScreenWideRunesTakeTwoCells(t *testing.T) {
	for _, wide := range []string{"日", "語", "漢", "한"} {
		t.Run(fmt.Sprint(wide), func(t *testing.T) {
			s := newScreen(6, 2)
			s.Write([]byte(wide + "本x"))
			if got := s.Line(0); got != wide+"本x" {
				t.Fatalf("line = %q", got)
			}
			if s.cx != 5 {
				t.Fatalf("cursor column = %d, want 5", s.cx)
			}
			// A wide rune that does not fit at the end of a row wraps whole.
			s.Write([]byte("語"))
			if got := s.Lines(); got[0] != wide+"本x" || got[1] != "語" {
				t.Fatalf("lines = %q", got)
			}
			// Overwriting half of a wide rune clears the other half.
			s.Write([]byte("\x1b[1;2Hz"))
			if got := s.Line(0); got != " z本x" {
				t.Fatalf("line after overwrite = %q", got)
			}
			// Combining marks take no cell.
			s.Write([]byte("\x1b[2J\x1b[1;1Hé!"))
			if got := s.Line(0); got != "e!" {
				t.Fatalf("line with combining mark = %q", got)
			}
		})
	}
}

func TestScreenLineAccessMatchesLines(t *testing.T) {
	for _, rows := range []int{1, 3, 9, 11} {
		t.Run(fmt.Sprint(rows), func(t *testing.T) {
			s := newScreen(20, rows)
			for i := range 10 {
				s.Write([]byte("line " + strings.Repeat("x", i) + "\r\n"))
			}
			all := s.Lines()
			if s.LineCount() != len(all) {
				t.Fatalf("LineCount = %d, len(Lines) = %d", s.LineCount(), len(all))
			}
			for i := range all {
				if s.Line(i) != all[i] {
					t.Fatalf("Line(%d) = %q, Lines()[%d] = %q", i, s.Line(i), i, all[i])
				}
			}
			if all[0] != "line" || all[9] != "line xxxxxxxxx" {
				t.Fatalf("lines = %q", all)
			}
		})
	}
}

func TestScreenShrinkKeepsCursorRow(t *testing.T) {
	for _, height := range []int{1, 2, 3, 4} {
		t.Run(fmt.Sprint(height), func(t *testing.T) {
			s := newScreen(20, 6)
			s.Write([]byte("one\r\ntwo\r\nthree\r\nfour\r\n$ "))
			s.Resize(10, height)
			lines := s.Lines()
			if got := strings.Join(lines, "|"); got != "one|two|three|four|$" {
				t.Fatalf("lines after shrink = %q", got)
			}
			if s.cy != height-1 || s.Line(s.LineCount()-1) != "$" {
				t.Fatalf("cursor row = %d, last line %q", s.cy, s.Line(s.LineCount()-1))
			}
		})
	}
}

func TestFitSize(t *testing.T) {
	cols, rows := fitSize(435, 340, 6.9)
	if cols != 63 || rows != 19 {
		t.Fatalf("fitSize = %dx%d, want 63x19", cols, rows)
	}
	cols, rows = fitSize(10, 10, 6.9)
	if cols != minCols || rows != minRows {
		t.Fatalf("tiny fitSize = %dx%d, want minimums", cols, rows)
	}
}

func TestLeavingAltScreenFitsTheMainScreenToTheCurrentSize(t *testing.T) {
	for _, size := range [][2]int{{40, 20}, {120, 4}} {
		s := newScreen(80, 10)
		s.Write([]byte("hello\r\nworld"))
		s.Write([]byte("\x1b[?1049h"))
		s.Resize(size[0], size[1])
		s.Write([]byte("\x1b[?1049l"))
		if len(s.grid) != s.rows || len(s.grid[0]) != s.cols {
			t.Fatalf("%v: grid is %dx%d, screen %dx%d", size, len(s.grid[0]), len(s.grid), s.cols, s.rows)
		}
		for range 30 {
			s.Write([]byte("line\r\n"))
		}
		if got := s.Line(0); got != "hello" {
			t.Fatalf("%v: first line = %q, want hello", size, got)
		}
	}
}

func TestAltScreenKeepsTheSavedCursor(t *testing.T) {
	for _, pos := range [][2]int{{1, 1}, {3, 5}, {10, 80}, {7, 24}} {
		t.Run(fmt.Sprint(pos), func(t *testing.T) {
			s := newScreen(80, 10)
			s.Write(fmt.Appendf(nil, "\x1b[%d;%dH\x1b7", pos[0], pos[1]))
			s.Write([]byte("\x1b[8;1H")) // move elsewhere
			s.Write([]byte("\x1b[?1049h\x1b[?1049l"))
			s.Write([]byte("\x1b8"))
			if s.cy != pos[0]-1 || s.cx != pos[1]-1 {
				t.Fatalf("restored cursor = (%d,%d)", s.cy, s.cx)
			}
		})
	}
}

func TestScreenTUIEditingAndPrivateModes(t *testing.T) {
	for _, cols := range []int{20, 40, 80} {
		t.Run(fmt.Sprint(cols), func(t *testing.T) { checkScreenTUIEditingAndPrivateModes(t, cols) })
	}
}

func checkScreenTUIEditingAndPrivateModes(t *testing.T, cols int) {
	s := newScreen(cols, 4)
	s.Write([]byte("abcdef\x1b[1;3H\x1b[2P")) // delete 2 chars at col 3 -> "abef"
	if got := s.Line(0); got != "abef" {
		t.Fatalf("after DCH = %q, want abef", got)
	}
	s.Write([]byte("\x1b[2@XY")) // insert 2 chars -> "abXYef"
	if got := s.Line(0); got != "abXYef" {
		t.Fatalf("after ICH = %q, want abXYef", got)
	}
	s.Write([]byte("\x1b[1;2H\x1b[2X")) // erase 2 chars -> "a  Yef"
	if got := s.Line(0); got != "a  Yef" {
		t.Fatalf("after ECH = %q, want %q", got, "a  Yef")
	}

	runs, ok := s.LineRuns(0, true, true)
	if !ok || len(runs) != 3 || runs[0].text != "a" || runs[0].style != runNormal ||
		runs[1].text != " " || runs[1].style != runCursorFilled ||
		runs[2].text != " Yef" || runs[2].style != runNormal {
		t.Fatalf("focused LineRuns = %+v, ok=%v", runs, ok)
	}
	runs, ok = s.LineRuns(0, true, false)
	if !ok || len(runs) != 3 || runs[1].style != runCursorOutline {
		t.Fatalf("unfocused LineRuns = %+v, ok=%v", runs, ok)
	}

	s.Write([]byte("\x1b[?1;25l\x1b[?2004h"))
	if s.appCursor || !s.cursorHidden || !s.bracketedPaste {
		t.Fatalf("modes = appCursor:%v cursorHidden:%v bracketedPaste:%v", s.appCursor, s.cursorHidden, s.bracketedPaste)
	}
	if _, ok := s.LineRuns(0, true, true); ok {
		t.Fatal("expected hidden cursor without reverse cells to report ok=false")
	}
	// TUI software cursor via SGR reverse video (\x1b[7m...\x1b[27m) while hardware cursor is hidden.
	s.Write([]byte("\x1b[2;1H> /\x1b[7m \x1b[27m\x1b[38;5;7mok"))
	runs, ok = s.LineRuns(1, true, true)
	if !ok || len(runs) != 3 || runs[0].text != "> /" || runs[0].style != runNormal ||
		runs[1].text != " " || runs[1].style != runReverse ||
		runs[2].text != "ok" || runs[2].style != runNormal {
		t.Fatalf("SGR reverse cursor LineRuns = %+v, ok=%v", runs, ok)
	}

	s.Write([]byte("\x1b[?1;25h\x1b[?2004l"))
	if !s.appCursor || s.cursorHidden || s.bracketedPaste {
		t.Fatalf("modes after toggle = appCursor:%v cursorHidden:%v bracketedPaste:%v", s.appCursor, s.cursorHidden, s.bracketedPaste)
	}
}

func TestScreenKittyKeyboardSequencesKeepTheCursor(t *testing.T) {
	s := newScreen(10, 3)
	s.Write([]byte("\x1b[s\x1b[2;3Hab\x1b[>1u\x1b[?u\x1b[<uX"))
	if got := s.Line(1); got != "  abX" {
		t.Fatalf("line = %q, want the cursor kept after the kitty sequences", got)
	}
	s.Write([]byte("\x1b[uY"))
	if got := s.Line(0); got != "Y" {
		t.Fatalf("line = %q, want CSI u to restore the saved cursor", got)
	}
}

// 307f35f, aff8eeb: private keyboard commands and alternate-screen cursor saves.
func FuzzScreenCursor(f *testing.F) {
	f.Add(uint8(5), uint8(4), uint8(1), math.MaxInt)
	f.Add(uint8(20), uint8(9), uint8(7), 1)
	f.Fuzz(func(t *testing.T, w, h, prefix uint8, n int) {
		cols, rows := int(w)+1, int(h)+1
		s := newScreen(10, 5)
		s.Write([]byte("a\r\nb\x1b[?1049h\x1b[4;4H\x1b7"))
		s.Resize(cols, rows)
		s.Write([]byte("\x1b[?1049l"))
		if s.cx != min(1, cols-1) || s.cy != min(1, rows-1) {
			t.Fatal("alternate cursor leaked")
		}
		x, y := s.cx, s.cy
		s.Write([]byte(fmt.Sprintf("\x1b[%c%du", "?<>="[prefix%4], n)))
		if s.cx != x || s.cy != y {
			t.Fatal("private CSI moved cursor")
		}
		s.Write([]byte(fmt.Sprintf("\x1b[%dB\x1b[%dC", n, n)))
		if s.cx < 0 || s.cx >= cols || s.cy < 0 || s.cy >= rows {
			t.Fatal("cursor escaped screen")
		}
	})
}
