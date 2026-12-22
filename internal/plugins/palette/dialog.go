package palette

import (
	"slices"
	"strings"

	"wada-desktop-go/internal/icons"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/native"
)

type commandItem struct {
	ID, Title, Description, Group, Shortcut string
	Keywords                                []string
	Icon                                    *ui.SVG
	Disabled                                bool
}

type commandState struct {
	Query                 string
	ActiveID              string
	scroll                ui.ListState
	lastQuery, lastActive string
	lastIDs               []string
	lastIndex             int
	composing             bool
	refocus               bool
}

type commandOptions struct {
	Filter                   func(items []commandItem, query string) []commandItem
	SearchLabel, Placeholder string
	ResultsLabel, EmptyText  string
	OnActivate               func(id string)
	OnQueryChange            func(query string)
}

func filterCommands(items []commandItem, query string) []commandItem {
	terms := strings.Fields(strings.ToLower(query))
	type match struct {
		item  commandItem
		score int
	}
	matches := make([]match, 0, len(items))
	for _, item := range items {
		title := strings.ToLower(item.Title)
		keywords := strings.ToLower(strings.Join(item.Keywords, " "))
		score, ok := 0, true
		for _, term := range terms {
			switch {
			case title == term:
			case strings.HasPrefix(title, term):
				score += 1
			case strings.Contains(title, term):
				score += 2
			case strings.Contains(keywords, term):
				score += 3
			default:
				ok = false
			}
		}
		if ok {
			matches = append(matches, match{item, score})
		}
	}
	slices.SortStableFunc(matches, func(a, b match) int { return a.score - b.score })
	out := make([]commandItem, len(matches))
	for i, m := range matches {
		out[i] = m.item
	}
	return out
}

func groupedCommands(items []commandItem) []commandItem {
	var groups []string
	buckets := make(map[string][]commandItem)
	for _, item := range items {
		if _, ok := buckets[item.Group]; !ok {
			groups = append(groups, item.Group)
		}
		buckets[item.Group] = append(buckets[item.Group], item)
	}
	out := make([]commandItem, 0, len(items))
	for _, group := range groups {
		out = append(out, buckets[group]...)
	}
	return out
}

func (s *commandState) sync(items []commandItem) int {
	changed := s.Query != s.lastQuery || len(items) != len(s.lastIDs)
	for i := 0; !changed && i < len(items); i++ {
		changed = items[i].ID != s.lastIDs[i]
	}
	top := changed && s.ActiveID == s.lastActive
	if top {
		s.ActiveID = ""
	}
	index := -1
	for i, item := range items {
		if !item.Disabled && item.ID != "" && (index < 0 || item.ID == s.ActiveID) {
			index = i
			if item.ID == s.ActiveID {
				break
			}
		}
	}
	s.ActiveID = ""
	if index >= 0 {
		s.ActiveID = items[index].ID
	}
	switch {
	case top && index >= 0:
		s.scroll.ScrollTo(0, ui.Start)
	case changed || s.ActiveID != s.lastActive || index != s.lastIndex:
		if index >= 0 {
			s.scroll.ScrollIntoView(index)
		}
	}
	if changed {
		s.lastIDs = s.lastIDs[:0]
		for _, item := range items {
			s.lastIDs = append(s.lastIDs, item.ID)
		}
	}
	s.lastQuery, s.lastActive = s.Query, s.ActiveID
	s.lastIndex = index
	return index
}

func (s *commandState) move(items []commandItem, delta int) {
	i := s.sync(items)
	for next := i + delta; next >= 0 && next < len(items); next += delta {
		if !items[next].Disabled && items[next].ID != "" {
			s.ActiveID = items[next].ID
			s.scroll.ScrollIntoView(next)
			return
		}
	}
}

func commandDialog(c *ui.Context, open *bool, s *commandState, items []commandItem, options commandOptions, dialog native.DialogOptions) ui.Element {
	if !*open {
		s.composing = false
		s.refocus = false
	}
	dialog.DisableEscapeClose = dialog.DisableEscapeClose || s.composing
	return native.DialogPanel(c, open, dialog, func(panel ui.Element) {
		panel.Width(640).Height(440).Padding(0).Gap(0).Radius(c.Theme().Radius * 3).Clip()
		t := c.Theme()
		root := ui.Column(c).FillWidth().FillHeight().MinWidth(0).MinHeight(0)
		root.Children(func() {
			input := native.TextBox(c, &s.Query, native.TextBoxOptions{}).
				Label(options.SearchLabel).Placeholder(options.Placeholder).
				FillWidth().Shrink(0).FontSize(t.Rem(1.15)).
				Padding(t.Space(4.5), t.Space(4.5), t.Space(4.5), t.Space(12)).
				Background(ui.Transparent).Border(0, ui.Transparent).Radius(0).FocusRing(false)
			input.DrawOver(func(p *ui.Painter, r ui.Rect) {
				size := t.Space(5)
				p.Icon(icons.Search(), ui.Rect{X: r.X + t.Space(4.5), Y: r.Y + (r.H-size)/2, W: size, H: size}, t.TextMuted)
			})
			if input.Changed() && options.OnQueryChange != nil {
				options.OnQueryChange(s.Query)
			}
			s.composing = input.Composing()
			if s.refocus {
				input.Focus()
				s.refocus = false
			}
			results := items
			if options.Filter != nil {
				results = options.Filter(items, s.Query)
			}
			results = groupedCommands(results)
			s.sync(results)
			activate := func(id string) {
				for _, item := range results {
					if item.ID == id && id != "" && !item.Disabled {
						s.ActiveID = id
						if options.OnActivate != nil {
							options.OnActivate(id)
						}
						return
					}
				}
			}
			input.OnShortcut(0, ui.KeyDown, func() { s.move(results, 1) })
			input.OnShortcut(0, ui.KeyUp, func() { s.move(results, -1) })
			input.OnSubmit(func() { activate(s.ActiveID) })
			if len(results) == 0 {
				ui.Box(c).Fill().MinHeight(0).Padding(t.Space(4)).Center().Children(func() {
					ui.Text(c, options.EmptyText).Role(ui.RoleStatus).TextColor(t.TextMuted).Wrap()
				})
				return
			}
			ui.List(c, &s.scroll, len(results)).
				ItemKey(func(i int) any { return results[i].ID }).
				Label(options.ResultsLabel).
				Fill().MinHeight(0).Padding(0, t.Space(2), t.Space(3), t.Space(2)).
				Rows(func(r ui.ListRow) {
					i := r.Index
					item := results[i]
					if item.Group != "" && (i == 0 || results[i-1].Group != item.Group) {
						ui.Text(r.Context, item.Group).TextColor(t.TextMuted).FontSize(t.Rem(.8)).Padding(t.Space(2), t.Space(2.5)).SingleLine()
					}
					row := ui.Row(r.Context).FillWidth().MinWidth(0).AlignItems(ui.Center).Gap(t.Space(2.5)).
						Padding(t.Space(2.5), t.Space(2.5)).Radius(t.Radius * 1.5).Role(ui.RoleButton).
						Label(item.Title).Description(item.Description).Disabled(item.Disabled || item.ID == "").
						Selected(item.ID == s.ActiveID).TextColor(t.Text)
					if item.ID == s.ActiveID {
						row.Background(t.Text.Alpha(.1))
						input.ActiveDescendant(row)
					} else if row.Hovered() && !item.Disabled {
						row.Background(t.Text.Alpha(.04))
					}
					row.OnClick(func() { s.refocus = true; activate(item.ID) })
					row.Children(func() {
						if item.Icon != nil {
							ui.Icon(r.Context, item.Icon).Size(t.Space(5), t.Space(5)).Shrink(0)
						}
						ui.Column(r.Context).Grow(1).MinWidth(0).Children(func() {
							color := t.Text
							if item.Disabled {
								color = t.TextMuted
							}
							ui.Text(r.Context, item.Title).TextColor(color).SingleLine()
							if item.Description != "" {
								ui.Text(r.Context, item.Description).TextColor(t.TextMuted).FontSize(t.Rem(.85)).SingleLine()
							}
						})
						if item.Shortcut != "" {
							ui.Text(r.Context, item.Shortcut).TextColor(t.TextMuted).FontSize(t.Rem(.8)).Shrink(0).SingleLine()
						}
					})
				})
		})
	})
}
