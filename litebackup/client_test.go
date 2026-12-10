package litebackup

import (
	"bufio"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"testing"
	"testing/synctest"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/session"
)

// fakeRequest is one request the fake daemon received.
type fakeRequest struct {
	Method string
	Path   string
	Query  map[string]string
	Body   map[string]any
	Header http.Header
}

// fakeDaemon answers on a unix socket like the litebackup daemon.
type fakeDaemon struct {
	memory   bool
	listener *pipeListener
	serving  sync.WaitGroup
	served   chan struct{}
	t        *testing.T
	socket   string

	mutex    sync.Mutex
	requests []fakeRequest
	routes   map[string]func(request *fakeRequest) (int, any)
	// answerVersion, when set, is the daemon version an answer reports;
	// 2.0.0 otherwise.
	answerVersion func(request *fakeRequest) string
	// server is the HTTP server answering now; nil while the daemon is stopped.
	server *http.Server
}

// shortDirectory returns a temporary directory short enough for a unix socket path.
func shortDirectory(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("", "lb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	return directory
}

// newFakeDaemon starts a fake daemon whose routes answer by method and path.
func newFakeDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	return newTestDaemon(t, false)
}

// newMemoryDaemon serves the same routes through synctest-aware connections.
func newMemoryDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	return newTestDaemon(t, true)
}

func newTestDaemon(t *testing.T, memory bool) *fakeDaemon {
	t.Helper()
	daemon := &fakeDaemon{
		memory: memory,
		t:      t,
		socket: filepath.Join(shortDirectory(t), "client.sock"),
		routes: map[string]func(request *fakeRequest) (int, any){},
	}
	daemon.route("GET /v1/status/get", func(*fakeRequest) (int, any) {
		return http.StatusOK, map[string]any{
			"session":        "unit",
			"server":         "http://example",
			"client_version": "2.0.0",
			"lease_id":       "s",
			"watch":          "inotify",
			"databases":      []any{},
		}
	})
	daemon.serve()
	t.Cleanup(daemon.stop)
	return daemon
}

// serve listens on the daemon's socket and answers there until stop.
func (d *fakeDaemon) serve() {
	d.t.Helper()
	var listener net.Listener
	if d.memory {
		d.mutex.Lock()
		d.listener = newPipeListener()
		listener = d.listener
		d.mutex.Unlock()
	} else {
		var err error
		listener, err = net.Listen("unix", d.socket)
		if err != nil {
			d.t.Fatal(err)
		}
	}
	served := make(chan struct{})
	server := &http.Server{
		Handler: d, ConnState: func(_ net.Conn, phase http.ConnState) {
			switch phase {
			case http.StateNew:
				d.serving.Add(1)
			case http.StateClosed:
				d.serving.Done()
			}
		}}
	go func() {
		defer close(served)
		if serveErr := server.Serve(listener); serveErr != nil &&
			!errors.Is(serveErr, http.ErrServerClosed) {
			d.t.Error(serveErr)
		}
	}()
	d.mutex.Lock()
	d.server = server
	d.served = served
	d.mutex.Unlock()
}

// stop closes the socket and every connection, as a daemon that exits does;
// calls then fail with connection_failed until serve.
func (d *fakeDaemon) stop() {
	d.mutex.Lock()
	server := d.server
	served := d.served
	d.server = nil
	d.mutex.Unlock()
	if server == nil {
		return
	}
	if err := server.Close(); err != nil {
		d.t.Error(err)
	}
	<-served
	d.serving.Wait()
}

// route sets the answer for "METHOD /path".
func (d *fakeDaemon) route(key string, answer func(request *fakeRequest) (int, any)) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	d.routes[key] = answer
}

// ServeHTTP records the request and answers from its route.
func (d *fakeDaemon) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	seen := fakeRequest{
		Method: request.Method,
		Path:   request.URL.Path,
		Query:  map[string]string{},
		Header: request.Header.Clone(),
	}
	for key, values := range request.URL.Query() {
		seen.Query[key] = values[0]
	}
	content, err := io.ReadAll(request.Body)
	if err != nil {
		d.t.Error(err)
	}
	if len(content) > 0 {
		if err := json.Unmarshal(content, &seen.Body); err != nil {
			d.t.Errorf("%s: body %q: %v", request.URL.Path, content, err)
		}
	}
	d.mutex.Lock()
	d.requests = append(d.requests, seen)
	answer := d.routes[request.Method+" "+request.URL.Path]
	version := "2.0.0"
	if d.answerVersion != nil {
		version = d.answerVersion(&seen)
	}
	d.mutex.Unlock()
	writer.Header().Set("Litebackup-Client-Version", version)
	writer.Header().Set("Content-Type", "application/json")
	if answer == nil {
		writer.WriteHeader(http.StatusNotFound)
		if _, err := writer.Write(
			[]byte(`{"code":"not_found","message":"no route ` + request.URL.Path + `"}`),
		); err != nil {
			d.t.Error(err)
		}
		return
	}
	status, body := answer(&seen)
	encoded, err := json.Marshal(body)
	if err != nil {
		d.t.Error(err)
	}
	writer.WriteHeader(status)
	if _, err := writer.Write(encoded); err != nil {
		d.t.Error(err)
	}
}

// received returns the requests to one path.
func (d *fakeDaemon) received(path string) []fakeRequest {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	var matching []fakeRequest
	for _, request := range d.requests {
		if request.Path == path {
			matching = append(matching, request)
		}
	}
	return matching
}

// connect connects a client to the fake daemon.
func (d *fakeDaemon) connect(t *testing.T) *Client {
	t.Helper()
	if d.memory {
		return connectPipe(t, func(ctx context.Context, network, address string) (net.Conn, error) {
			d.mutex.Lock()
			listener := d.listener
			d.mutex.Unlock()
			return listener.dial(ctx, network, address)
		})
	}
	client, err := Connect(t.Context(), &ConnectArgs{SocketPath: d.socket})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return client
}

// databaseStatus is a canned DatabaseStatus answer.
func databaseStatus(
	name string,
	role string,
	databaseState string,
	server int64,
	bucket int64,
) map[string]any {
	return map[string]any{
		"name": name, "path": "/var/lib/app/" +
			name, "role": role, "state": databaseState, "acquired": false, "failover": false,
		"local_changed": false, "synced_server": map[string]any{
			"version": server,
		}, "synced_bucket": map[string]any{
			"version": bucket,
		},
		"journal_mode": "wal", "page_count": 2, "sync_count": 1, "hint_misses": 0,
	}
}

func TestVersionHeaderAndErrors(t *testing.T) {
	daemon := newFakeDaemon(t)
	daemon.route("POST /v1/backup-rules/start", func(*fakeRequest) (int, any) {
		return http.StatusBadRequest, map[string]any{
			"code":    "invalid_argument",
			"message": "invalid destination",
		}
	})
	daemon.route("POST /v1/databases/release", func(*fakeRequest) (int, any) {
		return http.StatusUpgradeRequired, map[string]any{
			"code":    "sdk_unsupported",
			"message": "update the SDK",
		}
	})
	client := daemon.connect(t)
	if client.DaemonVersion() != "" {
		t.Fatalf("daemon version %q before any call", client.DaemonVersion())
	}
	_, err := client.Backups.Start(t.Context(), "/var/lib/app/main.db", nil)
	if client.DaemonVersion() != "2.0.0" {
		t.Fatalf("daemon version %q", client.DaemonVersion())
	}
	var answered *Error
	if !errors.As(err, &answered) || answered.Code != "invalid_argument" ||
		answered.Status != http.StatusBadRequest ||
		!strings.Contains(answered.Message, "destination") {
		t.Fatalf("backup error %#v", err)
	}
	if !IsCode(err, "invalid_argument") {
		t.Fatal("IsCode missed invalid_argument")
	}
	_, err = client.Databases.Release(t.Context(), "main.db", nil)
	if !IsCode(err, "sdk_unsupported") {
		t.Fatalf("release error %v", err)
	}
	for _, path := range []string{
		"/v1/status/get",
		"/v1/backup-rules/start",
		"/v1/databases/release",
	} {
		for _, request := range daemon.received(path) {
			if got := request.Header.Get("Litebackup-SDK-Version"); got != "go/"+SDKVersion {
				t.Fatalf("%s sent SDK version %q", path, got)
			}
		}
	}
}

func TestStartBackup(t *testing.T) {
	daemon := newFakeDaemon(t)
	daemon.route("POST /v1/backup-rules/start", func(request *fakeRequest) (int, any) {
		return 200, map[string]any{"id": "b1", "path": request.Body["path"]}
	})
	client := daemon.connect(t)
	dir := t.TempDir()
	t.Chdir(dir)
	rule, err := client.Backups.Start(t.Context(), "My App.sqlite", &StartBackupArgs{Prefix: "É/"})
	if err != nil || rule.ID != "b1" || rule.Path != filepath.Join(dir, "My App.sqlite") {
		t.Fatalf("rule %v %v", rule, err)
	}
}

func TestStartBackupLatency(t *testing.T) {
	daemon := newFakeDaemon(t)
	daemon.route("POST /v1/backup-rules/start", func(request *fakeRequest) (int, any) {
		return 200, map[string]any{
			"id":             "b1",
			"path":           request.Body["path"],
			"latency_millis": request.Body["latency_millis"],
		}
	})
	client := daemon.connect(t)
	rule, err := client.Backups.Start(
		t.Context(),
		"/var/lib/app/main.sqlite",
		&StartBackupArgs{Latency: 2 * time.Minute},
	)
	if err != nil {
		t.Fatal(err)
	}
	if rule.Latency != 2*time.Minute {
		t.Errorf("Latency = %s, want 2m", rule.Latency)
	}
	rule, err = client.Backups.Start(t.Context(), "/var/lib/app/main.sqlite", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rule.Latency != 0 {
		t.Errorf("Latency = %s, want 0 for the server's", rule.Latency)
	}
	sent := daemon.received("/v1/backup-rules/start")
	if len(sent) != 2 || sent[0].Body["latency_millis"] != float64(120000) {
		t.Fatalf("start bodies %v, want latency_millis 120000 first", sent)
	}
	if _, ok := sent[1].Body["latency_millis"]; ok {
		t.Errorf("start body %v, want no latency_millis", sent[1].Body)
	}
	for _, latency := range []time.Duration{-time.Millisecond, MaximumLatency + time.Millisecond} {
		_, err := client.Backups.Start(
			t.Context(),
			"/var/lib/app/main.sqlite",
			&StartBackupArgs{Latency: latency},
		)
		if !IsCode(err, CodeInvalidArgument) {
			t.Errorf("StartBackup(Latency: %s) error = %v, want invalid_argument", latency, err)
		}
	}
	if got := len(daemon.received("/v1/backup-rules/start")); got != 2 {
		t.Errorf("start requests = %d, want 2", got)
	}
}

func TestSyncSendsOnlyTheName(t *testing.T) {
	daemon := newFakeDaemon(t)
	daemon.route("POST /v1/databases/sync", func(request *fakeRequest) (int, any) {
		return 200, map[string]any{"name": request.Body["name"], "synced_server": map[string]any{
			"version": 3, "state_digest": "1234567890abcdef",
		}}
	})
	client := daemon.connect(t)
	status, err := client.Databases.Sync(t.Context(), "app.db", nil)
	if err != nil {
		t.Fatal(err)
	}
	if status.SyncedServer.Version != 3 {
		t.Errorf("SyncedServer.Version = %d, want 3", status.SyncedServer.Version)
	}
	sent := daemon.received("/v1/databases/sync")
	if len(sent) != 1 || len(sent[0].Body) != 1 || sent[0].Body["name"] != "app.db" {
		t.Errorf("sync bodies %v, want only the name", sent)
	}
}

func TestRestoreVersionsReplicateAcquire(t *testing.T) {
	daemon := newFakeDaemon(t)
	daemon.route("GET /v1/databases/list-versions", func(request *fakeRequest) (int, any) {
		if request.Query["cursor"] == "" {
			return http.StatusOK, map[string]any{
				"versions": []any{
					map[string]any{
						"version":      1,
						"state_digest": "aa",
						"time":         "2026-11-15T09:30:00Z",
					},
				},
				"next_cursor": "WyJhc2NlbmRpbmciLDFd",
			}
		}
		return http.StatusOK, map[string]any{
			"versions": []any{
				map[string]any{"version": 2, "state_digest": "bb", "time": "2026-11-15T09:31:00Z"},
			},
			"next_cursor": nil,
		}
	})
	daemon.route("POST /v1/databases/restore", func(request *fakeRequest) (int, any) {
		return http.StatusOK, map[string]any{
			"name":         request.Body["name"],
			"path":         request.Body["path"],
			"version":      2,
			"page_count":   3,
			"page_size":    4096,
			"state_digest": "bb",
		}
	})
	daemon.route("POST /v1/replicas/start", func(request *fakeRequest) (int, any) {
		return http.StatusOK, map[string]any{
			"database": databaseStatus("app/main.db", "replica", "syncing", 2, 2),
		}
	})
	daemon.route("POST /v1/databases/acquire", func(request *fakeRequest) (int, any) {
		return http.StatusOK, map[string]any{
			"database": databaseStatus("tenants/42.db", "origin", "syncing", 0, 0),
			"decision": "created",
		}
	})
	client := daemon.connect(t)

	versions, err := readAll(client.Databases.Versions(t.Context(), "app/main.db", nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 || versions[1].Version != 2 || versions[1].StateDigest != "bb" ||
		versions[0].Time.IsZero() {
		t.Fatalf("versions %+v", versions)
	}
	cursor := daemon.received("/v1/databases/list-versions")[1].Query["cursor"]
	if cursor != "WyJhc2NlbmRpbmciLDFd" {
		t.Fatalf("second page cursor %q", cursor)
	}
	restoreTime := time.Date(2026, 11, 15, 9, 30, 30, 0, time.UTC)
	restored, err := client.Databases.Restore(
		t.Context(),
		"app/main.db",
		"/tmp/restored.db",
		&RestoreArgs{Time: restoreTime},
	)
	if err != nil {
		t.Fatal(err)
	}
	if restored.PageSize != 4096 || restored.StateDigest != "bb" {
		t.Fatalf("restored %+v", restored)
	}
	if body := daemon.received(
		"/v1/databases/restore",
	)[0].Body; body["time"] != "2026-11-15T09:30:30Z" ||
		body["path"] != "/tmp/restored.db" {
		t.Fatalf("restore body %v", body)
	}
	if _, err := client.Databases.Restore(
		t.Context(),
		"app/main.db",
		"/tmp/x.db",
		&RestoreArgs{Version: 1, Time: restoreTime},
	); err == nil {
		t.Fatal("a restore with a version and a time passed")
	}
	replica, err := client.Replicas.Start(
		t.Context(),
		"app/main.db",
		"/var/lib/replica/main.db",
		&StartReplicaArgs{WriteProtection: WriteProtectionDetect, Timeout: 5 * time.Second},
	)
	if err != nil {
		t.Fatal(err)
	}
	if replica.Role != RoleReplica || replica.SyncedServer.Version != 2 {
		t.Fatalf("replica %+v", replica)
	}
	body := daemon.received("/v1/replicas/start")[0].Body
	if body["path"] != "/var/lib/replica/main.db" || body["write_protection"] != "detect" ||
		body["timeout_millis"] != float64(5000) {
		t.Fatalf("replicate body %v", body)
	}
	acquired, err := client.Databases.Acquire(
		t.Context(),
		"tenants/42.db",
		&AcquireArgs{Path: "/var/lib/app/42.db", OffloadOnRelease: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if acquired.Decision != "created" {
		t.Fatalf("acquired %+v", acquired)
	}
	body = daemon.received("/v1/databases/acquire")[0].Body
	if body["offload_on_release"] != true ||
		body["path"] != "/var/lib/app/42.db" {
		t.Fatalf("acquire body %v", body)
	}
}

func TestFailoverEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		daemon := newMemoryDaemon(t)
		pages := make(chan map[string]any, 4)
		daemon.route("GET /v1/events/list", func(request *fakeRequest) (int, any) {
			after, _ := strconv.ParseInt(request.Query["after_event_id"], 10, 64)
			if request.Query["wait_millis"] == "" {
				// The cursor read before the start request asks where the log ends.
				if request.Query["after_event_id"] != "-1" {
					t.Errorf("the cursor read asked after_event_id=%q, want -1",
						request.Query["after_event_id"])
				}
				return http.StatusOK, map[string]any{"events": []any{}, "next_event_id": 7}
			}
			select {
			case page := <-pages:
				return http.StatusOK, page
			case <-time.After(200 * time.Millisecond):
				return http.StatusOK, map[string]any{"events": []any{}, "next_event_id": after}
			}
		})
		daemon.route("POST /v1/failovers/start", func(request *fakeRequest) (int, any) {
			return http.StatusOK, map[string]any{
				"name": "app/main.db", "path": request.Body["path"], "role": "replica",
				"database": databaseStatus("app/main.db", "replica", "waiting", 3, 3),
				"writer": map[string]any{
					"name":                 "app/main.db",
					"active":               true,
					"this_machine":         false,
					"writer_machine_label": "web-1",
					"lapsed":               false,
				},
			}
		})
		daemon.route(
			"POST /v1/backup-rules/stop",
			func(*fakeRequest) (int, any) { return http.StatusOK, map[string]any{} },
		)
		client := daemon.connect(t)

		roles := make(chan Role, 4)
		denials := make(chan string, 4)
		failover, err := client.Failovers.Start(t.Context(), "/var/lib/app/main.db", &FailoverArgs{
			OnRoleChange: func(role Role) { roles <- role },
			OnDenied:     func(message string) { denials <- message },
		})
		if err != nil {
			t.Fatal(err)
		}
		body := daemon.received("/v1/failovers/start")[0].Body
		if _, found := body["takeover"]; found || body["path"] != "/var/lib/app/main.db" {
			t.Fatalf("start body %v", body)
		}
		if failover.Role() != RoleReplica || failover.IsOrigin() {
			t.Fatalf("role %s", failover.Role())
		}
		if role := receive(t, roles); role != RoleReplica {
			t.Fatalf("start role %s, want replica", role)
		}

		pages <- map[string]any{
			"events": []any{
				map[string]any{
					"id":      8,
					"time":    "2026-11-15T09:01:00Z",
					"type":    "role_changed",
					"message": "origin",
					"name":    "other.db",
					"role":    "origin",
				},
				map[string]any{
					"id":      9,
					"time":    "2026-11-15T09:01:00Z",
					"type":    "role_changed",
					"message": "origin",
					"name":    "app/main.db",
					"role":    "origin",
				},
			}, "next_event_id": 9}
		if role := receive(t, roles); role != RoleOrigin {
			t.Fatalf("role change %s", role)
		}
		if !failover.IsOrigin() {
			t.Fatal("not the origin after role_changed")
		}
		pages <- map[string]any{
			"events": []any{
				map[string]any{
					"id":      10,
					"time":    "2026-11-15T09:02:00Z",
					"type":    "role_changed",
					"message": "replica",
					"name":    "app/main.db",
					"role":    "replica",
				},
				map[string]any{
					"id":      11,
					"time":    "2026-11-15T09:02:00Z",
					"type":    "denied",
					"message": deniedMessage,
					"name":    "app/main.db",
					"path":    "/var/lib/app/main.db",
				},
			}, "next_event_id": 11}
		if role := receive(t, roles); role != RoleReplica {
			t.Fatalf("role change %s", role)
		}
		if message := receive(t, denials); message != deniedMessage {
			t.Fatalf("refusal %q", message)
		}
		// A refused file leaves this machine neither origin nor replica.
		if role := receive(t, roles); role != RoleUnknown || failover.IsOrigin() {
			t.Fatalf("role after the refusal %s", role)
		}
		for _, request := range daemon.received("/v1/events/list") {
			after, _ := strconv.ParseInt(request.Query["after_event_id"], 10, 64)
			if request.Query["wait_millis"] != "" && after < 7 {
				t.Fatalf("long-poll started at after_event_id=%s, before the cursor",
					request.Query["after_event_id"])
			}
		}

		if err := failover.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
		if body := daemon.received("/v1/backup-rules/stop")[0].Body; body["name"] != "app/main.db" {
			t.Fatalf("stop body %v", body)
		}
	})
}

// receive waits for one value.
func receive[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case received := <-values:
		return received
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
		var zero T
		return zero
	}
}

func TestResolveBinaryInstallCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv(BinaryPathEnvironment, "")
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", home)
	_, err := resolveBinary("")
	if err == nil ||
		!strings.Contains(err.Error(), "curl -fsSL https://litebackup.com/cli.sh | bash") {
		t.Fatalf("error %v", err)
	}
	local := filepath.Join(home, ".local", "bin", "litebackup")
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	found, err := resolveBinary("")
	if err != nil || found != local {
		t.Fatalf("a user install in ~/.local/bin: %s %v", found, err)
	}
	override := filepath.Join(t.TempDir(), "litebackup")
	if err := os.WriteFile(override, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(BinaryPathEnvironment, override)
	binary, err := resolveBinary("")
	if err != nil || binary != override {
		t.Fatalf("binary %s %v", binary, err)
	}
}

func TestReplicatePrefix(t *testing.T) {
	daemon := newFakeDaemon(t)
	daemon.route("POST /v1/replicas/start", func(request *fakeRequest) (int, any) {
		return http.StatusOK, map[string]any{
			"prefix_replica": map[string]any{
				"id":               "p1",
				"name_prefix":      request.Body["name_prefix"],
				"directory":        request.Body["directory"],
				"write_protection": "lock",
				"database_count":   0,
			},
		}
	})
	daemon.route("POST /v1/replicas/stop", func(request *fakeRequest) (int, any) {
		if request.Body["name_prefix"] != "tenants" ||
			request.Body["directory"] != filepath.Join(mustWorkingDirectory(t), "replicas") {
			t.Errorf("stop body: %#v", request.Body)
		}
		return http.StatusOK, map[string]any{}
	})
	client, err := Connect(t.Context(), &ConnectArgs{SocketPath: daemon.socket})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	prefixReplica, err := client.Replicas.StartPrefix(
		t.Context(),
		"tenants",
		"replicas",
		&StartPrefixReplicaArgs{WriteProtection: WriteProtectionLock},
	)
	if err != nil {
		t.Fatal(err)
	}
	if prefixReplica.ID != "p1" ||
		prefixReplica.Directory != filepath.Join(mustWorkingDirectory(t), "replicas") {
		t.Fatalf("prefix: %#v", prefixReplica)
	}
	if err := client.Replicas.StopPrefix(t.Context(), "tenants", "replicas"); err != nil {
		t.Fatal(err)
	}
	prefixReplica, err = client.Replicas.StartPrefix(t.Context(), "", "all", nil)
	if err != nil || prefixReplica.Prefix != "" {
		t.Fatalf("all databases: %#v, %v", prefixReplica, err)
	}
	if _, err := client.Replicas.StartPrefix(t.Context(), "tenants", "", nil); !IsCode(
		err,
		"invalid_argument",
	) {
		t.Fatalf("empty directory: %v", err)
	}
	if err := client.Replicas.StopPrefix(t.Context(), "tenants", ""); !IsCode(
		err,
		"invalid_argument",
	) {
		t.Fatalf("empty stop directory: %v", err)
	}
	daemon.route(
		"POST /v1/replicas/start",
		func(*fakeRequest) (int, any) { return http.StatusOK, map[string]any{} },
	)
	if _, err := client.Replicas.StartPrefix(t.Context(), "tenants", "replicas", nil); !IsCode(
		err,
		"invalid_response",
	) {
		t.Fatalf("missing prefix: %v", err)
	}
	daemon.route("POST /v1/replicas/start", func(*fakeRequest) (int, any) {
		return http.StatusForbidden, map[string]any{
			"code":    "forbidden",
			"message": "namespace not allowed",
		}
	})
	if _, err := client.Replicas.StartPrefix(t.Context(), "tenants", "replicas", nil); !IsCode(
		err,
		"forbidden",
	) {
		t.Fatalf("forbidden: %v", err)
	}
}

func mustWorkingDirectory(t *testing.T) string {
	t.Helper()
	path, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// TestIsCodeChecksTheFirstError checks that IsCode finds the first *Error
// through %w wrapping and errors.Join, as errors.As does, and compares only
// its code.
func TestIsCodeChecksTheFirstError(t *testing.T) {
	joined := errors.Join(&Error{Code: CodeBusy}, &Error{Code: CodeLeaseCleanupFailed})
	if !IsCode(joined, CodeBusy) || !IsCode(fmt.Errorf("outer: %w", joined), CodeBusy) {
		t.Fatalf("IsCode missed the first error's code in %v", joined)
	}
	if IsCode(joined, CodeLeaseCleanupFailed) {
		t.Fatal("IsCode matched a joined error after the first")
	}
	if IsCode(joined, CodeClosed) {
		t.Fatal("IsCode matched a code that is not there")
	}
	if !IsCode(fmt.Errorf("step: %w", &Error{Code: CodeTimeout}), CodeTimeout) {
		t.Fatal("IsCode missed a wrapped error")
	}
	cleanup := &Error{
		Code:         CodeLeaseCleanupFailed,
		Err:          &Error{Code: CodeStillOpen},
		LeaseCleanup: &LeaseCleanup{Step: LeaseCleanupStepRelease},
	}
	if !IsCode(cleanup, CodeLeaseCleanupFailed) || IsCode(cleanup, CodeStillOpen) {
		t.Fatal("IsCode looked past the first error to its cause")
	}
	if !IsCode(&Error{Code: "future_code"}, "future_code") {
		t.Fatal("IsCode missed a code this SDK does not list")
	}
	if IsCode(nil, CodeTimeout) {
		t.Fatal("IsCode matched nil")
	}
	if IsCode(errors.New("plain"), CodeTimeout) {
		t.Fatal("IsCode matched an error that is not an *Error")
	}
}

// foregroundClient is a client whose foreground jobs run script as the binary.
func foregroundClient(t *testing.T, script string) *Client {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "litebackup")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	client := newFakeDaemon(t).connect(t)
	client.customSocket, client.session, client.binaryPath = false, "unit", binary
	return client
}

func TestForegroundBackupErrors(t *testing.T) {
	ctx := t.Context()
	closed := foregroundClient(t, "exit 0")
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := closed.Backups.Once(ctx, "a.db", nil); !IsCode(err, CodeClosed) {
		t.Fatalf("backup on a closed client: %v", err)
	}

	startedPath := filepath.Join(t.TempDir(), "started")
	if err := syscall.Mkfifo(startedPath, 0o600); err != nil {
		t.Fatalf("create process notification pipe error = %v, want nil", err)
	}
	// Opening both ends without blocking lets the test select process exit or
	// timeout while a pollable read waits for the child's notification.
	started, err := os.OpenFile(startedPath, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatalf("open process notification error = %v, want nil", err)
	}
	defer started.Close()
	notified := make(chan error, 1)
	go func() {
		notification := make([]byte, len("ready\n"))
		_, err := io.ReadFull(started, notification)
		if err == nil && string(notification) != "ready\n" {
			err = fmt.Errorf("process notification = %q, want ready", notification)
		}
		notified <- err
	}()
	running := foregroundClient(t, "echo ready > '"+startedPath+"'; exec sleep 30")
	defer running.Close()
	finished := make(chan error, 1)
	go func() { finished <- running.Backups.Once(ctx, "a.db", nil) }()
	select {
	case err := <-notified:
		if err != nil {
			t.Fatalf("process notification error = %v, want nil", err)
		}
	case err := <-finished:
		t.Fatalf("backup exited before process notification: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("backup did not send its process notification")
	}
	if err := running.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if !IsCode(err, CodeClosed) {
			t.Fatalf("backup ended by Close: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not end the foreground backup")
	}

	plain := foregroundClient(t, "echo 'disk on fire' >&2; exit 3")
	err = plain.Backups.Once(ctx, "a.db", nil)
	var answered *Error
	if !errors.As(err, &answered) || answered.Code != CodeBackupFailed ||
		answered.Message != "disk on fire" {
		t.Fatalf("plain failure: %#v", err)
	}
	logs := "head -c 70000 /dev/zero | tr '\\0' x >&2; echo >&2; "
	diagnosed := foregroundClient(
		t,
		logs+"echo '{\"code\":\"busy\",\"message\":\"/var/lib/app/a.sqli"+
			"te: another session writes this database (host-b)\"}' "+
			">&2; "+
			logs+logs+"echo '{\"code\":\"invalid_database\",\"message\":\"/var/li"+
			"b/app/b.sqlite: not a database\"}' >&2; "+
			logs+`echo '{"code":"busy","message":"2 files could not be backed up"}' >&2; exit 1`,
	)
	err = diagnosed.Backups.Once(ctx, "a.db", nil)
	if !errors.As(err, &answered) || answered.Code != CodeBusy ||
		answered.Message != "2 files could not be backed up\n"+
			"/var/lib/app/a.sqlite: another session writes this database (host-b)\n"+
			"/var/lib/app/b.sqlite: not a database" {
		t.Fatalf("a job's file diagnostics: %#v", err)
	}
	repeating := foregroundClient(
		t,
		"for n in $(seq 25); do echo "+
			"'{\"code\":\"busy\",\"message\":\"/var/lib/app/a.sqlite: "+
			"another session writes this database (host-b)\"}' >&2; "+
			"done; "+
			"echo '{\"code\":\"invalid_database\",\"message\":\"/var/li"+
			"b/app/b.sqlite: not a database\"}' >&2; "+
			`echo '{"code":"busy","message":"2 files could not be backed up"}' >&2; exit 1`,
	)
	err = repeating.Backups.Once(ctx, "a.db", nil)
	if !errors.As(err, &answered) ||
		answered.Message != "2 files could not be backed up\n"+
			"/var/lib/app/a.sqlite: another session writes this database (host-b)\n"+
			"/var/lib/app/b.sqlite: not a database" {
		t.Fatalf("a file reported many times: %#v", err)
	}
	structured := foregroundClient(t,
		`echo '{"code":"busy","message":"held","field":"path"}' >&2; exit 1`,
	)
	err = structured.Backups.Once(ctx, "a.db", nil)
	if !errors.As(err, &answered) || answered.Code != CodeBusy || answered.Field != "path" {
		t.Fatalf("structured failure = %#v, want busy with field path", err)
	}
	if err := plain.Backups.Once(ctx, "a.db", &BackupOnceArgs{Timeout: -time.Second}); !IsCode(
		err,
		CodeInvalidArgument,
	) {
		t.Fatalf("negative timeout: %v", err)
	}
	missing := foregroundClient(t, "exit 0")
	missing.binaryPath = filepath.Join(t.TempDir(), "absent")
	if err := missing.Backups.Once(ctx, "a.db", nil); !IsCode(err, CodeBinaryNotFound) {
		t.Fatalf("missing binary: %v", err)
	}
	notExecutable := filepath.Join(t.TempDir(), "litebackup")
	if err := os.WriteFile(notExecutable, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing.binaryPath = notExecutable
	if err := missing.Backups.Once(ctx, "a.db", nil); !IsCode(err, CodeLaunchFailed) {
		t.Fatalf("binary that cannot start: %v", err)
	}
}

// asBusy converts itself to a busy *Error through errors.As without wrapping one.
type asBusy struct{}

func (asBusy) Error() string { return "adapted" }

func (asBusy) As(target any) bool {
	answered, wantsError := target.(**Error)
	if wantsError {
		*answered = &Error{Code: CodeBusy}
		return true
	}
	return false
}

// TestIsCodeFollowsAsAndIgnoresTypedNils checks that IsCode follows an As
// conversion and that a typed nil *Error matches no code.
func TestIsCodeFollowsAsAndIgnoresTypedNils(t *testing.T) {
	var absent *Error
	if IsCode(absent, CodeTimeout) {
		t.Fatal("a typed nil matched")
	}
	if !IsCode(asBusy{}, CodeBusy) || !IsCode(fmt.Errorf("wrapped: %w", asBusy{}), CodeBusy) {
		t.Fatal("IsCode ignored an As conversion")
	}
}

func TestForegroundBackupLocalDeadline(t *testing.T) {
	previousGrace, previousStop := foregroundGrace, stopGrace
	foregroundGrace, stopGrace = 100*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { foregroundGrace, stopGrace = previousGrace, previousStop })
	// A job that ignores both its own timeout and SIGTERM.
	stuck := foregroundClient(t, `trap "" TERM; while :; do sleep 0.05; done`)
	started := time.Now()
	err := stuck.Backups.Once(t.Context(), "a.db", &BackupOnceArgs{Timeout: 100 * time.Millisecond})
	if !IsCode(err, CodeTimeout) {
		t.Fatalf("stuck job: %v, want timeout", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the stuck job took %s to stop", elapsed)
	}
	// The job's own timeout answer still wins.
	answers := foregroundClient(
		t,
		`echo '{"code":"timeout","message":"the job timed out"}' >&2; exit 1`,
	)
	err = answers.Backups.Once(t.Context(), "a.db", &BackupOnceArgs{Timeout: time.Minute})
	var answered *Error
	if !errors.As(err, &answered) || answered.Code != CodeTimeout ||
		answered.Message != "the job timed out" {
		t.Fatalf("the job's own answer: %v", err)
	}
}

// TestSessionSocketDeniesSharedRuntimeDirectory checks that without
// $XDG_RUNTIME_DIR the per-user directory under the temporary directory is
// created with mode 0700, and that one open to others is refused, so another
// user cannot answer as the daemon.

// closingDaemon answers the connect probe on a unix socket and closes the
// connection, without an answer, on each other request that closes asks it
// to; otherwise it answers an empty rule list. It counts the requests each
// path received.
type closingDaemon struct {
	socket   string
	closes   func(reused bool) bool
	mutex    sync.Mutex
	received map[string]int
}

// newClosingDaemon listens on a new socket until the test ends.
func newClosingDaemon(t *testing.T, closes func(reused bool) bool) *closingDaemon {
	t.Helper()
	daemon := &closingDaemon{
		socket:   filepath.Join(shortDirectory(t), "client.sock"),
		closes:   closes,
		received: map[string]int{},
	}
	listener, err := net.Listen("unix", daemon.socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go daemon.serve(connection)
		}
	}()
	return daemon
}

// serve answers the requests of one connection until it closes it.
func (d *closingDaemon) serve(connection net.Conn) {
	defer connection.Close()
	reader := bufio.NewReader(connection)
	for served := 0; ; served++ {
		request, err := http.ReadRequest(reader)
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, request.Body)
		answer := `{"rules":[]}`
		if request.URL.Path == "/v1/status/get" {
			answer = `{"session":"contract","server":"http://example","client_version":"2.0.0",` +
				`"lease_id":"s","watch":"inotify","databases":[]}`
		} else {
			d.mutex.Lock()
			d.received[request.URL.Path]++
			d.mutex.Unlock()
			if d.closes(served > 0) {
				return
			}
		}
		response := fmt.Sprintf(
			"HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n%s: "+
				"2.0.0\r\nContent-Length: %d\r\n\r\n%s",
			clientVersionHeader,
			len(answer),
			answer,
		)
		if _, err := io.WriteString(connection, response); err != nil {
			return
		}
	}
}

// count returns how many requests path received.
func (d *closingDaemon) count(path string) int {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	return d.received[path]
}

// TestClosedPooledConnectionResend checks the contract's one resend: a GET
// whose reused pooled connection closes before any answer is sent once more
// on a new connection, a failure there is not resent, and a POST is never
// resent.
func TestClosedPooledConnectionResend(t *testing.T) {
	connect := func(t *testing.T, daemon *closingDaemon) *Client {
		t.Helper()
		client, err := Connect(t.Context(), &ConnectArgs{SocketPath: daemon.socket})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close() })
		return client
	}
	t.Run("get-on-reused-connection", func(t *testing.T) {
		daemon := newClosingDaemon(t, func(reused bool) bool { return reused })
		if _, err := readAll(connect(t, daemon).Backups.List(t.Context())); err != nil {
			t.Fatal(err)
		}
		if received := daemon.count("/v1/backup-rules/list"); received != 2 {
			t.Fatalf("the daemon received the GET %d times, want 2", received)
		}
	})
	t.Run("get-on-new-connection", func(t *testing.T) {
		daemon := newClosingDaemon(t, func(bool) bool { return true })
		_, err := readAll(connect(t, daemon).Backups.List(t.Context()))
		if !IsCode(err, CodeConnectionFailed) {
			t.Fatalf("got %v, want connection_failed", err)
		}
		if received := daemon.count("/v1/backup-rules/list"); received != 2 {
			t.Fatalf("the daemon received the GET %d times, want 2", received)
		}
	})
	t.Run("post", func(t *testing.T) {
		daemon := newClosingDaemon(t, func(bool) bool { return true })
		err := connect(t, daemon).Replicas.Stop(t.Context(), "main.sqlite")
		if !IsCode(err, CodeConnectionFailed) {
			t.Fatalf("got %v, want connection_failed", err)
		}
		if received := daemon.count("/v1/replicas/stop"); received != 1 {
			t.Fatalf("the daemon received the POST %d times, want 1", received)
		}
	})
}

// TestListsStopOnARepeatedOrEmptyCursor checks that Databases.List,
// Backups.List, and Replicas.List read no further page once a page's next
// cursor is empty or the cursor it was read with, so a daemon that repeats
// a cursor cannot make them loop.
func TestListsStopOnARepeatedOrEmptyCursor(t *testing.T) {
	for _, next := range []string{`""`, `"same"`} {
		t.Run(next, func(t *testing.T) {
			version := "2.0.0"
			daemon := newMemoryContractDaemon(t, &version,
				func(received receivedRequest) (int, string, []byte) {
					cursor := `"same"`
					if received.Query["cursor"] == "same" {
						cursor = next
					}
					switch received.Path {
					case "/v1/databases/list":
						return http.StatusOK, "application/json",
							[]byte(`{"databases":[],"next_cursor":` + cursor + `}`)
					case "/v1/backup-rules/list":
						return http.StatusOK, "application/json",
							[]byte(`{"rules":[],"next_cursor":` + cursor + `}`)
					default:
						return http.StatusOK, "application/json",
							[]byte(`{"prefixes":[],"replicas":[],"next_cursor":` + cursor + `}`)
					}
				})
			client := daemon.connect(t)
			if _, err := readAll(client.Databases.List(t.Context())); err != nil {
				t.Fatal(err)
			}
			if _, err := readAll(client.Backups.List(t.Context())); err != nil {
				t.Fatal(err)
			}
			if _, err := client.Replicas.List(t.Context()); err != nil {
				t.Fatal(err)
			}
			if sent := len(daemon.requests()); sent != 6 {
				t.Fatalf("the lists sent %d requests, want two each", sent)
			}
		})
	}
}

// TestEventsPageAfterWithCursorIsInvalid checks that Events.Page refuses After
// and Cursor together before anything is sent, the connect probe of a
// client that has not called the daemon yet included.
func TestEventsPageAfterWithCursorIsInvalid(t *testing.T) {
	version := "2.0.0"
	daemon := newMemoryContractDaemon(t, &version, func(receivedRequest) (int, string, []byte) {
		return http.StatusOK, "application/json", []byte(`{"events":[],"next_event_id":0}`)
	})
	client := unprobedPipeClient(t, daemon.listener.dial)
	_, err := client.Events.Page(t.Context(), &EventPageArgs{After: new(int64(7)), Cursor: "8"})
	if !IsCode(err, CodeInvalidArgument) {
		t.Fatalf("Page = %v, want invalid_argument", err)
	}
	if sent := daemon.requestCount(); sent != 0 {
		t.Fatalf("Page sent %d requests, the connect probe included, want none", sent)
	}
}

// TestProbeOlderDaemonUnsupportedBeforeDecoding checks that a daemon at the
// socket that answers the connect probe with 200 and a body that is no
// status, and reports a 1.x version or none, is daemon_unsupported with the
// install guidance, not invalid_response from decoding its answer.
func TestProbeOlderDaemonUnsupportedBeforeDecoding(t *testing.T) {
	for _, testCase := range []struct {
		name         string
		version      string
		freshInstall bool
	}{
		{name: "1.x", version: "1.22.0", freshInstall: true},
		{name: "no version"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			socket := filepath.Join(shortDirectory(t), "client.sock")
			listener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			var requests atomic.Int32
			server := &http.Server{Handler: http.HandlerFunc(
				func(writer http.ResponseWriter, request *http.Request) {
					requests.Add(1)
					if testCase.version != "" {
						writer.Header().Set(clientVersionHeader, testCase.version)
					}
					writer.Header().Set("Content-Type", "application/json")
					_, _ = writer.Write([]byte(`[]`))
				})}
			served := make(chan struct{})
			go func() {
				defer close(served)
				_ = server.Serve(listener)
			}()
			t.Cleanup(func() {
				_ = server.Close()
				<-served
			})
			client, err := Connect(t.Context(), &ConnectArgs{SocketPath: socket})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			_, err = client.Session.Summary(t.Context())
			if !IsCode(err, CodeDaemonUnsupported) {
				t.Fatalf("summary from a daemon answering [] = %v, want daemon_unsupported", err)
			}
			if strings.Contains(err.Error(), "fresh installation") != testCase.freshInstall {
				t.Fatalf("message %q, want fresh-install guidance %t", err, testCase.freshInstall)
			}
			if sent := requests.Load(); sent != 1 {
				t.Fatalf("the daemon got %d requests, want only the probe", sent)
			}
		})
	}
}

// TestProbeOlderDaemonUnsupportedWithoutReadingBody checks that a 1.x
// daemon that answers the connect probe with its version header and then
// holds the body open is daemon_unsupported at once: the version decides,
// and nothing of the body is waited for.
func TestProbeOlderDaemonUnsupportedWithoutReadingBody(t *testing.T) {
	socket := filepath.Join(shortDirectory(t), "client.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(
		func(writer http.ResponseWriter, request *http.Request) {
			writer.Header().Set(clientVersionHeader, "1.22.0")
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"session":`))
			writer.(http.Flusher).Flush()
			select {
			case <-release:
			case <-request.Context().Done():
			}
		})}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		close(release)
		_ = server.Close()
		<-served
	})
	client, err := Connect(t.Context(), &ConnectArgs{SocketPath: socket})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	// Far longer than a refusal from the headers takes; a read of the body
	// would last until it ends.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err = client.Session.Summary(ctx)
	if !IsCode(err, CodeDaemonUnsupported) {
		t.Fatalf("Summary from a 1.x daemon holding its body open = %v, want daemon_unsupported",
			err)
	}
	if ctx.Err() != nil {
		t.Fatal("Summary from a 1.x daemon holding its body open waited until its deadline")
	}
}

// TestConnectNewerServiceFormatInvalid checks that public Connect refuses
// a system or user service file of a newer format as invalid_argument
// naming the SDK upgrade, before it starts a daemon with the credential.
func TestConnectNewerServiceFormatInvalid(t *testing.T) {
	directory := shortDirectory(t)
	t.Setenv("HOME", directory)
	t.Setenv("XDG_RUNTIME_DIR", directory)
	t.Setenv(SessionEnvironment, "")
	previous := session.SystemConfigurationPath
	session.SystemConfigurationPath = filepath.Join(directory, "client.json")
	t.Cleanup(func() { session.SystemConfigurationPath = previous })
	serviceFile := filepath.Join(directory, ".config", "litebackup", "service.json")
	if err := os.MkdirAll(filepath.Dir(serviceFile), 0o700); err != nil {
		t.Fatal(err)
	}
	// A binary that cannot run: Connect must refuse before it would launch.
	t.Setenv(BinaryPathEnvironment, filepath.Join(directory, "missing"))
	newer := `{"format":2,"uid":0,"runtime_directory":"/run/litebackup"}`
	for _, path := range []string{session.SystemConfigurationPath, serviceFile} {
		if err := os.WriteFile(path, []byte(newer), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Connect(t.Context(), nil)
		if !IsCode(err, CodeInvalidArgument) || !strings.Contains(err.Error(), "upgrade the SDK") {
			t.Fatalf(
				"connect with %s holding format 2 = %v, want invalid_argument to upgrade the SDK",
				path,
				err,
			)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}
