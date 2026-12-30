package pig

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/google/uuid"
	"wada-desktop-go/internal/backend/dto"
)

type providerLogin struct {
	cancel context.CancelFunc
	reply  chan string
}

// Providers lists registered AI model providers and their current credential state.
func (r *Runtime) Providers(ctx context.Context) ([]dto.ProviderInfo, error) {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var list []dto.ProviderInfo
	for _, pr := range e.models.GetProviders() {
		item := dto.ProviderInfo{
			ID:             pr.ID,
			Name:           pr.Name,
			SupportsAPIKey: pr.Auth.APIKey != nil,
			SupportsOAuth:  pr.Auth.OAuth != nil,
		}
		if auth, err := e.models.CheckAuth(ctx, pr.ID); err == nil && auth != nil {
			item.Connected = true
			item.Source = string(auth.Source)
		}
		list = append(list, item)
	}
	slices.SortFunc(list, func(a, b dto.ProviderInfo) int {
		if a.Connected != b.Connected {
			if a.Connected {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return list, nil
}

// StartProviderLogin begins an interactive provider authentication flow and streams
// prompts and status notices as EventProviderAuth events keyed by loginID.
func (r *Runtime) StartProviderLogin(ctx context.Context, req dto.ProviderLoginStartRequest) (string, error) {
	e, release, err := r.acquire()
	if err != nil {
		release()
		return "", err
	}
	if err := ctx.Err(); err != nil {
		release()
		return "", err
	}
	if req.ProviderID == "" {
		release()
		return "", errors.New("providerId is required")
	}
	var authType ai.AuthType
	switch req.AuthType {
	case dto.ProviderAuthAPIKey:
		authType = ai.CredentialAPIKey
	case dto.ProviderAuthOAuth:
		authType = ai.CredentialOAuth
	default:
		release()
		return "", errors.New("unsupported provider auth type")
	}

	loginID := req.LoginID
	if loginID == "" {
		loginID = uuid.NewString()
	}
	loginCtx, cancel := context.WithCancel(e.ctx)
	state := &providerLogin{cancel: cancel}

	e.loginsMu.Lock()
	if _, exists := e.logins[loginID]; exists {
		e.loginsMu.Unlock()
		cancel()
		release()
		return "", errors.New("login session already active")
	}
	e.logins[loginID] = state
	e.loginsMu.Unlock()

	if !e.spawn(func(_ context.Context) {
		defer release()
		defer func() {
			cancel()
			e.loginsMu.Lock()
			if cur := e.logins[loginID]; cur == state {
				delete(e.logins, loginID)
			}
			e.loginsMu.Unlock()
		}()
		interaction := ai.AuthInteraction{
			Prompt: func(pctx context.Context, prompt ai.AuthPrompt) (string, error) {
				reply := make(chan string, 1)
				e.loginsMu.Lock()
				state.reply = reply
				e.loginsMu.Unlock()
				defer func() {
					e.loginsMu.Lock()
					if state.reply == reply {
						state.reply = nil
					}
					e.loginsMu.Unlock()
				}()

				ev := dto.ProviderAuthEvent{
					LoginID:    loginID,
					ProviderID: req.ProviderID,
				}
				switch p := prompt.(type) {
				case ai.AuthTextPrompt:
					ev.Kind = dto.ProviderAuthPromptText
					ev.Message = p.Message
				case ai.AuthSecretPrompt:
					ev.Kind = dto.ProviderAuthPromptSecret
					ev.Message = p.Message
				case ai.AuthManualCodePrompt:
					ev.Kind = dto.ProviderAuthPromptCode
					ev.Message = p.Message
				case ai.AuthSelectPrompt:
					ev.Kind = dto.ProviderAuthPromptSelect
					ev.Message = p.Message
					for _, opt := range p.Options {
						ev.Options = append(ev.Options, dto.ProviderSelectOption{
							ID:    opt.ID,
							Label: opt.Label,
						})
					}
				}
				e.emit(dto.Event{
					Kind:         dto.EventProviderAuth,
					ProviderAuth: &ev,
				})

				select {
				case ans := <-reply:
					return ans, nil
				case <-pctx.Done():
					return "", pctx.Err()
				case <-loginCtx.Done():
					return "", context.Canceled
				}
			},
			Notify: func(event ai.AuthEvent) {
				ev := dto.ProviderAuthEvent{
					LoginID:    loginID,
					ProviderID: req.ProviderID,
				}
				switch n := event.(type) {
				case ai.AuthURLEvent:
					ev.Kind = dto.ProviderAuthURL
					ev.URL = n.URL
					ev.Message = n.Instructions
				case ai.AuthDeviceCodeEvent:
					ev.Kind = dto.ProviderAuthDeviceCode
					ev.URL = n.VerificationURI
					ev.UserCode = n.UserCode
					ev.Message = "Enter code " + n.UserCode
				case ai.AuthInfoEvent:
					ev.Kind = dto.ProviderAuthInfo
					ev.Message = n.Message
				case ai.AuthProgressEvent:
					ev.Kind = dto.ProviderAuthProgress
					ev.Message = n.Message
				default:
					return
				}
				e.emit(dto.Event{
					Kind:         dto.EventProviderAuth,
					ProviderAuth: &ev,
				})
			},
		}

		_, loginErr := e.models.Login(loginCtx, req.ProviderID, authType, interaction)
		if loginErr == nil {
			e.emit(dto.Event{
				Kind: dto.EventProviderAuth,
				ProviderAuth: &dto.ProviderAuthEvent{
					LoginID:    loginID,
					ProviderID: req.ProviderID,
					Kind:       dto.ProviderAuthDone,
				},
			})
			e.emit(dto.Event{Kind: dto.EventModelsChanged})
			return
		}
		if !errors.Is(loginErr, context.Canceled) {
			e.emit(dto.Event{
				Kind: dto.EventProviderAuth,
				ProviderAuth: &dto.ProviderAuthEvent{
					LoginID:    loginID,
					ProviderID: req.ProviderID,
					Kind:       dto.ProviderAuthError,
					Message:    loginErr.Error(),
				},
			})
		}
	}) {
		e.loginsMu.Lock()
		delete(e.logins, loginID)
		e.loginsMu.Unlock()
		cancel()
		release()
		return "", ErrNotConnected
	}

	return loginID, nil
}

// AnswerProviderLogin delivers user input to a waiting provider login prompt.
func (r *Runtime) AnswerProviderLogin(ctx context.Context, loginID, value string) error {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.loginsMu.Lock()
	state := e.logins[loginID]
	var ch chan string
	if state != nil {
		ch = state.reply
	}
	e.loginsMu.Unlock()
	if state == nil || ch == nil {
		return errors.New("provider login prompt is not active")
	}
	select {
	case ch <- value:
		return nil
	default:
		return errors.New("provider login prompt already answered")
	}
}

// CancelProviderLogin aborts an in-flight provider login session.
func (r *Runtime) CancelProviderLogin(ctx context.Context, loginID string) error {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.loginsMu.Lock()
	state := e.logins[loginID]
	if state != nil {
		delete(e.logins, loginID)
	}
	e.loginsMu.Unlock()
	if state != nil {
		state.cancel()
	}
	return nil
}

// LogoutProvider disconnects a provider's stored credentials.
func (r *Runtime) LogoutProvider(ctx context.Context, providerID string) error {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.models.Logout(ctx, providerID); err != nil {
		return err
	}
	e.emit(dto.Event{Kind: dto.EventModelsChanged})
	return nil
}
