package backend

import (
	"fmt"
	"testing"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/host"
	"wada-desktop-go/internal/contract/agent"
)

var benchSink any

func benchMessages(n int, tool bool) []dto.Message {
	out := make([]dto.Message, 0, n)
	for i := range n {
		if i%2 == 0 {
			out = append(out, dto.Message{
				ID: fmt.Sprintf("u%d", i), Role: dto.RoleUser, Text: fmt.Sprintf("question %d", i),
				Parts: []dto.Part{{Kind: dto.PartText, Text: fmt.Sprintf("question %d", i)}},
			})
			continue
		}
		m := dto.Message{
			ID: fmt.Sprintf("a%d", i), Role: dto.RoleAssistant, Text: "answer",
			Parts: []dto.Part{{Kind: dto.PartText, Text: "answer"}},
			Model: dto.ModelRef{Provider: "p", ID: "m"},
		}
		if tool {
			m.Parts = append(m.Parts, dto.Part{Kind: dto.PartTool, Tool: &dto.Tool{
				ID: "t", Name: "bash", Kind: dto.ToolShell, Command: "echo hi",
				Output: []string{"hello", "world", "some longer output line"}, Status: "completed",
			}})
		}
		out = append(out, m)
	}
	return out
}

func BenchmarkConvertMessages(b *testing.B) {
	for _, tool := range []bool{false, true} {
		msgs := benchMessages(1000, tool)
		b.Run(fmt.Sprintf("tool=%v", tool), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				out := make([]agent.Message, len(msgs))
				for i, m := range msgs {
					out[i] = fromProtoMessage(m)
				}
				benchSink = out
			}
		})
	}
}

func BenchmarkExtendHistory(b *testing.B) {
	const transcript = 1000
	base := make([]agent.Message, transcript)
	for i := range base {
		base[i] = agent.Message{ID: agent.MessageID(fmt.Sprint(i)), Role: agent.RoleUser, Text: "question"}
	}
	h := new(host.Backend)
	p := &Plugin{host: h}
	const id agent.SessionID = "s1"
	delta := []dto.Message{{ID: "next", Role: dto.RoleUser, Text: "next"}}
	b.ReportAllocs()
	for b.Loop() {
		p.history = []cachedMessages{{id: id, epoch: "e1", messages: base, rev: "e1:1000"}}
		for range 100 {
			p.mergeHistory(h, id, p.history[0], delta, "e1")
		}
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*100), "ns/append")
}

func BenchmarkConvertEventDelta(b *testing.B) {
	ev := dto.Event{
		Kind:    dto.EventTextDelta,
		Session: "s1",
		Text:    &dto.TextEvent{Message: "m1", Ordinal: 1, Delta: "some words here", Text: "some words here and more"},
		Model:   dto.ModelRef{Provider: "p", ID: "m"},
	}
	b.ReportAllocs()
	for b.Loop() {
		benchSink = fromProtoEvent(ev)
	}
}
