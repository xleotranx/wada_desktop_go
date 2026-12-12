package server

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"wada-desktop-go/internal/protocol"
)

// abf99a7: the wire representation must be lossless even when a fragment
// ends in the middle of a multi-byte character or JSON escape.
func TestTranscriptPagingProperty(t *testing.T) {
	for _, unit := range []string{"x", "🌏", "\n"} {
		messages := []protocol.Message{{Text: "head"}, {Text: strings.Repeat(unit, messagePageBytes/len(unit)+1)}, {Text: "tail"}}
		var req protocol.MessagesRequest
		var restored []json.RawMessage
		var partial []byte
		for {
			page, rpcErr := pageMessages(messages, req)
			if rpcErr != nil {
				t.Fatal(rpcErr)
			}
			wire, err := json.Marshal(page)
			if err != nil || len(wire) >= 4<<20 {
				t.Fatalf("wire size %d, %v", len(wire), err)
			}
			restored = append(restored, page.Messages...)
			if len(page.Fragment) > 0 {
				partial = append(partial, page.Fragment...)
				if page.NextOffset == 0 {
					restored = append(restored, partial)
					partial = nil
				}
			}
			if !page.More {
				break
			}
			if page.NextIndex < req.Index || page.NextIndex == req.Index && page.NextOffset <= req.Offset {
				t.Fatal("cursor did not progress")
			}
			req = protocol.MessagesRequest{Index: page.NextIndex, Offset: page.NextOffset, Revision: page.Revision}
			if req.Offset > 0 {
				stale := req
				stale.Revision = "other"
				if _, failure := pageMessages(messages, stale); failure == nil || failure.Code != protocol.ErrCodeConflict {
					t.Fatal("accepted stale cursor")
				}
			}
		}
		got, err := json.Marshal(restored)
		want, werr := json.Marshal(messages)
		if err != nil || werr != nil || !bytes.Equal(got, want) {
			t.Fatal("transcript changed during paging")
		}
	}
}
