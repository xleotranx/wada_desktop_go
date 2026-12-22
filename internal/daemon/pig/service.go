package pig

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/Pi-in-Go/PiG/durable"
	durableharness "github.com/Pi-in-Go/PiG/durable/harness"
	"github.com/google/uuid"
	"wada-desktop-go/internal/protocol"
)

func (r *Runtime) Modes(context.Context) ([]protocol.Mode, error) {
	if _, release, err := r.acquire(); err != nil {
		release()
		return nil, err
	} else {
		release()
	}
	return []protocol.Mode{
		{ID: modeAsk, Name: "Ask before changes", Description: "Read and search code freely; ask before editing files or running shell commands."},
		{ID: modeFull, Name: "Work independently", Description: "Read, edit files and run commands in the selected workspace without individual approvals."},
	}, nil
}

// SessionMode is the mode the conversation's next message runs in unless the
// message selects another.
func (r *Runtime) SessionMode(ctx context.Context, id string) (string, error) {
	_, c, release, err := r.acquireConversation(id)
	defer release()
	if err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return cmp.Or(c.rec.Mode, modeAsk), nil
}

func validMode(mode string) bool { return mode == "" || mode == modeAsk || mode == modeFull }

func (r *Runtime) Create(ctx context.Context, req protocol.CreateSessionRequest) (protocol.Session, error) {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return protocol.Session{}, err
	}
	return e.create(ctx, req, "", nil)
}

func (r *Runtime) Spawn(ctx context.Context, req protocol.SpawnRequest) (protocol.Session, error) {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return protocol.Session{}, err
	}
	if _, err = e.get(req.Parent); err != nil {
		return protocol.Session{}, err
	}
	policy := protocol.ToolPolicy{Allow: slices.Clone(req.Policy.Allow), Deny: slices.Clone(req.Policy.Deny)}
	return e.create(ctx, protocol.CreateSessionRequest{Title: req.Name, Directory: req.Directory, Model: req.Model, Mode: req.Mode}, req.Parent, &policy)
}

func (e *engine) create(ctx context.Context, req protocol.CreateSessionRequest, parent string, policy *protocol.ToolPolicy) (protocol.Session, error) {
	if err := ctx.Err(); err != nil {
		return protocol.Session{}, err
	}
	if !validMode(req.Mode) {
		return protocol.Session{}, errors.New("unknown access mode")
	}
	dir := req.Directory
	if dir == "" {
		dir = filepath.Join(filepath.Dir(e.root), "workspaces", "inbox")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return protocol.Session{}, err
		}
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return protocol.Session{}, err
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return protocol.Session{}, errors.New("the conversation folder is not available")
	}
	mode := req.Mode
	modelRefReq := req.Model
	if e.configResolver != nil {
		eff, err := e.configResolver(ctx, "", dir)
		if err != nil {
			return protocol.Session{}, fmt.Errorf("load scoped config: %w", err)
		}
		if mode == "" && validMode(eff.ModeDefault) && eff.ModeDefault != "" {
			mode = eff.ModeDefault
		}
		if modelRefReq.IsZero() && !eff.ModelDefault.IsZero() {
			modelRefReq = eff.ModelDefault
		}
	}
	if mode == "" {
		mode = modeAsk
	}

	model := e.resolveModel(modelRefReq)
	var mref protocol.ModelRef
	if model != nil {
		mref = modelRef(model)
		mref.Variant = modelRefReq.Variant
	} else if !modelRefReq.IsZero() {
		return protocol.Session{}, errors.New("the selected model is not available")
	}

	sid := uuid.NewString()
	rec := record{
		Session: protocol.Session{
			ID:        sid,
			Title:     req.Title,
			Directory: dir,
			Model:     mref,
			Updated:   time.Now().UnixMilli(),
		},
		Mode:        mode,
		Parent:      parent,
		Policy:      policy,
		Attachments: map[string]attachment{},
		Allowed:     map[string]bool{},
	}

	agentChange := &durableharness.AgentChange{
		Cwd: durableharness.SetTo(dir),
	}
	if model != nil {
		agentChange.Model = durableharness.SetTo(durable.ModelRef{Provider: model.ProviderMeta.ProviderID, ModelId: model.ID})
	}
	if modelRefReq.Variant != "" {
		agentChange.ThinkingLevel = durableharness.SetTo(ai.ModelThinkingLevel(modelRefReq.Variant))
	}
	if err := e.ensureChiefExtension(); err != nil {
		return protocol.Session{}, err
	}
	if parent != "" && e.chiefExt != nil {
		agentChange.Extensions = durableharness.SetTo(durableharness.ExtensionChange{
			Edit: &durableharness.ExtensionEdit{Remove: []*durable.Extension{e.chiefExt}},
		})
	}

	conv, err := e.harness.CreateConversation(ctx, durableharness.ConversationCreateOptions{
		Agent: agentChange,
		Init: func(tx durable.Tx, id durable.ConversationId) error {
			return writeBlob(tx, metaDoc, rec, id)
		},
	})
	if err != nil {
		return protocol.Session{}, err
	}

	if err := e.saveIndex(ctx, func(idx *indexState) {
		idx.Sessions[sid] = conv.Id()
	}); err != nil {
		return protocol.Session{}, err
	}

	c := &conversation{
		convID: conv.Id(),
		conv:   conv,
		rec:    rec,
	}
	c.translator.session = sid

	e.mu.Lock()
	e.sessions[sid] = c
	e.byConvID[conv.Id()] = c
	e.mu.Unlock()

	if err := e.attachObserver(ctx, c); err != nil {
		return protocol.Session{}, err
	}
	return rec.Session, nil
}

func (r *Runtime) Sessions(ctx context.Context, q protocol.SessionQuery) (protocol.SessionPage, error) {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return protocol.SessionPage{}, err
	}
	if err = ctx.Err(); err != nil {
		return protocol.SessionPage{}, err
	}
	e.mu.Lock()
	all := make([]*conversation, 0, len(e.sessions))
	for _, c := range e.sessions {
		all = append(all, c)
	}
	e.mu.Unlock()
	var out []protocol.Session
	for _, c := range all {
		c.mu.Lock()
		rec := c.rec
		deleted := c.deleted
		c.mu.Unlock()
		if deleted || rec.Parent != "" {
			continue
		}
		if q.Directory != "" && filepath.Clean(q.Directory) != rec.Session.Directory {
			continue
		}
		if !strings.Contains(strings.ToLower(rec.Session.Title), strings.ToLower(q.Search)) {
			continue
		}
		out = append(out, rec.Session)
	}
	slices.SortFunc(out, func(a, b protocol.Session) int {
		if a.Updated != b.Updated {
			if a.Updated > b.Updated {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	start := 0
	if q.Cursor != "" {
		start, err = strconv.Atoi(q.Cursor)
		if err != nil || start < 0 || start > len(out) {
			return protocol.SessionPage{}, errors.New("invalid conversation cursor")
		}
	}
	end := min(start+100, len(out))
	page := protocol.SessionPage{Sessions: out[start:end]}
	if end < len(out) {
		page.Next = strconv.Itoa(end)
	}
	return page, nil
}

// ChildSession describes a persisted child conversation spawned under a parent session.
type ChildSession struct {
	Session protocol.Session
	Parent  string
	Mode    string
	Busy    bool
}

// WorkspaceChildSessions lists every embedded child in a workspace, including side chats.
func (r *Runtime) WorkspaceChildSessions(ctx context.Context, dir string) ([]string, error) {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	all := make([]*conversation, 0, len(e.sessions))
	for _, c := range e.sessions {
		all = append(all, c)
	}
	e.mu.Unlock()
	var ids []string
	for _, c := range all {
		c.mu.Lock()
		if !c.deleted && c.rec.Parent != "" && c.rec.Session.Directory == dir {
			ids = append(ids, c.rec.Session.ID)
		}
		c.mu.Unlock()
	}
	return ids, ctx.Err()
}

// Children returns all non-deleted child conversations persisted in pig/durable.sqlite.
func (r *Runtime) Children(ctx context.Context) ([]ChildSession, error) {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	all := make([]*conversation, 0, len(e.sessions))
	for _, c := range e.sessions {
		all = append(all, c)
	}
	e.mu.Unlock()
	var out []ChildSession
	for _, c := range all {
		c.mu.Lock()
		rec := cloneRecord(c.rec)
		deleted := c.deleted
		c.mu.Unlock()
		if deleted || rec.Parent == "" {
			continue
		}
		busy, _ := e.isBusy(ctx, c)
		out = append(out, ChildSession{
			Session: rec.Session,
			Parent:  rec.Parent,
			Mode:    rec.Mode,
			Busy:    busy,
		})
	}
	slices.SortFunc(out, func(a, b ChildSession) int {
		if a.Session.Updated != b.Session.Updated {
			if a.Session.Updated > b.Session.Updated {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Session.ID, b.Session.ID)
	})
	return out, nil
}

func (r *Runtime) Messages(ctx context.Context, id string) ([]protocol.Message, error) {
	messages, _, err := r.MessageSnapshot(ctx, id)
	return messages, err
}

// MessageSnapshot returns immutable messages and their append-only epoch.
func (r *Runtime) MessageSnapshot(ctx context.Context, id string) ([]protocol.Message, string, error) {
	e, c, release, err := r.acquireConversation(id)
	defer release()
	if err != nil {
		return nil, "", err
	}
	snapshot, err := e.snapshot(ctx, c)
	return snapshot.messages, snapshot.epoch, err
}

func (r *Runtime) Send(ctx context.Context, req protocol.SendRequest) (protocol.SendDisposition, error) {
	e, c, release, err := r.acquireConversation(req.Session)
	defer release()
	if err != nil {
		return "", err
	}
	if !validMode(req.Mode) {
		return "", fmt.Errorf("%w: unknown access mode", ErrNotSent)
	}
	text, images, err := promptContent(req)
	if err != nil {
		return "", err
	}

	if err := e.ensureChiefExtension(); err != nil {
		return "", err
	}
	if req.Deliver == protocol.DeliverInterrupt {
		if err := e.interrupt(ctx, c); err != nil {
			return "", err
		}
	}

	c.ops.Lock()
	defer c.ops.Unlock()

	busy, err := e.isBusy(ctx, c)
	if err != nil {
		return "", err
	}
	if busy {
		if req.Deliver != protocol.DeliverSteer && req.Deliver != protocol.DeliverQueue {
			return "", fmt.Errorf("%w: this conversation is already running", ErrNotSent)
		}
		if len(req.Files) > 0 || len(req.Skills) > 0 {
			return "", fmt.Errorf("%w: a message for a running turn takes text only", ErrNotSent)
		}
		whenBusy := durable.WhenBusyFollowUp
		if req.Deliver == protocol.DeliverSteer {
			whenBusy = durable.WhenBusySteer
		}
		content := buildUserContent(text, images)
		if _, err := c.conv.Submit(ctx, durable.SubmissionDraft{
			Type:      durable.SubmissionTypeInput,
			RequestId: requestID(req.MessageID),
			Content:   content,
			WhenBusy:  whenBusy,
		}); err != nil {
			return "", submitErr(err)
		}
		return protocol.SendQueued, nil
	}

	if len(req.Skills) > 0 {
		c.mu.Lock()
		dir := c.rec.Session.Directory
		c.mu.Unlock()
		extra, err := r.ExpandSkills(ctx, dir, req.Skills)
		if err != nil {
			return "", err
		}
		text += extra
	}

	snapshot, err := e.snapshot(ctx, c)
	if err != nil {
		return "", fmt.Errorf("%w: read prompt history: %v", ErrNotSent, err)
	}
	userCount := snapshot.users

	c.mu.Lock()
	if req.Mode != "" {
		c.rec.Mode = req.Mode
	}
	if c.rec.Attachments == nil {
		c.rec.Attachments = map[string]attachment{}
	}
	renamed := ""
	if c.rec.Session.Title == "" && userCount == 0 {
		title := strings.TrimSpace(strings.SplitN(req.Text, "\n", 2)[0])
		runes := []rune(title)
		if len(runes) > 80 {
			title = string(runes[:80]) + "…"
		}
		if title != "" {
			c.rec.Session.Title = title
			renamed = title
		}
	}
	files := slices.Clone(req.Files)
	for i := range files {
		files[i].Data = nil
	}
	c.rec.Attachments[strconv.Itoa(userCount)] = attachment{Text: req.Text, Files: files}
	rec := cloneRecord(c.rec)
	c.mu.Unlock()

	if err := e.saveMeta(ctx, c, rec); err != nil {
		return "", fmt.Errorf("%w: could not save prompt metadata", ErrNotSent)
	}
	if renamed != "" {
		e.emit(protocol.Event{Kind: protocol.EventSessionRenamed, Session: rec.Session.ID, Title: renamed})
	}

	// Ensure conversation has a model configured if none was set at Create time.
	if rec.Session.Model.IsZero() {
		if m := e.resolveModel(protocol.ModelRef{}); m != nil {
			_ = c.conv.Configure(ctx, durableharness.AgentChange{
				Model: durableharness.SetTo(durable.ModelRef{Provider: m.ProviderMeta.ProviderID, ModelId: m.ID}),
			})
			c.mu.Lock()
			c.rec.Session.Model = modelRef(m)
			rec = cloneRecord(c.rec)
			c.mu.Unlock()
			_ = e.saveMeta(ctx, c, rec)
		}
	}

	content := buildUserContent(text, images)
	if _, err := c.conv.Submit(ctx, durable.SubmissionDraft{
		Type:      durable.SubmissionTypeInput,
		RequestId: requestID(req.MessageID),
		Content:   content,
		WhenBusy:  durable.WhenBusyReject,
	}); err != nil {
		return "", submitErr(err)
	}
	return protocol.SendAccepted, nil
}

// requestID is a message's ID as the durable submission's deduplication key,
// so sending the same message again after an unknown outcome admits it once.
func requestID(messageID string) *string {
	if messageID == "" {
		return nil
	}
	return &messageID
}

// submitErr is a failed submission's error. Only a refusal the conversation
// made before storing anything is ErrNotSent; any other failure, such as a
// commit cut short, leaves the outcome unknown.
func submitErr(err error) error {
	var busy *durable.ConversationBusy
	var idle *durable.ConversationIdle
	if errors.As(err, &busy) {
		return fmt.Errorf("%w: this conversation is already running", ErrNotSent)
	}
	if errors.As(err, &idle) {
		return fmt.Errorf("%w: this conversation has no running turn", ErrNotSent)
	}
	return err
}

// ExpandSkills resolves skill references for dir (including built-in skills)
// and formats them as <skill> prompt sections.
func (r *Runtime) ExpandSkills(ctx context.Context, dir string, refs []protocol.SkillRef) (string, error) {
	if len(refs) == 0 {
		return "", nil
	}
	skills, err := r.Skills(ctx, dir)
	if err != nil {
		return "", fmt.Errorf("%w: could not load skills", ErrNotSent)
	}
	var out strings.Builder
	for _, ref := range refs {
		if name, body, ok := ReadBuiltinSkill(ref.ID); ok {
			out.WriteString("\n\n<skill name=" + strconv.Quote(name) + ">\n" + body + "\n</skill>")
			continue
		}
		found := false
		for _, sk := range skills {
			if sk.ID == ref.ID {
				body, readErr := os.ReadFile(sk.ID)
				if readErr != nil {
					return "", fmt.Errorf("%w: could not read skill", ErrNotSent)
				}
				out.WriteString("\n\n<skill name=" + strconv.Quote(sk.Name) + ">\n" + string(body) + "\n</skill>")
				found = true
				break
			}
		}
		if !found {
			return "", fmt.Errorf("%w: skill is no longer available", ErrNotSent)
		}
	}
	return out.String(), nil
}

func buildUserContent(text string, images []ai.ImageContent) ai.UserContent {
	if len(images) == 0 {
		return ai.UserText(text)
	}
	blocks := make([]ai.UserContentBlock, 0, len(images)+1)
	if text != "" {
		blocks = append(blocks, ai.TextContent{Text: text})
	}
	for _, img := range images {
		blocks = append(blocks, img)
	}
	return ai.UserContentBlocks(blocks)
}

func promptContent(req protocol.SendRequest) (string, []ai.ImageContent, error) {
	text := req.Text
	var images []ai.ImageContent
	for _, f := range req.Files {
		switch {
		case strings.HasPrefix(f.MIME, "image/") && acceptsMIME(f.MIME):
			images = append(images, ai.ImageContent{Data: base64.StdEncoding.EncodeToString(f.Data), MimeType: f.MIME})
		case strings.HasPrefix(f.MIME, "text/"):
			text += "\n\n(file: " + filepath.Base(f.Name) + ")\n```\n" + string(f.Data) + "\n```"
		default:
			return "", nil, fmt.Errorf("%w: PiG takes images and text files, not %s", ErrNotSent, f.Name)
		}
	}
	return text, images, nil
}

func (r *Runtime) Abort(ctx context.Context, id string) error {
	e, c, release, err := r.acquireConversation(id)
	defer release()
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	e.clearSessionApprovals(ctx, id)
	return c.conv.Abort(ctx, nil)
}

// StopTurn aborts the turn and waits until the conversation is idle.
func (r *Runtime) StopTurn(ctx context.Context, id string) error {
	e, c, release, err := r.acquireConversation(id)
	defer release()
	if err != nil {
		return err
	}
	if err := e.interrupt(ctx, c); err != nil {
		return err
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		busy, err := e.isBusy(ctx, c)
		if err != nil || !busy {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the conversation's turn did not stop: %w", ctx.Err())
		case <-tick.C:
		}
	}
}

// AbortAndDelete stops a conversation's turn, waits until it has settled and
// deletes the conversation. A turn still going when ctx ends is reported.
func (r *Runtime) AbortAndDelete(ctx context.Context, id string) error {
	if err := r.StopTurn(ctx, id); err != nil {
		return err
	}
	return r.Delete(ctx, id)
}

func (r *Runtime) Rename(ctx context.Context, id, title string) error {
	e, c, release, err := r.acquireConversation(id)
	defer release()
	if err != nil {
		return err
	}
	c.ops.Lock()
	defer c.ops.Unlock()
	if err = ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	c.rec.Session.Title = title
	c.rec.Session.Updated = time.Now().UnixMilli()
	rec := cloneRecord(c.rec)
	c.mu.Unlock()
	if err := e.saveMeta(ctx, c, rec); err != nil {
		return err
	}
	e.emit(protocol.Event{Kind: protocol.EventSessionRenamed, Session: id, Title: title})
	return nil
}

func (r *Runtime) Delete(ctx context.Context, id string) error {
	e, c, release, err := r.acquireConversation(id)
	defer release()
	if err != nil {
		return err
	}
	c.ops.Lock()
	defer c.ops.Unlock()
	if err = ctx.Err(); err != nil {
		return err
	}
	busy, err := e.isBusy(ctx, c)
	if err != nil {
		return err
	}
	if busy {
		return errors.New("stop the conversation before deleting it")
	}

	c.mu.Lock()
	c.deleted = true
	c.rec.Deleted = true
	rec := cloneRecord(c.rec)
	obs := c.obs
	c.obs = nil
	c.mu.Unlock()

	if obs != nil {
		obs.Detach()
	}
	_ = e.saveMeta(ctx, c, rec)
	if err := e.saveIndex(ctx, func(idx *indexState) {
		delete(idx.Sessions, id)
	}); err != nil {
		return err
	}
	e.history.forget(c)
	e.clearSessionApprovals(ctx, id)
	e.removeBaselines(id)

	e.mu.Lock()
	delete(e.sessions, id)
	delete(e.byConvID, c.convID)
	e.mu.Unlock()

	e.emit(protocol.Event{Kind: protocol.EventSessionDeleted, Session: id})
	return nil
}

func (r *Runtime) Models(ctx context.Context) ([]protocol.Model, error) {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return nil, err
	}
	available, err := e.models.GetAllAvailable(ctx)
	if err != nil {
		return nil, err
	}
	var out []protocol.Model
	for _, entry := range available {
		m, ok := entry.(*ai.Model)
		if !ok {
			continue
		}
		out = append(out, normalizeModel(m))
	}
	return out, nil
}

func (r *Runtime) DefaultModel(ctx context.Context) (protocol.ModelRef, error) {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return protocol.ModelRef{}, err
	}
	if err = ctx.Err(); err != nil {
		return protocol.ModelRef{}, err
	}
	if m := e.resolveModel(protocol.ModelRef{}); m != nil {
		return modelRef(m), nil
	}
	return protocol.ModelRef{}, nil
}

func (r *Runtime) SetModel(ctx context.Context, id string, ref protocol.ModelRef) error {
	e, c, release, err := r.acquireConversation(id)
	defer release()
	if err != nil {
		return err
	}
	c.ops.Lock()
	defer c.ops.Unlock()
	if err = ctx.Err(); err != nil {
		return err
	}
	busy, err := e.isBusy(ctx, c)
	if err != nil {
		return err
	}
	if busy {
		return errors.New("stop the turn before changing its model")
	}
	m := e.resolveModel(ref)
	if m == nil {
		return errors.New("the selected model is not available")
	}
	change := durableharness.AgentChange{
		Model: durableharness.SetTo(durable.ModelRef{Provider: m.ProviderMeta.ProviderID, ModelId: m.ID}),
	}
	if ref.Variant != "" {
		change.ThinkingLevel = durableharness.SetTo(ai.ModelThinkingLevel(ref.Variant))
	}
	if err := c.conv.Configure(ctx, change); err != nil {
		return err
	}
	mref := modelRef(m)
	mref.Variant = ref.Variant
	c.mu.Lock()
	c.rec.Session.Model = mref
	rec := cloneRecord(c.rec)
	c.mu.Unlock()
	err = e.saveMeta(ctx, c, rec)
	e.emit(protocol.Event{Kind: protocol.EventModelChanged, Session: id, Model: mref})
	return err
}

func (r *Runtime) Rewind(ctx context.Context, id, msg string) (string, error) {
	e, c, release, err := r.acquireConversation(id)
	defer release()
	if err != nil {
		return "", err
	}
	c.ops.Lock()
	defer c.ops.Unlock()
	if err = ctx.Err(); err != nil {
		return "", err
	}
	busy, err := e.isBusy(ctx, c)
	if err != nil {
		return "", err
	}
	if busy {
		return "", errors.New("stop the turn before editing its history")
	}

	rawID, err := strconv.ParseInt(msg, 10, 64)
	if err != nil {
		return "", fmt.Errorf("invalid message id %q", msg)
	}
	entryID := durable.EntryId(rawID)

	c.mu.Lock()
	copyRec := c.rec
	copyRec.Attachments = maps.Clone(c.rec.Attachments)
	copyRec.Allowed = maps.Clone(c.rec.Allowed)
	c.mu.Unlock()

	forkSID := uuid.NewString()
	copyRec.Session.ID = forkSID
	copyRec.Session.Updated = time.Now().UnixMilli()

	forkConv, err := c.conv.Fork(ctx, entryID, durableharness.ConversationCreateOptions{
		Init: func(tx durable.Tx, cid durable.ConversationId) error {
			return writeBlob(tx, metaDoc, copyRec, cid)
		},
	})
	if err != nil {
		return "", err
	}

	if err := e.copyBaselines(id, forkSID); err != nil {
		return "", err
	}
	if err := e.saveIndex(ctx, func(idx *indexState) {
		idx.Sessions[forkSID] = forkConv.Id()
	}); err != nil {
		return "", err
	}

	fork := &conversation{
		convID: forkConv.Id(),
		conv:   forkConv,
		rec:    copyRec,
	}
	fork.translator.session = forkSID

	e.mu.Lock()
	e.sessions[forkSID] = fork
	e.byConvID[forkConv.Id()] = fork
	e.mu.Unlock()

	if err := e.attachObserver(ctx, fork); err != nil {
		return "", err
	}
	return forkSID, nil
}

// Generate asks a model for a short piece of text outside any conversation,
// such as a branch name or a commit message: ref, or the default model when
// ref is zero or unknown.
func (r *Runtime) Generate(ctx context.Context, ref protocol.ModelRef, system, prompt string) (string, error) {
	e, release, err := r.acquire()
	defer release()
	if err != nil {
		return "", err
	}
	var model *ai.Model
	if !ref.IsZero() {
		model = e.models.GetModel(ref.Provider, ref.ID)
	}
	if model == nil {
		model = e.resolveModel(protocol.ModelRef{})
	}
	if model == nil {
		return "", errors.New("pig: no model is available")
	}
	// Some providers route by session; each request is a session of its own.
	opts := ai.StreamOptions{SessionID: "wada-generate-" + strconv.FormatInt(time.Now().UnixNano(), 36)}
	msg := e.models.CompleteSimple(ctx, model, ai.Context{SystemPrompt: system,
		Messages: []ai.Message{ai.UserMessage{Content: ai.UserText(prompt), Timestamp: time.Now().UnixMilli()}}}, opts)
	if msg == nil {
		return "", errors.New("pig: the model returned nothing")
	}
	if msg.ErrorMessage != "" {
		return "", errors.New(msg.ErrorMessage)
	}
	var b strings.Builder
	for _, block := range msg.Content {
		if t, ok := block.(ai.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return strings.TrimSpace(b.String()), nil
}

// interruptWait bounds how long an interrupting send waits for the turn to stop.
const interruptWait = 15 * time.Second

// interrupt stops a running turn and waits for it to end.
func (e *engine) interrupt(ctx context.Context, c *conversation) error {
	busy, err := e.isBusy(ctx, c)
	if err != nil || !busy {
		return err
	}
	c.mu.Lock()
	sid := c.rec.Session.ID
	c.mu.Unlock()
	e.clearSessionApprovals(ctx, sid)
	ictx, cancel := context.WithTimeout(ctx, interruptWait)
	defer cancel()
	if err := c.conv.Abort(ictx, nil); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: the running turn didn't stop", ErrNotSent)
		}
		return err
	}
	return nil
}
