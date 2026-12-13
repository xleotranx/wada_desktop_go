package daemon

import (
	"cmp"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/xleotranx/wada-kit/native"
	"wada-desktop-go/internal/contract/agent"
	lucide "wada-desktop-go/internal/icons"
	"wada-desktop-go/internal/protocol"
)

// providerNeeded reports that the daemon is ready but no provider is connected,
// so a new chat has no model to work with.
func (p *Plugin) providerNeeded() bool {
	if p.status.State != agent.Ready || !p.providers.loaded {
		return false
	}
	for _, pr := range p.providers.list {
		if pr.Connected {
			return false
		}
	}
	return true
}

// providerSetup connects a provider from the first run's new chat.
func (p *Plugin) providerSetup(c *ui.Context) {
	pal := native.PaletteFor(c)
	ui.Column(c).Fill().Center().Padding(32).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(520).AlignItems(ui.Center).Gap(16).Children(func() {
			ui.Box(c).Size(48, 48).Radius(14).Center().Background(pal.Orange.Alpha(.12)).Children(func() {
				ui.Icon(c, lucide.PlugZap()).FontSize(22).TextColor(pal.Orange)
			})
			ui.Column(c).AlignItems(ui.Center).Gap(7).Children(func() {
				ui.Text(c, "Connect a model provider").FontSize(24).FontWeight(600).TextColor(pal.Text).TextAlign(ui.Center)
				ui.Text(c, "Connect the provider you use. Your credentials stay on the host.").
					FontSize(13).TextColor(pal.Muted).TextAlign(ui.Center)
			})
			if p.providers.selected != "" {
				p.providerLogin(c, pal)
				return
			}
			if p.providers.err != "" {
				ui.Text(c, p.providers.err).FontSize(12).TextColor(pal.Danger).TextAlign(ui.Center)
			}
			if len(p.providers.list) == 0 {
				ui.Text(c, "Wada couldn't load the provider list. Check the connection to your host and try again.").
					FontSize(12).TextColor(pal.Muted).TextAlign(ui.Center)
				native.Button(c, "Try again", native.ButtonSecondary).OnClick(p.loadProviders)
				return
			}
			query := strings.ToLower(strings.TrimSpace(p.providers.query))
			if quick := p.quickProviders(); query == "" && len(quick) > 0 {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					for _, pr := range quick {
						c.Key("quick-" + pr.ID)
						p.providerQuick(c, pal, pr)
					}
				})
				ui.Text(c, "Other providers").FillWidth().FontSize(11.5).FontWeight(600).TextColor(pal.Faint).
					Margin(8, 0, 0, 0)
			}
			p.providerSearch(c, pal, query)
			ui.Text(c, "You can change providers later in Settings → Providers.").
				FontSize(11.5).TextColor(pal.Faint).TextAlign(ui.Center)
		})
	})
}

// quickStart lists the providers most people connect first, in the order the
// setup shows them above the full list.
var quickStart = []string{"opencode-go", "anthropic", "openai", "google"}

// quickProviders are the providers of quickStart that are on offer.
func (p *Plugin) quickProviders() []protocol.ProviderInfo {
	var out []protocol.ProviderInfo
	for _, id := range quickStart {
		for _, pr := range p.providers.list {
			if pr.ID == id && !pr.Connected && (pr.SupportsAPIKey || pr.SupportsOAuth) {
				out = append(out, pr)
			}
		}
	}
	return out
}

// providerQuick connects a usual provider in one click, signing in when it
// can and taking a key otherwise.
func (p *Plugin) providerQuick(c *ui.Context, pal native.Palette, pr protocol.ProviderInfo) {
	name := "Continue with " + cmp.Or(pr.Name, pr.ID)
	kind := protocol.ProviderAuthAPIKey
	if pr.SupportsOAuth {
		kind = protocol.ProviderAuthOAuth
	}
	row := ui.ButtonBase(c).Label(name).Height(42).FillWidth().Radius(10).Padding(0, 14).
		Justify(ui.Start).AlignItems(ui.Center).Gap(10).Background(pal.Raised).
		Border(1, pal.Hairline).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(pal.Hover)
	}
	row.OnClick(func() { p.login(pr.ID, kind) })
	row.Children(func() {
		ui.Text(c, name).FontSize(14).FontWeight(500).TextColor(pal.Text).Grow(1).MinWidth(0).SingleLine()
		ui.Icon(c, lucide.ChevronRight()).FontSize(13).TextColor(pal.Faint).Shrink(0)
	})
}

// providerSearch is the full catalog, filtered by query.
func (p *Plugin) providerSearch(c *ui.Context, pal native.Palette, query string) {
	native.TextBox(c, &p.providers.query, native.TextBoxOptions{}).
		Placeholder("Search providers").FillWidth()
	ui.Scroll(c).FillWidth().Height(280).Children(func() {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			shown := 0
			for _, pr := range p.providers.list {
				if pr.Connected || !strings.Contains(strings.ToLower(pr.Name+" "+pr.ID), query) {
					continue
				}
				shown++
				c.Key(pr.ID)
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Padding(10, 12).Radius(10).
					Background(pal.Raised).Border(1, pal.Hairline).Children(func() {
					ui.Text(c, cmp.Or(pr.Name, pr.ID)).Grow(1).MinWidth(0).FontSize(13.5).FontWeight(500).
						TextColor(pal.Text).SingleLine().Ellipsis("…")
					if pr.SupportsAPIKey {
						native.Button(c, "API key", native.ButtonSecondary).OnClick(func() { p.login(pr.ID, protocol.ProviderAuthAPIKey) })
					}
					if pr.SupportsOAuth {
						native.Button(c, "Sign in", native.ButtonSecondary).OnClick(func() { p.login(pr.ID, protocol.ProviderAuthOAuth) })
					}
					if !pr.SupportsAPIKey && !pr.SupportsOAuth {
						ui.Text(c, "Unavailable").FontSize(12).TextColor(pal.Muted)
					}
				})
			}
			if shown == 0 {
				ui.Text(c, "No providers match").FontSize(12).TextColor(pal.Muted)
			}
		})
	})
}

// providerLogin is the login form the setup and settings sections share.
func (p *Plugin) providerLogin(c *ui.Context, pal native.Palette) {
	ui.Column(c).FillWidth().MaxWidth(420).AlignItems(ui.Center).Gap(10).Children(func() {
		ui.Text(c, "Connect "+p.providerName(p.providers.selected)).FontSize(16).FontWeight(600).
			TextColor(pal.Text).TextAlign(ui.Center)
		if p.providers.message != "" {
			ui.Text(c, p.providers.message).FontSize(12).TextColor(pal.Muted).TextAlign(ui.Center)
		}
		if p.providers.busy && !p.providers.awaitingAnswer {
			ui.Text(c, "Connecting…").FontSize(12).TextColor(pal.Muted)
		}
		if p.providers.awaitingAnswer {
			ui.Text(c, p.providers.prompt).FontSize(12.5).TextColor(pal.Text).TextAlign(ui.Center)
			if len(p.providers.options) > 0 {
				for _, option := range p.providers.options {
					c.Key(option.ID)
					native.Button(c, option.Label, native.ButtonSecondary).OnClick(func() { p.answerLogin(option.ID) })
				}
			} else {
				c.Key("provider-answer")
				input := native.TextBox(c, &p.providers.answer, native.TextBoxOptions{}).FillWidth()
				if p.providers.secret {
					input.Password()
				}
				native.Button(c, "Continue", native.ButtonPrimary).OnClick(func() { p.answerLogin(p.providers.answer) })
			}
		}
		native.Button(c, "Cancel", native.ButtonGhost).OnClick(p.cancelLogin)
	})
}

func (p *Plugin) providerName(id string) string {
	for _, pr := range p.providers.list {
		if pr.ID == id {
			return cmp.Or(pr.Name, pr.ID)
		}
	}
	return id
}
