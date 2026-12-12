package server

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestAuthLimiterBacksOffAfterRepeatedFailures(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	l := newAuthLimiter()
	l.now = func() time.Time { return now }

	for range authFreeFailures - 1 {
		l.fail("p")
		if w := l.retryAfter("p"); w != 0 {
			t.Fatalf("throttled before %d failures: %s", authFreeFailures, w)
		}
	}
	l.fail("p")
	if w := l.retryAfter("p"); w != authBaseDelay {
		t.Fatalf("after %d failures wait = %s, want %s", authFreeFailures, w, authBaseDelay)
	}
	l.fail("p")
	if w := l.retryAfter("p"); w != 2*authBaseDelay {
		t.Fatalf("next wait = %s, want %s", w, 2*authBaseDelay)
	}
	if w := l.retryAfter("other"); w != 0 {
		t.Fatalf("another peer was throttled: %s", w)
	}
	for range 40 {
		l.fail("p")
	}
	if w := l.retryAfter("p"); w != authMaxDelay {
		t.Fatalf("capped wait = %s, want %s", w, authMaxDelay)
	}
	now = now.Add(authForget)
	if w := l.retryAfter("p"); w != 0 {
		t.Fatalf("failures not forgotten: %s", w)
	}
	l.fail("q")
	l.succeed("q")
	if _, ok := l.peers["q"]; ok {
		t.Fatal("success kept the failure count")
	}
}

func TestAuthLimiterEvictsTheOldestPeerWhenFull(t *testing.T) {
	for _, oldest := range []int{0, 1, 37} {
		t.Run(fmt.Sprint(oldest), func(t *testing.T) { checkAuthLimiterEvictsTheOldestPeerWhenFull(t, oldest) })
	}
}

func checkAuthLimiterEvictsTheOldestPeerWhenFull(t *testing.T, oldest int) {
	now := time.Unix(1_000_000, 0)
	l := newAuthLimiter()
	l.now = func() time.Time { return now }
	for i := range authMaxPeers {
		now = now.Add(time.Millisecond)
		l.fail(fmt.Sprint("peer", (i+oldest)%authMaxPeers))
	}
	for range authFreeFailures {
		now = now.Add(time.Millisecond)
		l.fail("newcomer")
	}
	if len(l.peers) != authMaxPeers {
		t.Fatalf("peers = %d, want %d", len(l.peers), authMaxPeers)
	}
	if _, ok := l.peers[fmt.Sprint("peer", oldest)]; ok {
		t.Fatal("the oldest peer was kept")
	}
	if w := l.retryAfter("newcomer"); w == 0 {
		t.Fatal("a new peer past the limit was not throttled")
	}
	if w := l.retryAfter("someone-else"); w != 0 {
		t.Fatalf("an unseen peer is throttled: %s", w)
	}
}

func TestAuthLimiterThrottlesAttemptsMadeAtOnce(t *testing.T) {
	for _, size := range []int{1, 4, 5, 6, 16, 64} {
		l := newAuthLimiter()
		l.now = func() time.Time { return time.Unix(1000000, 0) }
		waits := make([]time.Duration, size)
		var wg sync.WaitGroup
		for i := range waits {
			wg.Go(func() { waits[i] = l.attempt("p") })
		}
		wg.Wait()
		admitted := 0
		for _, wait := range waits {
			if wait == 0 {
				admitted++
			} else if wait != authBaseDelay {
				t.Fatalf("unexpected delay %s", wait)
			}
		}
		if admitted != min(size, authFreeFailures) {
			t.Fatalf("admitted %d of %d", admitted, size)
		}
		l.succeed("p")
		if w := l.attempt("p"); w != 0 {
			t.Fatalf("throttled after success: %s", w)
		}
	}
}

func FuzzPeerBackoff(f *testing.F) {
	f.Add([]byte{0, 0, 0, 0, 0, 0, 1, 8, 0, 16, 32, 0, 64, 0, 128})
	f.Add([]byte{1, 1, 1, 1, 1, 1, 5, 1, 1, 1, 1, 1, 128})
	f.Fuzz(func(t *testing.T, trace []byte) {
		now := time.Unix(10000, 0)
		limiter := newAuthLimiter()
		limiter.now = func() time.Time { return now }
		type state struct {
			failures       int
			ready, expires time.Time
		}
		var model [4]state
		for step, op := range trace[:min(len(trace), 512)] {
			now = now.Add([]time.Duration{0, time.Second - time.Nanosecond, time.Second, 2 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute, 0}[op>>3&7])
			peer := op & 3
			key := string('a' + peer)
			m := &model[peer]
			if !now.Before(m.expires) {
				*m = state{}
			}
			if op&4 != 0 {
				limiter.succeed(key)
				*m = state{}
			} else {
				want := max(0, m.ready.Sub(now))
				if got := limiter.attempt(key); got != want {
					t.Fatalf("step %d peer %d waited %v, want %v", step, peer, got, want)
				}
				if want == 0 {
					m.failures++
					m.expires = now.Add(15 * time.Minute)
					if m.failures >= 5 {
						m.ready = now.Add(min(5*time.Minute, time.Second<<min(m.failures-5, 9)))
					}
				}
			}
			for i, other := range model {
				if got, want := limiter.retryAfter(string('a'+byte(i))), max(0, other.ready.Sub(now)); got != want {
					t.Fatalf("step %d changed peer %d delay to %v, want %v", step, i, got, want)
				}
			}
		}
	})
}
