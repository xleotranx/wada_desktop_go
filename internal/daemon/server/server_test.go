package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/gorilla/websocket"
	"wada-desktop-go/internal/client"
	"wada-desktop-go/internal/daemon/pig"
	"wada-desktop-go/internal/daemon/store"
	"wada-desktop-go/internal/protocol"
)

func startTestServer(t *testing.T, dataDir string, opts ...func(*Config)) (*Server, *pig.Runtime, *ai.FauxProviderHandle, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	rt, err := pig.New(t.Context(), pig.Options{Root: filepath.Join(dataDir, "pig")})
	if err != nil {
		t.Fatal(err)
	}
	faux := ai.NewFauxProvider(ai.FauxConfig{ProviderID: "wada-test", Model: "test-model"})
	if err := rt.ModelRuntime().RegisterNativeProvider(faux.Provider()); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		DataDir: dataDir,
		Listen:  "127.0.0.1:0",
		Version: "test-0.1",
		Backend: rt,
	}
	for _, fn := range opts {
		fn(&cfg)
	}
	srv, err := New(t.Context(), cfg)
	if err != nil {
		_ = rt.Close()
		t.Fatal(err)
	}
	addr, err := srv.Start()
	if err != nil {
		_ = rt.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return srv, rt, faux, addr
}

func TestHostHeaderDNSRebindingRejected(t *testing.T) {
	_, _, _, addr := startTestServer(t, t.TempDir())
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/api/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "evil.example.com:6767"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}

	okReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/api/health", nil)
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d, want 200", okResp.StatusCode)
	}
}

func TestHelloRejectsInvalidCredentialAndAdmitsLocalCredential(t *testing.T) {
	dataDir := t.TempDir()
	_, _, _, addr := startTestServer(t, dataDir)

	if _, err := client.Dial(t.Context(), client.Options{Endpoint: addr, Credential: "wrong"}); err == nil {
		t.Fatal("expected invalid credential rejection")
	}

	c, err := client.DialLocal(t.Context(), dataDir, client.Options{ClientType: "cli"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	st, err := c.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.ServerID == "" || st.Epoch != 1 {
		t.Fatalf("status = %+v", st)
	}
}

func TestSessionCreateIdempotencyDedupAndConflict(t *testing.T) {
	dataDir := t.TempDir()
	_, _, _, addr := startTestServer(t, dataDir)
	rec, cred, err := client.ReadLocalEndpoint(dataDir)
	if err != nil || rec.Listen != addr {
		t.Fatalf("local endpoint = %+v, err=%v", rec, err)
	}
	c, err := client.Dial(t.Context(), client.Options{Endpoint: addr, Credential: cred})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	workDir := t.TempDir()
	req := protocol.CreateSessionRequest{
		IdempotencyKey: "create-key-1",
		Title:          "Idempotent",
		Directory:      workDir,
		Model:          protocol.ModelRef{Provider: "wada-test", ID: "test-model"},
	}
	s1, err := c.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := c.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if s1.ID != s2.ID {
		t.Fatalf("idempotent create diverged: %s vs %s", s1.ID, s2.ID)
	}

	req.Title = "Different"
	if _, err := c.Create(t.Context(), req); err == nil {
		t.Fatal("expected conflict on mismatched idempotencyKey payload")
	} else {
		var rpcErr *protocol.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeConflict {
			t.Fatalf("unexpected error: %v", err)
		}
	}
}

func TestConcurrentIdempotentCreatesMakeOneSession(t *testing.T) {
	dataDir := t.TempDir()
	_, _, _, addr := startTestServer(t, dataDir)
	_, cred, err := client.ReadLocalEndpoint(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.Dial(t.Context(), client.Options{Endpoint: addr, Credential: cred})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	req := protocol.CreateSessionRequest{
		IdempotencyKey: "create-race",
		Title:          "Raced",
		Directory:      t.TempDir(),
		Model:          protocol.ModelRef{Provider: "wada-test", ID: "test-model"},
	}
	var wg sync.WaitGroup
	ids := make([]string, 8)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sess, err := c.Create(t.Context(), req)
			var rpcErr *protocol.RPCError
			switch {
			case err == nil:
				ids[i] = sess.ID
			case errors.As(err, &rpcErr) && rpcErr.Code == protocol.ErrCodeOutcomeUnknown:
			default:
				t.Errorf("create %d: %v", i, err)
			}
		}()
	}
	wg.Wait()
	final, err := c.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range ids {
		if id != "" && id != final.ID {
			t.Fatalf("create %d made %s, want %s", i, id, final.ID)
		}
	}
	page, err := c.Sessions(t.Context(), protocol.SessionQuery{})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, sess := range page.Sessions {
		if sess.Title == "Raced" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d sessions created, want 1", n)
	}
}

func TestSetPasswordDisconnectsRemoteClientsAndRotatesToken(t *testing.T) {
	for _, password := range []string{"n3w-pass", "mật khẩu dài"} {
		t.Run(fmt.Sprint(password), func(t *testing.T) { checkSetPasswordDisconnectsRemoteClientsAndRotatesToken(t, password) })
	}
}

func checkSetPasswordDisconnectsRemoteClientsAndRotatesToken(t *testing.T, password string) {
	dataDir := t.TempDir()
	srv, _, _, addr := startTestServer(t, dataDir)
	local, err := client.DialLocal(t.Context(), dataDir, client.Options{Endpoint: addr})
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	oldToken := srv.RemoteToken()
	remote, err := client.Dial(t.Context(), client.Options{Endpoint: addr, Credential: oldToken})
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()

	if err := local.SetPassword(t.Context(), password); err != nil {
		t.Fatal(err)
	}
	select {
	case <-remote.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("remote client stayed connected after the password changed")
	}
	if _, err := local.Status(t.Context()); err != nil {
		t.Fatalf("local client lost: %v", err)
	}
	if srv.RemoteToken() == oldToken {
		t.Fatal("remote token was not rotated")
	}
	if c, err := client.Dial(t.Context(), client.Options{Endpoint: addr, Credential: oldToken}); err == nil {
		_ = c.Close()
		t.Fatal("old token still accepted")
	}
	c, err := client.Dial(t.Context(), client.Options{Endpoint: addr, Password: password})
	if err != nil {
		t.Fatalf("new password refused: %v", err)
	}
	_ = c.Close()
}

func TestRemoteClientRegistrationRequiresCurrentCredentials(t *testing.T) {
	for _, rotations := range []int{1, 2, 5} {
		t.Run(fmt.Sprint(rotations), func(t *testing.T) { checkRemoteClientRegistrationRequiresCurrentCredentials(t, rotations) })
	}
}

func checkRemoteClientRegistrationRequiresCurrentCredentials(t *testing.T, rotations int) {
	srv := &Server{
		remoteToken: "initial-token",
		authLimit:   newAuthLimiter(),
		clients:     make(map[*clientConn]struct{}),
	}
	hello := protocol.HelloPayload{Credential: srv.RemoteToken()}
	local, ok, wait, generation := srv.authenticate(hello, "test-peer")
	if local || !ok || wait != 0 {
		t.Fatalf("initial remote credentials refused: local=%t ok=%t wait=%s", local, ok, wait)
	}

	for range rotations {
		if err := srv.setPassword(nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	if srv.registerClient(&clientConn{}, generation) {
		t.Fatal("registered a remote client with credentials verified before rotation")
	}
}

func TestLiveStreamingApprovalAndTimelineCatchup(t *testing.T) {
	dataDir := t.TempDir()
	_, _, faux, addr := startTestServer(t, dataDir)
	c, err := client.DialLocal(t.Context(), dataDir, client.Options{Endpoint: addr})
	if err != nil {
		t.Fatal(err)
	}

	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "app.go"), []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := c.Create(t.Context(), protocol.CreateSessionRequest{
		Directory: workDir,
		Model:     protocol.ModelRef{Provider: "wada-test", ID: "test-model"},
	})
	if err != nil {
		t.Fatal(err)
	}

	subID, ch, err := c.Subscribe(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}

	faux.SetResponses([]ai.FauxResponseStep{
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxToolCall("write", map[string]any{"path": "app.go", "content": "package app\n// via ws\n"}, nil)}, StopReason: "toolUse"},
		ai.FauxResponse{Content: []ai.FauxContentBlock{ai.FauxText("Done over WS.")}},
	})

	disp, err := c.Send(t.Context(), protocol.SendRequest{
		MessageID: "msg-ws-1",
		Session:   s.ID,
		Text:      "Update app.go",
	})
	if err != nil || disp != protocol.SendAccepted {
		t.Fatalf("send = %q, err = %v", disp, err)
	}

	var firstSeq uint64
	deadline := time.After(10 * time.Second)
	succeeded := false
	for !succeeded {
		select {
		case ev := <-ch:
			if firstSeq == 0 && ev.Seq > 0 {
				firstSeq = ev.Seq
			}
			switch ev.Kind {
			case protocol.EventApprovalRequested:
				// A client that opens the conversation now learns its turn runs.
				if running, err := c.Running(t.Context(), s.ID); err != nil || !running {
					t.Fatalf("running during the turn = %v, err = %v", running, err)
				}
				if err := c.Reply(t.Context(), protocol.ReplyRequest{
					Session:  s.ID,
					Approval: ev.Approval.ID,
					Decision: protocol.DecisionOnce,
				}); err != nil {
					t.Fatal(err)
				}
			case protocol.EventTurnSucceeded:
				succeeded = true
				if running, err := c.Running(t.Context(), s.ID); err != nil || running {
					t.Fatalf("running after the turn = %v, err = %v", running, err)
				}
			case protocol.EventTurnFailed:
				t.Fatalf("turn failed: %s", ev.Error)
			case protocol.EventTextStarted, protocol.EventTextDelta, protocol.EventTextEnded,
				protocol.EventToolStarted, protocol.EventToolCalled, protocol.EventToolFinished,
				protocol.EventInteractionRequested, protocol.EventTurnStarted, protocol.EventTurnInterrupted,
				protocol.EventModelChanged, protocol.EventSessionRenamed, protocol.EventSessionDeleted,
				protocol.EventModelsChanged, protocol.EventProviderAuth, protocol.EventWorkerUpdated,
				protocol.EventTerminalUpdated, protocol.EventWorkspaceUpdated, protocol.EventScheduleUpdated,
				protocol.EventAppUpdated, protocol.EventAppOpen, protocol.EventPortsChanged:
			}
		case <-deadline:
			t.Fatal("timed out waiting for WS turn")
		}
	}
	_ = c.Unsubscribe(t.Context(), subID)
	_ = c.Close()

	// Reconnect on a fresh client and fetch missed timeline events after firstSeq.
	c2, err := client.DialLocal(t.Context(), dataDir, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	tl, err := c2.FetchTimeline(t.Context(), protocol.TimelineFetchRequest{Session: s.ID, Epoch: 1, AfterSeq: firstSeq, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if len(tl.Events) == 0 || tl.Events[len(tl.Events)-1].Kind != protocol.EventTurnSucceeded {
		t.Fatalf("timeline catchup = %+v", tl)
	}
	changes, err := c2.Changes(t.Context(), s.ID)
	if err != nil || len(changes) != 1 || !strings.Contains(changes[0].Patch, "+// via ws") {
		t.Fatalf("changes = %+v, err=%v", changes, err)
	}
}

func TestPendingDeliveryBecomesOutcomeUnknownAfterRestart(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(t.Context(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	req := protocol.SendRequest{Session: "sess-1", MessageID: "msg-inflight", Text: "hello"}
	if err := st.PutDeliveryReceipt(t.Context(), store.DeliveryReceipt{
		SessionID:   req.Session,
		MessageID:   req.MessageID,
		RequestHash: hashStruct(req),
		Status:      store.DeliveryPending,
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	// Starting server marks previous pending deliveries unknown.
	_, _, _, _ = startTestServer(t, dataDir)
	c, err := client.DialLocal(t.Context(), dataDir, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	if _, err := c.Send(t.Context(), req); err == nil {
		t.Fatal("expected outcome_unknown error")
	} else {
		var rpcErr *protocol.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeOutcomeUnknown {
			t.Fatalf("got %v, want outcome_unknown", err)
		}
	}
}

func TestSubscribeHonorsClientChosenIDAndRejectsReuse(t *testing.T) {
	for _, id := range []string{"sub_mine", "sub-2", "đăng-ký"} {
		t.Run(fmt.Sprint(id), func(t *testing.T) {
			dataDir := t.TempDir()
			_, _, _, addr := startTestServer(t, dataDir)
			c, err := client.DialLocal(t.Context(), dataDir, client.Options{Endpoint: addr})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()

			var resp protocol.SubscribeResponse
			if err := c.Call(t.Context(), protocol.MethodEventsSubscribe, protocol.SubscribeRequest{SubscriptionID: id}, &resp); err != nil {
				t.Fatal(err)
			}
			if resp.SubscriptionID != id {
				t.Fatalf("subscriptionId = %q, want chosen ID", resp.SubscriptionID)
			}
			err = c.Call(t.Context(), protocol.MethodEventsSubscribe, protocol.SubscribeRequest{SubscriptionID: id}, &resp)
			var rpcErr *protocol.RPCError
			if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeConflict {
				t.Fatalf("reused subscriptionId err = %v, want conflict", err)
			}
			if err := c.Call(t.Context(), protocol.MethodEventsSubscribe, protocol.SubscribeRequest{}, &resp); err != nil || !strings.HasPrefix(resp.SubscriptionID, "sub_") {
				t.Fatalf("server-chosen subscriptionId = %q, err = %v", resp.SubscriptionID, err)
			}
		})
	}
}

// exitingTerminals is a backend whose one terminal ends when the test closes
// out.
type exitingTerminals struct {
	*pig.Runtime
	out chan []byte
}

func (*exitingTerminals) ListTerminals(context.Context) ([]protocol.TerminalInfo, error) {
	return nil, nil
}

func (*exitingTerminals) CreateTerminal(context.Context, protocol.TerminalCreateRequest) (protocol.TerminalInfo, error) {
	return protocol.TerminalInfo{}, errors.New("not supported")
}

func (b *exitingTerminals) AttachTerminal(_ context.Context, _ string, req protocol.TerminalAttachRequest) (protocol.TerminalInfo, []byte, <-chan []byte, func(), error) {
	return protocol.TerminalInfo{ID: req.ID, Running: true}, nil, b.out, func() {}, nil
}

func (*exitingTerminals) TerminalInput(context.Context, string, []byte) error { return nil }
func (*exitingTerminals) TerminalResize(context.Context, string, int, int) error {
	return nil
}

func (*exitingTerminals) CaptureTerminal(context.Context, string, int) (protocol.TerminalCaptureResponse, error) {
	return protocol.TerminalCaptureResponse{}, nil
}
func (*exitingTerminals) KillTerminal(context.Context, string) error { return nil }

// Output may be queued before attach, after it, or on both sides.
// In each case the client sees every byte exactly once before exit.
func TestTerminalAttachThroughExit(t *testing.T) {
	const output = "a🦉z"
	for early := 0; early <= len(output); early++ {
		t.Run(fmt.Sprint(early), func(t *testing.T) {
			dataDir := t.TempDir()
			backend := &exitingTerminals{out: make(chan []byte, len(output))}
			startTestServer(t, dataDir, func(cfg *Config) {
				backend.Runtime = cfg.Backend.(*pig.Runtime)
				cfg.Backend = backend
			})
			c, err := client.DialLocal(t.Context(), dataDir, client.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			for i := range early {
				backend.out <- []byte{output[i]}
			}
			st, err := c.AttachTerminal(t.Context(), protocol.TerminalAttachRequest{ID: "term_1"})
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			for i := early; i < len(output); i++ {
				backend.out <- []byte{output[i]}
			}
			close(backend.out)

			var got []byte
			timeout := time.After(5 * time.Second)
			for open := true; open; {
				select {
				case chunk, ok := <-st.Output():
					got = append(got, chunk...)
					open = ok
				case <-timeout:
					t.Fatalf("stream still open after the terminal ended; got %q", got)
				}
			}
			if string(got) != output {
				t.Fatalf("output = %q, want %q", got, output)
			}
		})
	}
}

// resyncTerminals hands out a new output channel and snapshot per attach and
// counts detaches.
type resyncTerminals struct {
	exitingTerminals
	mu       sync.Mutex
	attaches []chan []byte
	detached int
}

func (b *resyncTerminals) AttachTerminal(_ context.Context, _ string, req protocol.TerminalAttachRequest) (protocol.TerminalInfo, []byte, <-chan []byte, func(), error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch := make(chan []byte, 4)
	b.attaches = append(b.attaches, ch)
	snap := fmt.Sprintf("snap%d", len(b.attaches))
	return protocol.TerminalInfo{ID: req.ID, Running: true}, []byte(snap), ch, func() {
		b.mu.Lock()
		b.detached++
		b.mu.Unlock()
	}, nil
}

func (b *resyncTerminals) attachment(i int) chan []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if i < len(b.attaches) {
		return b.attaches[i]
	}
	return nil
}

func TestLostTerminalOutputRedrawsFromAFreshSnapshot(t *testing.T) {
	for _, tail := range []string{"b", "more", "dữ liệu"} {
		t.Run(fmt.Sprint(tail), func(t *testing.T) { checkLostTerminalOutputRedrawsFromAFreshSnapshot(t, tail) })
	}
}

func checkLostTerminalOutputRedrawsFromAFreshSnapshot(t *testing.T, tail string) {
	dataDir := t.TempDir()
	backend := &resyncTerminals{}
	startTestServer(t, dataDir, func(cfg *Config) {
		backend.Runtime = cfg.Backend.(*pig.Runtime)
		cfg.Backend = backend
	})
	c, err := client.DialLocal(t.Context(), dataDir, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	st, err := c.AttachTerminal(t.Context(), protocol.TerminalAttachRequest{ID: "term_1"})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if string(st.Snapshot()) != "snap1" {
		t.Fatalf("snapshot = %q", st.Snapshot())
	}
	backend.attachment(0) <- []byte("a")
	backend.attachment(0) <- nil // the backend lost output for this client

	var got []byte
	timeout := time.After(5 * time.Second)
	for !strings.Contains(string(got), "snap2") {
		select {
		case chunk := <-st.Output():
			got = append(got, chunk...)
		case <-timeout:
			t.Fatalf("no redraw after lost output; got %q", got)
		}
	}
	next := backend.attachment(1)
	next <- []byte(tail)
	for !strings.HasSuffix(string(got), tail) {
		select {
		case chunk := <-st.Output():
			got = append(got, chunk...)
		case <-timeout:
			t.Fatalf("output after the redraw did not arrive; got %q", got)
		}
	}
	if string(got) != "a\x1bcsnap2"+tail {
		t.Fatalf("output = %q", got)
	}
	backend.mu.Lock()
	detached := backend.detached
	backend.mu.Unlock()
	if detached != 1 {
		t.Fatalf("detached %d attachments, want the lost one", detached)
	}
}

func TestAnInterruptedCreationKeepsItsKeyUnknown(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(fmt.Sprint(cause), func(t *testing.T) { checkAnInterruptedCreationKeepsItsKeyUnknown(t, cause) })
	}
}

func checkAnInterruptedCreationKeepsItsKeyUnknown(t *testing.T, cause error) {
	srv, _, _, _ := startTestServer(t, t.TempDir())
	calls := 0
	create := func(err error) func() (string, any, error) {
		return func() (string, any, error) { calls++; return "", nil, err }
	}
	existing := func(string) any { return nil }

	_, rerr := srv.withCreationReceipt(t.Context(), "k_cancel", "session", "h", existing, create(cause))
	if rerr == nil || rerr.Code != protocol.ErrCodeOutcomeUnknown {
		t.Fatalf("interrupted creation = %+v", rerr)
	}
	_, rerr = srv.withCreationReceipt(t.Context(), "k_cancel", "session", "h", existing, create(nil))
	if rerr == nil || rerr.Code != protocol.ErrCodeOutcomeUnknown || calls != 1 {
		t.Fatalf("retry after an interrupted creation = %+v after %d calls", rerr, calls)
	}

	_, rerr = srv.withCreationReceipt(t.Context(), "k_refused", "session", "h", existing, create(errors.New("unknown access mode")))
	if rerr == nil || rerr.Code != protocol.ErrCodeInternal {
		t.Fatalf("refused creation = %+v", rerr)
	}
	if _, rerr = srv.withCreationReceipt(t.Context(), "k_refused", "session", "h", existing,
		func() (string, any, error) { calls++; return "s_1", "made", nil }); rerr != nil || calls != 3 {
		t.Fatalf("retry after a refusal = %+v after %d calls", rerr, calls)
	}
}

type transcriptFixture struct{ *pig.Runtime }

func (*transcriptFixture) MessageSnapshot(context.Context, string) ([]protocol.Message, string, error) {
	return []protocol.Message{
		{ID: "first", Text: "hello"},
		{ID: "large", Text: strings.Repeat("🦉", 2<<20)},
		{ID: "last", Text: "goodbye"},
	}, "fixture-epoch", nil
}

func TestLargeTranscriptIsReadWithoutDisconnecting(t *testing.T) {
	dataDir := t.TempDir()
	startTestServer(t, dataDir, func(cfg *Config) {
		cfg.Backend = &transcriptFixture{cfg.Backend.(*pig.Runtime)}
	})
	c, err := client.DialLocal(t.Context(), dataDir, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	msgs, epoch, err := c.MessagesSince(t.Context(), "fixture", "obsolete", 2)
	if err != nil {
		t.Fatal(err)
	}
	want, _, _ := (&transcriptFixture{}).MessageSnapshot(t.Context(), "fixture")
	if len(msgs) != len(want) || msgs[0].Text != want[0].Text || msgs[1].Text != want[1].Text || msgs[2].Text != want[2].Text {
		t.Fatalf("incomplete transcript with %d messages", len(msgs))
	}
	if epoch != "fixture-epoch" {
		t.Fatal(epoch)
	}
	for _, prefix := range []int{1, 2, 3} {
		suffix, got, err := c.MessagesSince(t.Context(), "fixture", epoch, prefix)
		if err != nil || got != epoch || len(suffix) != len(want)-prefix {
			t.Fatalf("prefix %d: %d messages, epoch %q, error %v", prefix, len(suffix), got, err)
		}
		for i, msg := range suffix {
			if msg.Text != want[prefix+i].Text {
				t.Fatalf("prefix %d: wrong message %d", prefix, i)
			}
		}
	}
	if _, _, err := c.MessagesSince(t.Context(), "fixture", epoch, 4); err == nil {
		t.Fatal("accepted oversized prefix")
	}
	if _, err := c.Status(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestDirectSocketHelloSizeLimit(t *testing.T) {
	for _, excess := range []int{1, 32, 1024} {
		t.Run(fmt.Sprint(excess), func(t *testing.T) {
			_, _, _, addr := startTestServer(t, t.TempDir())
			ws, _, err := websocket.DefaultDialer.DialContext(t.Context(), "ws://"+addr+"/ws", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer ws.Close()
			if err := ws.WriteMessage(websocket.TextMessage, []byte(strings.Repeat(" ", maxHelloBytes+excess))); err != nil {
				t.Fatal(err)
			}
			if _, _, err := ws.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseMessageTooBig) {
				t.Fatalf("oversized hello returned %v, want a message-size close", err)
			}
		})
	}
}

// A conversation the backend doesn't have is not_found, not an internal
// failure, so a client can tell a wrong ID from a broken daemon.
func TestUnknownConversationIsNotFound(t *testing.T) {
	dataDir := t.TempDir()
	startTestServer(t, dataDir)
	c, err := client.DialLocal(t.Context(), dataDir, client.Options{ClientType: "cli"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, missing := range []string{"nope", "removed-session", "other session", "不存在"} {
		_, msgErr := c.Messages(t.Context(), missing)
		for name, err := range map[string]error{"messages": msgErr, "abort": c.Abort(t.Context(), missing), "delete": c.Delete(t.Context(), missing)} {
			var rpcErr *protocol.RPCError
			if !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeNotFound {
				t.Errorf("%s of an unknown conversation = %v, want not_found", name, err)
			}
		}
	}
}

func TestAConversationReportsItsMode(t *testing.T) {
	dataDir := t.TempDir()
	startTestServer(t, dataDir)
	c, err := client.DialLocal(t.Context(), dataDir, client.Options{ClientType: "cli"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, mode := range []string{"", "full"} {
		s, err := c.Create(t.Context(), protocol.CreateSessionRequest{IdempotencyKey: "mode-" + mode, Directory: t.TempDir(),
			Model: protocol.ModelRef{Provider: "wada-test", ID: "test-model"}, Mode: mode})
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.SessionMode(t.Context(), s.ID)
		if want := cmp.Or(mode, "ask"); err != nil || got != want {
			t.Errorf("created in %q: mode %q, %v; want %q", mode, got, err, want)
		}
	}
	var rpcErr *protocol.RPCError
	if _, err := c.SessionMode(t.Context(), "nope"); !errors.As(err, &rpcErr) || rpcErr.Code != protocol.ErrCodeNotFound {
		t.Errorf("mode of an unknown conversation = %v, want not_found", err)
	}
}

func TestRuntimeOwnership(t *testing.T) {
	for _, pid := range []int{-1, 0, os.Getpid(), os.Getpid() + 1} {
		dir := t.TempDir()
		if err := WriteRuntimeFiles(dir, PIDRecord{PID: pid}, "test"); err != nil {
			t.Fatal(err)
		}
		CleanupRuntimeFiles(dir)
		CleanupRuntimeFiles(dir)
		for _, file := range []string{CredentialFileName, PIDFileName} {
			_, err := os.Stat(filepath.Join(dir, file))
			if pid == os.Getpid() && !os.IsNotExist(err) || pid != os.Getpid() && err != nil {
				t.Fatalf("pid %d file %s: %v", pid, file, err)
			}
		}
	}
}

type deadlineTerminals struct {
	fakeTerminals
	calls int
}

func (b *deadlineTerminals) TerminalInput(ctx context.Context, _ string, _ []byte) error {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= binaryFrameTimeout && ctx.Err() == nil {
		b.calls++
	}
	return nil
}

func (b *deadlineTerminals) TerminalResize(ctx context.Context, id string, _, _ int) error {
	return b.TerminalInput(ctx, id, nil)
}

func TestTerminalBindingLifecycle(t *testing.T) {
	b := &deadlineTerminals{}
	ctx, cancel := context.WithCancel(t.Context())
	server := &Server{ctx: ctx, cfg: Config{Backend: b}}
	defer func() { cancel(); server.wg.Wait() }()
	c := &clientConn{server: server, termChannels: map[uint8]termBinding{}, termToChan: map[string]uint8{}}
	detached := 0
	for i := range 8 {
		ch, start, err := c.bindTerminalChannel("term", make(chan []byte), func() {
			if !c.mu.TryLock() {
				t.Error("detach held the connection lock")
				return
			}
			c.mu.Unlock()
			detached++
		})
		if err != nil {
			t.Fatal(err)
		}
		start()
		if detached != i {
			t.Fatalf("after bind %d got %d detach calls", i, detached)
		}
		c.handleBinaryFrame(protocol.EncodeBinaryFrame(protocol.OpTermInput, ch, []byte("input")))
		c.handleBinaryFrame(protocol.EncodeBinaryFrame(protocol.OpTermResize, ch, protocol.EncodeTermResize(80+i, 24)))
		if b.calls != 2*(i+1) {
			t.Fatal("missing deadline on terminal operation")
		}
	}
}
