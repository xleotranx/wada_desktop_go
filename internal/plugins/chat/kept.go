package chat

import (
	"encoding/binary"
	"hash/maphash"
	"math"
	"slices"

	"wada-desktop-go/internal/contract/agent"

	"github.com/egoist/mygo/ui"
)

// keptLimit is how many conversations the user left keep their transcript
// in memory, besides the open one.
const keptLimit = 8

// kept is a conversation the user left, as it was on show: coming back to it
// shows it at once, scrolled where it was, while it is read again.
type kept struct {
	id       agent.SessionID
	t        transcript
	list     ui.ListState
	expanded map[uint64]bool
	worked   map[uint64]bool
}

// keptSet holds the conversations left most recently, newest first.
type keptSet []*kept

func (s keptSet) find(id agent.SessionID) *kept {
	if i := slices.IndexFunc(s, func(k *kept) bool { return k.id == id }); i >= 0 {
		return s[i]
	}
	return nil
}

// take removes id's entry and returns it, or nil.
func (s *keptSet) take(id agent.SessionID) *kept {
	i := slices.IndexFunc(*s, func(k *kept) bool { return k.id == id })
	if i < 0 {
		return nil
	}
	k := (*s)[i]
	*s = slices.Delete(*s, i, i+1)
	return k
}

// put keeps k first, dropping the oldest past keptLimit.
func (s *keptSet) put(k *kept) {
	s.take(k.id)
	*s = slices.Insert(*s, 0, k)
	if len(*s) > keptLimit {
		clear((*s)[keptLimit:])
		*s = (*s)[:keptLimit]
	}
}

var readSeed = maphash.MakeSeed()

// readSum identifies what a read returned, so that reading a conversation
// again rebuilds the transcript only when it changed. Every field of a
// message is hashed with its length, so equal fields hash alike and any
// change hashes differently, without encoding the whole conversation.
func readSum(messages []agent.Message) uint64 {
	var h maphash.Hash
	h.SetSeed(readSeed)
	writeSumU64(&h, uint64(len(messages)))
	for _, m := range messages {
		writeSumString(&h, string(m.ID))
		writeSumU64(&h, uint64(m.Role))
		writeSumString(&h, m.Text)
		writeSumU64(&h, uint64(len(m.Files)))
		for _, f := range m.Files {
			writeSumString(&h, f.Name)
			writeSumString(&h, f.MIME)
			writeSumU64(&h, uint64(len(f.Data)))
			h.Write(f.Data)
		}
		writeSumU64(&h, uint64(len(m.Parts)))
		for _, p := range m.Parts {
			writeSumU64(&h, uint64(p.Kind))
			writeSumString(&h, p.Text)
			if p.Tool == nil {
				h.WriteByte(0)
				continue
			}
			h.WriteByte(1)
			t := p.Tool
			writeSumString(&h, t.ID)
			writeSumString(&h, t.Name)
			writeSumU64(&h, uint64(t.Kind))
			writeSumString(&h, t.Command)
			writeSumU64(&h, uint64(len(t.Output)))
			for _, out := range t.Output {
				writeSumString(&h, out)
			}
			writeSumString(&h, t.Status)
			writeSumU64(&h, uint64(t.Exit))
			if t.Truncated {
				h.WriteByte(1)
			} else {
				h.WriteByte(0)
			}
		}
		writeSumString(&h, m.Model.Provider)
		writeSumString(&h, m.Model.ID)
		writeSumString(&h, m.Model.Variant)
		writeSumU64(&h, math.Float64bits(m.Cost))
		writeSumU64(&h, uint64(m.Tokens.Input))
		writeSumU64(&h, uint64(m.Tokens.Output))
		writeSumU64(&h, uint64(m.Tokens.Reasoning))
		writeSumU64(&h, uint64(m.Tokens.CacheRead))
		writeSumU64(&h, uint64(m.Tokens.CacheWrite))
	}
	return h.Sum64() | 1
}

func writeSumU64(h *maphash.Hash, v uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	h.Write(b[:])
}

func writeSumString(h *maphash.Hash, s string) {
	writeSumU64(h, uint64(len(s)))
	h.WriteString(s)
}
