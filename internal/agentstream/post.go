// Package agentstream schedules ordered agent events for desktop listeners.
package agentstream

import (
	"github.com/xleotranx/wada-kit/kernel"
	"wada-desktop-go/internal/contract/agent"
)

// Post schedules one immutable batch. A non-nil applied channel closes after
// dispatch. A waiting producer must also watch the scope's cancellation,
// since a disposed scope drops queued work.
func Post(scope *kernel.Scope, batch []agent.Event, applied chan<- struct{}) {
	deliver := func() {
		if applied != nil {
			defer close(applied)
		}
		kernel.Emit(scope, agent.Events, batch)
	}
	// Text consumers already schedule their visible changes. Keep the
	// fallback for mixed batches, including any future event kinds.
	for _, ev := range batch {
		if ev.Kind != agent.TextStarted && ev.Kind != agent.TextDelta && ev.Kind != agent.TextEnded {
			scope.PostQuiet(deliver)
			return
		}
	}
	scope.PostBackground(deliver)
}
