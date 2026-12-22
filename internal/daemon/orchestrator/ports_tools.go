package orchestrator

import (
	"context"
	"encoding/json"

	"wada-desktop-go/internal/daemon/pig"
	"wada-desktop-go/internal/daemon/ports"
	"wada-desktop-go/internal/protocol"
)

func (o *Orchestrator) portTools(getCtx func() pig.ChiefContext) []pig.Tool {
	return []pig.Tool{
		{
			Name:        "ports_list",
			Label:       "List port forwards",
			Description: "List active E2EE tunneled localhost port forwards in this workspace.",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
			Execute: func(context.Context, json.RawMessage) (any, error) {
				here, err := o.workspaceHere(getCtx().Dir)
				if err != nil {
					return nil, err
				}
				all := o.ports.List()
				out := make([]protocol.PortForward, 0, len(all))
				for _, f := range all {
					if f.Workspace == here.ID {
						out = append(out, f)
					}
				}
				return out, nil
			},
		},
		{
			Name:        "ports_open",
			Label:       "Open port forward",
			Description: "Open an E2EE tunneled preview forward for a running localhost service port on this machine.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"port":    map[string]any{"type": "integer"},
					"name":    map[string]any{"type": "string"},
					"service": map[string]any{"type": "string"},
				},
				"required":             []string{"port"},
				"additionalProperties": false,
			},
			Execute: func(_ context.Context, params json.RawMessage) (any, error) {
				var in struct {
					Port    int    `json:"port"`
					Name    string `json:"name"`
					Service string `json:"service"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				here, err := o.workspaceHere(getCtx().Dir)
				if err != nil {
					return nil, err
				}
				return o.ports.Open(protocol.PortOpenRequest{
					Port:           in.Port,
					Name:           in.Name,
					Service:        in.Service,
					Workspace:      here.ID,
					TrustedService: false,
				}, "agent")
			},
		},
		{
			Name:        "ports_close",
			Label:       "Close port forward",
			Description: "Close an active port forward in this workspace by ID or port number.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":   map[string]any{"type": "string"},
					"port": map[string]any{"type": "integer"},
				},
				"additionalProperties": false,
			},
			Execute: func(_ context.Context, params json.RawMessage) (any, error) {
				var in struct {
					ID   string `json:"id"`
					Port int    `json:"port"`
				}
				if err := json.Unmarshal(params, &in); err != nil {
					return nil, err
				}
				here, err := o.workspaceHere(getCtx().Dir)
				if err != nil {
					return nil, err
				}
				found := false
				targetID := ""
				for _, f := range o.ports.List() {
					if (in.ID != "" && f.ID == in.ID) || (in.ID == "" && in.Port > 0 && f.Port == in.Port) {
						if f.Workspace != here.ID {
							return nil, ports.ErrNotFound
						}
						found = true
						targetID = f.ID
						break
					}
				}
				if !found {
					return nil, ports.ErrNotFound
				}
				return o.ports.Close(targetID, 0)
			},
		},
	}
}

// Ports returns the orchestrator's port-forward manager when configured.
func (o *Orchestrator) Ports() *ports.Manager { return o.ports }
