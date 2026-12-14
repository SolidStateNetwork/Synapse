package events

import (
	"context"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"testing"
)

func newTransactionalOutbox(t *testing.T) (*store.Store, *Outbox) {
	t.Helper()
	st, err := store.OpenDataDir(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ob, err := New(st, Config{})
	if err != nil {
		t.Fatal(err)
	}
	return st, ob
}

func TestPublishTxAtomicRollbackAndCommit(t *testing.T) {
	st, ob := newTransactionalOutbox(t)
	ctx := t.Context()
	for _, commit := range []bool{false, true} {
		tx, err := st.WriterDB().BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		ev, duplicate, err := ob.PublishTx(ctx, tx, PublishInput{Topic: "health.check.down", IdempotencyKey: "health:monitor:down:1", Payload: map[string]string{"monitor_id": "monitor"}, Consumers: []string{"status"}})
		if err != nil || duplicate || ev.ID == 0 {
			t.Fatalf("publish: %+v %v %v", ev, duplicate, err)
		}
		if commit {
			err = tx.Commit()
		} else {
			err = tx.Rollback()
		}
		if err != nil {
			t.Fatal(err)
		}
		var count int
		if err := st.ReaderDB().QueryRowContext(ctx, "SELECT count(*) FROM events").Scan(&count); err != nil {
			t.Fatal(err)
		}
		want := 0
		if commit {
			want = 1
		}
		if count != want {
			t.Fatalf("events %d want %d", count, want)
		}
	}
	tx, err := st.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	_, dup, err := ob.PublishTx(ctx, tx, PublishInput{Topic: "health.check.down", IdempotencyKey: "health:monitor:down:1"})
	if err != nil || !dup {
		t.Fatalf("dedup: %v %v", dup, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var deliveries int
	if err := st.ReaderDB().QueryRowContext(ctx, "SELECT count(*) FROM event_deliveries").Scan(&deliveries); err != nil || deliveries != 1 {
		t.Fatalf("deliveries: %d %v", deliveries, err)
	}
	if _, _, err := ob.PublishTx(context.Background(), nil, PublishInput{Topic: "test"}); err == nil {
		t.Fatal("nil transaction accepted")
	}
}
