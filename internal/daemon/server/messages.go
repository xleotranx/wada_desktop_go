package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"wada-desktop-go/internal/protocol"
)

// Leave space for the RPC envelope and Noise overhead below the 4 MiB relay cap.
const messagePageBytes = 3 << 20

func pageMessages(messages []protocol.Message, req protocol.MessagesRequest) (protocol.MessagesPage, *protocol.RPCError) {
	index, offset := req.Index, req.Offset
	if index < 0 || index > len(messages) || offset < 0 || (index == len(messages) && offset != 0) {
		return protocol.MessagesPage{}, invalidErr(errors.New("invalid transcript cursor"))
	}

	var page protocol.MessagesPage
	size := 2 // JSON array brackets
	for index < len(messages) {
		raw, err := json.Marshal(messages[index])
		if err != nil {
			return protocol.MessagesPage{}, internalErr(err)
		}
		if offset >= len(raw) {
			return protocol.MessagesPage{}, invalidErr(errors.New("transcript changed while loading"))
		}
		if size+len(raw)+1 > messagePageBytes || offset != 0 {
			if len(page.Messages) > 0 {
				break
			}
			sum := sha256.Sum256(raw)
			revision := hex.EncodeToString(sum[:])
			if offset != 0 && req.Revision != revision {
				return protocol.MessagesPage{}, &protocol.RPCError{Code: protocol.ErrCodeConflict, Message: "transcript changed while loading"}
			}
			end := offset + min(messagePageBytes*3/4, len(raw)-offset)
			page.Fragment = raw[offset:end]
			if end < len(raw) {
				page.NextIndex, page.NextOffset, page.More = index, end, true
				page.Revision = revision
				return page, nil
			}
			index++
			break
		}
		page.Messages = append(page.Messages, raw)
		size += len(raw) + 1
		index++
	}
	page.NextIndex, page.More = index, index < len(messages)
	return page, nil
}
