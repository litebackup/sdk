package litebackup

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/session"
)

// integrationLease is the test server's session lease: short, so a failover
// replica takes over a dead origin within seconds.
const integrationLease = 3 * time.Second

// developmentServer is a `litebackup server run --development` with a local
// bucket, the clients its test connected, and their sessions.
type developmentServer struct {
	t               *testing.T
	binary          string
	directory       string
	invocation      string
	dataDirectory   string
	address         string
	clients         []*Client
	registerCleanup func(cleanupRegistration)
}

// startDevelopmentServer runs a local server, adds a local bucket, and
// completes setup. It skips unless LITEBACKUP_INTEGRATION=true and
// LITEBACKUP_PATH names the binary.
func startDevelopmentServer(t *testing.T) *developmentServer {
	t.Helper()
	integration := os.Getenv("LITEBACKUP_INTEGRATION")
	if integration != "true" && integration != "1" {
		t.Skip("set LITEBACKUP_INTEGRATION=true and LITEBACKUP_PATH")
	}
	binary := os.Getenv(BinaryPathEnvironment)
	if binary == "" {
		t.Fatal("LITEBACKUP_INTEGRATION=true needs LITEBACKUP_PATH")
	}
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Fatal("the integration test writes databases with the sqlite3 command")
	}
	directory := shortDirectory(t)
	// Every session has a unique name, including across concurrent test runs.
	invocation := strings.ToLower(filepath.Base(directory))
	server := &developmentServer{
		t:             t,
		binary:        binary,
		directory:     directory,
		invocation:    invocation,
		dataDirectory: filepath.Join(directory, "server"),
		address:       "127.0.0.1:" + strconv.Itoa(freePort(t)),
	}
	server.registerCleanup = registerSessionCleanup(t)
	// Every daemon this test starts keeps its sockets and state here.
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(directory, "run"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(directory, "state"))
	t.Setenv("LITEBACKUP_DEVELOPMENT_HTTP", "true")
	t.Setenv(APIKeyEnvironment, "")
	t.Setenv(SessionEnvironment, "")

	log, err := os.Create(filepath.Join(directory, "server.log"))
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(
		binary,
		"server",
		"run",
		"--development",
		"--data-directory",
		server.dataDirectory,
		"--listen-address",
		server.address,
		"--archive-delay",
		"1s",
		"--backup-latency",
		"100ms",
		"--lease-duration",
		integrationLease.String(),
		"--lease-renewal-interval",
		(integrationLease / 3).String(),
		// The loopback health listener's default port would collide with
		// another server on the machine.
		"--health-address",
		"127.0.0.1:0",
	)
	command.Stdout = log
	command.Stderr = log
	command.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	server.registerCleanup(cleanupRegistration{PID: command.Process.Pid, Arguments: command.Args})
	t.Cleanup(func() {
		// Stop the daemons before the server, because their shutdown ends their sessions on it.
		for _, client := range server.clients {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			if _, err := client.Session.Shutdown(
				ctx,
				&ShutdownArgs{Durability: DurabilityNone},
			); err != nil {
				t.Logf("shutting down %s: %v", client.Session.Name(), err)
			}
			cancel()
			if err := client.Close(); err != nil {
				t.Log(err)
			}
		}
		if err := command.Process.Kill(); err != nil {
			t.Log(err)
		}
		if err := command.Wait(); err != nil {
			t.Logf("server exited: %v", err)
		}
		if err := log.Close(); err != nil {
			t.Log(err)
		}
		if t.Failed() {
			content, err := os.ReadFile(log.Name())
			if err == nil {
				t.Logf("server log:\n%s", content)
			}
		}
	})
	// The admin socket answers once the server is up.
	deadline := time.Now().Add(30 * time.Second)
	for {
		_, err := server.joinToken("probe")
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server never answered: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	bucketDirectory := filepath.Join(directory, "bucket")
	if err := os.Mkdir(bucketDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	server.admin(
		"bucket",
		"create",
		"--provider",
		"local",
		"--bucket-directory",
		bucketDirectory,
		"--name",
		"local",
	)
	server.admin("setup", "complete", "recovery_key_backup")
	server.admin("setup", "complete", "backups")
	return server
}

// cleanupRegistration identifies an existing process by PID or a session to
// find on exit. Arguments include the test's unique session or directory.
type cleanupRegistration struct {
	PID       int      `json:"pid,omitempty,omitzero"`
	Arguments []string `json:"arguments"`
}

// registerSessionCleanup cleans up even when a test timeout skips t.Cleanup.
func registerSessionCleanup(t *testing.T) func(cleanupRegistration) {
	t.Helper()
	cleanup := exec.Command("python3", "../testdata/stop_sessions.py")
	cleanup.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	input, err := cleanup.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	cleanup.Stderr = os.Stderr
	if err := cleanup.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = input.Close()
		if err := cleanup.Wait(); err != nil {
			t.Errorf("session cleanup: %v", err)
		}
	})
	return func(registration cleanupRegistration) {
		t.Helper()
		if err := json.MarshalEncode(jsontext.NewEncoder(input), registration); err != nil {
			t.Fatal(err)
		}
	}
}

// sessionDaemons finds this test's exact binary and session, allowing launch
// to append flags after the session. Never match a session prefix or another run.
func (s *developmentServer) sessionDaemons(session string) []*os.Process {
	s.t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		s.t.Fatal(err)
	}
	var processes []*os.Process
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		commandLine, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) ||
			errors.Is(err, os.ErrPermission) {
			continue
		}
		if err != nil {
			s.t.Fatal(err)
		}
		arguments := strings.Split(string(commandLine), "\x00")
		if len(arguments) < 4 || arguments[0] != s.binary || arguments[1] != "daemon" ||
			arguments[2] != "--session" || arguments[3] != session {
			continue
		}
		process, err := os.FindProcess(pid)
		if errors.Is(err, syscall.ESRCH) {
			continue
		}
		if err != nil {
			s.t.Fatal(err)
		}
		s.t.Cleanup(func() { _ = process.Release() })
		// Recheck arguments before registration. The cleanup and failover
		// helper acquire and validate their own pidfds before signalling.
		confirmed, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil || string(confirmed) != string(commandLine) {
			continue
		}
		if err := process.Signal(syscall.Signal(0)); err != nil {
			continue
		}
		s.registerCleanup(cleanupRegistration{PID: pid, Arguments: arguments[:4]})
		processes = append(processes, process)
	}
	return processes
}

// freePort returns a loopback port nothing listens on.
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

// admin runs a `litebackup server` command against the data directory.
func (s *developmentServer) admin(arguments ...string) string {
	s.t.Helper()
	arguments = append(
		append([]string{"server"}, arguments...),
		"--data-directory",
		s.dataDirectory,
	)
	output, err := exec.Command(s.binary, arguments...).CombinedOutput()
	if err != nil {
		s.t.Fatalf("litebackup %s: %v\n%s", strings.Join(arguments, " "), err, output)
	}
	return string(output)
}

// joinToken creates a join token named after a session.
func (s *developmentServer) joinToken(name string) (string, error) {
	output, err := exec.Command(
		s.binary,
		"server",
		"join-token",
		"create",
		"--name",
		name,
		"--data-directory",
		s.dataDirectory,
		"--stdout-format",
		"json",
	).
		Output()
	if err != nil {
		return "", err
	}
	var created struct {
		JoinToken string `json:"join_token"`
	}
	if err := json.Unmarshal(output, &created); err != nil {
		return "", err
	}
	return created.JoinToken + "@http://" + s.address, nil
}

// connect starts a session's daemon with its own join token, as an app on
// another machine would: Connect asks nothing, and the first call starts it.
func (s *developmentServer) connect(session string) *Client {
	s.t.Helper()
	session = s.session(session)
	token, err := s.joinToken(session)
	if err != nil {
		s.t.Fatal(err)
	}
	client, err := Connect(s.t.Context(), &ConnectArgs{APIKey: token, Session: session})
	if err != nil {
		s.t.Fatalf("connecting %s: %v", session, err)
	}
	s.clients = append(s.clients, client)
	if _, err := client.Session.Summary(s.t.Context()); err != nil {
		s.t.Fatalf("starting %s: %v", session, err)
	}
	return client
}

// reconnect starts a session's daemon again; it keeps the join it made.
func (s *developmentServer) reconnect(session string) *Client {
	s.t.Helper()
	session = s.session(session)
	client, err := Connect(s.t.Context(), &ConnectArgs{Session: session})
	if err != nil {
		s.t.Fatalf("reconnecting %s: %v", session, err)
	}
	s.clients = append(s.clients, client)
	if _, err := client.Session.Summary(s.t.Context()); err != nil {
		s.t.Fatalf("restarting %s: %v", session, err)
	}
	return client
}

// kill stops a session's daemon with SIGKILL, so its lease runs out on the server.
func (s *developmentServer) kill(session string) {
	s.t.Helper()
	processes := s.sessionDaemons(s.session(session))
	if len(processes) != 1 {
		s.t.Fatalf("%d daemons for session %s, want 1", len(processes), session)
	}
	registration, err := json.Marshal(struct {
		PID       int      `json:"pid"`
		Arguments []string `json:"arguments"`
	}{processes[0].Pid, []string{s.binary, "daemon", "--session", s.session(session)}})
	if err != nil {
		s.t.Fatal(err)
	}
	command := exec.Command("python3", "../testdata/stop_sessions.py", "--kill")
	command.Stdin = strings.NewReader(string(registration))
	output, err := command.CombinedOutput()
	if err != nil {
		s.t.Fatalf("kill daemon: %v\n%s", err, output)
	}
}

// session names a session of this run.
func (s *developmentServer) session(name string) string {
	session := name + "-" + s.invocation
	s.registerCleanup(
		cleanupRegistration{Arguments: []string{s.binary, "daemon", "--session", session}},
	)
	return session
}

// path returns a file path under the test directory, creating its directory.
func (s *developmentServer) path(elements ...string) string {
	s.t.Helper()
	path := filepath.Join(append([]string{s.directory}, elements...)...)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	return path
}

// sqlite runs SQL with the sqlite3 command and returns its output.
func sqlite(t *testing.T, path string, statements string) (string, error) {
	t.Helper()
	output, err := exec.Command("sqlite3", "-cmd", ".timeout 200", path, statements).
		CombinedOutput()
	return strings.TrimSpace(string(output)), err
}

// addItems adds rows to a database, creating it when needed.
func addItems(t *testing.T, path string, itemCount int) {
	t.Helper()
	statements := "CREATE TABLE IF NOT EXISTS items (id INTEGER PRIMARY KEY, body BLOB);"
	for range itemCount {
		statements += "INSERT INTO items (body) VALUES (randomblob(2000));"
	}
	output, err := sqlite(t, path, statements)
	if err != nil {
		t.Fatalf("writing %s: %v %s", path, err, output)
	}
}

// countItems counts the rows of a database.
func countItems(t *testing.T, path string) int {
	t.Helper()
	output, err := sqlite(t, path, "SELECT count(*) FROM items;")
	if err != nil {
		t.Fatalf("reading %s: %v %s", path, err, output)
	}
	count, err := strconv.Atoi(output)
	if err != nil {
		t.Fatal(err)
	}
	return count
}

// eventually calls check until it returns nil or the timeout passes.
func eventually(t *testing.T, timeout time.Duration, check func() error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func TestIntegration(t *testing.T) {
	server := startDevelopmentServer(t)
	ctx := t.Context()
	web1 := server.connect("web-1")
	web2 := server.connect("web-2")
	reader := server.connect("reader")
	if web1.DaemonVersion() == "" {
		t.Fatal("the daemon did not report its version")
	}

	// Backups and name collisions.
	mainPath := server.path("web-1", "main.db")
	addItems(t, mainPath, 10)
	backup, err := web1.Backups.Start(ctx, mainPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if backup.Name != "main.db" {
		t.Fatalf("backup name %q", backup.Name)
	}
	if _, err := web1.Databases.Sync(ctx, backup.Name, nil); err != nil {
		t.Fatal(err)
	}
	web2Path := server.path("web-2", "main.db")
	addItems(t, web2Path, 3)
	err = web2.Backups.Once(ctx, web2Path, nil)
	if !IsCode(err, "busy") {
		t.Fatalf("a second machine backing up main.db got %v, want busy", err)
	}
	prefixed, err := web2.Backups.Start(ctx, web2Path, &StartBackupArgs{Prefix: "web-2/"})
	if err != nil {
		t.Fatal(err)
	}
	if prefixed.Name != "web-2/main.db" {
		t.Fatalf("prefixed name %q", prefixed.Name)
	}
	backups, err := readAll(web2.Backups.List(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 1 || backups[0].ID != prefixed.ID {
		t.Fatalf("backups %+v", backups)
	}

	// Versions and restore.
	addItems(t, mainPath, 5)
	if _, err := web1.Databases.Sync(ctx, backup.Name, nil); err != nil {
		t.Fatal(err)
	}
	versions, err := readAll(web1.Databases.Versions(ctx, "main.db", nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) < 2 {
		t.Fatalf("versions %+v", versions)
	}
	restoredPath := server.path("restored", "main.db")
	restored, err := web2.Databases.Restore(
		ctx,
		"main.db",
		restoredPath,
		&RestoreArgs{Version: versions[0].Version},
	)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Version != versions[0].Version || countItems(t, restoredPath) != 10 {
		t.Fatalf("restored %+v with %d rows", restored, countItems(t, restoredPath))
	}
	_, err = web2.Databases.Restore(ctx, "main.db", restoredPath, nil)
	if !IsCode(err, CodeFileExists) {
		t.Fatalf("restoring over a file got %v, want file_exists", err)
	}
	headPath := server.path("restored", "head.db")
	// Default shares a client of LITEBACKUP_SESSION.
	t.Setenv(SessionEnvironment, server.session("web-2"))
	shared, err := Default(ctx)
	if err != nil {
		t.Fatal(err)
	}
	headVersions, err := readAll(shared.Databases.Versions(ctx, "main.db", nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(headVersions) != len(versions) {
		t.Fatalf("shared Versions %d, client Versions %d", len(headVersions), len(versions))
	}
	if _, err := shared.Databases.Restore(
		ctx,
		"main.db",
		headPath,
		&RestoreArgs{Time: time.Now()},
	); err != nil {
		t.Fatal(err)
	}
	if countItems(t, headPath) != 15 {
		t.Fatalf("the head restore has %d rows", countItems(t, headPath))
	}

	// A replica on a readonly machine.
	replicaPath := server.path("reader", "main.db")
	replica, err := reader.Replicas.Start(ctx, "main.db", replicaPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	head, err := web1.Databases.Get(ctx, "main.db")
	if err != nil {
		t.Fatal(err)
	}
	if replica.Role != RoleReplica || replica.SyncedServer.Version != head.SyncedServer.Version {
		t.Fatalf("replica %+v, head %d", replica, head.SyncedServer.Version)
	}
	if countItems(t, replicaPath) != 15 {
		t.Fatalf("the replica has %d rows", countItems(t, replicaPath))
	}
	if _, err := sqlite(t, replicaPath, "DELETE FROM items;"); err == nil {
		t.Fatal("a write to the replica passed")
	}
	replicas, err := reader.Replicas.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(replicas.Replicas) != 1 {
		t.Fatalf("replicas %+v", replicas)
	}

	// Acquire and release move a database between machines.
	tenantPath := server.path("web-1", "42.db")
	addItems(t, tenantPath, 4)
	acquired, err := web1.Databases.Acquire(
		ctx,
		"tenants/42.db",
		&AcquireArgs{Path: tenantPath, Maintenance: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if acquired.Decision != "created" || !acquired.Database.Acquired {
		t.Fatalf("acquired %+v", acquired)
	}
	writer, err := web1.Databases.Writer(ctx, "tenants/42.db")
	if err != nil {
		t.Fatal(err)
	}
	if !writer.ThisMachine || !writer.Active {
		t.Fatalf("writer %+v", writer)
	}
	addItems(t, tenantPath, 2)
	released, err := web1.Databases.Release(
		ctx,
		"tenants/42.db",
		&ReleaseArgs{Durability: DurabilityServer},
	)
	if err != nil {
		t.Fatal(err)
	}
	if released.Database.SyncedServer.Version < 2 {
		t.Fatalf("released %+v", released)
	}
	movedPath := server.path("web-2", "42.db")
	moved, err := web2.Databases.Acquire(ctx, "tenants/42.db", &AcquireArgs{Path: movedPath})
	if err != nil {
		t.Fatal(err)
	}
	if moved.Decision != "downloaded" || countItems(t, movedPath) != 6 {
		t.Fatalf("moved %+v with %d rows", moved, countItems(t, movedPath))
	}
	if _, err := web2.Databases.Release(
		ctx,
		"tenants/42.db",
		&ReleaseArgs{Durability: DurabilityServer},
	); err != nil {
		t.Fatal(err)
	}
}

// TestIntegrationFailover runs one database on three machines. The origin
// dies and exactly one replica takes over within about the server's short
// lease; the old origin comes back with writes the server lacks and is refused,
// its file left as it is; then the new origin dies too and the last replica
// takes over.
func TestIntegrationFailover(t *testing.T) {
	server := startDevelopmentServer(t)
	ctx := t.Context()
	first := server.connect("first")
	second := server.connect("second")
	third := server.connect("third")
	const name = "shared.db"

	firstPath := server.path("first", "shared.db")
	addItems(t, firstPath, 5)
	firstFailover, err := first.Failovers.Start(ctx, firstPath, &FailoverArgs{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	if !firstFailover.IsOrigin() {
		t.Fatalf("the first machine is %s", firstFailover.Role())
	}
	if _, err := first.Databases.Sync(ctx, name, nil); err != nil {
		t.Fatal(err)
	}
	roles := make(chan Role, 8)
	secondFailover, err := second.Failovers.Start(
		ctx,
		server.path("second", "shared.db"),
		&FailoverArgs{
			Name:         name,
			OnRoleChange: func(role Role) { roles <- role },
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	thirdPath := server.path("third", "shared.db")
	thirdFailover, err := third.Failovers.Start(ctx, thirdPath, &FailoverArgs{
		Name:         name,
		OnRoleChange: func(role Role) { roles <- role },
	})
	if err != nil {
		t.Fatal(err)
	}
	if secondFailover.IsOrigin() || thirdFailover.IsOrigin() {
		t.Fatalf("roles %s %s", secondFailover.Role(), thirdFailover.Role())
	}
	// Each replica's callback first hears the role its start answered.
	for range 2 {
		if role := receive(t, roles); role != RoleReplica {
			t.Fatalf("a replica's start role is %s", role)
		}
	}
	eventually(t, 30*time.Second, func() error {
		if rowCount := countItems(t, thirdPath); rowCount != 5 {
			return fmt.Errorf("the third machine's replica has %d rows", rowCount)
		}
		return nil
	})

	// The origin dies; one replica takes over about a lease later.
	server.kill("first")
	killed := time.Now()
	// The old origin's follower loses its daemon: its role is unknown at once,
	// so a health route stops sending it writes.
	eventually(t, 2*time.Second, func() error {
		if role := firstFailover.Role(); role != RoleUnknown {
			return fmt.Errorf("the old origin is %s once its daemon died", role)
		}
		return nil
	})
	if firstFailover.IsOrigin() {
		t.Fatal("the old origin reports IsOrigin once its daemon died")
	}
	select {
	case role := <-roles:
		if role != RoleOrigin {
			t.Fatalf("a replica became %s", role)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no replica took over")
	}
	if elapsed := time.Since(killed); elapsed > integrationLease+3*time.Second {
		t.Errorf("the takeover took %s with a %s lease", elapsed, integrationLease)
	}
	time.Sleep(2 * time.Second)
	if secondFailover.IsOrigin() == thirdFailover.IsOrigin() {
		t.Fatalf("roles after the takeover %s %s", secondFailover.Role(), thirdFailover.Role())
	}
	origin, replica, originClient := secondFailover, thirdFailover, "second"
	if thirdFailover.IsOrigin() {
		origin, replica, originClient = thirdFailover, secondFailover, "third"
	}
	// The old origin's app kept writing while its daemon was gone.
	addItems(t, firstPath, 3)

	// The first machine comes back: its file holds writes the new origin
	// never saw, so it is refused and left as it is. The restarted daemon
	// resumes the failover rule on its own and may refuse the file before
	// this call, which then answers conflict.
	restarted := server.reconnect("first")
	_, err = restarted.Failovers.Start(ctx, firstPath, &FailoverArgs{Name: name})
	if err != nil && !IsCode(err, CodeConflict) {
		t.Fatal(err)
	}
	eventually(t, 60*time.Second, func() error {
		cursor := ""
		for {
			page, err := restarted.Events.Page(
				ctx,
				&EventPageArgs{Limit: 1000, Cursor: cursor},
			)
			if err != nil {
				return err
			}
			for _, event := range page.Items {
				if event.Type == EventDenied && event.Name != nil && *event.Name == name &&
					event.Path != nil && *event.Path == firstPath {
					return nil
				}
			}
			// An event page always has a next cursor; an empty page is the end of the log.
			if len(page.Items) == 0 {
				break
			}
			cursor = *page.NextCursor
		}
		return fmt.Errorf("no denied event yet")
	})
	if countItems(t, firstPath) != 8 {
		t.Fatalf(
			"the first machine's refused file has %d rows, want its own 8",
			countItems(t, firstPath),
		)
	}
	if !origin.IsOrigin() {
		t.Fatalf("the new origin is %s once the old one returned", origin.Role())
	}

	// The new origin dies too; the last replica takes over.
	server.kill(originClient)
	eventually(t, 30*time.Second, func() error {
		if !replica.IsOrigin() {
			return fmt.Errorf("no replica took over yet")
		}
		return nil
	})
	if err := replica.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationPrefixReplica(t *testing.T) {
	server := startDevelopmentServer(t)
	ctx := t.Context()
	origin := server.connect("prefix-origin")
	reader := server.connect("prefix-reader")
	firstPath := server.path("prefix-origin", "first.db")
	addItems(t, firstPath, 2)
	_, err := origin.Backups.Start(ctx, firstPath, &StartBackupArgs{Prefix: "tenants/"})
	if err != nil {
		t.Fatal(err)
	}
	directory := server.path("prefix-reader", "replicas")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = reader.Replicas.StartPrefix(ctx, "tenants", directory, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitItems := func(path string, want int) {
		t.Helper()
		eventually(t, 30*time.Second, func() error {
			if _, err := os.Stat(path); err != nil {
				return err
			}
			output, err := sqlite(t, path, "SELECT count(*) FROM items")
			if err != nil {
				return err
			}
			if output != strconv.Itoa(want) {
				return fmt.Errorf("rows %s, want %d", output, want)
			}
			return nil
		})
	}
	waitItems(filepath.Join(directory, "first.db"), 2)
	secondPath := server.path("prefix-origin", "second.db")
	addItems(t, secondPath, 3)
	_, err = origin.Backups.Start(ctx, secondPath, &StartBackupArgs{Prefix: "tenants/"})
	if err != nil {
		t.Fatal(err)
	}
	waitItems(filepath.Join(directory, "second.db"), 3)

	page, err := origin.Session.Status(ctx, &SessionStatusArgs{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	// The cursor is opaque, so the page is checked by the database it holds.
	if len(page.Databases) != 1 || page.Databases[0].Name != "tenants/first.db" ||
		page.NextCursor == nil {
		t.Fatalf("first page: %+v", page)
	}
	first, err := origin.Databases.Page(ctx, &PageArgs{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 1 || first.Items[0].Name != "tenants/first.db" ||
		first.NextCursor == nil {
		t.Fatalf("first database page: %+v", first)
	}
	last, err := origin.Databases.Page(ctx, &PageArgs{Cursor: *first.NextCursor, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(last.Items) != 1 || last.Items[0].Name != "tenants/second.db" ||
		last.NextCursor != nil {
		t.Fatalf("last page: %+v", last)
	}
	// Names and rule IDs keep their meaning even after a source is renamed.
	rules, err := readAll(origin.Backups.List(ctx))
	if err != nil || len(rules) != 2 {
		t.Fatalf("backup rules: %v %v", rules, err)
	}
	if err := os.Rename(firstPath, firstPath+".moved"); err != nil {
		t.Fatal(err)
	}
	if _, err := origin.Backups.Stop(ctx, "tenants/first.db"); err != nil {
		t.Fatal(err)
	}
	remaining, err := readAll(origin.Backups.List(ctx))
	if err != nil || len(remaining) != 1 || remaining[0].Name != "tenants/second.db" {
		t.Fatalf("remaining rule: %v %v", remaining, err)
	}
	if _, err := origin.Backups.StopRule(ctx, remaining[0].ID); err != nil {
		t.Fatal(err)
	}

	if err := reader.Replicas.StopPrefix(ctx, "tenants", directory); err != nil {
		t.Fatal(err)
	}
	replicas, err := reader.Replicas.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(replicas.Prefixes) != 0 {
		t.Fatalf("prefixes after stop: %#v", replicas.Prefixes)
	}
	output, err := sqlite(
		t,
		filepath.Join(directory, "first.db"),
		"INSERT INTO items (body) VALUES ('local after stop')",
	)
	if err != nil {
		t.Fatalf("writing stopped replica: %v %s", err, output)
	}
}

// TestForegroundJobs runs foreground backups on a machine with credentials
// but no daemon. The reader uses an independent machine identity.
func TestForegroundJobs(t *testing.T) {
	server := startDevelopmentServer(t)
	reader := server.connect("verify")
	cron := server.session("cron")
	token, err := server.joinToken(cron)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(APIKeyEnvironment, token)
	t.Setenv(SessionEnvironment, cron)
	// A fresh client of the cron session runs foreground jobs and never
	// starts its daemon; the end of the test checks no socket was left.
	worker, err := Connect(t.Context(), &ConnectArgs{Session: cron})
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	backupOnce := worker.Backups.Once
	source := server.path("exports", "Å Team", "42.sqlite")
	addItems(t, source, 2)
	top := server.path("exports", "My DB.sqlite")
	addItems(t, top, 1)
	bad := server.path("exports", "Broken.sqlite")
	if err := os.WriteFile(bad, []byte("broken sqlite"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	var missing *Error
	err = backupOnce(ctx, server.path("exports", "*.absent"), nil)
	if !errors.As(err, &missing) || missing.Code != "invalid_argument" {
		t.Fatalf("empty selection: %v", err)
	}
	err = backupOnce(
		ctx,
		server.path("exports", "**", "*.sqlite"),
		&BackupOnceArgs{Prefix: "租户/", Durability: DurabilityServer},
	)
	var failure *Error
	if !errors.As(err, &failure) || !strings.Contains(failure.Message, "could not be backed up") ||
		!strings.Contains(failure.Message, "Broken.sqlite") {
		t.Fatalf("partial failure: %v", err)
	}
	for _, name := range []string{"租户/My DB.sqlite", "租户/Å Team/42.sqlite"} {
		versions, err := readAll(reader.Databases.Versions(ctx, name, nil))
		if err != nil || len(versions) != 1 {
			t.Fatalf("%s versions %v: %v", name, versions, err)
		}
	}
	link := server.path("exports", "Linked.db")
	if err := os.Symlink(top, link); err != nil {
		t.Fatal(err)
	}
	if err := backupOnce(ctx, link, nil); err != nil {
		t.Fatal(err)
	}
	versions, err := readAll(reader.Databases.Versions(ctx, "Linked.db", nil))
	if err != nil || len(versions) != 1 {
		t.Fatalf("link versions %v: %v", versions, err)
	}
	job, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	const exact = "Tenant/ E\u0301.sqlite "
	go func() {
		done <- backupOnce(job, source, &BackupOnceArgs{Name: exact, Durability: DurabilityBucket})
	}()
	eventually(t, 3*time.Second, func() error {
		writer, err := reader.Databases.Writer(ctx, exact)
		if err != nil {
			return err
		}
		if !writer.Active {
			return fmt.Errorf("waiting for writer")
		}
		return nil
	})
	if err := backupOnce(ctx, top, &BackupOnceArgs{Name: exact}); !IsCode(err, CodeBusy) {
		t.Fatalf("overlap: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	writer, err := reader.Databases.Writer(ctx, exact)
	if err != nil || writer.Active {
		t.Fatalf("writer after cancellation %v: %v", writer, err)
	}
	// Cancellation can land on either side of the server commit. Finish the
	// original backup, then try the same name with a different file.
	if err := backupOnce(
		ctx,
		source,
		&BackupOnceArgs{Name: exact, Durability: DurabilityBucket},
	); err != nil {
		t.Fatal(err)
	}
	err = reader.Backups.Once(ctx, top, &BackupOnceArgs{Name: exact})
	if !IsCode(err, CodeConflict) {
		t.Fatalf("backing up a different file over the head: %v", err)
	}
	restored := server.path("restored", "exact.sqlite")
	if _, err := reader.Databases.Restore(ctx, exact, restored, nil); err != nil {
		t.Fatal(err)
	}
	count, err := sqlite(t, restored, "SELECT COUNT(*) FROM items")
	if err != nil || count != "2" {
		t.Fatalf("the restored backup contains %q rows: %v", count, err)
	}
	_, socket, err := session.Socket(cron)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Fatalf("foreground session left socket: %v", err)
	}
}

// TestIntegrationSyncToServer recovers the acknowledged row on a second
// machine after SIGKILL, with and without an older snapshot in flight.
func TestIntegrationSyncToServer(t *testing.T) {
	for _, olderUpload := range []bool{false, true} {
		name := "idle"
		if olderUpload {
			name = "uploading"
		}
		t.Run(name, func(t *testing.T) {
			server := startDevelopmentServer(t)
			reader := server.connect("reader")
			uploading, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			if olderUpload {
				target := &url.URL{Scheme: "http", Host: server.address}
				proxy := httputil.NewSingleHostReverseProxy(target)
				var stalled atomic.Bool
				forward := func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/v1/databases/sync" && stalled.CompareAndSwap(false, true) {
						close(uploading)
						<-resume
					}
					proxy.ServeHTTP(w, r)
				}
				gate := httptest.NewUnstartedServer(http.HandlerFunc(forward))
				gate.Config.Protocols = new(http.Protocols)
				gate.Config.Protocols.SetHTTP1(true)
				gate.Config.Protocols.SetUnencryptedHTTP2(true)
				gate.Start()
				defer gate.Close()
				defer release()
				server.address = gate.Listener.Addr().String()
			}
			writer := server.connect("writer")
			path := server.path("writer", "app.db")
			addItems(t, path, 1)
			if _, err := writer.Backups.Start(t.Context(), path, nil); err != nil {
				t.Fatal(err)
			}
			if olderUpload {
				select {
				case <-uploading:
				case <-time.After(10 * time.Second):
					t.Fatal("older upload did not start")
				}
			}
			addItems(t, path, 1)
			ctx := t.Context()
			if olderUpload {
				// Keep the old snapshot in flight until the entire durability
				// request has been written to the writer daemon's socket.
				ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
					WroteRequest: func(httptrace.WroteRequestInfo) { // vocabulary:allow httptrace
						release()
					},
				})
			}
			ack, err := writer.Databases.Sync(ctx, "app.db", nil)
			if err != nil {
				t.Fatal(err)
			}
			server.kill("writer")
			if err := os.RemoveAll(filepath.Dir(path)); err != nil {
				t.Fatal(err)
			}
			dest := server.path("reader", "app.db")
			restored, err := reader.Databases.Restore(
				t.Context(),
				"app.db",
				dest,
				&RestoreArgs{Version: ack.SyncedServer.Version},
			)
			if err != nil {
				t.Fatal(err)
			}
			if restored.StateDigest != ack.SyncedServer.StateDigest || countItems(t, dest) != 2 {
				t.Fatalf("restored %+v, want %+v with both commits", restored, ack.SyncedServer)
			}
		})
	}
}
