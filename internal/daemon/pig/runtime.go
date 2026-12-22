// Package pig runs the embedded PiG coding-agent SDK headlessly inside wadad,
// decoupled from desktop UI frameworks and emitting protocol events.
package pig

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"github.com/Pi-in-Go/PiG/coding"
	"wada-desktop-go/internal/protocol"
)

// ErrNotSent indicates validation refused Send before reaching the model.
var ErrNotSent = errors.New("the message was not sent")

// ErrNotFound reports a conversation the runtime doesn't have.
var ErrNotFound = errors.New("the PiG conversation was not found")

// ErrNotConnected indicates the runtime has been closed.
var ErrNotConnected = errors.New("the agent runtime is closed")

// Options configures a headless PiG runtime.
type Options struct {
	Root string
	// ChiefTools gives a top-level conversation's extra tools; contextFn
	// reports that conversation's session, folder and mode at call time.
	ChiefTools func(contextFn func() ChiefContext) []Tool
	// ConfigResolver optionally resolves the 4-level scoped config cascade
	// (global -> project -> workspace -> session) for instructions, defaults,
	// disabled tools, and codemode.
	ConfigResolver func(ctx context.Context, sessionID, dir string) (protocol.EffectiveConfig, error)
}

// ChiefContext is the conversation a Chief tool call runs in.
type ChiefContext struct {
	SessionID string
	Dir       string
	// FullAccess reports whether the conversation works without approvals.
	FullAccess bool
}

// Runtime owns a headless PiG durable engine and its lifecycle.
type Runtime struct {
	origin string
	cancel context.CancelFunc
	events <-chan protocol.Event
	mu     sync.Mutex
	engine *engine
}

// New initializes a headless PiG durable runtime rooted at opts.Root.
func New(ctx context.Context, opts Options) (*Runtime, error) {
	absRoot, err := filepath.Abs(opts.Root)
	if err != nil {
		return nil, err
	}
	rctx, cancel := context.WithCancel(ctx)
	r := &Runtime{
		origin: "pig " + absRoot,
		cancel: cancel,
	}
	spawn := func(fn func(context.Context)) bool {
		if rctx.Err() != nil {
			return false
		}
		go fn(rctx)
		return true
	}
	instructions := "You are Wada, a focused software engineering assistant and Chief Agent. Read the codebase before editing, make minimal verified changes, and use the selected workspace folder. For multi-part or parallel engineering tasks, you can also create workspaces in isolated Git worktrees and spawn/supervise worker agents in them (embedded PiG, Claude Code, Codex, or ACP harnesses) via your orchestration tools."
	e, err := newEngine(rctx, absRoot, instructions, opts.ChiefTools, spawn)
	if err != nil {
		cancel()
		return nil, err
	}
	e.configResolver = opts.ConfigResolver
	e.modelsChanged = func() {
		e.emit(protocol.Event{Kind: protocol.EventModelsChanged})
	}
	off := e.models.SetChangeListener(e.modelsChanged)
	e.offModels = off
	r.events = e.events
	r.engine = e
	return r, nil
}

// Origin returns the backend origin identifier for this PiG storage root.
func (r *Runtime) Origin() string { return r.origin }

// ModelRuntime exposes PiG's ModelRuntime (used by tests to register faux providers).
func (r *Runtime) ModelRuntime() *coding.ModelRuntime {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.engine == nil {
		return nil
	}
	return r.engine.models
}

// Events returns the stream of normalized protocol events produced by this runtime.
func (r *Runtime) Events() <-chan protocol.Event {
	return r.events
}

// Close cancels active turns, drains workers, and closes SDK resources.
func (r *Runtime) Close() error {
	r.cancel()
	r.mu.Lock()
	e := r.engine
	r.engine = nil
	r.mu.Unlock()
	if e != nil {
		e.close()
	}
	return nil
}

func (r *Runtime) acquire() (*engine, func(), error) {
	r.mu.Lock()
	e := r.engine
	r.mu.Unlock()
	if e == nil || e.ctx.Err() != nil {
		return nil, func() {}, ErrNotConnected
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx.Err() != nil {
		return nil, func() {}, ErrNotConnected
	}
	e.active.Add(1)
	return e, func() { e.active.Done() }, nil
}
