package server

import (
	"context"
	"encoding/json"

	"wada-desktop-go/internal/daemon/search"
	"wada-desktop-go/internal/protocol"
)

// MemoryBackend is optionally implemented by Backends that expose full-text
// entry extraction and read-only session inspection.
type MemoryBackend interface {
	InspectSession(ctx context.Context, id string) (protocol.SessionInspection, error)
	SearchableEntries(ctx context.Context, id string) ([]protocol.SearchEntry, error)
}

func (s *Server) handleMemory(ctx context.Context, method string, payload json.RawMessage) (any, *protocol.RPCError, bool) {
	switch method {
	case protocol.MethodSearchMessages:
		var req protocol.SearchMessagesRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		if s.search == nil {
			return []protocol.SearchHit{}, nil, true
		}
		hits, err := s.search.Search(ctx, search.Query{
			Text:      req.Query,
			Workspace: req.Workspace,
			SessionID: req.Session,
			Limit:     req.Limit,
		})
		if err != nil {
			return nil, backendErr(err), true
		}
		out := make([]protocol.SearchHit, len(hits))
		for i, h := range hits {
			out[i] = protocol.SearchHit(h)
		}
		return out, nil, true

	case protocol.MethodSessionInspect:
		var req protocol.SessionInspectRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		mb, ok := s.cfg.Backend.(MemoryBackend)
		if !ok {
			return nil, &protocol.RPCError{Code: protocol.ErrCodeNotFound, Message: "session inspection unavailable"}, true
		}
		insp, err := mb.InspectSession(ctx, req.Session)
		if err != nil {
			return nil, backendErr(err), true
		}
		if s.config != nil {
			insp.Config = s.configProvenanceFor(ctx, req.Session, insp.Directory)
		}
		return insp, nil, true
	}
	return nil, nil, false
}

func (s *Server) indexSessionAsync(sessionID string) {
	if s.search == nil || sessionID == "" {
		return
	}
	mb, ok := s.cfg.Backend.(MemoryBackend)
	if !ok {
		return
	}
	s.indexMu.Lock()
	if s.indexActive == nil {
		s.indexActive = map[string]bool{}
		s.indexPending = map[string]bool{}
	}
	if s.indexActive[sessionID] {
		s.indexPending[sessionID] = true
		s.indexMu.Unlock()
		return
	}
	s.indexActive[sessionID] = true
	s.indexMu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			s.indexSessionOnce(mb, sessionID)

			s.indexMu.Lock()
			if s.indexPending[sessionID] && s.ctx.Err() == nil {
				delete(s.indexPending, sessionID)
				s.indexMu.Unlock()
				continue
			}
			delete(s.indexPending, sessionID)
			delete(s.indexActive, sessionID)
			s.indexMu.Unlock()
			return
		}
	}()
}

func (s *Server) indexSessionOnce(mb MemoryBackend, sessionID string) {
	entries, err := mb.SearchableEntries(s.ctx, sessionID)
	if err != nil {
		return
	}
	rows := make([]search.Entry, len(entries))
	for i, e := range entries {
		wsID := e.Workspace
		if wsID == "" && e.Directory != "" && s.workspaces != nil {
			if w, ok := s.workspaces.At(e.Directory); ok {
				wsID = w.ID
			}
		}
		rows[i] = search.Entry{
			SessionID: e.SessionID,
			Workspace: wsID,
			Title:     e.Title,
			EntryID:   e.EntryID,
			Role:      e.Role,
			Timestamp: e.Timestamp,
			Body:      e.Body,
		}
	}
	_ = s.search.ReplaceSession(s.ctx, sessionID, rows)
}

func (s *Server) purgeSessionIndex(sessionID string) {
	if s.search == nil || sessionID == "" {
		return
	}
	_ = s.search.DeleteSession(s.ctx, sessionID)
}
