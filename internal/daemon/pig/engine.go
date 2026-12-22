package pig

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Pi-in-Go/PiG/ai"
	_ "github.com/Pi-in-Go/PiG/ai/all"
	cm "github.com/Pi-in-Go/PiG/codemode"
	"github.com/Pi-in-Go/PiG/coding"
	"github.com/Pi-in-Go/PiG/durable"
	durablecodemode "github.com/Pi-in-Go/PiG/durable/codemode"
	durableenv "github.com/Pi-in-Go/PiG/durable/env"
	envnode "github.com/Pi-in-Go/PiG/durable/env/node"
	durableharness "github.com/Pi-in-Go/PiG/durable/harness"
	durablesqlite "github.com/Pi-in-Go/PiG/durable/storage/sqlite"
	sqlitenode "github.com/Pi-in-Go/PiG/durable/storage/sqlite/node"
	durabletools "github.com/Pi-in-Go/PiG/durable/tools"
	"wada-desktop-go/internal/protocol"
)

type blobState struct {
	JSON string `json:"json"`
}

var (
	indexDoc = durable.DefineDoc(durable.DocDefinition[blobState]{
		CommonDocDefinition: durable.CommonDocDefinition[blobState]{
			Kind:           "wada.index",
			Version:        1,
			Initial:        func() blobState { return blobState{JSON: "{}"} },
			CheckpointWhen: func(blobState, []durable.Op, durable.CheckpointInfo) bool { return false },
		},
		DocumentSemantics: durable.DocumentSemantics{Scope: durable.ScopeSession},
	})

	metaDoc = durable.DefineDoc(durable.DocDefinition[blobState]{
		CommonDocDefinition: durable.CommonDocDefinition[blobState]{
			Kind:           "wada.meta",
			Version:        1,
			Initial:        func() blobState { return blobState{JSON: "{}"} },
			CheckpointWhen: func(blobState, []durable.Op, durable.CheckpointInfo) bool { return false },
		},
		DocumentSemantics: durable.DocumentSemantics{
			Scope:   durable.ScopeConversation,
			History: durable.HistoryLatest,
			Fork:    durable.ForkCurrent,
		},
	})

	approvalsDoc = durable.DefineDoc(durable.DocDefinition[blobState]{
		CommonDocDefinition: durable.CommonDocDefinition[blobState]{
			Kind:           "wada.approvals",
			Version:        1,
			Initial:        func() blobState { return blobState{JSON: "{}"} },
			CheckpointWhen: func(blobState, []durable.Op, durable.CheckpointInfo) bool { return false },
		},
		DocumentSemantics: durable.DocumentSemantics{Scope: durable.ScopeSession},
	})
)

type indexState struct {
	Sessions map[string]durable.ConversationId `json:"sessions"`
}

type record struct {
	Session      protocol.Session      `json:"session"`
	HasMessages  bool                  `json:"hasMessages,omitempty"`
	ChangesError string                `json:"changesError,omitempty"`
	Mode         string                `json:"mode"`
	Parent       string                `json:"parent,omitempty"`
	Policy       *protocol.ToolPolicy  `json:"policy,omitempty"`
	Attachments  map[string]attachment `json:"attachments,omitempty"`
	Allowed      map[string]bool       `json:"allowed,omitempty"`
	Deleted      bool                  `json:"deleted,omitempty"`
}

type attachment struct {
	Text  string          `json:"text"`
	Files []protocol.File `json:"files,omitempty"`
}

type conversation struct {
	lifetime   sync.RWMutex
	ops        sync.Mutex
	captureMu  sync.Mutex
	capture    *mutationCapture
	mu         sync.Mutex
	convID     durable.ConversationId
	conv       durableharness.Conversation
	obs        durable.Observation[durableharness.ConversationView]
	rec        record
	deleted    bool
	translator translator
}

var storageLocks sync.Map // storage root -> *sync.Mutex

type engine struct {
	search         fileIndex
	history        historyCache
	storageLock    *sync.Mutex
	active         sync.WaitGroup
	turns          sync.WaitGroup
	ctx            context.Context
	root           string
	spawn          func(func(context.Context)) bool
	models         *coding.ModelRuntime
	offModels      func()
	services       *coding.AgentSessionServices
	storage        *durablesqlite.SqliteStorage
	sandbox        *cm.Sandbox
	reg            durableharness.Registry
	harness        durableharness.Harness
	rootConv       durableharness.Conversation
	chiefExt       *durable.Extension
	chiefInstalled bool
	events         chan protocol.Event
	eventMu        sync.Mutex
	eventQueue     []protocol.Event
	eventNotify    chan struct{}
	eventClosed    bool
	eventDone      chan struct{}
	instructions   string
	configResolver func(ctx context.Context, sessionID, dir string) (protocol.EffectiveConfig, error)
	modelsChanged  func()
	chiefTools     func(contextFn func() ChiefContext) []Tool
	// replyMu makes approval replies one at a time, so one decision is
	// signalled per request.
	replyMu    sync.Mutex
	mu         sync.Mutex
	closed     bool
	sessions   map[string]*conversation
	byConvID   map[durable.ConversationId]*conversation
	dialogs    map[string]*interactionWait
	loginsMu   sync.Mutex
	logins     map[string]*providerLogin
	dirLocksMu sync.Mutex
	dirLocks   map[string]*sync.Mutex
	dirRepos   map[string]string
}

func writeBlob(tx durable.Tx, token durable.DocToken[blobState], v any, args ...any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	draft, err := durable.TxDoc[blobState](tx, token, args...)
	if err != nil {
		return err
	}
	return draft.Set("json", string(data))
}

func readBlob[T any](ctx context.Context, reader durable.DocumentReader, token durable.DocToken[blobState], args ...any) (T, bool, error) {
	var zero T
	snap, err := durable.Snapshot[blobState](ctx, reader, token, args...)
	if err != nil || snap == nil || snap.JSON == "" || snap.JSON == "{}" {
		return zero, false, err
	}
	var out T
	if err := json.Unmarshal([]byte(snap.JSON), &out); err != nil {
		return zero, false, err
	}
	return out, true, nil
}

// mutationLock is the lock for tracking changes under dir. It belongs to
// dir's Git repository, so conversations in a repository and in its
// subfolders take the same one.
func (e *engine) mutationLock(ctx context.Context, dir string) *sync.Mutex {
	dir = filepath.Clean(dir)
	e.dirLocksMu.Lock()
	key, known := e.dirRepos[dir]
	e.dirLocksMu.Unlock()
	if !known {
		key = dir
		gctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		out, err := exec.CommandContext(gctx, "git", "-C", dir, "rev-parse", "--show-toplevel").Output()
		cancel()
		if top := strings.TrimSpace(string(out)); err == nil && top != "" {
			key = filepath.Clean(top)
		}
	}
	e.dirLocksMu.Lock()
	defer e.dirLocksMu.Unlock()
	if e.dirRepos == nil {
		e.dirRepos = map[string]string{}
	}
	if !known && ctx.Err() == nil {
		e.dirRepos[dir] = key
	}
	if e.dirLocks == nil {
		e.dirLocks = map[string]*sync.Mutex{}
	}
	l := e.dirLocks[key]
	if l == nil {
		l = &sync.Mutex{}
		e.dirLocks[key] = l
	}
	return l
}

func newEngine(ctx context.Context, root, instructions string, chiefTools func(func() ChiefContext) []Tool, spawn func(func(context.Context)) bool) (*engine, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	lock, _ := storageLocks.LoadOrStore(root, new(sync.Mutex))
	storageLock := lock.(*sync.Mutex)
	storageLock.Lock()
	succeeded := false
	defer func() {
		if !succeeded {
			storageLock.Unlock()
		}
	}()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Join(root, "baselines"), 0o700); err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	svcs, err := coding.CreateAgentSessionServices(coding.CreateAgentSessionServicesOptions{
		CWD:                home,
		AgentDir:           filepath.Join(root, "agent"),
		ModelRuntimeSignal: ctx,
	})
	if err != nil {
		return nil, err
	}
	dbPath := filepath.Join(root, "durable.sqlite")
	store, err := sqlitenode.OpenNodeSqliteStorage(dbPath, sqlitenode.NodeSqliteStorageOptions{})
	if err != nil {
		svcs.Close()
		return nil, err
	}

	e := &engine{
		storageLock:  storageLock,
		ctx:          ctx,
		root:         root,
		spawn:        spawn,
		models:       svcs.ModelRuntime(),
		services:     svcs,
		storage:      store,
		events:       make(chan protocol.Event, 256),
		eventNotify:  make(chan struct{}, 1),
		eventDone:    make(chan struct{}),
		instructions: instructions,
		chiefTools:   chiefTools,
		sessions:     map[string]*conversation{},
		byConvID:     map[durable.ConversationId]*conversation{},
		dialogs:      map[string]*interactionWait{},
		logins:       map[string]*providerLogin{},
		dirLocks:     map[string]*sync.Mutex{},
	}
	go e.pumpEvents()

	reg := durableharness.CreateRegistry()
	if err := reg.Install(durabletools.CodingTools); err != nil {
		e.cleanupFailedInit()
		return nil, err
	}
	sb, err := cm.NewSandbox(cm.SandboxOptions{
		CacheDir:    filepath.Join(root, "codemode-cache"),
		Interpreter: os.Getenv("WADA_CODEMODE_INTERPRETER") == "1",
	})
	if err != nil {
		e.cleanupFailedInit()
		return nil, err
	}
	e.sandbox = sb
	modelsOff := false
	if err := reg.Install(durablecodemode.CreateExtension(durablecodemode.ToolOptions{
		Sandbox: sb,
		Models:  &modelsOff,
	})); err != nil {
		e.cleanupFailedInit()
		return nil, err
	}
	untagged := false
	sysPrompt := instructions
	if sysPrompt == "" {
		sysPrompt = "You are Wada, a focused software engineering assistant. Read the codebase before editing and verify your changes."
	}
	if err := reg.Install(&durable.Extension{
		Name: "wada.system",
		Sections: []*durable.PromptSection{{
			Key: "wada-instructions",
			Tag: &untagged,
			Render: func(rctx context.Context, input durable.PromptInput) (*string, error) {
				sid, dir := "", ""
				e.mu.Lock()
				if c := e.byConvID[input.ConversationId]; c != nil {
					c.mu.Lock()
					sid = c.rec.Session.ID
					dir = c.rec.Session.Directory
					c.mu.Unlock()
				}
				resolver := e.configResolver
				e.mu.Unlock()
				s := sysPrompt
				if resolver != nil {
					eff, err := resolver(rctx, sid, dir)
					if err != nil {
						return nil, err
					}
					if eff.Instructions != "" {
						s = sysPrompt + "\n\n" + eff.Instructions
					}
				}
				return &s, nil
			},
		}},
	}); err != nil {
		e.cleanupFailedInit()
		return nil, err
	}
	if err := reg.Install(e.approvalsExtension()); err != nil {
		e.cleanupFailedInit()
		return nil, err
	}
	e.reg = reg

	h, err := durableharness.OpenHarness(ctx, store, durableharness.HarnessOptions{
		Models:   e.models,
		Registry: reg,
		Env:      e.buildEnv,
		Settings: e.harnessSettings,
	})
	if err != nil {
		e.cleanupFailedInit()
		return nil, err
	}
	e.harness = h

	rootConv, err := h.Root(ctx, nil)
	if err != nil {
		_ = h.Close(context.Background())
		e.cleanupFailedInit()
		return nil, err
	}
	e.rootConv = rootConv

	e.spawn = func(work func(context.Context)) bool {
		e.mu.Lock()
		if e.closed || e.ctx.Err() != nil {
			e.mu.Unlock()
			return false
		}
		e.turns.Add(1)
		e.mu.Unlock()
		if !spawn(func(ctx context.Context) { defer e.turns.Done(); work(ctx) }) {
			e.turns.Done()
			return false
		}
		return true
	}

	if err := e.loadConversations(ctx); err != nil {
		_ = h.Close(context.Background())
		e.cleanupFailedInit()
		return nil, err
	}

	h.Resume()
	succeeded = true
	return e, nil
}

func (e *engine) cleanupFailedInit() {
	e.stopEventPump()
	if e.sandbox != nil {
		_ = e.sandbox.Close()
	}
	if e.storage != nil {
		_ = e.storage.Close(context.Background())
	}
	if e.services != nil {
		e.services.Close()
	}
}

func (e *engine) harnessSettings() *durableharness.HarnessSettings {
	retryEnabled := false
	partialMs := float64(30)
	outputMs := float64(50)
	return &durableharness.HarnessSettings{
		ToolExecution: durable.ToolExecutionSequential,
		Retry:         &durableharness.RetryPolicyPatch{Enabled: &retryEnabled},
		Progress: &durableharness.ProgressPolicyPatch{
			PartialIntervalMs: &partialMs,
			OutputIntervalMs:  &outputMs,
		},
	}
}

func (e *engine) buildEnv(_ context.Context, target durableharness.EnvTarget) (durableenv.ExecutionEnv, error) {
	cwd := ""
	if target.Cwd != nil && *target.Cwd != "" {
		cwd = *target.Cwd
	}
	if cwd == "" {
		e.mu.Lock()
		if c := e.byConvID[target.ConversationId]; c != nil {
			c.mu.Lock()
			cwd = c.rec.Session.Directory
			c.mu.Unlock()
		}
		e.mu.Unlock()
	}
	if cwd == "" {
		cwd, _ = os.UserHomeDir()
	}
	return envnode.NewNodeExecutionEnv(envnode.NodeExecutionEnvOptions{Cwd: cwd}), nil
}

func (e *engine) loadConversations(ctx context.Context) error {
	idx, ok, err := readBlob[indexState](ctx, e.harness, indexDoc)
	if err != nil {
		return err
	}
	if !ok || len(idx.Sessions) == 0 {
		return nil
	}
	for sid, cid := range idx.Sessions {
		if !validID(sid) {
			continue
		}
		conv, err := e.harness.Conversation(ctx, cid)
		if err != nil || conv == nil {
			continue
		}
		rec, hasMeta, err := readBlob[record](ctx, e.harness, metaDoc, cid)
		if err != nil || !hasMeta || rec.Deleted {
			continue
		}
		if rec.Session.ID == "" {
			rec.Session.ID = sid
		}
		if rec.Attachments == nil {
			rec.Attachments = map[string]attachment{}
		}
		if rec.Allowed == nil {
			rec.Allowed = map[string]bool{}
		}
		c := &conversation{
			convID: cid,
			conv:   conv,
			rec:    rec,
		}
		c.translator.session = sid
		e.mu.Lock()
		e.sessions[sid] = c
		e.byConvID[cid] = c
		e.mu.Unlock()
		if err := e.attachObserver(ctx, c); err != nil {
			return err
		}
	}
	return nil
}

func (e *engine) ensureChiefExtension() error {
	e.mu.Lock()
	if e.chiefInstalled || e.chiefTools == nil {
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()

	ext := e.chiefExtension()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.chiefInstalled {
		return nil
	}
	if ext != nil {
		if err := e.reg.Install(ext); err != nil {
			return err
		}
		e.chiefExt = ext
	}
	e.chiefInstalled = true
	return nil
}

func (e *engine) chiefContextFor(convID durable.ConversationId) ChiefContext {
	e.mu.Lock()
	c := e.byConvID[convID]
	e.mu.Unlock()
	if c == nil {
		return ChiefContext{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return ChiefContext{
		SessionID:  c.rec.Session.ID,
		Dir:        c.rec.Session.Directory,
		FullAccess: c.rec.Mode == modeFull,
	}
}

func validID(id string) bool {
	return id != "" && id != "." && id != ".." && filepath.Base(id) == id && !filepath.IsAbs(id)
}

// emit enqueues an event without blocking the caller (required for durable
// Watch/Observer Advance callbacks per PiG D224).
func (e *engine) emit(ev protocol.Event) {
	e.eventMu.Lock()
	if e.eventClosed {
		e.eventMu.Unlock()
		return
	}
	e.eventQueue = append(e.eventQueue, ev)
	e.eventMu.Unlock()
	select {
	case e.eventNotify <- struct{}{}:
	default:
	}
}

func (e *engine) pumpEvents() {
	defer close(e.eventDone)
	defer close(e.events)
	for {
		e.eventMu.Lock()
		if len(e.eventQueue) == 0 {
			if e.eventClosed {
				e.eventMu.Unlock()
				return
			}
			e.eventMu.Unlock()
			select {
			case <-e.eventNotify:
				continue
			case <-e.ctx.Done():
				return
			}
		}
		ev := e.eventQueue[0]
		e.eventQueue = e.eventQueue[1:]
		e.eventMu.Unlock()
		select {
		case e.events <- ev:
		case <-e.ctx.Done():
			return
		}
	}
}

func (e *engine) stopEventPump() {
	e.eventMu.Lock()
	e.eventClosed = true
	e.eventMu.Unlock()
	select {
	case e.eventNotify <- struct{}{}:
	default:
	}
	<-e.eventDone
}

func (e *engine) close() {
	defer e.storageLock.Unlock()
	if e.offModels != nil {
		e.offModels()
	}
	e.loginsMu.Lock()
	for id, login := range e.logins {
		login.cancel()
		delete(e.logins, id)
	}
	e.loginsMu.Unlock()

	e.mu.Lock()
	e.closed = true
	all := make([]*conversation, 0, len(e.sessions))
	for _, c := range e.sessions {
		all = append(all, c)
	}
	e.mu.Unlock()
	for _, c := range all {
		c.mu.Lock()
		obs := c.obs
		c.obs = nil
		c.mu.Unlock()
		if obs != nil {
			obs.Detach()
		}
	}

	e.active.Wait()
	e.turns.Wait()

	if e.harness != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = e.harness.Close(closeCtx)
		cancel()
	}
	if e.sandbox != nil {
		_ = e.sandbox.Close()
	}
	if e.storage != nil {
		_ = e.storage.Close(context.Background())
	}
	if e.services != nil {
		e.services.Close()
	}
	e.stopEventPump()
}

func cloneRecord(r record) record {
	out := r
	if r.Attachments != nil {
		out.Attachments = make(map[string]attachment, len(r.Attachments))
		for k, v := range r.Attachments {
			v.Files = append([]protocol.File(nil), v.Files...)
			out.Attachments[k] = v
		}
	}
	out.Allowed = maps.Clone(r.Allowed)
	if r.Policy != nil {
		p := protocol.ToolPolicy{
			Allow: append([]protocol.ToolKind(nil), r.Policy.Allow...),
			Deny:  append([]protocol.ToolKind(nil), r.Policy.Deny...),
		}
		out.Policy = &p
	}
	return out
}

func (e *engine) get(id string) (*conversation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.sessions[id]
	if c == nil {
		return nil, ErrNotFound
	}
	return c, nil
}

func (e *engine) saveMeta(ctx context.Context, c *conversation, rec record) error {
	_, err := c.conv.Commit(ctx, func(tx durable.Tx) (any, error) {
		return nil, writeBlob(tx, metaDoc, rec, c.convID)
	})
	return err
}

func (e *engine) saveIndex(ctx context.Context, mutate func(idx *indexState)) error {
	_, err := e.rootConv.Commit(ctx, func(tx durable.Tx) (any, error) {
		idx := indexState{Sessions: map[string]durable.ConversationId{}}
		draft, err := durable.TxDoc[blobState](tx, indexDoc)
		if err != nil {
			return nil, err
		}
		if s, ok := draft.Get("json").(string); ok && s != "" && s != "{}" {
			_ = json.Unmarshal([]byte(s), &idx)
		}
		if idx.Sessions == nil {
			idx.Sessions = map[string]durable.ConversationId{}
		}
		mutate(&idx)
		data, err := json.Marshal(idx)
		if err != nil {
			return nil, err
		}
		return nil, draft.Set("json", string(data))
	})
	return err
}

func (e *engine) resolveModel(ref protocol.ModelRef) *ai.Model {
	if !ref.IsZero() {
		return e.models.GetModel(ref.Provider, ref.ID)
	}
	settings := e.services.Settings()
	if m := e.models.GetModel(settings.DefaultProvider, settings.DefaultModel); m != nil {
		return m
	}
	models, err := e.models.GetAllAvailable(e.ctx)
	if err == nil {
		for _, m := range models {
			if chat, ok := m.(*ai.Model); ok {
				return chat
			}
		}
	}
	return nil
}

func (e *engine) isBusy(ctx context.Context, c *conversation) (bool, error) {
	live, err := durable.Snapshot[durableharness.LiveState](ctx, e.harness, durableharness.LiveDoc, c.convID)
	if err != nil || live == nil {
		return false, err
	}
	return live.Run != nil, nil
}
