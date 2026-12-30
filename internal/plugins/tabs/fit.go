package tabs

import "wada-desktop-go/internal/contract/tabs"

const overflowWidth = 44 // the overflow button and its gap

// fit splits the tabs the strip shows into those drawn and those only the
// overflow menu reaches. Tabs shrink to tabMinWidth; past that, tabs move
// into the menu from the end, never the active one. Without a width, every
// tab is drawn. The fitted list is appended to buf and returned as out so the
// strip can reuse its buffer between frames.
func fit(list []tabs.Tab, active string, width float32, buf []tabs.Tab) (shown, hidden, out []tabs.Tab) {
	if width <= 0 || float32(len(list))*tabMinWidth <= width {
		return list, nil, buf
	}
	// Reserve one slot for the active tab if it falls outside the prefix.
	// Keep the overflow menu's snapshot independent of the next frame.
	n := max(0, int((width-overflowWidth)/tabMinWidth))
	out = append(buf[:0], list...)
	for i := n; i < len(out); i++ {
		if out[i].ID == active {
			n = max(1, n)
			tab := out[i]
			copy(out[n:i+1], out[n-1:i])
			out[n-1] = tab
			break
		}
	}
	return out[:n:n], out[n:], out
}
