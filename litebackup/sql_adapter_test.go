package litebackup

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// blockingDriver hands out connections whose Close waits for release.
type blockingDriver struct{ release chan struct{} }

func (d blockingDriver) Open(string) (driver.Conn, error) { return blockingConn(d), nil }

type blockingConn struct{ release chan struct{} }

func (blockingConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unsupported") }
func (blockingConn) Begin() (driver.Tx, error)           { return nil, errors.New("unsupported") }

func (c blockingConn) Close() error {
	<-c.release
	return nil
}

var blockingDriverSequence atomic.Uint64

// TestSQLAdapterCloseTimeoutRetainsOwner checks a timed-out driver close cannot
// be mistaken for a completed close when the caller retries it.
func TestSQLAdapterCloseTimeoutRetainsOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		driverName := fmt.Sprintf("litebackup-blocking-close-%d", blockingDriverSequence.Add(1))
		sql.Register(driverName, blockingDriver{release: release})
		db, err := sql.Open(driverName, "x")
		if err != nil {
			t.Fatal(err)
		}
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		adapter := SQLAdapter(driverName, nil)
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if err := adapter.Close(ctx, db); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Close = %v, want the cleanup deadline", err)
		}
		closed := make(chan error, 1)
		go func() { closed <- adapter.Close(t.Context(), db) }()
		synctest.Wait()
		select {
		case err := <-closed:
			t.Fatalf("retried Close returned %v before the driver finished", err)
		default:
		}
		close(release)
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
	})
}
