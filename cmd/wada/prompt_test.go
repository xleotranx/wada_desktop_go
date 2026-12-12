package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"wada-desktop-go/internal/client"
	"wada-desktop-go/internal/protocol"
)

// Exercise the CLI through the real client. A disconnected daemon must not
// make an admitted prompt look successful or cause a second submission.
func TestProfilePromptWire(t *testing.T) {
	for _, mode := range []string{"", "ask", "full"} {
		for _, drop := range []bool{false, true} {
			t.Run(mode+map[bool]string{false: "-done", true: "-drop"}[drop], func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var up websocket.Upgrader
					ws, err := up.Upgrade(w, r, nil)
					if err != nil {
						t.Error(err)
						return
					}
					defer ws.Close()
					var id string
					for {
						var req protocol.Envelope
						if ws.ReadJSON(&req) != nil {
							return
						}
						resp := protocol.Envelope{Type: protocol.TypeRPCResponse, RequestID: req.RequestID}
						var payload any = struct{}{}
						switch req.Method {
						case "":
							var hello protocol.HelloPayload
							if json.Unmarshal(req.Payload, &hello) != nil || hello.Credential != "saved" || hello.Password != "saved" {
								t.Error("saved credential missing")
							}
							resp.Type = protocol.TypeServerInfo
							payload = protocol.ServerInfoPayload{ServerID: "test", ProtocolVersion: protocol.ProtocolVersion}
						case protocol.MethodSessionCreate:
							var create protocol.CreateSessionRequest
							if json.Unmarshal(req.Payload, &create) != nil || create.Profile != "chief" || create.Mode != mode || create.Directory != "../remote folder" {
								t.Errorf("create %+v", create)
							}
							payload = protocol.Session{ID: "chat"}
						case protocol.MethodEventsSubscribe:
							var sub protocol.SubscribeRequest
							if json.Unmarshal(req.Payload, &sub) != nil || sub.SubscriptionID == "" {
								t.Error("missing subscription ID")
							}
							id = sub.SubscriptionID
							payload = protocol.SubscribeResponse{SubscriptionID: id}
						case protocol.MethodSessionSend:
							var send protocol.SendRequest
							if json.Unmarshal(req.Payload, &send) != nil || send.Mode != mode || send.Text != "hello" || send.Session != "chat" {
								t.Errorf("send %+v", send)
							}
						case protocol.MethodEventsUnsubscribe:
						default:
							t.Errorf("unexpected method %s", req.Method)
							return
						}
						resp.Payload, _ = json.Marshal(payload)
						if ws.WriteJSON(resp) != nil {
							return
						}
						if req.Method == protocol.MethodSessionSend {
							if drop {
								return
							}
							data, _ := json.Marshal(protocol.Event{Session: "chat", Kind: protocol.EventTurnSucceeded})
							if ws.WriteJSON(protocol.Envelope{Type: protocol.TypeEvent, SubscriptionID: id, Payload: data}) != nil {
								return
							}
						}
					}
				}))
				defer server.Close()
				dir := t.TempDir()
				if err := client.SaveHost(dir, client.HostRecord{Name: "test", Endpoint: "ws" + strings.TrimPrefix(server.URL, "http"), Credential: "saved"}); err != nil {
					t.Fatal(err)
				}
				c, err := client.DialHost(ctx, dir, "test", client.Options{})
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				args := []string{"--dir", "../remote folder", "--profile", "chief"}
				if mode != "" {
					args = append(args, "--mode", mode)
				}
				err = runPrompt(ctx, c, true, append(args, "hello"))
				if !drop && err != nil || drop && (err == nil || !strings.Contains(err.Error(), "may still be running")) {
					t.Fatalf("drop=%v: %v", drop, err)
				}
			})
		}
	}
}
