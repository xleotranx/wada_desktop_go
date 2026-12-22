package store

import (
	"encoding/json"
	"testing"

	"wada-desktop-go/internal/protocol"
)

func TestMiniAppCRUDPreservesStateOnSourceUpdate(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	created, err := s.UpsertMiniApp(ctx, protocol.MiniApp{
		ID:        "a1",
		Workspace: "w1",
		Session:   "s1",
		Title:     "Tasks",
		Source:    "root = App(\"Tasks\", [])",
	})
	if err != nil || created.Revision != 1 {
		t.Fatalf("created = %+v, err = %v", created, err)
	}

	withState, ok, err := s.SetMiniAppState(ctx, "a1", json.RawMessage(`{"count":3}`))
	if err != nil || !ok || withState.Revision != 2 || string(withState.State) != `{"count":3}` {
		t.Fatalf("withState = %+v ok=%v err=%v", withState, ok, err)
	}

	updated, err := s.UpsertMiniApp(ctx, protocol.MiniApp{
		ID:        "a1",
		Workspace: "w1",
		Title:     "Tasks v2",
		Source:    "root = App(\"Tasks v2\", [])",
	})
	if err != nil || updated.Revision != 3 || string(updated.State) != `{"count":3}` || updated.Title != "Tasks v2" {
		t.Fatalf("updated = %+v err=%v", updated, err)
	}

	list, err := s.ListMiniApps(ctx, "w1")
	if err != nil || len(list) != 1 || list[0].ID != "a1" {
		t.Fatalf("list = %+v err=%v", list, err)
	}

	if ok, err := s.DeleteMiniApp(ctx, "a1"); err != nil || !ok {
		t.Fatalf("delete ok=%v err=%v", ok, err)
	}
	list, err = s.ListMiniApps(ctx, "w1")
	if err != nil || len(list) != 0 {
		t.Fatalf("list after delete = %+v err=%v", list, err)
	}
}
