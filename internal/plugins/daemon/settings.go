package daemon

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
	"github.com/xleotranx/wada-kit/contract/settings"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/native"
	"wada-desktop-go/internal/client"
	"wada-desktop-go/internal/contract/agent"
	lucide "wada-desktop-go/internal/icons"
	"wada-desktop-go/internal/protocol"
)

type remoteForm struct {
	hosts         []client.HostRecord
	newName       string
	newTarget     string
	newPassword   string
	newCredential string
	newRelayToken string
	// passwords are the hosts' passwords for this run of the app, by name;
	// they are never written to disk.
	passwords      map[string]string
	authFailed     bool   // the active host refused the connection
	authPassword   string // typed in answer to that
	daemonPassword string
	// The dialogs open on this page, and what each one has to say.
	addOpen      bool
	addErr       string
	passwordOpen bool
	passwordErr  string
	// pairErr and hostsErr are the page's own failures.
	pairErr  string
	hostsErr string

	loadHostsTask  kernel.Task
	saveHostTask   kernel.Task
	removeHostTask kernel.Task
	pairTask       kernel.Task
	passwordTask   kernel.Task
}

type providerForm struct {
	list                                  []protocol.ProviderInfo
	loaded                                bool
	query, selected, answer, message, err string
	loginID                               string
	busy, awaitingAnswer, secret          bool
	prompt                                string
	options                               []protocol.ProviderSelectOption
	load                                  kernel.Task
	loginTask                             kernel.Task
	answerTask                            kernel.Task
	logoutTask                            kernel.Task
}

func (p *Plugin) contributeSettings(c *kernel.Context) {
	kernel.Contribute(c, settings.Sections, "daemon.agent", 10, settings.Section{
		Title:       "Daemon",
		Description: "The background daemon (wadad) that keeps your conversations running when this window closes.",
		Render:      p.daemonSection,
	})
	kernel.Contribute(c, settings.Sections, "daemon.providers", 11, settings.Section{
		Title:       "Providers",
		Description: "Connect the model providers wadad uses. Credentials stay on the daemon.",
		Render:      p.providersSection,
	})
	kernel.Contribute(c, settings.Sections, "daemon.defaults", 12, settings.Section{
		Title:       "Agent Defaults",
		Description: "Scoped instructions, defaults, Code Mode, and MCP servers across Global, Project, and Workspace.",
		Render:      p.defaultsSection,
	})
	c.OnDispose(func() {
		p.resetLoginState()
		p.providers.load.Cancel()
		p.providers.loginTask.Cancel()
		p.providers.answerTask.Cancel()
		p.providers.logoutTask.Cancel()
		p.remote.loadHostsTask.Cancel()
		p.remote.saveHostTask.Cancel()
		p.remote.removeHostTask.Cancel()
		p.remote.pairTask.Cancel()
		p.remote.passwordTask.Cancel()
		p.defaults.cancel()
	})
}

func (p *Plugin) daemonSection(c *ui.Context) {
	pal := native.PaletteFor(c)
	activeHost := ""
	if p.activeHost != nil {
		activeHost = p.activeHost.Get()
	}
	ui.Column(c.Key("daemon-settings")).FillWidth().MinWidth(0).MaxWidth(600).Gap(24).Children(func() {
		p.statusBlock(c, pal, activeHost)
		p.hostsGroup(c, pal, activeHost)
		if p.status.State == agent.Ready {
			p.shareGroup(c, pal)
		}
	})
	p.hostDialog(c, pal)
	p.passwordDialog(c, pal)
}

// statusBlock is the daemon's state, how to recover it, and the password a
// host asks for.
func (p *Plugin) statusBlock(c *ui.Context, pal native.Palette, activeHost string) {
	target := "this Mac"
	if activeHost != "" {
		target = activeHost
	}
	text, dot := "Connected to "+target, pal.GreenBadge
	switch p.status.State {
	case agent.Connecting:
		text, dot = "Connecting to "+target+"…", pal.Warning
	case agent.Down:
		text, dot = "Not connected to "+target, pal.Danger
	case agent.Stopped:
		text, dot = "The daemon is not running", pal.Muted
	case agent.Ready:
	}
	authPrompt := p.remote.authFailed && activeHost != ""
	ui.Column(c.Key("daemon-status")).FillWidth().MinWidth(0).Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Box(c).Size(8, 8).Radius(4).Background(dot).Shrink(0)
			ui.Text(c, text).FontSize(13.5).FontWeight(500).TextColor(pal.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			// A refused host waits for its password: Connect is the way back,
			// and redialing without it only refuses again.
			if !authPrompt && (p.status.State == agent.Down || p.status.State == agent.Stopped) {
				native.Button(c, "Reconnect", native.ButtonSecondary).OnClick(p.Reconnect)
				if activeHost == "" {
					native.Button(c, "Restart Daemon", native.ButtonGhost).OnClick(p.Restart)
				}
			}
		})
		if authPrompt || p.status.Err != nil {
			ui.Column(c).FillWidth().MinWidth(0).Padding(0, 0, 0, 18).Gap(8).Children(func() {
				if p.status.Err != nil && !authPrompt {
					problem(c, pal, p.status.Err.Error())
				}
				if authPrompt {
					problem(c, pal, activeHost+" needs its password")
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Box(c.Key("host-auth-input")).Grow(1).MinWidth(0).Children(func() {
							native.TextBox(c, &p.remote.authPassword, native.TextBoxOptions{}).
								FillWidth().Placeholder("Password").Password().Label("Password").OnSubmit(p.retryWithPassword)
						})
						native.Button(c, "Connect", native.ButtonPrimary).OnClick(p.retryWithPassword)
					})
				}
			})
		}
	})
}

// shareGroup shares this daemon: a pairing link for another device, and the
// password it must give.
func (p *Plugin) shareGroup(c *ui.Context, pal native.Palette) {
	ui.Column(c.Key("daemon-share")).FillWidth().MinWidth(0).Gap(10).Children(func() {
		groupTitle(c, pal, "Share this daemon", "Copy a link that connects another device to this daemon.")
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			native.Button(c, "Copy Pairing Link", native.ButtonSecondary).OnClick(p.copyPairingLink)
			native.Button(c, "Password…", native.ButtonGhost).OnClick(p.openPassword)
		})
		problem(c, pal, p.remote.pairErr)
	})
}

// hostsGroup is the daemon Wada talks to: this Mac's, then the saved ones.
func (p *Plugin) hostsGroup(c *ui.Context, pal native.Palette, activeHost string) {
	ui.Column(c.Key("daemon-hosts")).FillWidth().MinWidth(0).Gap(10).Children(func() {
		groupTitle(c, pal, "Hosts", "Where the agent runs.")
		ui.Column(c).Role(ui.RoleRadioGroup).Label("Hosts").FillWidth().Children(func() {
			p.hostChoice(c, pal, "This Mac", "Local daemon", "", activeHost == "", false)
			for _, h := range p.remote.hosts {
				rec := h
				p.hostChoice(c, pal, rec.Name, cmp.Or(rec.RelayURL, rec.Endpoint), rec.Name, activeHost == rec.Name, true)
			}
		})
		ui.Row(c).Children(func() {
			native.Button(c, "Add a host…", native.ButtonSecondary).OnClick(p.openAddHost)
		})
		problem(c, pal, p.remote.hostsErr)
	})
}

// hostChoice is one host as a radio row: clicking it switches to that daemon.
func (p *Plugin) hostChoice(c *ui.Context, pal native.Palette, label, detail, hostID string, active, saved bool) {
	ui.Row(c.Key("host:" + cmp.Or(hostID, "local"))).FillWidth().AlignItems(ui.Center).Gap(2).Children(func() {
		id := hostID
		choice := ui.ButtonBase(c).Role(ui.RoleRadio).Checked(active).Label("Use " + label).
			FillWidth().Grow(1).MinWidth(0).Radius(8).Padding(8).Cursor(ui.CursorPointer)
		if choice.Hovered() && !active {
			choice.Background(pal.Hover)
		}
		choice.OnClick(func() {
			if !active {
				p.switchHost(id)
			}
		})
		choice.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				icon, tint := lucide.Circle(), pal.Muted
				if active {
					icon, tint = lucide.CircleCheck(), pal.Orange
				}
				ui.Icon(c, icon).FontSize(16).Shrink(0).TextColor(tint)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, label).FontSize(13.5).FontWeight(500).TextColor(pal.Text).SingleLine().Ellipsis("…")
					if detail != "" {
						ui.Text(c, detail).FontSize(12).TextColor(pal.Muted).SingleLine().Ellipsis("…")
					}
				})
			})
		})
		if saved {
			native.Button(c, "Remove", native.ButtonGhost).Label("Remove " + label).
				OnClick(func() { p.removeHost(id) })
		}
	})
}

// hostDialog adds a daemon: a pairing link or an address, plus what the host
// may ask for.
func (p *Plugin) hostDialog(c *ui.Context, pal native.Palette) {
	native.Dialog(c, &p.remote.addOpen, 480, "Add a host", func() {
		ui.Text(c, "Add a host").FontSize(14).FontWeight(600).TextColor(pal.Text)
		ui.Text(c, "Paste a pairing link from the other daemon, or enter its address.").
			FontSize(12.5).LineHeight(1.5).TextColor(pal.Muted)
		ui.Row(c).FillWidth().Gap(12).Children(func() {
			labeledField(c, pal, "host-name", "Name", 1, func() {
				native.TextBox(c, &p.remote.newName, native.TextBoxOptions{}).
					FillWidth().Placeholder("Work Mac").Label("Host name")
			})
			labeledField(c, pal, "host-target", "Address", 2, func() {
				native.TextBox(c, &p.remote.newTarget, native.TextBoxOptions{}).
					FillWidth().Placeholder("host:port, ssh://user@host or #offer= link").Label("Host address")
			})
		})
		ui.Row(c).FillWidth().Gap(12).Children(func() {
			labeledField(c, pal, "host-credential", "Credential (optional)", 1, func() {
				native.TextBox(c, &p.remote.newCredential, native.TextBoxOptions{}).
					FillWidth().Placeholder("Token").Password().Label("Host credential")
			})
			labeledField(c, pal, "host-relay-token", "Relay token (optional)", 1, func() {
				native.TextBox(c, &p.remote.newRelayToken, native.TextBoxOptions{}).
					FillWidth().Placeholder("Token").Password().Label("Relay token")
			})
			labeledField(c, pal, "host-pass", "Password (optional)", 1, func() {
				native.TextBox(c, &p.remote.newPassword, native.TextBoxOptions{}).
					FillWidth().Placeholder("Password").Password().Label("Remote password")
			})
		})
		ui.Text(c, "Credentials are saved on this Mac; a password is kept only for this run.").
			FontSize(11.5).TextColor(pal.Muted)
		problem(c, pal, p.remote.addErr)
		ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
			native.Button(c, "Cancel", native.ButtonSecondary).OnClick(p.closeAddHost)
			native.Button(c, "Add & Connect", native.ButtonPrimary).OnClick(p.addAndConnectHost)
		})
	})
}

// passwordDialog sets the password remote clients must give, or removes it.
func (p *Plugin) passwordDialog(c *ui.Context, pal native.Palette) {
	native.Dialog(c, &p.remote.passwordOpen, 420, "Remote password", func() {
		ui.Text(c, "Remote password").FontSize(14).FontWeight(600).TextColor(pal.Text)
		ui.Text(c, "Other devices must enter this password to connect.").
			FontSize(12.5).LineHeight(1.5).TextColor(pal.Muted)
		native.TextBox(c, &p.remote.daemonPassword, native.TextBoxOptions{}).
			FillWidth().Placeholder("New password").Password().Label("Remote daemon password").OnSubmit(p.savePassword)
		problem(c, pal, p.remote.passwordErr)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			native.Button(c, "Remove Password", native.ButtonGhost).OnClick(p.removePassword)
			ui.Box(c).Grow(1)
			native.Button(c, "Cancel", native.ButtonSecondary).OnClick(p.closePassword)
			native.Button(c, "Save", native.ButtonPrimary).OnClick(p.savePassword)
		})
	})
}

func (p *Plugin) openAddHost() {
	p.remote.addOpen = true
	p.remote.addErr = ""
}

func (p *Plugin) closeAddHost() {
	p.remote.addOpen = false
	p.remote.addErr = ""
}

func (p *Plugin) openPassword() {
	p.remote.passwordOpen = true
	p.remote.passwordErr = ""
	p.remote.daemonPassword = ""
}

func (p *Plugin) closePassword() {
	p.remote.passwordOpen = false
	p.remote.passwordErr = ""
	p.remote.daemonPassword = ""
}

// groupTitle is a group's heading and its one-line caption.
func groupTitle(c *ui.Context, pal native.Palette, title, caption string) {
	ui.Column(c).FillWidth().Gap(3).Children(func() {
		ui.Text(c, title).FontSize(14).FontWeight(500).TextColor(pal.Text)
		if caption != "" {
			ui.Text(c, caption).FontSize(12).TextColor(pal.Muted)
		}
	})
}

// labeledField stacks a small label over a control, so a filled field keeps
// its name.
func labeledField(c *ui.Context, pal native.Palette, key, label string, grow float32, control func()) {
	ui.Column(c.Key(key)).Grow(grow).MinWidth(0).Gap(4).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(pal.Muted)
		control()
	})
}

// problem is the failure text under the control that failed.
func problem(c *ui.Context, pal native.Palette, msg string) {
	if msg == "" {
		return
	}
	ui.Text(c, msg).FontSize(12).LineHeight(1.45).TextColor(pal.Danger)
}

func (p *Plugin) loadHosts() {
	dataDir := p.host.DataDir()
	kernel.Go(p.ctx, &p.remote.loadHostsTask, func(context.Context) ([]client.HostRecord, error) {
		return client.LoadHosts(dataDir)
	}, func(list []client.HostRecord, err error) {
		if err != nil {
			p.remote.hostsErr = err.Error()
			p.ctx.Invalidate()
			return
		}
		p.remote.hosts = list
		p.remote.hostsErr = ""
		p.ctx.Invalidate()
	})
}

// switchHost connects to a saved host, with the password given for it in
// this run of the app, if any.
func (p *Plugin) switchHost(name string) {
	if p.activeHost == nil {
		return
	}
	p.remote.pairErr = ""
	_ = p.activeHost.Set(name)
	p.Reconnect()
}

func (p *Plugin) setHostPassword(name, pw string) {
	if p.remote.passwords == nil {
		p.remote.passwords = map[string]string{}
	}
	if pw == "" {
		delete(p.remote.passwords, name)
		return
	}
	p.remote.passwords[name] = pw
}

// retryWithPassword reconnects to the active host that refused the
// connection, with the password typed for it.
func (p *Plugin) retryWithPassword() {
	if p.activeHost == nil {
		return
	}
	name := p.activeHost.Get()
	if name == "" {
		return
	}
	p.setHostPassword(name, p.remote.authPassword)
	p.remote.authPassword = ""
	p.switchHost(name)
}

func (p *Plugin) addAndConnectHost() {
	name := strings.TrimSpace(p.remote.newName)
	target := strings.TrimSpace(p.remote.newTarget)
	pw := p.remote.newPassword
	if name == "" || target == "" {
		p.remote.addErr = "Enter a name and the host's address"
		p.ctx.Invalidate()
		return
	}
	rec := client.HostRecord{
		Name:       name,
		Credential: strings.TrimSpace(p.remote.newCredential),
		RelayToken: strings.TrimSpace(p.remote.newRelayToken),
	}
	rec.Offer, rec.Endpoint = client.ParseHostTarget(target)
	dataDir := p.host.DataDir()
	kernel.Go(p.ctx, &p.remote.saveHostTask, func(context.Context) (struct{}, error) {
		return struct{}{}, client.SaveHost(dataDir, rec)
	}, func(_ struct{}, err error) {
		if err != nil {
			p.remote.addErr = err.Error()
			p.ctx.Invalidate()
			return
		}
		p.remote.newName = ""
		p.remote.newTarget = ""
		p.remote.newPassword = ""
		p.remote.newCredential = ""
		p.remote.newRelayToken = ""
		p.remote.addErr = ""
		p.remote.addOpen = false
		p.setHostPassword(name, pw)
		p.loadHosts()
		p.switchHost(name)
	})
}

func (p *Plugin) removeHost(name string) {
	dataDir := p.host.DataDir()
	wasActive := p.activeHost != nil && p.activeHost.Get() == name
	kernel.Go(p.ctx, &p.remote.removeHostTask, func(context.Context) (struct{}, error) {
		return struct{}{}, client.RemoveHost(dataDir, name)
	}, func(_ struct{}, err error) {
		if err != nil {
			p.remote.hostsErr = err.Error()
			p.ctx.Invalidate()
			return
		}
		p.setHostPassword(name, "")
		p.loadHosts()
		if wasActive {
			p.switchHost("")
		}
	})
}

func (p *Plugin) copyPairingLink() {
	cli, err := p.current()
	if err != nil {
		p.remote.pairErr = err.Error()
		p.ctx.Invalidate()
		return
	}
	kernel.Go(p.ctx, &p.remote.pairTask, func(ctx context.Context) (protocol.PairingOfferResponse, error) {
		return cli.PairingOffer(ctx, "")
	}, func(resp protocol.PairingOfferResponse, err error) {
		if err != nil {
			p.remote.pairErr = err.Error()
			p.ctx.Invalidate()
			return
		}
		p.remote.pairErr = ""
		if cerr := p.host.Copy(resp.URL); cerr == nil {
			p.host.Toast(ui.Toast{Title: "Copied pairing link", Type: "success"})
		} else {
			p.remote.pairErr = "Could not copy the pairing link: " + cerr.Error()
		}
		p.ctx.Invalidate()
	})
}

// savePassword sets the password typed in the dialog. Removing it is Remove
// Password's: an empty field is a slip.
func (p *Plugin) savePassword() {
	if p.remote.daemonPassword == "" {
		p.remote.passwordErr = "Enter a password, or use Remove Password."
		p.ctx.Invalidate()
		return
	}
	p.updateDaemonPassword(p.remote.daemonPassword)
}

func (p *Plugin) removePassword() { p.updateDaemonPassword("") }

func (p *Plugin) updateDaemonPassword(pw string) {
	cli, err := p.current()
	if err != nil {
		p.remote.passwordErr = err.Error()
		p.ctx.Invalidate()
		return
	}
	kernel.Go(p.ctx, &p.remote.passwordTask, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, cli.SetPassword(ctx, pw)
	}, func(_ struct{}, err error) {
		if err != nil {
			p.remote.passwordErr = err.Error()
			p.ctx.Invalidate()
			return
		}
		p.remote.daemonPassword = ""
		p.remote.passwordErr = ""
		p.remote.passwordOpen = false
		if host := p.activeHost.Get(); host != "" {
			// The connection to it stays open; the next one needs the password.
			p.setHostPassword(host, pw)
		}
		if pw == "" {
			p.host.Toast(ui.Toast{Title: "Remote password removed", Type: "success"})
		} else {
			p.host.Toast(ui.Toast{Title: "Remote password updated", Type: "success"})
		}
		p.ctx.Invalidate()
	})
}

func (p *Plugin) loadProviders() {
	if p.run == nil {
		return
	}
	kernel.Go(p.run, &p.providers.load, func(ctx context.Context) ([]protocol.ProviderInfo, error) {
		cli, err := p.current()
		if err != nil {
			return nil, err
		}
		return cli.Providers(ctx)
	}, func(list []protocol.ProviderInfo, err error) {
		p.providers.loaded = true
		if err != nil {
			p.providers.err = "Could not load providers"
			p.ctx.Invalidate()
			return
		}
		p.providers.err = ""
		p.providers.list = list
		p.ctx.Invalidate()
	})
}

func (p *Plugin) providersSection(c *ui.Context) {
	pal := native.PaletteFor(c)
	native.TextBox(c, &p.providers.query, native.TextBoxOptions{}).Placeholder("Search providers").FillWidth()
	if p.providers.err != "" {
		ui.Text(c, p.providers.err).TextColor(pal.Danger)
	}
	if p.providers.selected != "" {
		ui.Column(c.Key("provider-login")).FillWidth().Gap(8).Children(func() {
			ui.Text(c, p.providers.selected).FontWeight(600).TextColor(pal.Text)
			if p.providers.message != "" {
				ui.Text(c, p.providers.message).TextColor(pal.Muted)
			}
			if p.providers.awaitingAnswer {
				ui.Text(c, p.providers.prompt).TextColor(pal.Text)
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
			native.Button(c, "Cancel", native.ButtonSecondary).OnClick(p.cancelLogin)
		})
		return
	}
	for _, pr := range p.providers.list {
		if !strings.Contains(strings.ToLower(pr.Name+" "+pr.ID), strings.ToLower(p.providers.query)) {
			continue
		}
		c.Key(pr.ID)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, pr.Name).Grow(1).TextColor(pal.Text)
			if pr.Connected {
				ui.Text(c, "Connected · "+pr.Source).TextColor(pal.Muted)
				native.Button(c, "Disconnect", native.ButtonSecondary).OnClick(func() { p.disconnect(pr.ID) })
			} else {
				if pr.SupportsAPIKey {
					native.Button(c, "API key", native.ButtonSecondary).OnClick(func() { p.login(pr.ID, protocol.ProviderAuthAPIKey) })
				}
				if pr.SupportsOAuth {
					native.Button(c, "Sign in", native.ButtonSecondary).OnClick(func() { p.login(pr.ID, protocol.ProviderAuthOAuth) })
				}
			}
		})
	}
}

func (p *Plugin) resetLoginState() {
	p.providers.loginID = ""
	p.providers.selected = ""
	p.providers.answer = ""
	p.providers.awaitingAnswer = false
	p.providers.secret = false
	p.providers.prompt = ""
	p.providers.options = nil
	p.providers.message = ""
	p.providers.busy = false
}

func (p *Plugin) login(id string, kind protocol.ProviderAuthType) {
	p.cancelLogin()
	loginID := uuid.NewString()
	p.providers.loginID = loginID
	p.providers.selected = id
	p.providers.err = ""
	if p.run == nil {
		p.resetLoginState()
		p.providers.err = agent.ErrNotConnected.Error()
		p.ctx.Invalidate()
		return
	}
	p.providers.busy = true
	kernel.Go(p.run, &p.providers.loginTask, func(ctx context.Context) (string, error) {
		cli, err := p.current()
		if err != nil {
			return "", err
		}
		return cli.StartProviderLogin(ctx, protocol.ProviderLoginStartRequest{
			LoginID:    loginID,
			ProviderID: id,
			AuthType:   kind,
		})
	}, func(_ string, err error) {
		if err != nil && p.providers.loginID == loginID {
			p.resetLoginState()
			p.providers.err = "Could not start provider login."
			p.ctx.Invalidate()
		}
	})
}

func (p *Plugin) answerLogin(value string) {
	loginID := p.providers.loginID
	if loginID == "" || p.run == nil {
		return
	}
	p.providers.awaitingAnswer = false
	p.providers.answer = ""
	p.providers.options = nil
	kernel.Go(p.run, &p.providers.answerTask, func(ctx context.Context) (struct{}, error) {
		cli, err := p.current()
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, cli.AnswerProviderLogin(ctx, loginID, value)
	}, func(_ struct{}, err error) {
		if err != nil && p.providers.loginID == loginID {
			p.providers.err = "Could not submit credential response."
			p.ctx.Invalidate()
		}
	})
}

func (p *Plugin) cancelLogin() {
	loginID := p.providers.loginID
	p.resetLoginState()
	if loginID == "" || p.run == nil {
		return
	}
	// The login it ends must not be cancelled or answered meanwhile.
	p.providers.loginTask.Cancel()
	p.providers.answerTask.Cancel()
	// Each cancel has a task of its own: a later login or cancel must not
	// replace it before it reaches the daemon. The connection's scope ends it.
	kernel.Go(p.run, new(kernel.Task), func(ctx context.Context) (struct{}, error) {
		cli, err := p.current()
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, cli.CancelProviderLogin(ctx, loginID)
	}, func(struct{}, error) {})
}

func (p *Plugin) handleProviderAuth(ev *protocol.ProviderAuthEvent) {
	if ev == nil || ev.LoginID == "" || ev.LoginID != p.providers.loginID {
		return
	}
	switch ev.Kind {
	case protocol.ProviderAuthPromptText:
		p.providers.awaitingAnswer = true
		p.providers.answer = ""
		p.providers.options = nil
		p.providers.secret = false
		p.providers.prompt = ev.Message
	case protocol.ProviderAuthPromptSecret, protocol.ProviderAuthPromptCode:
		p.providers.awaitingAnswer = true
		p.providers.answer = ""
		p.providers.options = nil
		p.providers.secret = true
		p.providers.prompt = ev.Message
	case protocol.ProviderAuthPromptSelect:
		p.providers.awaitingAnswer = true
		p.providers.answer = ""
		p.providers.secret = false
		p.providers.prompt = ev.Message
		p.providers.options = slices.Clone(ev.Options)
	case protocol.ProviderAuthURL:
		p.providers.message = ev.Message
		if ev.URL != "" {
			p.host.OpenURL(ev.URL)
		}
	case protocol.ProviderAuthDeviceCode:
		if ev.UserCode != "" {
			p.providers.message = "Enter code " + ev.UserCode
		} else {
			p.providers.message = ev.Message
		}
		if ev.URL != "" {
			p.host.OpenURL(ev.URL)
		}
	case protocol.ProviderAuthInfo, protocol.ProviderAuthProgress:
		p.providers.message = ev.Message
	case protocol.ProviderAuthDone:
		p.resetLoginState()
		p.providers.err = ""
		kernel.Emit(p.ctx, agent.ModelsChanged, struct{}{})
		p.loadProviders()
	case protocol.ProviderAuthError:
		p.resetLoginState()
		if ev.Message != "" {
			p.providers.err = "The provider could not be connected: " + ev.Message
		} else {
			p.providers.err = "The provider could not be connected. Check your credentials and try again."
		}
		p.loadProviders()
	}
	p.ctx.Invalidate()
}

func (p *Plugin) disconnect(id string) {
	if p.run == nil {
		return
	}
	kernel.Go(p.run, &p.providers.logoutTask, func(ctx context.Context) (struct{}, error) {
		cli, err := p.current()
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, cli.LogoutProvider(ctx, id)
	}, func(_ struct{}, err error) {
		if err != nil {
			p.providers.err = "The provider could not be disconnected"
		}
		p.loadProviders()
		p.ctx.Invalidate()
	})
}
