// Package sessiondebug declares the contract for read-only session inspection
// (prompt, context token breakdown, active tools, config provenance, tasks)
// and full-text message search.
package sessiondebug

import (
	"context"

	"github.com/xleotranx/wada-kit/kernel"
)

// PaneKind is the tabs.Panes ID used for Session Info tabs.
const PaneKind = "sessiondebug.view"

var ServiceKey = kernel.NewKey[Service]("sessiondebug.service")

// SearchHit is one FTS5 message search hit.
type SearchHit struct {
	SessionID string
	Workspace string
	Title     string
	EntryID   string
	Role      string
	Timestamp int64
	Snippet   string
}

// InspectedMessage summarizes one message in the assembled context window.
type InspectedMessage struct {
	Index           int
	Role            string
	EstimatedTokens int
	Chars           int
	Preview         string
}

// InspectedTask summarizes one live durable task.
type InspectedTask struct {
	ID     string
	Kind   string
	Status string
}

// ConfigProvenance describes where one effective config value came from.
type ConfigProvenance struct {
	Key       string
	ScopeKind string
	ScopeID   string
	Mode      string
	Summary   string
}

// Inspection is a read-only diagnostic snapshot of a conversation.
type Inspection struct {
	Session            string
	Title              string
	Directory          string
	Model              string
	Mode               string
	Cost               float64
	SystemPrompt       string
	SystemPromptTokens int
	EstimatedTokens    int
	EntryCount         int
	MessageCount       int
	DirectTools        []string
	CallableTools      []string
	Messages           []InspectedMessage
	Tasks              []InspectedTask
	Scheduling         string
	PendingApprovals   int
	Config             []ConfigProvenance
	MetaJSON           string
}

// Service exposes message search and session inspection on the connected daemon.
type Service interface {
	SearchMessages(ctx context.Context, query, workspace, session string, limit int) ([]SearchHit, error)
	InspectSession(ctx context.Context, sessionID string) (Inspection, error)
}
