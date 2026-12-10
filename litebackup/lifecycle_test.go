package litebackup

import (
	"errors"
	"net/http"
	"testing"
)

// TestLifecycleDrainMessage checks that a drain's failures are named as
// litebackup drain names them.
func TestLifecycleDrainMessage(t *testing.T) {
	version := "2.0.0"
	daemon := newContractDaemon(t, &version, func(receivedRequest) (int, string, []byte) {
		return http.StatusOK, "application/json", []byte(`{"released_count":0,"failures":[` +
			`{"name":"a.sqlite","code":"unavailable","message":"the server did not answer"},` +
			`{"name":"b.sqlite","code":"still_open","message":"a process has it open"}]}`)
	})
	lifecycle, err := NewLifecycle(daemon.connect(t), &LifecycleArgs{DrainOnShutdown: true})
	if err != nil {
		t.Fatal(err)
	}
	err = lifecycle.Shutdown(t.Context())
	expected := "drain incomplete: a.sqlite: unavailable: the server did not answer; " +
		"b.sqlite: still_open: a process has it open"
	var raised *Error
	if !errors.As(err, &raised) || raised.Code != CodeUnavailable || raised.Message != expected {
		t.Fatalf("got %v, want unavailable %q", err, expected)
	}
}

// TestNewLifecycleRequiresNames checks that a database without a name is
// refused before anything is sent.
func TestNewLifecycleRequiresNames(t *testing.T) {
	_, err := NewLifecycle(new(Client), &LifecycleArgs{
		Acquire: []LifecycleDatabase{{Path: "data/app.sqlite"}},
	})
	if !IsCode(err, CodeInvalidArgument) {
		t.Fatalf("got %v, want invalid_argument", err)
	}
}

// TestLifecycleStartRuleDatabase checks that Start refuses a database a
// backup rule keeps, which the daemon matches without the write lock, and
// acquires nothing after it.
func TestLifecycleStartRuleDatabase(t *testing.T) {
	version := "2.0.0"
	daemon := newContractDaemon(t, &version, func(receivedRequest) (int, string, []byte) {
		return http.StatusOK, "application/json", []byte(`{"database":{"name":"app.sqlite",` +
			`"path":"/var/lib/app/app.sqlite","role":"origin","state":"syncing",` +
			`"acquired":false,"failover":false,"local_changed":false,` +
			`"synced_server":{"version":1,"state_digest":"0000000000000000"},` +
			`"synced_bucket":{"version":0},"journal_mode":"wal","page_count":1,` +
			`"sync_count":1,"hint_misses":0},"decision":"matched"}`)
	})
	lifecycle, err := NewLifecycle(daemon.connect(t), &LifecycleArgs{
		Acquire: []LifecycleDatabase{
			{Name: "app.sqlite", Path: "/var/lib/app/app.sqlite"},
			{Name: "jobs.sqlite", Path: "/var/lib/app/jobs.sqlite"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = lifecycle.Start(t.Context())
	expected := "app.sqlite is a backup rule's database on this machine, " +
		"which start cannot acquire"
	var raised *Error
	if !errors.As(err, &raised) || raised.Code != CodeInvalidArgument ||
		raised.Message != expected {
		t.Fatalf("got %v, want invalid_argument %q", err, expected)
	}
	if sent := daemon.requests(); len(sent) != 1 {
		t.Fatalf("sent %d requests, want the first acquire only", len(sent))
	}
}
