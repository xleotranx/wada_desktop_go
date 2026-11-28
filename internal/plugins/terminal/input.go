package terminal

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

var (
	ctrlKeyBytes = map[ui.Key]byte{
		ui.KeySpace:        0x00,
		ui.Key2:            0x00,
		ui.KeyBracketLeft:  0x1b,
		ui.KeyBackslash:    0x1c,
		ui.KeyBracketRight: 0x1d,
		ui.Key6:            0x1e,
		ui.KeyMinus:        0x1f,
		ui.KeySlash:        0x1f,
	}
	cursorKeyLetters = map[ui.Key]byte{
		ui.KeyUp:    'A',
		ui.KeyDown:  'B',
		ui.KeyRight: 'C',
		ui.KeyLeft:  'D',
		ui.KeyHome:  'H',
		ui.KeyEnd:   'F',
	}
	ss3FnKeyLetters = map[ui.Key]byte{
		ui.KeyF1: 'P',
		ui.KeyF2: 'Q',
		ui.KeyF3: 'R',
		ui.KeyF4: 'S',
	}
	tildeKeyCodes = map[ui.Key]int{
		ui.KeyInsert:   2,
		ui.KeyDelete:   3,
		ui.KeyPageUp:   5,
		ui.KeyPageDown: 6,
		ui.KeyF5:       15,
		ui.KeyF6:       17,
		ui.KeyF7:       18,
		ui.KeyF8:       19,
		ui.KeyF9:       20,
		ui.KeyF10:      21,
		ui.KeyF11:      23,
		ui.KeyF12:      24,
	}
)

// encodeKeyDown translates a non-text or modified key press into VT/xterm
// bytes for the PTY. Printable keys without Ctrl/Super return handled=false so
// the platform delivers layout-translated text (including Shift, dead keys,
// and IME commits) through ui.InputText.
func encodeKeyDown(ev ui.InputEvent, appCursor bool) ([]byte, bool) {
	if ev.Mods&ui.Super != 0 || ev.Key == ui.KeyUnknown {
		return nil, false
	}

	hasShift := ev.Mods&ui.Shift != 0
	hasAlt := ev.Mods&ui.Alt != 0
	hasCtrl := ev.Mods&ui.Ctrl != 0

	if hasCtrl {
		if b, ok := ctrlByte(ev.Key); ok {
			if hasAlt {
				return []byte{0x1b, b}, true
			}
			return []byte{b}, true
		}
	}

	mod := csiMod(hasShift, hasAlt, hasCtrl)

	if ev.Key == ui.KeyEnter {
		switch {
		case hasAlt:
			return []byte("\x1b\r"), true
		case hasShift:
			return []byte("\x1b[13;2u"), true
		default:
			return []byte("\r"), true
		}
	}
	if ev.Key == ui.KeyBackspace {
		switch {
		case hasCtrl:
			return []byte{0x08}, true
		case hasAlt:
			return []byte{0x1b, 0x7f}, true
		default:
			return []byte{0x7f}, true
		}
	}
	if ev.Key == ui.KeyTab {
		if hasShift {
			return []byte("\x1b[Z"), true
		}
		return []byte{'\t'}, true
	}
	if ev.Key == ui.KeyEscape {
		return []byte{0x1b}, true
	}

	if ch, ok := cursorKeyLetters[ev.Key]; ok {
		return cursorSeq(ch, mod, appCursor), true
	}
	if ch, ok := ss3FnKeyLetters[ev.Key]; ok {
		return fnSS3Seq(ch, mod), true
	}
	if code, ok := tildeKeyCodes[ev.Key]; ok {
		return tildeSeq(code, mod), true
	}
	return nil, false
}

func ctrlByte(key ui.Key) (byte, bool) {
	if key >= ui.KeyA && key <= ui.KeyZ {
		return byte(key - ui.KeyA + 1), true
	}
	b, ok := ctrlKeyBytes[key]
	return b, ok
}

func csiMod(shift, alt, ctrl bool) int {
	m := 1
	if shift {
		m += 1
	}
	if alt {
		m += 2
	}
	if ctrl {
		m += 4
	}
	return m
}

func cursorSeq(ch byte, mod int, appCursor bool) []byte {
	if mod > 1 {
		return fmt.Appendf(nil, "\x1b[1;%d%c", mod, ch)
	}
	if appCursor {
		return []byte{0x1b, 'O', ch}
	}
	return []byte{0x1b, '[', ch}
}

func fnSS3Seq(ch byte, mod int) []byte {
	if mod > 1 {
		return fmt.Appendf(nil, "\x1b[1;%d%c", mod, ch)
	}
	return []byte{0x1b, 'O', ch}
}

func tildeSeq(code, mod int) []byte {
	if mod > 1 {
		return fmt.Appendf(nil, "\x1b[%d;%d~", code, mod)
	}
	return fmt.Appendf(nil, "\x1b[%d~", code)
}

// pasteBytes prepares clipboard text for the PTY, converting line endings to
// carriage returns and wrapping in bracketed paste markers when enabled.
func pasteBytes(text string, bracketed bool) []byte {
	if text == "" {
		return nil
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\r")
	normalized = strings.ReplaceAll(normalized, "\n", "\r")
	if !bracketed {
		return []byte(normalized)
	}
	out := make([]byte, 0, len(normalized)+12)
	out = append(out, "\x1b[200~"...)
	out = append(out, normalized...)
	out = append(out, "\x1b[201~"...)
	return out
}
