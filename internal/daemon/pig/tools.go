package pig

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
)

// Tool is a tool the runtime offers a top-level conversation's model, declared
// without PiG's types so other packages need not import PiG. Execute receives
// the call's JSON arguments, and its result reaches the model as indented JSON.
type Tool struct {
	Name        string
	Label       string
	Description string
	// Parameters is the arguments' JSON Schema.
	Parameters map[string]any
	Execute    func(ctx context.Context, params json.RawMessage) (any, error)
}

// RequiresApproval reports whether Ask mode needs a user decision for this tool.
func (t Tool) RequiresApproval() bool {
	return permissionFor(modeAsk, nil, toolKind(t.Name)) == ask
}

// chiefExtension adapts Wada's ChiefTools into a durable.Extension whose tools
// resolve the calling conversation's ChiefContext dynamically via api.ConversationId().
func (e *engine) chiefExtension() *durable.Extension {
	if e.chiefTools == nil {
		return nil
	}
	sample := e.chiefTools(func() ChiefContext { return ChiefContext{} })
	if len(sample) == 0 {
		return nil
	}
	regs := make([]*durable.ToolRegistration, 0, len(sample))
	for _, spec := range sample {
		toolName := spec.Name
		regs = append(regs, &durable.ToolRegistration{
			Name:        spec.Name,
			Description: spec.Description,
			Parameters:  spec.Parameters,
			Execute: func(ctx context.Context, args any, api durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
				raw, err := json.Marshal(args)
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
				if len(raw) == 0 || string(raw) == "null" {
					raw = json.RawMessage("{}")
				}
				convID := api.ConversationId()
				tools := e.chiefTools(func() ChiefContext { return e.chiefContextFor(convID) })
				for _, t := range tools {
					if t.Name == toolName {
						res, err := t.Execute(ctx, raw)
						if err != nil {
							return durable.ToolExecutionResult{}, err
						}
						data, err := json.MarshalIndent(res, "", "  ")
						if err != nil {
							return durable.ToolExecutionResult{}, err
						}
						return durable.ToolExecutionResult{
							Output: []ai.ToolResultMessageContent{ai.TextContent{Text: string(data)}},
						}, nil
					}
				}
				return durable.ToolExecutionResult{}, fmt.Errorf("chief tool %q is not available", toolName)
			},
		})
	}
	return &durable.Extension{
		Name:  "wada.chief",
		Tools: regs,
	}
}
