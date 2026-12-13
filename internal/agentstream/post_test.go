package agentstream

import (
	"slices"
	"testing"
	"time"

	"github.com/xleotranx/wada-kit/kernel"
	"github.com/xleotranx/wada-kit/kernel/kerneltest"
	"wada-desktop-go/internal/contract/agent"
)

type listener struct {
	ctx  *kernel.Context
	seen []agent.EventKind
}

func (*listener) Manifest() kernel.Manifest { return kernel.Manifest{ID: "listener"} }

func (p *listener) Setup(c *kernel.Context) error {
	p.ctx = c
	kernel.On(c, agent.Events, func(batch []agent.Event) {
		for _, e := range batch {
			p.seen = append(p.seen, e.Kind)
			if e.Session == "shown" {
				c.Invalidate()
			}
		}
	})
	return nil
}

func TestStreamFrames(t *testing.T) {
	p := &listener{}
	h := kerneltest.Start(t, kerneltest.Config{QuietRedraw: time.Millisecond}, func() kernel.Plugin { return p })
	h.Flush()
	scope := p.ctx.NewScope()
	before := h.Frames()
	done := make(chan struct{})
	Post(scope, []agent.Event{{Kind: agent.TextStarted}, {Kind: agent.TextDelta}, {Kind: agent.TextEnded}}, done)
	select {
	case <-done:
		t.Fatal("ack before dispatch")
	default:
	}
	h.RunPosts()
	select {
	case <-done:
	default:
		t.Fatal("missing ack")
	}
	time.Sleep(20 * time.Millisecond)
	if !slices.Equal(p.seen, []agent.EventKind{agent.TextStarted, agent.TextDelta, agent.TextEnded}) || h.Frames() != before {
		t.Fatalf("hidden stream delivered %v with %d frames", p.seen, h.Frames()-before)
	}
	Post(scope, []agent.Event{{Kind: agent.TextDelta, Session: "shown"}}, nil)
	h.RunPosts()
	if h.Frames() != before+1 {
		t.Fatal("visible listener lost its redraw")
	}

	Post(scope, []agent.Event{{Kind: agent.TextDelta}, {Kind: agent.ApprovalRequested}, {Kind: agent.TextEnded}}, nil)
	h.RunPosts()
	deadline := time.Now().Add(2 * time.Second)
	for h.Frames() == before+1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if h.Frames() != before+2 {
		t.Fatal("mixed batch lost fallback redraw")
	}
}
