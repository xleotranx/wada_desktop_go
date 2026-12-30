package host

import (
	"context"
	"encoding/json"
	"testing"

	"wada-desktop-go/internal/backend/dto"
	"wada-desktop-go/internal/backend/store"
)

func TestMiniAppHostLifecycleAndValidation(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := &Backend{store: st, ctx: context.Background(), events: make(chan dto.Event, 16)}

	if _, err := h.UpsertMiniApp(ctx, dto.AppUpsertRequest{}); err == nil {
		t.Fatal("empty workspace accepted")
	}
	if res, err := h.UpsertMiniApp(ctx, dto.AppUpsertRequest{Workspace: "w1", Source: "not a program"}); err != nil || res.App != nil || len(res.Problems) == 0 {
		t.Fatalf("invalid upsert = %+v, %v", res, err)
	}

	res, err := h.UpsertMiniApp(ctx, dto.AppUpsertRequest{
		Workspace: "w1", Title: "Tasks", Source: `root = App("Tasks", [Text("hi")])`, Open: true,
	})
	if err != nil || res.App == nil || res.App.Title != "Tasks" {
		t.Fatalf("create = %+v, %v", res, err)
	}
	id := res.App.ID
	if ev := <-h.events; ev.Kind != dto.EventAppUpdated || ev.App == nil || ev.App.ID != id {
		t.Fatalf("updated event = %+v", ev)
	}
	if ev := <-h.events; ev.Kind != dto.EventAppOpen || ev.App == nil || ev.App.ID != id {
		t.Fatalf("open event = %+v", ev)
	}

	if _, err := h.UpsertMiniApp(ctx, dto.AppUpsertRequest{ID: id, Workspace: "w2", Source: `root = App("X", [])`}); err == nil {
		t.Fatal("cross-workspace upsert accepted")
	}
	res, err = h.UpsertMiniApp(ctx, dto.AppUpsertRequest{ID: id, Workspace: "w1", Source: `root = App("Tasks v2", [Text("hi")])`})
	if err != nil || res.App == nil || res.App.Title != "Tasks" || res.App.Revision != 2 {
		t.Fatalf("update = %+v, %v", res, err)
	}
	if ev := <-h.events; ev.Kind != dto.EventAppUpdated {
		t.Fatalf("update event = %+v", ev)
	}

	saved, err := h.SetMiniAppState(ctx, id, json.RawMessage(`{"count":3}`))
	if err != nil || string(saved.State) != `{"count":3}` || saved.Revision != 3 {
		t.Fatalf("set state = %+v, %v", saved, err)
	}
	if ev := <-h.events; ev.Kind != dto.EventAppUpdated {
		t.Fatalf("state event = %+v", ev)
	}

	if err := h.DeleteMiniApp(ctx, id); err != nil {
		t.Fatal(err)
	}
	if ev := <-h.events; ev.Kind != dto.EventAppUpdated || ev.App == nil || !ev.App.Archived {
		t.Fatalf("delete event = %+v", ev)
	}
	if _, err := h.GetMiniApp(ctx, id); err == nil {
		t.Fatal("archived mini-app returned")
	}
	if err := h.DeleteMiniApp(ctx, id); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-h.events:
		t.Fatalf("unexpected event on second delete: %+v", ev)
	default:
	}
}
