package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Pi-in-Go/PiG/coding"
	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
	"github.com/xleotranx/wada-kit/kittest"
	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/host"
	backendterminal "wada-desktop-go/internal/backend/terminal"
	"wada-desktop-go/internal/contract/agent"
	"wada-desktop-go/internal/contract/terminal"
	"wada-desktop-go/internal/plugintest"
)

func TestMain(m *testing.M) {
	for i, arg := range os.Args {
		if arg == "--terminal-worker" {
			if err := backendterminal.RunWorkerCLI(os.Args[i+1:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

var testModel = agent.ModelRef{Provider: "test-faux", ID: "faux-1"}

var enableFaux sync.Once

func waitFor(t *testing.T, h *kerneltest.Harness, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		h.Flush()
		time.Sleep(time.Millisecond)
	}
}

func call[T any](t *testing.T, h *kerneltest.Harness, fn func(context.Context) (T, error)) T {
	t.Helper()
	done := make(chan struct{})
	var value T
	var err error
	go func() { value, err = fn(context.Background()); close(done) }()
	waitFor(t, h, "call", func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func startBackendHarness(t *testing.T, extra ...kernel.Factory) (*kerneltest.Harness, *Plugin) {
	t.Helper()
	enableFaux.Do(coding.EnableTestFauxProvider)
	t.Setenv("PIG_TEST_FAUX", "1")
	t.Setenv("HOME", t.TempDir())
	hostFake := &kittest.Host{Data: t.TempDir()}
	var p *Plugin
	factory := func() kernel.Plugin {
		p = New().(*Plugin)
		return p
	}
	factories := append([]kernel.Factory{hostFake.New, factory}, extra...)
	h := kerneltest.New(t, factories...)
	waitFor(t, h, "backend ready", func() bool { return p.Status().State == agent.Ready })
	return h, p
}

func createChat(t *testing.T, h *kerneltest.Harness, p *Plugin, dir string) agent.Session {
	t.Helper()
	return call(t, h, func(ctx context.Context) (agent.Session, error) {
		return p.Create(ctx, agent.CreateSession{
			Directory: dir,
			Title:     "Example",
			Model:     testModel,
		})
	})
}

func TestBackendContract(t *testing.T) {
	h, p := startBackendHarness(t)
	s := createChat(t, h, p, t.TempDir())

	var approval agent.Approval
	kernel.On(h, agent.Events, func(batch []agent.Event) {
		for _, ev := range batch {
			if ev.Kind == agent.ApprovalRequested && ev.Approval != nil && approval.ID == "" {
				approval = *ev.Approval
			}
		}
	})
	disp := call(t, h, func(ctx context.Context) (agent.SendDisposition, error) {
		return p.Send(ctx, agent.Send{Session: s.ID, Text: "Run: write parity-write-output.txt"})
	})
	if disp != agent.SendAccepted {
		t.Fatalf("disposition = %v, want SendAccepted", disp)
	}
	waitFor(t, h, "session waiting for approval", func() bool { return approval.ID != "" })

	plugintest.CheckBackend(t, plugintest.BackendCase{
		Harness:   h,
		Session:   s.ID,
		Reconnect: p.Restart,
		RejectSend: func() (string, func() int) {
			return "another message", func() int { return 1 }
		},
	})
}

func TestSessionLifecycleChildrenAndDeletedTopic(t *testing.T) {
	h, p := startBackendHarness(t)
	dir := t.TempDir()
	s := createChat(t, h, p, dir)
	if s.ID == "" {
		t.Fatal("missing session ID")
	}

	page := call(t, h, func(ctx context.Context) (agent.SessionPage, error) {
		return p.Sessions(ctx, agent.SessionQuery{})
	})
	if len(page.Sessions) != 1 || page.Sessions[0].ID != s.ID {
		t.Fatalf("sessions = %+v", page)
	}

	child := call(t, h, func(ctx context.Context) (agent.Session, error) {
		return p.Spawn(ctx, agent.Spawn{
			Parent:    s.ID,
			Name:      "Reviewer",
			Directory: dir,
			Model:     testModel,
			Policy:    agent.ToolPolicy{Deny: []agent.ToolKind{agent.ToolEdit}},
		})
	})
	if child.ID == s.ID {
		t.Fatal("child shares parent identity")
	}
	page = call(t, h, func(ctx context.Context) (agent.SessionPage, error) {
		return p.Sessions(ctx, agent.SessionQuery{})
	})
	if len(page.Sessions) != 1 {
		t.Fatalf("children leaked into top-level list: %+v", page)
	}

	call(t, h, func(ctx context.Context) (struct{}, error) { return struct{}{}, p.Rename(ctx, s.ID, "Renamed") })
	page = call(t, h, func(ctx context.Context) (agent.SessionPage, error) {
		return p.Sessions(ctx, agent.SessionQuery{Search: "Renamed"})
	})
	if len(page.Sessions) != 1 || page.Sessions[0].Title != "Renamed" {
		t.Fatalf("rename did not persist: %+v", page)
	}

	var deleted agent.SessionID
	kernel.On(h, agent.Deleted, func(id agent.SessionID) { deleted = id })
	call(t, h, func(ctx context.Context) (struct{}, error) { return struct{}{}, p.Delete(ctx, s.ID) })
	waitFor(t, h, "deleted topic", func() bool { return deleted == s.ID })
}

func TestStreamingApprovalsChangesAndImageFit(t *testing.T) {
	h, p := startBackendHarness(t)
	dir := t.TempDir()
	s := createChat(t, h, p, dir)

	var events []agent.Event
	kernel.On(h, agent.Events, func(batch []agent.Event) {
		events = append(events, batch...)
	})

	disp := call(t, h, func(ctx context.Context) (agent.SendDisposition, error) {
		return p.Send(ctx, agent.Send{
			Session: s.ID,
			Text:    "Run: write parity-write-output.txt",
			Files:   []agent.File{{Name: "note.txt", MIME: "text/plain", Data: []byte("attached")}},
		})
	})
	if disp != agent.SendAccepted {
		t.Fatalf("disposition = %v, want SendAccepted", disp)
	}

	approved := false
	succeeded := false
	waitFor(t, h, "approval and completion", func() bool {
		for _, ev := range events {
			if ev.Kind == agent.TurnFailed {
				t.Fatalf("turn failed: %s", ev.Error)
			}
			if ev.Kind == agent.ApprovalRequested && !approved {
				approved = true
				call(t, h, func(ctx context.Context) (struct{}, error) {
					return struct{}{}, p.Reply(ctx, agent.Reply{
						Session:  ev.Approval.Session,
						Approval: ev.Approval.ID,
						Decision: agent.Once,
					})
				})
			}
			if ev.Kind == agent.TurnSucceeded {
				succeeded = true
			}
		}
		return succeeded
	})

	msgs := call(t, h, func(ctx context.Context) ([]agent.Message, error) { return p.Messages(ctx, s.ID) })
	if len(msgs) < 2 || !strings.Contains(msgs[0].Text, "parity-write-output.txt") || len(msgs[0].Files) != 1 || msgs[0].Files[0].Name != "note.txt" {
		t.Fatalf("messages = %+v", msgs)
	}
	foundFinal := slices.ContainsFunc(msgs, func(m agent.Message) bool {
		if m.Role != agent.RoleAssistant {
			return false
		}
		if m.Text == "wrote" {
			return true
		}
		return slices.ContainsFunc(m.Parts, func(p agent.Part) bool { return p.Text == "wrote" })
	})
	if !foundFinal {
		t.Fatalf("assistant reply missing: %+v", msgs)
	}

	again := call(t, h, func(ctx context.Context) ([]agent.Message, error) { return p.Messages(ctx, s.ID) })
	if len(again) != len(msgs) || &again[0] != &msgs[0] {
		t.Fatal("unchanged transcript should reuse the cached messages")
	}

	changes := call(t, h, func(ctx context.Context) ([]agent.FileChange, error) { return p.Changes(ctx, s.ID) })
	if len(changes) != 1 || changes[0].Path != "parity-write-output.txt" || !strings.Contains(changes[0].Patch, "+hello from faux") {
		t.Fatalf("changes = %+v", changes)
	}

	// Verify agent.ImagesKey RPC.
	img := image.NewNRGBA(image.Rect(0, 0, 120, 80))
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	dims := call(t, h, func(ctx context.Context) ([2]int, error) {
		w, hh, err := p.Fit(ctx, agent.ModelRef{}, agent.File{Name: "shot.png", MIME: "image/png", Data: pngBuf.Bytes()})
		return [2]int{w, hh}, err
	})
	if dims != [2]int{120, 80} {
		t.Fatalf("Fit = %v, want [120 80]", dims)
	}
}

func TestRestartAdvancesAttempt(t *testing.T) {
	h, p := startBackendHarness(t)
	first := p.Status()
	if first.State != agent.Ready || first.Endpoint != "Embedded PiG" || first.Version != host.Version || first.Origin == "" {
		t.Fatalf("status = %+v", first)
	}
	dir := t.TempDir()
	s := createChat(t, h, p, dir)

	p.Restart()
	waitFor(t, h, "restart ready", func() bool {
		st := p.Status()
		return st.State == agent.Ready && st.Attempt > first.Attempt
	})
	st := p.Status()
	if st.Endpoint != "Embedded PiG" || st.Version != host.Version || st.Origin == "" {
		t.Fatalf("status after restart = %+v", st)
	}
	page := call(t, h, func(ctx context.Context) (agent.SessionPage, error) {
		return p.Sessions(ctx, agent.SessionQuery{})
	})
	if len(page.Sessions) != 1 || page.Sessions[0].ID != s.ID {
		t.Fatalf("sessions after restart = %+v", page)
	}
}

func TestOpenFailureSetsDown(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(bad, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	hostFake := &kittest.Host{Data: bad}
	var p *Plugin
	factory := func() kernel.Plugin {
		p = New().(*Plugin)
		return p
	}
	h := kerneltest.New(t, hostFake.New, factory)
	waitFor(t, h, "backend down", func() bool { return p.Status().State == agent.Down })
	st := p.Status()
	if st.Err == nil || st.Endpoint != "Embedded PiG" {
		t.Fatalf("status = %+v", st)
	}
	err := call(t, h, func(ctx context.Context) (error, error) {
		_, err := p.Sessions(ctx, agent.SessionQuery{})
		return err, nil
	})
	if !errors.Is(err, agent.ErrNotConnected) {
		t.Fatalf("Sessions while down = %v, want ErrNotConnected", err)
	}
	attempt := st.Attempt
	p.Restart()
	waitFor(t, h, "backend down again", func() bool {
		st := p.Status()
		return st.State == agent.Down && st.Attempt > attempt
	})
}

func TestProvidesTerminalService(t *testing.T) {
	h, p := startBackendHarness(t)
	dataDir := p.shellHost.(*kittest.Host).Data
	sup := backendterminal.NewSupervisor(backendterminal.SupervisorOptions{DataDir: dataDir})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = sup.ShutdownWorker(ctx)
		_ = sup.Close()
	})

	svc, ok := kernel.Use(h, terminal.ServiceKey)
	if !ok {
		t.Fatal("backend plugin did not provide terminal.ServiceKey")
	}
	info := call(t, h, func(ctx context.Context) (terminal.Info, error) {
		return svc.Create(ctx, terminal.CreateRequest{
			Name:      "probe",
			Directory: t.TempDir(),
			Shell:     "/bin/sh",
			Cols:      80,
			Rows:      24,
		})
	})
	if info.ID == "" || !info.Running {
		t.Fatalf("created terminal = %+v", info)
	}
	list := call(t, h, func(ctx context.Context) ([]terminal.Info, error) {
		return svc.List(ctx)
	})
	if !slices.ContainsFunc(list, func(ti terminal.Info) bool { return ti.ID == info.ID }) {
		t.Fatalf("terminals = %+v, missing %q", list, info.ID)
	}

	stream := call(t, h, func(ctx context.Context) (terminal.Stream, error) {
		return svc.Attach(ctx, terminal.AttachRequest{ID: info.ID, Cols: 90, Rows: 30})
	})
	if stream.Info().ID != info.ID || stream.Output() == nil {
		t.Fatalf("attached stream = %+v", stream.Info())
	}
	if err := stream.WriteInput([]byte("echo ADAPTER_OK\n")); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	deadline := time.After(5 * time.Second)
	for !strings.Contains(output.String(), "ADAPTER_OK") {
		select {
		case chunk, ok := <-stream.Output():
			if !ok {
				t.Fatalf("stream ended before output: %q", output.String())
			}
			output.Write(chunk)
		case <-deadline:
			t.Fatalf("timed out waiting for output: %q", output.String())
		}
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	call(t, h, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, svc.Kill(ctx, info.ID)
	})
}

func TestReplacingALoginCancelsThePreviousOne(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	h, p := startBackendHarness(t)
	p.login("anthropic", dto.ProviderAuthAPIKey)
	first := p.providers.loginID
	waitFor(t, h, "first login prompt", func() bool {
		return p.providers.loginID == first && p.providers.awaitingAnswer
	})

	p.login("openai", dto.ProviderAuthAPIKey)
	second := p.providers.loginID
	if second == first || second == "" {
		t.Fatalf("login IDs first=%q second=%q", first, second)
	}
	waitFor(t, h, "second login prompt", func() bool {
		return p.providers.loginID == second && p.providers.awaitingAnswer
	})
	b, err := p.current()
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, h, "first login cancelled", func() bool {
		return b.AnswerProviderLogin(context.Background(), first, "x") != nil
	})
}

func TestOfflineLoginReleasesState(t *testing.T) {
	_, p := startBackendHarness(t)
	run := p.run
	p.run = nil
	defer func() { p.run = run }()
	for _, kind := range []dto.ProviderAuthType{dto.ProviderAuthAPIKey, dto.ProviderAuthOAuth} {
		p.providers.busy = true
		p.login("offline", kind)
		if p.providers.busy || p.providers.loginID != "" || p.providers.err != agent.ErrNotConnected.Error() {
			t.Errorf("offline %s login left stale state", kind)
		}
	}
}

// A refusal names the reason once, without repeating the backend's own
// "not sent" prefix.
func TestRefusedSendSaysItOnce(t *testing.T) {
	for _, attempts := range []int{1, 2, 4} {
		t.Run(fmt.Sprint(attempts), func(t *testing.T) {
			h, p := startBackendHarness(t)
			s := createChat(t, h, p, t.TempDir())
			for range attempts {
				err := call(t, h, func(ctx context.Context) (error, error) {
					_, err := p.Send(ctx, agent.Send{
						Session: s.ID,
						Text:    "please look at this",
						Files:   []agent.File{{Name: "data.bin", MIME: "application/octet-stream", Data: []byte("x")}},
					})
					return err, nil
				})
				want := "the message was not sent: PiG takes images and text files, not data.bin"
				if !errors.Is(err, agent.ErrNotSent) || err.Error() != want {
					t.Fatalf("err = %v, want %q", err, want)
				}
			}
			msgs := call(t, h, func(ctx context.Context) ([]agent.Message, error) { return p.Messages(ctx, s.ID) })
			if len(msgs) != 0 {
				t.Fatalf("refused sends stored messages: %+v", msgs)
			}
		})
	}
}
