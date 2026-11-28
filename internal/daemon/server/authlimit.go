package server

import (
	"sync"
	"time"
)

// Failed remote sign-ins are throttled per peer: after authFreeFailures in a
// row, each further attempt must wait a doubling delay, up to authMaxDelay.
// A peer's count is forgotten authForget after its last failure. A relay
// client's peer is the address the relay reports for it.
const (
	authFreeFailures = 5
	authBaseDelay    = time.Second
	authMaxDelay     = 5 * time.Minute
	authForget       = 15 * time.Minute
	authMaxPeers     = 4096
)

type authFailure struct {
	count int
	last  time.Time
}

type authLimiter struct {
	mu    sync.Mutex
	now   func() time.Time
	peers map[string]authFailure
}

func newAuthLimiter() *authLimiter {
	return &authLimiter{now: time.Now, peers: map[string]authFailure{}}
}

func (l *authLimiter) delay(count int) time.Duration {
	if count < authFreeFailures {
		return 0
	}
	d := authBaseDelay
	for i := authFreeFailures; i < count && d < authMaxDelay; i++ {
		d *= 2
	}
	return min(d, authMaxDelay)
}

// retryAfter reports how long peer must still wait before its next attempt.
func (l *authLimiter) retryAfter(peer string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.retryAfterLocked(peer)
}

func (l *authLimiter) retryAfterLocked(peer string) time.Duration {
	f, ok := l.peers[peer]
	if !ok {
		return 0
	}
	now := l.now()
	if now.Sub(f.last) >= authForget {
		delete(l.peers, peer)
		return 0
	}
	return max(0, f.last.Add(l.delay(f.count)).Sub(now))
}

// attempt starts a sign-in by peer: it reports how long peer must still wait,
// or, when it need not, counts the attempt as failed until succeed clears it.
// Counting before the check, under one lock, means attempts made at the same
// time are throttled like attempts made one after another.
func (l *authLimiter) attempt(peer string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if wait := l.retryAfterLocked(peer); wait > 0 {
		return wait
	}
	l.failLocked(peer)
	return 0
}

func (l *authLimiter) fail(peer string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failLocked(peer)
}

func (l *authLimiter) failLocked(peer string) {
	now := l.now()
	if _, ok := l.peers[peer]; !ok && len(l.peers) >= authMaxPeers {
		for k, f := range l.peers {
			if now.Sub(f.last) >= authForget {
				delete(l.peers, k)
			}
		}
		if len(l.peers) >= authMaxPeers {
			// Forget the peer that failed longest ago rather than make
			// new peers share a key one of them could keep throttled.
			oldest := ""
			for k, f := range l.peers {
				if oldest == "" || f.last.Before(l.peers[oldest].last) {
					oldest = k
				}
			}
			delete(l.peers, oldest)
		}
	}
	f := l.peers[peer]
	if now.Sub(f.last) >= authForget {
		f.count = 0
	}
	f.count++
	f.last = now
	l.peers[peer] = f
}

func (l *authLimiter) succeed(peer string) {
	l.mu.Lock()
	delete(l.peers, peer)
	l.mu.Unlock()
}
