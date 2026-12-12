package schedules

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"wada-desktop-go/internal/daemon/store"
	"wada-desktop-go/internal/protocol"
)

func TestCronNext(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct{ expr, from, want string }{
		{"*/15 * * * *", "2026-11-28 10:07", "2026-11-28 10:15"},
		{"0 9 * * 1-5", "2026-11-28 10:00", "2026-11-30 09:00"}, // Saturday → Monday
		{"30 2 1 * *", "2026-11-28 10:00", "2026-12-01 02:30"},
		{"0 0 * * 7", "2026-11-28 10:00", "2026-11-29 00:00"}, // 7 is Sunday
		{"@daily", "2026-12-31 23:59", "2027-01-01 00:00"},
		{"0 12 13 * 5", "2026-11-28 10:00", "2026-12-04 12:00"}, // the 13th or a Friday
		{"5,10 8-9 * * *", "2026-11-28 08:10", "2026-11-28 09:05"},
	} {
		cr, err := ParseCron(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		if got := cr.Next(at(c.from)); !got.Equal(at(c.want)) {
			t.Errorf("%s after %s = %s, want %s", c.expr, c.from, got.Format("2006-01-02 15:04 Mon"), c.want)
		}
	}
	for _, bad := range []string{"* * * *", "60 * * * *", "*/0 * * * *", "5-1 * * * *", "x * * * *"} {
		if _, err := ParseCron(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestValidate(t *testing.T) {
	for _, c := range []struct {
		spec protocol.ScheduleSpec
		ok   bool
	}{
		{protocol.ScheduleSpec{Prompt: "check CI", Every: "30m"}, true},
		{protocol.ScheduleSpec{Prompt: "check CI", Cron: "@hourly", Session: "s1"}, true},
		{protocol.ScheduleSpec{Prompt: "", Every: "30m"}, false},
		{protocol.ScheduleSpec{Prompt: "x", Every: "10s"}, false},
		{protocol.ScheduleSpec{Prompt: "x", Every: "1h", Cron: "@daily"}, false},
		{protocol.ScheduleSpec{Prompt: "x"}, false},
		{protocol.ScheduleSpec{Prompt: "x", Every: "1h", Session: "s", Directory: "/d"}, false},
		{protocol.ScheduleSpec{Prompt: "x", Every: "1h", Mode: "yolo"}, false},
	} {
		got, err := Validate(c.spec)
		if (err == nil) != c.ok {
			t.Errorf("%+v: err %v", c.spec, err)
		}
		if err == nil && got.Name == "" {
			t.Errorf("%+v: no name", c.spec)
		}
	}
}

type fakeRunner struct {
	mu      sync.Mutex
	created []protocol.CreateSessionRequest
	sent    []protocol.SendRequest
	running map[string]bool
	sendErr error
	n       int
}

func (f *fakeRunner) Create(_ context.Context, req protocol.CreateSessionRequest) (protocol.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, req)
	f.n++
	return protocol.Session{ID: "new" + string(rune('0'+f.n))}, nil
}

func (f *fakeRunner) Send(_ context.Context, req protocol.SendRequest) (protocol.SendDisposition, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, req)
	return protocol.SendAccepted, f.sendErr
}

func (f *fakeRunner) Running(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running[id]
}

func TestServiceRunsAndRecords(t *testing.T) {
	st, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	clock := time.Date(2026, 11, 28, 10, 0, 0, 0, time.Local)
	var clockMu sync.Mutex
	now := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return clock }
	advance := func(d time.Duration) { clockMu.Lock(); clock = clock.Add(d); clockMu.Unlock() }
	run := &fakeRunner{running: map[string]bool{}}
	var events []protocol.Schedule
	var evMu sync.Mutex
	s, err := open(t.Context(), st, run, func(ev protocol.Event) {
		evMu.Lock()
		events = append(events, *ev.Schedule)
		evMu.Unlock()
	}, now)
	if err != nil {
		t.Fatal(err)
	}

	beat, err := s.Create(t.Context(), protocol.ScheduleSpec{Prompt: "keep going", Every: "10m", Session: "chat1"})
	if err != nil {
		t.Fatal(err)
	}
	daily, err := s.Create(t.Context(), protocol.ScheduleSpec{Name: "Triage", Prompt: "triage issues", Cron: "0 9 * * *", Workspace: "wks1", Profile: "triager"})
	if err != nil {
		t.Fatal(err)
	}
	if beat.NextRun != clock.Add(10*time.Minute).UnixMilli() || beat.Name != "keep going" {
		t.Fatalf("heartbeat = %+v", beat)
	}

	// Due: the heartbeat runs; the daily one waits for 9:00 tomorrow.
	advance(10 * time.Minute)
	s.due(t.Context())
	s.wg.Wait()
	if len(run.sent) != 1 || run.sent[0].Session != "chat1" || run.sent[0].Text != "keep going" || len(run.created) != 0 {
		t.Fatalf("sent %+v created %+v", run.sent, run.created)
	}
	// Busy: skipped, and not queued.
	run.running["chat1"] = true
	advance(10 * time.Minute)
	s.due(t.Context())
	s.wg.Wait()
	if got := s.get(beat.ID); got.LastStatus != protocol.ScheduleSkipped || len(run.sent) != 1 {
		t.Fatalf("busy heartbeat = %+v, sent %d", got, len(run.sent))
	}

	// Run now starts a new conversation as the profile, in the workspace.
	if err := s.RunNow(daily.ID); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	if len(run.created) != 1 || run.created[0].Workspace != "wks1" || run.created[0].Profile != "triager" {
		t.Fatalf("created %+v", run.created)
	}
	got := s.get(daily.ID)
	if got.LastStatus != protocol.ScheduleRan || got.LastSession != "new1" || got.NextRun != daily.NextRun {
		t.Fatalf("daily after run now = %+v", got)
	}
	// A failed send is recorded, not retried.
	run.sendErr = errors.New("boom")
	run.running["chat1"] = false
	advance(10 * time.Minute)
	s.due(t.Context())
	s.wg.Wait()
	if got := s.get(beat.ID); got.LastStatus != protocol.ScheduleFailed || got.LastError != "boom" || len(run.sent) != 3 {
		t.Fatalf("failed heartbeat = %+v, sent %d", got, len(run.sent))
	}

	// Paused: no next run. Reopened: still there, next counted from now.
	spec := beat.ScheduleSpec
	spec.Paused = true
	if p, err := s.Update(t.Context(), beat.ID, spec); err != nil || p.NextRun != 0 {
		t.Fatalf("paused = %+v, %v", p, err)
	}
	again, err := open(t.Context(), st, run, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if list := again.List(); len(list) != 2 || list[0].Name != "Triage" || list[1].LastStatus != protocol.ScheduleFailed {
		t.Fatalf("reopened = %+v", list)
	}
	if err := s.Delete(t.Context(), daily.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(t.Context(), daily.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	evMu.Lock()
	last := events[len(events)-1]
	evMu.Unlock()
	if !last.Removed || last.ID != daily.ID {
		t.Fatalf("last event = %+v", last)
	}
}

func (s *Service) get(id string) protocol.Schedule {
	s.mu.Lock()
	defer s.mu.Unlock()
	return *s.list[id]
}

func TestReopenKeepsAnEveryScheduleInterval(t *testing.T) {
	for _, elapsed := range []time.Duration{0, time.Millisecond, 9 * time.Hour, 24*time.Hour - time.Millisecond} {
		t.Run(fmt.Sprint(elapsed), func(t *testing.T) {
			st, err := store.Open(t.Context(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			clock := time.Date(2026, 11, 28, 10, 0, 0, 0, time.Local)
			now := func() time.Time { return clock }
			run := &fakeRunner{running: map[string]bool{}}
			s, err := open(t.Context(), st, run, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			daily, err := s.Create(t.Context(), protocol.ScheduleSpec{Prompt: "summarize", Every: "24h"})
			if err != nil {
				t.Fatal(err)
			}

			// Restart before the deadline must preserve it.
			clock = clock.Add(elapsed)
			again, err := open(t.Context(), st, run, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			if got := again.get(daily.ID).NextRun; got != daily.NextRun {
				t.Fatalf("next run after restart = %d, want %d", got, daily.NextRun)
			}

			// Restarted after its time passed while wadad was down: it runs now.
			clock = clock.Add(25*time.Hour - elapsed)
			late, err := open(t.Context(), st, run, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			if got := late.get(daily.ID).NextRun; got != clock.UnixMilli() {
				t.Fatalf("overdue next run = %d, want now %d", got, clock.UnixMilli())
			}
			late.due(t.Context())
			late.wg.Wait()
			if len(run.created) != 1 {
				t.Fatalf("overdue schedule created %d conversations, want 1", len(run.created))
			}
		})
	}
}

func TestManualRunPreservesNextTimeAcrossRestart(t *testing.T) {
	for _, elapsed := range []time.Duration{time.Minute, time.Hour, 23 * time.Hour} {
		t.Run(fmt.Sprint(elapsed), func(t *testing.T) { checkManualRunPreservesNextTimeAcrossRestart(t, elapsed) })
	}
}

func checkManualRunPreservesNextTimeAcrossRestart(t *testing.T, elapsed time.Duration) {
	st, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	clock := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	runner := &fakeRunner{}
	service, err := open(t.Context(), st, runner, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	created, err := service.Create(t.Context(), protocol.ScheduleSpec{Prompt: "summarize", Every: "24h"})
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(elapsed)
	if err := service.RunNow(created.ID); err != nil {
		t.Fatal(err)
	}
	service.wg.Wait()
	reopened, err := open(t.Context(), st, runner, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.get(created.ID).NextRun; got != created.NextRun {
		t.Fatalf("restart moved the next run by %s", time.UnixMilli(got).Sub(time.UnixMilli(created.NextRun)))
	}
}

type pausedSend struct {
	fakeRunner
	entered, release chan struct{}
}

func (r *pausedSend) Send(ctx context.Context, req protocol.SendRequest) (protocol.SendDisposition, error) {
	close(r.entered)
	select {
	case <-r.release:
		return r.fakeRunner.Send(ctx, req)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestInFlightScheduleEdits(t *testing.T) {
	for _, remove := range []bool{false, true} {
		for _, fail := range []bool{false, true} {
			t.Run(fmt.Sprintf("delete=%t/fail=%t", remove, fail), func(t *testing.T) {
				st, err := store.Open(t.Context(), t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				defer st.Close()
				run := &pausedSend{entered: make(chan struct{}), release: make(chan struct{})}
				if fail {
					run.sendErr = errors.New("failed")
				}
				s, err := Open(t.Context(), st, run, nil)
				if err != nil {
					t.Fatal(err)
				}
				sc, err := s.Create(t.Context(), protocol.ScheduleSpec{Every: "1h", Prompt: "before"})
				if err != nil {
					t.Fatal(err)
				}
				if err = s.RunNow(sc.ID); err != nil {
					t.Fatal(err)
				}
				resume := sync.OnceFunc(func() { close(run.release); s.wg.Wait() })
				defer resume()
				select {
				case <-run.entered:
				case <-time.After(5 * time.Second):
					t.Fatal("send did not start")
				}
				if remove {
					err = s.Delete(t.Context(), sc.ID)
				} else {
					_, err = s.Update(t.Context(), sc.ID, protocol.ScheduleSpec{Every: "2h", Prompt: "after"})
				}
				if err != nil {
					t.Fatal(err)
				}
				resume()
				reloaded, err := Open(t.Context(), st, run, nil)
				if err != nil {
					t.Fatal(err)
				}
				for _, state := range []*Service{s, reloaded} {
					list := state.List()
					if remove {
						if len(list) != 0 {
							t.Fatal("deleted schedule resurrected")
						}
					} else if len(list) != 1 || list[0].Prompt != "after" || list[0].Every != "2h" || (list[0].LastStatus == protocol.ScheduleFailed) != fail {
						t.Fatalf("lost update: %+v", list)
					}
				}
			})
		}
	}
}
