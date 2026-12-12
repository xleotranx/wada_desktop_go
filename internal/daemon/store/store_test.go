package store

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"wada-desktop-go/internal/protocol"
)

func TestStoreIdentityEpochReceiptsAndTimeline(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()

	s, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	id1, err := s.ServerID(ctx)
	if err != nil || id1 == "" {
		t.Fatalf("server id = %q, err = %v", id1, err)
	}
	id2, err := s.ServerID(ctx)
	if err != nil || id2 != id1 {
		t.Fatalf("server id changed: %q -> %q", id1, id2)
	}
	ep1, err := s.NextEpoch(ctx)
	if err != nil || ep1 != 1 {
		t.Fatalf("epoch1 = %d, err = %v", ep1, err)
	}

	if err := s.PutCreationReceipt(ctx, CreationReceipt{
		IdempotencyKey: "k1", Kind: "session", ResourceID: "s1", RequestHash: "h1",
	}); err != nil {
		t.Fatal(err)
	}
	gotCR, ok, err := s.GetCreationReceipt(ctx, "k1")
	if err != nil || !ok || gotCR.ResourceID != "s1" {
		t.Fatalf("creation receipt = %+v ok=%v err=%v", gotCR, ok, err)
	}

	if err := s.PutDeliveryReceipt(ctx, DeliveryReceipt{
		SessionID: "s1", MessageID: "m1", RequestHash: "rh1", Status: DeliveryPending,
	}); err != nil {
		t.Fatal(err)
	}
	for i := uint64(1); i <= 5; i++ {
		if err := s.AppendEvent(ctx, protocol.Event{
			Epoch: ep1, Seq: i, Session: "s1", Kind: protocol.EventTextDelta,
			Text: &protocol.TextEvent{Message: "a1", Delta: "x"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	// Reopen simulates daemon restart: epoch increments and pending deliveries become unknown.
	s, err = Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ep2, err := s.NextEpoch(ctx)
	if err != nil || ep2 != 2 {
		t.Fatalf("epoch2 = %d, err = %v", ep2, err)
	}
	if err := s.MarkPendingDeliveriesUnknown(ctx); err != nil {
		t.Fatal(err)
	}
	dr, ok, err := s.GetDeliveryReceipt(ctx, "s1", "m1")
	if err != nil || !ok || dr.Status != DeliveryUnknown {
		t.Fatalf("delivery receipt = %+v ok=%v err=%v", dr, ok, err)
	}

	page1, _, hasMore, err := s.FetchTimeline(ctx, "s1", ep1, 1, 2)
	if err != nil || len(page1) != 2 || !hasMore || page1[0].Seq != 2 || page1[1].Seq != 3 {
		t.Fatalf("page1 = %+v hasMore=%v err=%v", page1, hasMore, err)
	}
	page2, _, hasMore, err := s.FetchTimeline(ctx, "s1", ep1, 3, 5)
	if err != nil || len(page2) != 2 || hasMore || page2[0].Seq != 4 || page2[1].Seq != 5 {
		t.Fatalf("page2 = %+v hasMore=%v err=%v", page2, hasMore, err)
	}
}

func TestTimelineRetention(t *testing.T) {
	for _, latest := range []uint64{3, 4, 9} {
		t.Run(fmt.Sprint(latest), func(t *testing.T) { checkTimelineRetention(t, latest) })
	}
}

func checkTimelineRetention(t *testing.T, latest uint64) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	put := func(sess string, epoch, seq uint64) {
		t.Helper()
		if err := s.AppendEvent(ctx, protocol.Event{Kind: protocol.EventTextDelta, Session: sess, Epoch: epoch, Seq: seq}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(sess string) int {
		t.Helper()
		evs, _, _, err := s.FetchTimeline(ctx, sess, 0, 0, 100000)
		if err != nil {
			t.Fatal(err)
		}
		return len(evs)
	}
	for ep := uint64(1); ep <= latest; ep++ {
		put("a", ep, 1)
	}
	if err := s.PruneTimeline(ctx, latest); err != nil {
		t.Fatal(err)
	}
	if n := count("a"); n != 2 {
		t.Fatalf("after prune %d events, want two newest epochs", n)
	}

	put("b", latest, 1)
	put("b", latest, MaxSessionTimeline+5)
	if err := s.TrimSessionTimeline(ctx, "b", latest, MaxSessionTimeline+5); err != nil {
		t.Fatal(err)
	}
	if n := count("b"); n != 1 {
		t.Fatalf("after trim %d events, want 1", n)
	}

	if err := s.DeleteSessionTimeline(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if n := count("a"); n != 0 {
		t.Fatalf("after delete %d events, want 0", n)
	}
}

func TestReserveDeliveryLetsOneDeliveryRun(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := DeliveryReceipt{SessionID: "s1", MessageID: "m1", RequestHash: "h1"}

	if ok, _, err := s.ReserveDelivery(ctx, r); err != nil || !ok {
		t.Fatalf("first reserve = %v, %v", ok, err)
	}
	if ok, got, err := s.ReserveDelivery(ctx, r); err != nil || ok || got.Status != DeliveryPending {
		t.Fatalf("second reserve while pending = %v %+v %v", ok, got, err)
	}

	// A rejected delivery is taken over by exactly one of its retries.
	if err := s.UpdateDeliveryReceipt(ctx, "s1", "m1", DeliveryRejected); err != nil {
		t.Fatal(err)
	}
	other := r
	other.RequestHash = "h2"
	if ok, got, err := s.ReserveDelivery(ctx, other); err != nil || ok || got.RequestHash != "h1" {
		t.Fatalf("reserve with other arguments = %v %+v %v", ok, got, err)
	}
	if ok, _, err := s.ReserveDelivery(ctx, r); err != nil || !ok {
		t.Fatalf("retry of the rejected delivery = %v, %v", ok, err)
	}
	if ok, got, err := s.ReserveDelivery(ctx, r); err != nil || ok || got.Status != DeliveryPending {
		t.Fatalf("second retry = %v %+v %v", ok, got, err)
	}
}

func BenchmarkDuplicateDelivery(b *testing.B) {
	s, err := Open(b.Context(), b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	r := DeliveryReceipt{SessionID: "s", MessageID: "m", RequestHash: "h"}
	if _, _, err := s.ReserveDelivery(b.Context(), r); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if ok, _, err := s.ReserveDelivery(b.Context(), r); ok || err != nil {
			b.Fatalf("duplicate %v %v", ok, err)
		}
	}
}

func BenchmarkResumeTimeline(b *testing.B) {
	s, err := Open(b.Context(), b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	_, err = s.db.ExecContext(b.Context(), `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i < ?)
 INSERT INTO timeline_events SELECT 's',1,i,json_object('session','s','epoch',1,'seq',i) FROM n`, MaxSessionTimeline)
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		events, _, _, err := s.FetchTimeline(b.Context(), "s", 1, MaxSessionTimeline-1, 200)
		if err != nil || len(events) != 1 || events[0].Seq != MaxSessionTimeline {
			b.Fatalf("%v %v", events, err)
		}
	}
}

// 8cb8a25: pagination crosses epochs but cannot return expired or foreign rows.
func TestTimelineCursorProperty(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, id := range []string{"a", "b"} {
		for epoch := uint64(1); epoch <= 3; epoch++ {
			for seq := uint64(1); seq <= 7; seq++ {
				if err := s.AppendEvent(ctx, protocol.Event{Session: id, Epoch: epoch, Seq: seq, Kind: protocol.EventTextDelta}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if err := s.PruneTimeline(ctx, 3); err != nil {
		t.Fatal(err)
	}
	for size := 1; size <= 15; size++ {
		epoch, seq := uint64(1), uint64(0)
		count := 0
		for {
			page, _, more, err := s.FetchTimeline(ctx, "a", epoch, seq, size)
			if err != nil || len(page) != min(size, 14-count) {
				t.Fatalf("page %d after %d: %v, %v", size, count, page, err)
			}
			for _, ev := range page {
				if ev.Session != "a" || ev.Epoch != uint64(2+count/7) || ev.Seq != uint64(1+count%7) {
					t.Fatalf("event %d: %v", count, ev)
				}
				epoch, seq = ev.Epoch, ev.Seq
				count++
			}
			if more != (count < 14) {
				t.Fatalf("more=%v after %d", more, count)
			}
			if !more {
				break
			}
		}
	}
}

// bcf55c6, a00f9dd: exactly one caller can take an eligible delivery.
func TestConcurrentDeliveryProperty(t *testing.T) {
	s, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, status := range []string{"", DeliveryPending, DeliveryAccepted, DeliveryRejected, DeliveryUnknown} {
		for _, same := range []bool{true, false} {
			r := DeliveryReceipt{SessionID: "s", MessageID: fmt.Sprintf("%s-%v", status, same), RequestHash: "original", Status: status}
			if status != "" {
				if err := s.PutDeliveryReceipt(t.Context(), r); err != nil {
					t.Fatal(err)
				}
			}
			if !same {
				r.RequestHash = "different"
			}
			var wins atomic.Int32
			var wg sync.WaitGroup
			start := make(chan struct{})
			for range 12 {
				wg.Go(func() {
					<-start
					ok, _, err := s.ReserveDelivery(t.Context(), r)
					if err != nil {
						t.Error(err)
					}
					if ok {
						wins.Add(1)
					}
				})
			}
			close(start)
			wg.Wait()
			want := int32(0)
			if status == "" || status == DeliveryRejected && same {
				want = 1
			}
			if wins.Load() != want {
				t.Fatalf("status %q same %v: %d winners", status, same, wins.Load())
			}
		}
	}
}

// a00f9dd: concurrent create and spawn callers share one reservation per key.
func TestCreationReservationProperty(t *testing.T) {
	s, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, kind := range []string{"create", "spawn", "workspace"} {
		for _, n := range []int{1, 2, 8, 32} {
			key := fmt.Sprintf("%s-%d", kind, n)
			r := CreationReceipt{IdempotencyKey: key, Kind: kind, RequestHash: "same"}
			var wg sync.WaitGroup
			var wins atomic.Int32
			start := make(chan struct{})
			for range n {
				wg.Go(func() {
					<-start
					ok, got, err := s.ReserveCreationReceipt(t.Context(), r)
					if err != nil {
						t.Error(err)
						return
					}
					if ok {
						wins.Add(1)
					} else if got.IdempotencyKey != key || got.ResourceID != "" {
						t.Errorf("unexpected receipt %+v", got)
					}
				})
			}
			close(start)
			wg.Wait()
			if wins.Load() != 1 {
				t.Fatalf("%s got %d admissions", key, wins.Load())
			}
			r.ResourceID = "saved"
			if err := s.PutCreationReceipt(t.Context(), r); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteCreationReceipt(t.Context(), key); err != nil {
				t.Fatal(err)
			}
			if ok, got, err := s.ReserveCreationReceipt(t.Context(), r); ok || err != nil || got.ResourceID != "saved" {
				t.Fatalf("completed reservation lost: %+v %v", got, err)
			}
		}
	}
}
