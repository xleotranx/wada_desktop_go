package backend

import (
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
	"github.com/xleotranx/wada-kit/contract/settings"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/native"
	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/contract/agent"
)

type providerForm struct {
	list                                  []dto.ProviderInfo
	loaded                                bool
	query, selected, answer, message, err string
	loginID                               string
	busy, awaitingAnswer, secret          bool
	prompt                                string
	options                               []dto.ProviderSelectOption
	load                                  kernel.Task
	loginTask                             kernel.Task
	answerTask                            kernel.Task
	logoutTask                            kernel.Task
}

func (p *Plugin) contributeSettings(c *kernel.Context) {
	kernel.Contribute(c, settings.Sections, "backend.providers", 11, settings.Section{
		Title:       "Providers",
		Description: "Connect the model providers Wada uses. Credentials stay in your data folder.",
		Render:      p.providersSection,
	})
	kernel.Contribute(c, settings.Sections, "backend.defaults", 12, settings.Section{
		Title:       "Agent Defaults",
		Description: "Scoped instructions, model and mode defaults, Code Mode, and disabled tools across Global, Project, and Workspace.",
		Render:      p.defaultsSection,
	})
	c.OnDispose(func() {
		p.resetLoginState()
		p.providers.load.Cancel()
		p.providers.loginTask.Cancel()
		p.providers.answerTask.Cancel()
		p.providers.logoutTask.Cancel()
		p.defaults.cancel()
	})
}

func (p *Plugin) loadProviders() {
	if p.run == nil {
		return
	}
	kernel.Go(p.run, &p.providers.load, func(ctx context.Context) ([]dto.ProviderInfo, error) {
		h, err := p.current()
		if err != nil {
			return nil, err
		}
		return h.Providers(ctx)
	}, func(list []dto.ProviderInfo, err error) {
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
					native.Button(c, "API key", native.ButtonSecondary).OnClick(func() { p.login(pr.ID, dto.ProviderAuthAPIKey) })
				}
				if pr.SupportsOAuth {
					native.Button(c, "Sign in", native.ButtonSecondary).OnClick(func() { p.login(pr.ID, dto.ProviderAuthOAuth) })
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

func (p *Plugin) login(id string, kind dto.ProviderAuthType) {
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
		h, err := p.current()
		if err != nil {
			return "", err
		}
		return h.StartProviderLogin(ctx, dto.ProviderLoginStartRequest{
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
		h, err := p.current()
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, h.AnswerProviderLogin(ctx, loginID, value)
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
	// replace it before it reaches the backend. The connection's scope ends it.
	kernel.Go(p.run, new(kernel.Task), func(ctx context.Context) (struct{}, error) {
		h, err := p.current()
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, h.CancelProviderLogin(ctx, loginID)
	}, func(struct{}, error) {})
}

func (p *Plugin) handleProviderAuth(ev *dto.ProviderAuthEvent) {
	if ev == nil || ev.LoginID == "" || ev.LoginID != p.providers.loginID {
		return
	}
	switch ev.Kind {
	case dto.ProviderAuthPromptText:
		p.providers.awaitingAnswer = true
		p.providers.answer = ""
		p.providers.options = nil
		p.providers.secret = false
		p.providers.prompt = ev.Message
	case dto.ProviderAuthPromptSecret, dto.ProviderAuthPromptCode:
		p.providers.awaitingAnswer = true
		p.providers.answer = ""
		p.providers.options = nil
		p.providers.secret = true
		p.providers.prompt = ev.Message
	case dto.ProviderAuthPromptSelect:
		p.providers.awaitingAnswer = true
		p.providers.answer = ""
		p.providers.secret = false
		p.providers.prompt = ev.Message
		p.providers.options = slices.Clone(ev.Options)
	case dto.ProviderAuthURL:
		p.providers.message = ev.Message
		if ev.URL != "" {
			p.shellHost.OpenURL(ev.URL)
		}
	case dto.ProviderAuthDeviceCode:
		if ev.UserCode != "" {
			p.providers.message = "Enter code " + ev.UserCode
		} else {
			p.providers.message = ev.Message
		}
		if ev.URL != "" {
			p.shellHost.OpenURL(ev.URL)
		}
	case dto.ProviderAuthInfo, dto.ProviderAuthProgress:
		p.providers.message = ev.Message
	case dto.ProviderAuthDone:
		p.resetLoginState()
		p.providers.err = ""
		kernel.Emit(p.ctx, agent.ModelsChanged, struct{}{})
		p.loadProviders()
	case dto.ProviderAuthError:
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
		h, err := p.current()
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, h.LogoutProvider(ctx, id)
	}, func(_ struct{}, err error) {
		if err != nil {
			p.providers.err = "The provider could not be disconnected"
		}
		p.loadProviders()
		p.ctx.Invalidate()
	})
}
