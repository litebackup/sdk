package litebackup

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
)

// The contract tests run the language-neutral fixtures in
// ../testdata/contract, which the TypeScript and Python SDKs run too.

// contractExchange is one request a fixture expects and the answer it gets.
type contractExchange struct {
	Request  contractRequest `json:"request"`
	Response struct {
		Status      int            `json:"status"`
		ContentType string         `json:"content_type"`
		Body        jsontext.Value `json:"body"`
		// ClientVersion, when present, is the daemon version this answer
		// carries; null sends none.
		ClientVersion jsontext.Value `json:"client_version"`
	} `json:"response"`
}

// contractRequest is a request as fixtures write it.
type contractRequest struct {
	Method string            `json:"method"`
	Path   string            `json:"path"`
	Query  map[string]string `json:"query"`
	Body   jsontext.Value    `json:"body"`
}

// receivedRequest is a request the contract daemon received.
type receivedRequest struct {
	Method string
	Path   string
	Query  map[string]string
	Body   []byte
}

// contractDaemon answers the connect probe itself and hands every other
// request to answer.
type contractDaemon struct {
	listener      *pipeListener
	t             *testing.T
	socket        string
	clientVersion *string

	mutex    sync.Mutex
	received []receivedRequest
	// probes counts the connect probes, which received leaves out.
	probes  int
	headers map[string]string
	// laterVersion, when laterVersionSet, replaces clientVersion in every
	// answer but the connect probe's; nil sends no version.
	laterVersion    *string
	laterVersionSet bool
	// answerVersion, when set, gives the daemon version of one answer after
	// answer has chosen it, and whether that answer chooses one.
	answerVersion func() (version *string, chosen bool)
	answer        func(request receivedRequest) (status int, contentType string, body []byte)
}

// newContractDaemon serves on a fresh unix socket until the test ends.
func newContractDaemon(
	t *testing.T,
	clientVersion *string,
	answer func(request receivedRequest) (int, string, []byte),
) *contractDaemon {
	t.Helper()
	return newTestContractDaemon(t, clientVersion, answer, false)
}

// newMemoryContractDaemon serves contract fixtures through in-memory HTTP connections.
func newMemoryContractDaemon(t *testing.T, clientVersion *string,
	answer func(receivedRequest) (int, string, []byte)) *contractDaemon {
	t.Helper()
	return newTestContractDaemon(t, clientVersion, answer, true)
}

func newTestContractDaemon(t *testing.T, clientVersion *string,
	answer func(receivedRequest) (int, string, []byte), memory bool) *contractDaemon {
	t.Helper()
	daemon := &contractDaemon{
		t:             t,
		socket:        filepath.Join(shortDirectory(t), "client.sock"),
		clientVersion: clientVersion,
		answer:        answer,
	}
	var listener net.Listener
	if memory {
		daemon.listener = newPipeListener()
		listener = daemon.listener
	} else {
		var err error
		listener, err = net.Listen("unix", daemon.socket)
		if err != nil {
			t.Fatal(err)
		}
	}
	var serving sync.WaitGroup
	served := make(chan struct{})
	server := &http.Server{
		Handler: daemon, ConnState: func(_ net.Conn, phase http.ConnState) {
			switch phase {
			case http.StateNew:
				serving.Add(1)
			case http.StateClosed:
				serving.Done()
			}
		}}
	go func() {
		defer close(served)
		if serveErr := server.Serve(listener); serveErr != nil &&
			!errors.Is(serveErr, http.ErrServerClosed) {
			t.Error(serveErr)
		}
	}()
	t.Cleanup(func() {
		_ = server.Close()
		<-served
		serving.Wait()
	})
	return daemon
}

// ServeHTTP records a request and answers it.
func (d *contractDaemon) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	body, err := io.ReadAll(request.Body)
	if err != nil {
		d.t.Error(err)
	}
	received := receivedRequest{
		Method: request.Method,
		Path:   request.URL.Path,
		Query:  map[string]string{},
		Body:   body,
	}
	for key, values := range request.URL.Query() {
		received.Query[key] = values[0]
	}
	if request.Header.Get(sdkVersionHeader) != "go/"+SDKVersion {
		d.t.Errorf("%s sent SDK version %q", request.URL.Path, request.Header.Get(sdkVersionHeader))
	}
	if d.clientVersion != nil {
		writer.Header().Set(clientVersionHeader, *d.clientVersion)
	}
	if received.Method == http.MethodGet && received.Path == "/v1/status/get" &&
		reflect.DeepEqual(received.Query, map[string]string{"limit": "1"}) {
		d.mutex.Lock()
		d.probes++
		d.mutex.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write(
			[]byte(
				"{\"session\":\"contract\",\"server\":\"http://example\",\"" +
					"client_version\":\"2.0.0\",\"lease_id\":\"s\",\"watch\":" +
					"\"inotify\",\"databases\":[]}",
			),
		)
		return
	}
	d.mutex.Lock()
	d.received = append(d.received, received)
	for key, header := range d.headers {
		writer.Header().Set(key, header)
	}
	if d.laterVersionSet {
		writer.Header().Del(clientVersionHeader)
		if d.laterVersion != nil {
			writer.Header().Set(clientVersionHeader, *d.laterVersion)
		}
	}
	answerVersion := d.answerVersion
	d.mutex.Unlock()
	status, contentType, answer := d.answer(received)
	if answerVersion != nil {
		version, chosen := answerVersion()
		if chosen {
			writer.Header().Del(clientVersionHeader)
			if version != nil {
				writer.Header().Set(clientVersionHeader, *version)
			}
		}
	}
	writer.Header().Set("Content-Type", contentType)
	writer.WriteHeader(status)
	_, _ = writer.Write(answer)
}

// requests returns what the daemon received besides the connect probe.
func (d *contractDaemon) requests() []receivedRequest {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	return append([]receivedRequest(nil), d.received...)
}

// requestCount counts every request, connect probes included.
func (d *contractDaemon) requestCount() int {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	return len(d.received) + d.probes
}

// connect connects a client and closes it when the test ends.
func (d *contractDaemon) connect(t *testing.T) *Client {
	t.Helper()
	if d.listener != nil {
		return connectPipe(t, d.listener.dial)
	}
	client, err := Connect(t.Context(), &ConnectArgs{SocketPath: d.socket})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// contractRoot is the fixture directory, absolute so tests may change directory.
var contractRoot = func() string {
	directory, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	return filepath.Join(directory, "..", "testdata", "contract")
}()

// contractFixtures decodes every fixture in one fixture directory, with {cwd}
// and "{umask}" replaced.
func contractFixtures[Fixture any](
	t *testing.T,
	fixtureDirectory string,
	cwd string,
) map[string]Fixture {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(contractRoot, fixtureDirectory, "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no %s fixtures: %v", fixtureDirectory, err)
	}
	fixtures := map[string]Fixture{}
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// JSON-escape the directory before substituting it into JSON text.
		quoted, _ := json.Marshal(cwd)
		content = []byte(
			strings.ReplaceAll(string(content), "{cwd}", strings.Trim(string(quoted), `"`)),
		)
		content = []byte(
			strings.ReplaceAll(string(content), `"{umask}"`, strconv.Itoa(fixtureUmask())),
		)
		var fixture Fixture
		if err := json.Unmarshal(content, &fixture); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		fixtures[strings.TrimSuffix(filepath.Base(path), ".json")] = fixture
	}
	return fixtures
}

// fixtureUmask reads this process's umask by setting it and putting it
// back, apart from how the SDK reads it.
func fixtureUmask() int {
	previous := syscall.Umask(0)
	syscall.Umask(previous)
	return previous
}

// skipInGo skips a fixture that says why Go differs.
func skipInGo(t *testing.T, skip map[string]string) {
	t.Helper()
	if reason := skip["go"]; reason != "" {
		t.Skip(reason)
	}
}

// contractDirectory is a working directory for one fixture, its symlinks resolved.
func contractDirectory(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

// fixtureArgs are an operation's language-neutral arguments.
type fixtureArgs map[string]any

func (a fixtureArgs) text(t *testing.T, key string) string {
	t.Helper()
	switch actual := a[key].(type) {
	case nil:
		return ""
	case string:
		return actual
	case map[string]any:
		path, _ := actual["$path"].(string)
		return path
	default:
		t.Fatalf("argument %s is %T", key, actual)
		return ""
	}
}

func (a fixtureArgs) number(key string) int64 {
	number, _ := a[key].(float64)
	return int64(number)
}

// umask is a umask argument, nil when absent; a negative one wraps past
// 0777, as the other SDKs refuse it.
func (a fixtureArgs) umask(key string) *fs.FileMode {
	umaskNumber, ok := a[key].(float64)
	if !ok {
		return nil
	}
	mask := fs.FileMode(int64(umaskNumber))
	return &mask
}

// optionalLimit is a limit argument, nil when absent.
func (a fixtureArgs) optionalLimit(key string) *int {
	number, ok := a[key].(float64)
	if !ok {
		return nil
	}
	return new(int(number))
}

// optionalNumber is a number argument, nil when absent.
func (a fixtureArgs) optionalNumber(key string) *int64 {
	number, ok := a[key].(float64)
	if !ok {
		return nil
	}
	return new(int64(number))
}

// eventPage is the arguments of an events.page fixture; after is set only
// when the fixture has it, so an explicit 0 reaches the SDK.
func (a fixtureArgs) eventPage(t *testing.T) *EventPageArgs {
	t.Helper()
	return &EventPageArgs{
		After:  a.optionalNumber("after"),
		Cursor: a.text(t, "cursor"),
		Wait:   a.duration(t, "wait"),
		Limit:  int(a.number("limit")),
	}
}

// eventTypes is an event type list argument, nil when absent and empty
// but not nil when the fixture gives [].
func (a fixtureArgs) eventTypes(t *testing.T, key string) []EventType {
	t.Helper()
	listed, ok := a[key].([]any)
	if !ok {
		return nil
	}
	types := []EventType{}
	for _, listedType := range listed {
		text, isText := listedType.(string)
		if !isText {
			t.Fatalf("argument %s holds %T", key, listedType)
		}
		types = append(types, EventType(text))
	}
	return types
}

func (a fixtureArgs) flag(key string) bool {
	flag, _ := a[key].(bool)
	return flag
}

func (a fixtureArgs) duration(t *testing.T, key string) time.Duration {
	t.Helper()
	text := a.text(t, key)
	if text == "" {
		return 0
	}
	duration, err := time.ParseDuration(text)
	if err != nil {
		t.Fatal(err)
	}
	return duration
}

func (a fixtureArgs) moment(t *testing.T, key string) time.Time {
	t.Helper()
	text := a.text(t, key)
	if text == "" {
		return time.Time{}
	}
	moment, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatal(err)
	}
	return moment
}

// invokeOperation runs a fixture operation with the Go API.
func invokeOperation(
	t *testing.T,
	ctx context.Context,
	client *Client,
	operation string,
	args fixtureArgs,
) error {
	t.Helper()
	var err error
	switch operation {
	case "session.summary":
		_, err = client.Session.Summary(ctx)
	case "session.status":
		_, err = client.Session.Status(
			ctx,
			&SessionStatusArgs{Cursor: args.text(t, "cursor"), Limit: int(args.number("limit"))},
		)
	case "session.shutdown":
		_, err = client.Session.Shutdown(
			ctx,
			&ShutdownArgs{
				Durability: Durability(args.text(t, "durability")),
				Timeout:    args.duration(t, "timeout"),
			},
		)
	case "databases.page":
		_, err = client.Databases.Page(
			ctx,
			&PageArgs{Cursor: args.text(t, "cursor"), Limit: int(args.number("limit"))},
		)
	case "databases.get":
		_, err = client.Databases.Get(ctx, args.text(t, "name"))
	case "databases.sync":
		_, err = client.Databases.Sync(
			ctx,
			args.text(t, "name"),
			&SyncArgs{
				Durability: Durability(args.text(t, "durability")),
				Timeout:    args.duration(t, "timeout"),
			},
		)
	case "databases.offload":
		_, err = client.Databases.Offload(
			ctx,
			args.text(t, "name"),
			&OffloadArgs{Durability: Durability(args.text(t, "durability"))},
		)
	case "databases.writer":
		_, err = client.Databases.Writer(ctx, args.text(t, "name"))
	case "databases.restore":
		_, err = client.Databases.Restore(
			ctx,
			args.text(t, "name"),
			args.text(t, "path"),
			&RestoreArgs{
				Version: args.number("version"),
				Time:    args.moment(t, "time"),
				Umask:   args.umask("umask"),
			},
		)
	case "databases.revert":
		_, err = client.Databases.Revert(
			ctx,
			args.text(t, "name"),
			&RevertArgs{Version: args.number("version"), Time: args.moment(t, "time")},
		)
	case "databases.acquire":
		_, err = client.Databases.Acquire(ctx, args.text(t, "name"), &AcquireArgs{
			Path:              args.text(t, "path"),
			Maintenance:       args.flag("maintenance"),
			OffloadOnRelease:  args.flag("offload_on_release"),
			OffloadDurability: Durability(args.text(t, "offload_durability")),
			MachineLabel:      args.text(t, "machine_label"),
			Timeout:           args.duration(t, "timeout"),
			LockTimeout:       args.duration(t, "lock_timeout"),
			Umask:             args.umask("umask"),
			DiscardLocal:      args.flag("discard_local"),
			RequireExisting:   args.flag("require_existing"),
		})
	case "databases.release":
		_, err = client.Databases.Release(
			ctx,
			args.text(t, "name"),
			&ReleaseArgs{
				Durability: Durability(args.text(t, "durability")),
				Offload:    args.flag("offload"),
				Timeout:    args.duration(t, "timeout"),
			},
		)
	case "backups.start":
		var exclude []string
		patterns, _ := args["exclude"].([]any)
		for _, pattern := range patterns {
			exclude = append(exclude, pattern.(string))
		}
		_, err = client.Backups.Start(
			ctx,
			args.text(t, "source"),
			&StartBackupArgs{
				Exclude:                exclude,
				Name:                   args.text(t, "name"),
				Prefix:                 args.text(t, "prefix"),
				MaximumLocalDatabases:  args.number("maximum_local_databases"),
				OffloadDurability:      Durability(args.text(t, "offload_durability")),
				OffloadRollbackJournal: args.flag("offload_rollback_journal"),
				Latency:                args.duration(t, "latency"),
				Watch:                  WatchMethod(args.text(t, "watch")),
			},
		)
	case "backups.stop":
		_, err = client.Backups.Stop(ctx, args.text(t, "name"))
	case "backups.list":
		_, err = readAll(client.Backups.List(ctx))
	case "backups.stop_rule":
		_, err = client.Backups.StopRule(ctx, args.text(t, "id"))
	case "replicas.start":
		_, err = client.Replicas.Start(
			ctx,
			args.text(t, "name"),
			args.text(t, "path"),
			&StartReplicaArgs{
				WriteProtection: WriteProtection(args.text(t, "write_protection")),
				Timeout:         args.duration(t, "timeout"),
			},
		)
	case "replicas.start_prefix":
		_, err = client.Replicas.StartPrefix(
			ctx,
			args.text(t, "prefix"),
			args.text(t, "directory"),
			&StartPrefixReplicaArgs{
				WriteProtection: WriteProtection(args.text(t, "write_protection")),
			},
		)
	case "replicas.list":
		_, err = client.Replicas.List(ctx)
	case "replicas.stop":
		err = client.Replicas.Stop(ctx, args.text(t, "name"))
	case "replicas.stop_prefix":
		err = client.Replicas.StopPrefix(ctx, args.text(t, "prefix"), args.text(t, "directory"))
	case "events.page":
		_, err = client.Events.Page(ctx, args.eventPage(t))
	default:
		t.Fatalf("no Go mapping for operation %s", operation)
	}
	return err
}

// readAll returns what an iterator yields, stopping at its first error.
func readAll[T any](sequence iter.Seq2[T, error]) ([]T, error) {
	var yielded []T
	for element, err := range sequence {
		if err != nil {
			return yielded, err
		}
		yielded = append(yielded, element)
	}
	return yielded, nil
}

// sameJSON reports whether two JSON documents decode to equal values.
func sameJSON(t *testing.T, left []byte, right []byte) bool {
	t.Helper()
	var leftValue, rightValue any
	if err := json.Unmarshal(left, &leftValue); err != nil {
		t.Fatalf("decoding %s: %v", left, err)
	}
	if err := json.Unmarshal(right, &rightValue); err != nil {
		t.Fatalf("decoding %s: %v", right, err)
	}
	return reflect.DeepEqual(leftValue, rightValue)
}

// withSpentCleanup reads a release timeout_millis up to a second short of
// the fixture's full cleanup timeout as the fixture's value, since the
// release gets what closing left.
func withSpentCleanup(t *testing.T, body []byte, expected []byte) []byte {
	t.Helper()
	var sent, want map[string]any
	if json.Unmarshal(body, &sent) != nil || json.Unmarshal(expected, &want) != nil {
		return body
	}
	sentMillis, sentOK := sent["timeout_millis"].(float64)
	wantMillis, wantOK := want["timeout_millis"].(float64)
	if !sentOK || !wantOK || wantMillis-sentMillis < 0 || wantMillis-sentMillis > 1000 {
		return body
	}
	sent["timeout_millis"] = wantMillis
	adjusted, err := json.Marshal(sent)
	if err != nil {
		t.Fatal(err)
	}
	return adjusted
}

// checkRequest compares a received request with a fixture's.
func checkRequest(t *testing.T, received receivedRequest, expected contractRequest) {
	t.Helper()
	if received.Method != expected.Method || received.Path != expected.Path {
		t.Fatalf(
			"sent %s %s, want %s %s",
			received.Method,
			received.Path,
			expected.Method,
			expected.Path,
		)
	}
	query := expected.Query
	if query == nil {
		query = map[string]string{}
	}
	if !reflect.DeepEqual(received.Query, query) {
		t.Fatalf("sent query %v, want %v", received.Query, query)
	}
	if expected.Body == nil {
		if len(received.Body) > 0 {
			t.Fatalf("sent body %s, want none", received.Body)
		}
		return
	}
	if !sameJSON(t, received.Body, expected.Body) {
		t.Fatalf("sent body %s, want %s", received.Body, expected.Body)
	}
}

func TestContractRequests(t *testing.T) {
	type requestFixture struct {
		Operation string           `json:"operation"`
		Args      fixtureArgs      `json:"args"`
		Request   *contractRequest `json:"request"`
		Response  jsontext.Value   `json:"response"`
		// Result is what the operation returns, checked where it is given.
		Result *struct {
			NextCursor *string `json:"next_cursor"`
		} `json:"result"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	for name := range contractFixtures[requestFixture](t, "requests", "/") {
		t.Run(name, func(t *testing.T) {
			cwd := contractDirectory(t)
			t.Chdir(cwd)
			fixture := contractFixtures[requestFixture](t, "requests", cwd)[name]
			version := "2.0.0"
			daemon := newContractDaemon(t, &version, func(receivedRequest) (int, string, []byte) {
				return http.StatusOK, "application/json", fixture.Response
			})
			client := daemon.connect(t)
			var nextCursor *string
			var err error
			if fixture.Result != nil {
				if fixture.Operation != "events.page" {
					t.Fatalf("no Go result check for %s", fixture.Operation)
				}
				var page *Page[Event]
				page, err = client.Events.Page(t.Context(), fixture.Args.eventPage(t))
				if page != nil {
					nextCursor = page.NextCursor
				}
			} else {
				err = invokeOperation(t, t.Context(), client, fixture.Operation, fixture.Args)
			}
			sent := daemon.requests()
			// An error with a request is the answer's: the request is sent
			// as given, and the answer fails with the code.
			if fixture.Error != nil && fixture.Request != nil {
				if !IsCode(err, ErrorCode(fixture.Error.Code)) || len(sent) != 1 {
					t.Fatalf(
						"got %v after %d requests, want %s after 1",
						err,
						len(sent),
						fixture.Error.Code,
					)
				}
				checkRequest(t, sent[0], *fixture.Request)
				return
			}
			if fixture.Error != nil {
				// Nothing at all is sent, the connect probe included: the
				// client is not connected yet, so a probe would show here.
				sentAll := daemon.requestCount()
				if !IsCode(err, ErrorCode(fixture.Error.Code)) || sentAll != 0 {
					t.Fatalf(
						"got %v after %d requests, want %s before any",
						err,
						sentAll,
						fixture.Error.Code,
					)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(sent) != 1 {
				t.Fatalf("sent %d requests, want 1", len(sent))
			}
			checkRequest(t, sent[0], *fixture.Request)
			if fixture.Result != nil &&
				valueOrEmpty(nextCursor) != valueOrEmpty(fixture.Result.NextCursor) ||
				fixture.Result != nil && (nextCursor == nil) != (fixture.Result.NextCursor == nil) {
				t.Fatalf("next cursor %v, want %v", nextCursor, fixture.Result.NextCursor)
			}
		})
	}
}

// valueOrEmpty is the string a fixture's nullable string holds, "" for null.
func valueOrEmpty(optional *string) string {
	if optional == nil {
		return ""
	}
	return *optional
}

func TestContractErrors(t *testing.T) {
	type errorFixture struct {
		Response struct {
			Status      int               `json:"status"`
			ContentType string            `json:"content_type"`
			Headers     map[string]string `json:"headers"`
			Body        string            `json:"body"`
		} `json:"response"`
		Expect struct {
			Code       string         `json:"code"`
			Message    string         `json:"message"`
			Status     int            `json:"status"`
			RequestID  *string        `json:"request_id"`
			Field      *string        `json:"field"`
			Attributes map[string]any `json:"attributes"`
			CodeChecks []struct {
				Code    string `json:"code"`
				Matches bool   `json:"matches"`
			} `json:"code_checks"`
		} `json:"expect"`
		Skip map[string]string `json:"skip"`
	}
	for name, fixture := range contractFixtures[errorFixture](t, "errors", "/") {
		t.Run(name, func(t *testing.T) {
			skipInGo(t, fixture.Skip)
			version := "2.0.0"
			daemon := newContractDaemon(t, &version, func(receivedRequest) (int, string, []byte) {
				return fixture.Response.Status, fixture.Response.ContentType, []byte(
					fixture.Response.Body,
				)
			})
			daemon.mutex.Lock()
			daemon.headers = fixture.Response.Headers
			daemon.mutex.Unlock()
			_, err := readAll(daemon.connect(t).Backups.List(t.Context()))
			var answered *Error
			if !errors.As(err, &answered) {
				t.Fatalf("got %v", err)
			}
			if answered.Code != ErrorCode(fixture.Expect.Code) ||
				answered.Message != fixture.Expect.Message ||
				answered.Status != fixture.Expect.Status {
				t.Fatalf(
					"got %q %q %d, want %q %q %d",
					answered.Code,
					answered.Message,
					answered.Status,
					fixture.Expect.Code,
					fixture.Expect.Message,
					fixture.Expect.Status,
				)
			}
			if answered.RequestID != valueOrEmpty(fixture.Expect.RequestID) ||
				answered.Field != valueOrEmpty(fixture.Expect.Field) {
				t.Fatalf(
					"got request_id %q field %q, want %v %v",
					answered.RequestID,
					answered.Field,
					fixture.Expect.RequestID,
					fixture.Expect.Field,
				)
			}
			if !reflect.DeepEqual(answered.attributes, fixture.Expect.Attributes) {
				t.Fatalf("attributes %v, want %v", answered.attributes, fixture.Expect.Attributes)
			}
			// The rule a rule_exists answer carries is typed.
			expectedRule, _ := fixture.Expect.Attributes["rule"].(map[string]any)
			if (expectedRule == nil) != (answered.Rule() == nil) ||
				expectedRule != nil && answered.Rule().ID != expectedRule["id"] {
				t.Fatalf("Rule() = %+v, want %v", answered.Rule(), expectedRule)
			}
			for _, check := range fixture.Expect.CodeChecks {
				wrapped := fmt.Errorf("listing rules: %w", err)
				if IsCode(wrapped, ErrorCode(check.Code)) != check.Matches {
					t.Fatalf("IsCode(%v, %q) = %v, want %v",
						err, check.Code, !check.Matches, check.Matches)
				}
			}
			if answered.LeaseCleanup != nil {
				t.Fatalf("LeaseCleanup = %+v on a daemon answer, want nil", answered.LeaseCleanup)
			}
		})
	}
}

func TestContractVersion(t *testing.T) {
	type versionFixture struct {
		ClientVersion *string `json:"client_version"`
		Accepted      bool    `json:"accepted"`
		Expect        struct {
			Code            string   `json:"code"`
			MessageContains []string `json:"message_contains"`
			MessageExcludes []string `json:"message_excludes"`
		} `json:"expect"`
	}
	for name, fixture := range contractFixtures[versionFixture](t, "version", "/") {
		t.Run(name, func(t *testing.T) {
			summary := func(receivedRequest) (int, string, []byte) {
				return http.StatusOK, "application/json", []byte("{}")
			}
			daemon := newContractDaemon(t, fixture.ClientVersion, summary)
			// Connect asks nothing; the first call checks the version.
			client, err := Connect(t.Context(), &ConnectArgs{SocketPath: daemon.socket})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			_, err = client.Session.Summary(t.Context())
			if fixture.Accepted {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !IsCode(err, ErrorCode(fixture.Expect.Code)) ||
				!strings.Contains(err.Error(), MinimumDaemonVersion) ||
				!strings.Contains(err.Error(), "litebackup drain") {
				t.Fatalf(
					"got %v, want %s naming %s and how to restart",
					err,
					fixture.Expect.Code,
					MinimumDaemonVersion,
				)
			}
			for _, phrase := range fixture.Expect.MessageContains {
				if !strings.Contains(err.Error(), phrase) {
					t.Errorf("%v does not say %q", err, phrase)
				}
			}
			for _, phrase := range fixture.Expect.MessageExcludes {
				if strings.Contains(err.Error(), phrase) {
					t.Errorf("%v says %q", err, phrase)
				}
			}
		})
	}
}

// TestContractVersionEveryResponse checks the daemon version on an answer
// after the connect probe: an older daemon, or one reporting none, fails the
// call before its answer is decoded.
func TestContractVersionEveryResponse(t *testing.T) {
	type laterCase struct {
		Name          string  `json:"name"`
		ClientVersion *string `json:"client_version"`
		Response      struct {
			Status int            `json:"status"`
			Body   jsontext.Value `json:"body"`
		} `json:"response"`
		Expect struct {
			Code            string   `json:"code"`
			Status          int      `json:"status"`
			MessageContains []string `json:"message_contains"`
			MessageExcludes []string `json:"message_excludes"`
		} `json:"expect"`
	}
	type laterFixture struct {
		ConnectVersion string          `json:"connect_version"`
		Operation      string          `json:"operation"`
		Args           fixtureArgs     `json:"args"`
		Request        contractRequest `json:"request"`
		Cases          []laterCase     `json:"cases"`
	}
	for name, fixture := range contractFixtures[laterFixture](t, "version-every-response", "/") {
		for _, laterCase := range fixture.Cases {
			t.Run(name+"/"+laterCase.Name, func(t *testing.T) {
				daemon := newContractDaemon(
					t,
					&fixture.ConnectVersion,
					func(received receivedRequest) (int, string, []byte) {
						if received.Method != fixture.Request.Method ||
							received.Path != fixture.Request.Path ||
							!reflect.DeepEqual(received.Query, fixture.Request.Query) {
							t.Errorf("sent %s %s %v, want %s %s %v", received.Method,
								received.Path, received.Query, fixture.Request.Method,
								fixture.Request.Path, fixture.Request.Query)
						}
						response := laterCase.Response
						return response.Status, "application/json", response.Body
					},
				)
				daemon.laterVersion = laterCase.ClientVersion
				daemon.laterVersionSet = true
				client := daemon.connect(t)
				err := invokeOperation(t, t.Context(), client, fixture.Operation, fixture.Args)
				failure, isError := errors.AsType[*Error](err)
				if !isError || failure.Code != ErrorCode(laterCase.Expect.Code) ||
					failure.Status != laterCase.Expect.Status {
					t.Fatalf("got %v, want %s with status %d", err, laterCase.Expect.Code,
						laterCase.Expect.Status)
				}
				for _, phrase := range laterCase.Expect.MessageContains {
					if !strings.Contains(err.Error(), phrase) {
						t.Errorf("%v does not say %q", err, phrase)
					}
				}
				for _, phrase := range laterCase.Expect.MessageExcludes {
					if strings.Contains(err.Error(), phrase) {
						t.Errorf("%v says %q", err, phrase)
					}
				}
				if len(daemon.requests()) != 1 {
					t.Fatalf("sent %d requests after connecting, want 1", len(daemon.requests()))
				}
			})
		}
	}
}

// exchangeDaemon answers requests from a fixture's exchanges, in order.
func exchangeDaemon(t *testing.T, exchanges []contractExchange) *contractDaemon {
	t.Helper()
	var mutex sync.Mutex
	next := 0
	version := "2.0.0"
	var answered jsontext.Value
	daemon := newContractDaemon(t, &version, func(received receivedRequest) (int, string, []byte) {
		mutex.Lock()
		defer mutex.Unlock()
		answered = nil
		if next >= len(exchanges) {
			t.Errorf("unexpected request %s %s %v", received.Method, received.Path, received.Query)
			return http.StatusInternalServerError, "application/json", []byte(
				`{"code":"unexpected","message":"no more exchanges"}`,
			)
		}
		exchange := exchanges[next]
		next++
		answered = exchange.Response.ClientVersion
		if received.Method != exchange.Request.Method || received.Path != exchange.Request.Path ||
			!reflect.DeepEqual(received.Query, exchange.Request.Query) {
			t.Errorf(
				"request %d: sent %s %s %v, want %s %s %v",
				next,
				received.Method,
				received.Path,
				received.Query,
				exchange.Request.Method,
				exchange.Request.Path,
				exchange.Request.Query,
			)
		}
		return exchange.Response.Status, "application/json", exchange.Response.Body
	})
	daemon.mutex.Lock()
	defer daemon.mutex.Unlock()
	daemon.answerVersion = func() (*string, bool) {
		mutex.Lock()
		defer mutex.Unlock()
		if len(answered) == 0 {
			return nil, false
		}
		var chosen *string
		if err := json.Unmarshal(answered, &chosen); err != nil {
			t.Errorf("client_version %s: %v", answered, err)
		}
		return chosen, true
	}
	return daemon
}

func TestContractPaginationAndEvents(t *testing.T) {
	type pageFixture struct {
		Operation string             `json:"operation"`
		Args      fixtureArgs        `json:"args"`
		ItemKey   string             `json:"item_key"`
		ItemLimit int                `json:"item_limit"`
		Exchanges []contractExchange `json:"exchanges"`
		Skip      map[string]string  `json:"skip"`
		Expect    struct {
			Items []any `json:"items"`
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		} `json:"expect"`
	}
	for _, fixtureDirectory := range []string{"pagination", "events"} {
		for name, fixture := range contractFixtures[pageFixture](t, fixtureDirectory, "/") {
			t.Run(fixtureDirectory+"/"+name, func(t *testing.T) {
				skipInGo(t, fixture.Skip)
				daemon := exchangeDaemon(t, fixture.Exchanges)
				client := daemon.connect(t)
				items := []any{}
				var lastErr error
				appendItem := func(key any, err error) bool {
					if err != nil {
						lastErr = err
						return false
					}
					items = append(items, key)
					return fixture.ItemLimit == 0 || len(items) < fixture.ItemLimit
				}
				ctx := t.Context()
				switch fixture.Operation {
				case "databases.list":
					for database, err := range client.Databases.List(ctx) {
						if !appendItem(database.Name, err) {
							break
						}
					}
				case "databases.versions":
					for version, err := range client.Databases.Versions(
						ctx,
						fixture.Args.text(t, "name"),
						&VersionsArgs{
							Cursor: fixture.Args.text(t, "cursor"),
							Limit:  fixture.Args.optionalLimit("limit"),
						},
					) {
						if !appendItem(versionItem(t, version, fixture.ItemKey), err) {
							break
						}
					}
				case "backups.list":
					for rule, err := range client.Backups.List(ctx) {
						if !appendItem(rule.ID, err) {
							break
						}
					}
				case "replicas.list":
					list, err := client.Replicas.List(ctx)
					if err != nil {
						appendItem(nil, err)
						break
					}
					for _, prefix := range list.Prefixes {
						appendItem(prefix.Prefix, nil)
					}
					for _, replica := range list.Replicas {
						appendItem(replica.Name, nil)
					}
				case "events.watch":
					for event, err := range client.Events.Watch(
						ctx,
						&WatchEventsArgs{
							After: fixture.Args.number("after"),
							Types: fixture.Args.eventTypes(t, "types"),
							Name:  fixture.Args.text(t, "name"),
							Wait:  fixture.Args.duration(t, "wait"),
						},
					) {
						if !appendItem(float64(event.ID), err) {
							break
						}
					}
				default:
					t.Fatalf("no Go mapping for %s", fixture.Operation)
				}
				expected := fixture.Expect.Items
				if expected == nil {
					expected = []any{}
				}
				if !reflect.DeepEqual(items, expected) {
					t.Fatalf("yielded %v, want %v", items, expected)
				}
				if fixture.Expect.Error != nil {
					if !IsCode(lastErr, ErrorCode(fixture.Expect.Error.Code)) {
						t.Fatalf("ended with %v, want %s", lastErr, fixture.Expect.Error.Code)
					}
				} else if lastErr != nil {
					t.Fatal(lastErr)
				}
				if sent := len(daemon.requests()); sent != len(fixture.Exchanges) {
					t.Fatalf("sent %d requests, want %d", sent, len(fixture.Exchanges))
				}
			})
		}
	}
}

// versionItem is the field of a listed version a pagination fixture's
// item_key names, as JSON decodes it.
func versionItem(t *testing.T, version RestorableVersion, itemKey string) any {
	t.Helper()
	switch itemKey {
	case "version":
		return float64(version.Version)
	case "archived":
		if version.Archived.IsZero() {
			return nil
		}
		return version.Archived.UTC().Format(time.RFC3339)
	}
	t.Fatalf("no Go mapping for the version field %s", itemKey)
	return nil
}

// scopeSteps records the steps of a managed scope in order.
type scopeSteps struct {
	mutex sync.Mutex
	steps []string
}

func (s *scopeSteps) add(step string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.steps = append(s.steps, step)
}

func (s *scopeSteps) all() []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]string{}, s.steps...)
}

// stepLoggingAdapter is an Adapter that logs its steps and fails on demand.
type stepLoggingAdapter struct {
	steps     *scopeSteps
	failOpen  error
	failClose error
	openPath  string
}

func (a *stepLoggingAdapter) Open(_ context.Context, path string) (string, error) {
	a.steps.add("open")
	a.openPath = path
	return "connection", a.failOpen
}

func (a *stepLoggingAdapter) Close(context.Context, string) error {
	a.steps.add("close")
	return a.failClose
}

func TestContractLifecycle(t *testing.T) {
	type raisedError struct {
		Source     string         `json:"source"`
		Code       string         `json:"code"`
		Step       string         `json:"step"`
		Cause      string         `json:"cause"`
		Attributes map[string]any `json:"attributes"`
	}
	type lifecycleFixture struct {
		Lease struct {
			Name            string `json:"name"`
			Path            string `json:"path"`
			Durability      string `json:"durability"`
			Offload         bool   `json:"offload"`
			CleanupTimeout  string `json:"cleanup_timeout"`
			RequireExisting bool   `json:"require_existing"`
		} `json:"lease"`
		Fail            []string          `json:"fail"`
		Cancel          string            `json:"cancel"`
		AcquireResponse jsontext.Value    `json:"acquire_response"`
		Skip            map[string]string `json:"skip"`
		Expect          struct {
			Steps       []string       `json:"steps"`
			AcquireBody jsontext.Value `json:"acquire_body"`
			OpenPath    string         `json:"open_path"`
			ReleaseBody jsontext.Value `json:"release_body"`
			Raised      []raisedError  `json:"raised"`
			CloseRaised []raisedError  `json:"close_raised"`
			CreatedFile string         `json:"created_file"`
			MissingFile string         `json:"missing_file"`
		} `json:"expect"`
	}
	for name := range contractFixtures[lifecycleFixture](t, "lifecycle", "/") {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cwd := contractDirectory(t)
				t.Chdir(cwd)
				fixture := contractFixtures[lifecycleFixture](t, "lifecycle", cwd)[name]
				skipInGo(t, fixture.Skip)
				failing := map[string]bool{}
				for _, step := range fixture.Fail {
					failing[step] = true
				}
				steps := &scopeSteps{}
				version := "2.0.0"
				daemon := newMemoryContractDaemon(
					t,
					&version,
					func(received receivedRequest) (int, string, []byte) {
						if !strings.HasPrefix(received.Path, "/v1/databases/") {
							// The pool's watch for lock events: nothing happens.
							time.Sleep(50 * time.Millisecond)
							return http.StatusOK, "application/json", []byte(
								`{"events":[],"next_event_id":0}`,
							)
						}
						step := strings.TrimPrefix(received.Path, "/v1/databases/")
						steps.add(step)
						if step == "sync" {
							var body map[string]any
							if err := json.Unmarshal(received.Body, &body); err != nil ||
								len(body) != 1 || body["name"] == nil {
								t.Errorf(
									"durable lease sync body: %s, want only the name",
									received.Body,
								)
							}
						}
						if failing[step] {
							return http.StatusServiceUnavailable, "application/json", []byte(
								`{"code":"unavailable","message":"` + step + ` failed"}`,
							)
						}
						switch step {
						case "acquire":
							return http.StatusOK, "application/json", fixture.AcquireResponse
						case "sync":
							return http.StatusOK, "application/json", []byte(
								`{"name":"agents/42.sqlite","path":"/x",` +
									`"role":"origin","state":"synced","acquired":true}`,
							)
						}
						return http.StatusOK, "application/json", []byte(
							`{"database":{"name":"agents/42.sqlite","path":"/x",` +
								`"role":"origin","state":"synced"},` +
								`"checkpointed":false,"vacuumed":false}`,
						)
					},
				)
				client := daemon.connect(t)
				openErr := errors.New("open failed")
				closeErr := errors.New("close failed")
				adapter := &stepLoggingAdapter{steps: steps}
				if failing["open"] {
					adapter.failOpen = openErr
				}
				if failing["close"] {
					adapter.failClose = closeErr
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if fixture.Cancel == "before" {
					cancel()
				}
				var workErr error
				cleanupTimeout := time.Duration(0)
				if fixture.Lease.CleanupTimeout != "" {
					cleanupTimeout, _ = time.ParseDuration(fixture.Lease.CleanupTimeout)
				}
				pool, err := NewPool(client, &PoolArgs[string]{
					Adapter:        adapter,
					CleanupTimeout: cleanupTimeout,
				})
				var closeRaisedErr error
				if err == nil {
					err = pool.Lease(ctx, fixture.Lease.Name, &LeaseArgs{
						Path:            fixture.Lease.Path,
						Durability:      Durability(fixture.Lease.Durability),
						Offload:         fixture.Lease.Offload,
						RequireExisting: fixture.Lease.RequireExisting,
					}, func(ctx context.Context, connection string) error {
						steps.add("work")
						switch {
						case fixture.Cancel == "work":
							cancel()
							workErr = ctx.Err()
						case fixture.Cancel == "work-returns":
							cancel()
						case failing["work"]:
							workErr = errors.New("work failed")
						}
						return workErr
					})
					closeRaisedErr = pool.Close(t.Context())
				}
				expectedSteps := fixture.Expect.Steps
				if expectedSteps == nil {
					expectedSteps = []string{}
				}
				if !reflect.DeepEqual(steps.all(), expectedSteps) {
					t.Fatalf("steps %v, want %v", steps.all(), expectedSteps)
				}
				if fixture.Expect.CreatedFile != "" {
					if _, statErr := os.Stat(fixture.Expect.CreatedFile); statErr != nil {
						t.Fatalf(
							"the lease did not create %s: %v",
							fixture.Expect.CreatedFile, statErr,
						)
					}
				}
				if fixture.Expect.MissingFile != "" {
					if _, statErr := os.Stat(fixture.Expect.MissingFile); statErr == nil {
						t.Fatalf("the lease created %s", fixture.Expect.MissingFile)
					}
				}
				if fixture.Expect.OpenPath != "" && adapter.openPath != fixture.Expect.OpenPath {
					t.Fatalf("opened %s, want %s", adapter.openPath, fixture.Expect.OpenPath)
				}
				for _, received := range daemon.requests() {
					var expected jsontext.Value
					switch received.Path {
					case "/v1/databases/acquire":
						expected = fixture.Expect.AcquireBody
					case "/v1/databases/release":
						expected = fixture.Expect.ReleaseBody
					default:
						continue
					}
					if !sameJSON(t, withSpentCleanup(t, received.Body, expected), expected) {
						t.Fatalf("%s sent %s, want %s", received.Path, received.Body, expected)
					}
				}
				requireRaised := func(call string, err error, expectedErrors []raisedError) {
					t.Helper()
					raised := []error{}
					if err != nil {
						raised = append(raised, err)
						var joined interface{ Unwrap() []error }
						if errors.As(err, &joined) {
							raised = joined.Unwrap()
						}
					}
					if len(raised) != len(expectedErrors) {
						t.Fatalf("%s raised %v, want %d errors", call, err, len(expectedErrors))
					}
					for index, expected := range expectedErrors {
						actual := raised[index]
						switch {
						case expected.Source == "work":
							if actual != workErr {
								t.Fatalf(
									"%s error %d is %v, want the work's error %v",
									call,
									index,
									actual,
									workErr,
								)
							}
						case expected.Source == "open":
							if actual != openErr {
								t.Fatalf(
									"%s error %d is %v, want the open error",
									call, index, actual,
								)
							}
						case expected.Code != "":
							var answered *Error
							if !errors.As(actual, &answered) ||
								answered.Code != ErrorCode(expected.Code) {
								t.Fatalf(
									"%s error %d is %v, want %s",
									call,
									index,
									actual,
									expected.Code,
								)
							}
							if expected.Attributes != nil {
								cleanup := answered.LeaseCleanup
								if cleanup == nil {
									t.Fatalf("%s error %d is %v, want a lease cleanup",
										call, index, actual)
								}
								if attributes := cleanupAttributes(cleanup); !reflect.DeepEqual(
									attributes,
									expected.Attributes,
								) {
									t.Fatalf(
										"attributes %v, want %v",
										attributes, expected.Attributes,
									)
								}
							}
							if expected.Step != "" {
								cleanup := answered.LeaseCleanup
								if cleanup == nil || string(cleanup.Step) != expected.Step {
									t.Fatalf(
										"%s error %d is %v, want a %s lease cleanup",
										call,
										index,
										actual,
										expected.Step,
									)
								}
							}
							if expected.Cause == "close" && !errors.Is(actual, closeErr) ||
								expected.Cause == "release" &&
									!IsCode(answered.Err, CodeUnavailable) {
								t.Fatalf(
									"%s error %d's cause is %v, want the %s error",
									call,
									index,
									answered.Err,
									expected.Cause,
								)
							}
						}
					}
				}
				requireRaised("the lease", err, fixture.Expect.Raised)
				requireRaised("closing the pool", closeRaisedErr, fixture.Expect.CloseRaised)
			})
		})
	}
}

// TestContractIntegrations runs each integration fixture through Lifecycle:
// Start, then Shutdown, as main calls them, even after a failed Start.
func TestContractIntegrations(t *testing.T) {
	type integrationFixture struct {
		Settings struct {
			Acquire         []fixtureArgs `json:"acquire"`
			DrainOnShutdown bool          `json:"drain_on_shutdown"`
		} `json:"options"` // vocabulary:allow the shared fixture format's key
		Start    []contractExchange `json:"start"`
		Shutdown []contractExchange `json:"shutdown"`
		Raised   *struct {
			Phase string `json:"phase"`
			Code  string `json:"code"`
		} `json:"raised"`
	}
	for name := range contractFixtures[integrationFixture](t, "integrations", "/") {
		t.Run(name, func(t *testing.T) {
			cwd := contractDirectory(t)
			t.Chdir(cwd)
			fixture := contractFixtures[integrationFixture](t, "integrations", cwd)[name]
			daemon := exchangeDaemon(t, slices.Concat(fixture.Start, fixture.Shutdown))
			client := daemon.connect(t)
			args := &LifecycleArgs{DrainOnShutdown: fixture.Settings.DrainOnShutdown}
			for _, database := range fixture.Settings.Acquire {
				args.Acquire = append(args.Acquire, LifecycleDatabase{
					Name: database.text(t, "name"),
					Path: database.text(t, "path"),
				})
			}
			lifecycle, err := NewLifecycle(client, args)
			if err != nil {
				t.Fatal(err)
			}
			phases := []struct {
				phase     string
				callPhase func(context.Context) error
				exchanges []contractExchange
			}{
				{"start", lifecycle.Start, fixture.Start},
				{"shutdown", lifecycle.Shutdown, fixture.Shutdown},
			}
			sentBefore := 0
			for _, phase := range phases {
				err := phase.callPhase(t.Context())
				sent := daemon.requests()[sentBefore:]
				sentBefore += len(sent)
				if len(sent) != len(phase.exchanges) {
					t.Fatalf(
						"%s sent %d requests, want %d",
						phase.phase, len(sent), len(phase.exchanges),
					)
				}
				for index, exchange := range phase.exchanges {
					checkRequest(t, sent[index], exchange.Request)
				}
				if fixture.Raised == nil || fixture.Raised.Phase != phase.phase {
					if err != nil {
						t.Fatalf("%s raised %v, want nothing", phase.phase, err)
					}
					continue
				}
				var raised *Error
				if !errors.As(err, &raised) || raised.Code != ErrorCode(fixture.Raised.Code) {
					t.Fatalf("%s raised %v, want %s", phase.phase, err, fixture.Raised.Code)
				}
				if phase.phase == "shutdown" &&
					!strings.HasPrefix(raised.Message, "drain incomplete: ") {
					t.Fatalf("the drain's failure says %q", raised.Message)
				}
			}
		})
	}
}

// TestContractCredentials checks that a LITEBACKUP_API_KEY value is told
// apart by type, that a refusal gives the fixture's exact message, and that
// it never repeats the credential, its ID, or its secret.
func TestContractCredentials(t *testing.T) {
	type credentialFixture struct {
		APIKey string          `json:"api_key"`
		Type   *credentialType `json:"type"`
		Expect *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"expect"`
	}
	for name, fixture := range contractFixtures[credentialFixture](t, "credentials", "/") {
		t.Run(name, func(t *testing.T) {
			found, err := checkCredential(fixture.APIKey)
			if fixture.Expect != nil {
				var denied *Error
				if !errors.As(err, &denied) || denied.Code != ErrorCode(fixture.Expect.Code) {
					t.Fatalf("got %v, want %s", err, fixture.Expect.Code)
				}
				if denied.Message != fixture.Expect.Message {
					t.Fatalf("message %q, want %q", denied.Message, fixture.Expect.Message)
				}
				for _, part := range credentialSecretParts(fixture.APIKey) {
					if strings.Contains(err.Error(), part) {
						t.Fatalf("the refusal %q repeats %q from the credential", err, part)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			expected := credentialNone
			if fixture.Type != nil {
				expected = *fixture.Type
			}
			if found != expected {
				t.Fatalf("got %q, want %q", found, expected)
			}
		})
	}
}

// credentialSecretParts returns what a refusal must not repeat: the value
// before @, and its ID and its secret, the third and fourth parts split on _.
func credentialSecretParts(keyAndServer string) []string {
	credential, _, _ := strings.Cut(strings.TrimSpace(keyAndServer), "@")
	parts := []string{credential}
	split := strings.Split(credential, "_")
	if len(split) > 2 {
		parts = append(parts, split[2])
	}
	if len(split) > 3 {
		parts = append(parts, split[3])
	}
	return slices.DeleteFunc(parts, func(part string) bool { return part == "" })
}

// TestContractStatusTimes decodes the databases-get fixture's answer: the
// server time under synced_server.time and the archive time under
// synced_bucket.archived.
func TestContractStatusTimes(t *testing.T) {
	type answerFixture struct {
		Response jsontext.Value `json:"response"`
	}
	fixture := contractFixtures[answerFixture](t, "requests", "/")["databases-get"]
	status := decodeWire(t, fixture.Response, databaseStatusValue)
	serverTime := time.Date(2026, 11, 15, 9, 31, 0, 0, time.UTC)
	archived := time.Date(2026, 11, 15, 9, 30, 0, 0, time.UTC)
	if !status.SyncedServer.Time.Equal(serverTime) ||
		!status.SyncedBucket.Archived.Equal(archived) {
		t.Fatalf("synced_server %+v, synced_bucket %+v", status.SyncedServer, status.SyncedBucket)
	}
}

// TestContractStateTimes decodes each state's timestamp: the databases-offload
// fixture's offloaded database, the databases-sync one's retrying origin, and
// the databases-get-pending one's pending origin.
func TestContractStateTimes(t *testing.T) {
	type answerFixture struct {
		Response jsontext.Value `json:"response"`
	}
	fixtures := contractFixtures[answerFixture](t, "requests", "/")
	fixtureTime := func(minute, second int) time.Time {
		return time.Date(2026, 11, 15, 9, minute, second, 0, time.UTC)
	}
	offloaded := decodeWire(t, fixtures["databases-offload"].Response, databaseStatusValue)
	if !offloaded.Offloaded.Equal(fixtureTime(32, 0)) ||
		!offloaded.Synced.Equal(fixtureTime(31, 0)) ||
		!offloaded.Released.Equal(fixtureTime(31, 30)) {
		t.Fatalf(
			"offloaded %v, synced %v, released %v",
			offloaded.Offloaded,
			offloaded.Synced,
			offloaded.Released,
		)
	}
	retrying := decodeWire(t, fixtures["databases-sync"].Response, databaseStatusValue)
	if retrying.State != StateRetrying || !retrying.Retrying.Equal(fixtureTime(25, 0)) ||
		!retrying.Failed.Equal(fixtureTime(29, 0)) || !retrying.Syncing.Equal(fixtureTime(20, 0)) ||
		(retrying.Error == nil || *retrying.Error != "unavailable: the server did not answer") {
		t.Fatalf("retrying status %+v", retrying)
	}
	pending := decodeWire(t, fixtures["databases-get-pending"].Response, databaseStatusValue)
	if pending.State != StatePending || !pending.Pending.Equal(fixtureTime(33, 0)) ||
		!pending.Syncing.IsZero() {
		t.Fatalf("pending status %+v", pending)
	}
}

// TestContractReleaseOffloaded decodes the release-all fixture's answer, a
// release that offloaded, with when it removed the file, and the
// release-no-offload one, which kept it and has none.
func TestContractReleaseOffloaded(t *testing.T) {
	type answerFixture struct {
		Response jsontext.Value `json:"response"`
	}
	fixtures := contractFixtures[answerFixture](t, "requests", "/")
	offloaded := decodeWire(t, fixtures["release-all"].Response, releaseResultValue)
	if want := time.Date(2026, 11, 15, 9, 32, 0, 0, time.UTC); !offloaded.Offloaded.Equal(want) {
		t.Fatalf("offloaded %v, want %v", offloaded.Offloaded, want)
	}
	noOffload := decodeWire(t, fixtures["release-no-offload"].Response, releaseResultValue)
	if !noOffload.Offloaded.IsZero() {
		t.Fatalf("offloaded %v after a release that kept the file", noOffload.Offloaded)
	}
}

// TestContractShutdownFailed decodes the shutdown-all fixture's answer, a
// database the drain could not drain with its code and message, and the
// shutdown-default one, an empty list.
func TestContractShutdownFailed(t *testing.T) {
	type answerFixture struct {
		Response jsontext.Value `json:"response"`
	}
	fixture := contractFixtures[answerFixture](t, "requests", "/")["shutdown-all"]
	shutdown := decodeWire(t, fixture.Response, shutdownResultValue)
	defaultShutdown := decodeWire(
		t,
		contractFixtures[answerFixture](t, "requests", "/")["shutdown-default"].Response,
		shutdownResultValue,
	)
	failed := []DrainFailure{
		{
			Name:    "orders.sqlite",
			Code:    CodeLockUnavailable,
			Message: "another machine writes the database (worker-3)",
		}}
	if shutdown.ReleasedCount != 2 || !reflect.DeepEqual(shutdown.Failures, failed) {
		t.Fatalf(
			"released %d, failed %+v, want 2 and %+v",
			shutdown.ReleasedCount,
			shutdown.Failures,
			failed,
		)
	}
	if defaultShutdown.Failures == nil || len(defaultShutdown.Failures) != 0 {
		t.Fatalf("failed %#v after a drain that released everything", defaultShutdown.Failures)
	}
}

// TestContractStatusOffloadDurability decodes the acquire-all fixture's answer, an
// acquired database with offload_durability bucket, and the databases-get one, a
// database that is not acquired and has none.
func TestContractStatusOffloadDurability(t *testing.T) {
	type answerFixture struct {
		Response jsontext.Value `json:"response"`
	}
	fixtures := contractFixtures[answerFixture](t, "requests", "/")
	acquired := decodeWire(
		t,
		fixtures["acquire-all"].Response,
		func(wire *protocol.AcquireResult) DatabaseStatus {
			return databaseStatusValue(&wire.Database)
		},
	)
	if acquired.OffloadDurability != DurabilityBucket {
		t.Fatalf(
			"an acquired database's offload_durability %v",
			acquired.OffloadDurability,
		)
	}
	status := decodeWire(t, fixtures["databases-get"].Response, databaseStatusValue)
	if status.OffloadDurability != "" {
		t.Fatalf(
			"a database that is not acquired has offload_durability %v",
			status.OffloadDurability,
		)
	}
}

// missingOverrideFixture is binary/override-missing.json: an explicit binary
// path that names no file.
type missingOverrideFixture struct {
	MissingFile     string   `json:"missing_file"`
	Overrides       []string `json:"overrides"`
	Code            string   `json:"code"`
	MessageContains string   `json:"message_contains"`
	DeniedFile      string   `json:"denied_file"`
	Interpreter     string   `json:"interpreter_script"`
	InterpreterCode string   `json:"interpreter_code"`
	InterpreterText string   `json:"interpreter_message_contains"`
	NotDirectory    string   `json:"not_directory_file"`
}

// TestContractMissingOverride runs binary/override-missing.json: the option
// and LITEBACKUP_PATH naming no file are binary_not_found and name the path,
// even with a litebackup on PATH to fall back to.
func TestContractMissingOverride(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(contractRoot, "binary", "override-missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture missingOverrideFixture
	if err := json.Unmarshal(content, &fixture); err != nil {
		t.Fatal(err)
	}
	onPath := t.TempDir()
	onPathBinary := filepath.Join(onPath, "litebackup")
	if err := os.WriteFile(onPathBinary, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", onPath)
	for _, override := range fixture.Overrides {
		t.Run(override, func(t *testing.T) {
			missing := filepath.Join(t.TempDir(), filepath.FromSlash(fixture.MissingFile))
			binaryPathArgument := ""
			switch override {
			case "option":
				t.Setenv(BinaryPathEnvironment, "")
				binaryPathArgument = missing
			case "environment":
				t.Setenv(BinaryPathEnvironment, missing)
			default:
				t.Fatalf("unknown override %q", override)
			}
			binary, err := resolveBinary(binaryPathArgument)
			var sdkError *Error
			if !errors.As(err, &sdkError) || sdkError.Code != ErrorCode(fixture.Code) ||
				!strings.Contains(sdkError.Message, fixture.MessageContains) ||
				!strings.Contains(sdkError.Message, missing) {
				t.Fatalf("a missing %s override resolved to %q, %v", override, binary, err)
			}
		})
	}
}

// TestContractOverrideThatExists runs the rest of
// binary/override-missing.json: a file behind a directory this user may not
// enter resolves, and a foreground backup of a script whose interpreter is
// missing is launch_failed, not binary_not_found.
func TestContractOverrideThatExists(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(contractRoot, "binary", "override-missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture missingOverrideFixture
	if err := json.Unmarshal(content, &fixture); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		denied := filepath.Join(t.TempDir(), filepath.FromSlash(fixture.DeniedFile))
		if err := os.MkdirAll(filepath.Dir(denied), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(denied, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Dir(denied), 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Dir(denied), 0o755) })
		binary, err := resolveBinary(denied)
		if err != nil || binary != denied {
			t.Fatalf("a file behind a denied directory resolved to %q, %v", binary, err)
		}
	}
	client := foregroundClient(t, "exit 0")
	if err := os.WriteFile(client.binaryPath, []byte(fixture.Interpreter), 0o755); err != nil {
		t.Fatal(err)
	}
	err = client.Backups.Once(t.Context(), "a.db", nil)
	if !IsCode(err, ErrorCode(fixture.InterpreterCode)) ||
		!strings.Contains(err.Error(), fixture.InterpreterText) {
		t.Fatalf("a script whose interpreter is missing: %v", err)
	}
}

// TestContractOverrideUnderFile runs the not_directory_file case of
// binary/override-missing.json: an override under a regular file names no
// file, so a foreground backup is binary_not_found. A start that fails with
// ENOTDIR or ENOENT is binary_not_found only when the file is gone.
func TestContractOverrideUnderFile(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(contractRoot, "binary", "override-missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture missingOverrideFixture
	if err := json.Unmarshal(content, &fixture); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	underFile := filepath.Join(directory, filepath.FromSlash(fixture.NotDirectory))
	plainFile := []byte("a file, not a directory")
	if err := os.WriteFile(filepath.Dir(underFile), plainFile, 0o644); err != nil {
		t.Fatal(err)
	}
	client := foregroundClient(t, "exit 0")
	existing := client.binaryPath
	client.binaryPath = underFile
	err = client.Backups.Once(t.Context(), "a.db", nil)
	if !IsCode(err, ErrorCode(fixture.Code)) {
		t.Fatalf("a foreground backup of an override under a file: %v", err)
	}
	notDirectory := &fs.PathError{Op: "fork/exec", Path: underFile, Err: syscall.ENOTDIR}
	if !binaryMissing(underFile, notDirectory) {
		t.Fatal("ENOTDIR for a path under a file is not a missing binary")
	}
	if binaryMissing(existing, notDirectory) {
		t.Fatal("ENOTDIR for a file that exists is a missing binary")
	}
}

// decodeWire decodes a daemon answer into its wire type and converts it, as
// a call does.
func decodeWire[Wire any, Result any](
	t *testing.T,
	body []byte,
	convert func(*Wire) Result,
) Result {
	t.Helper()
	var wire Wire
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("decoding %s: %v", body, err)
	}
	return convert(&wire)
}

// cleanupAttributes are a LeaseCleanup's typed fields under the wire names
// the lifecycle fixtures give them.
func cleanupAttributes(cleanup *LeaseCleanup) map[string]any {
	attributes := map[string]any{
		"step": string(cleanup.Step),
		"name": cleanup.Name,
		"path": cleanup.Path,
	}
	switch cleanup.Step {
	case LeaseCleanupStepClose:
		attributes["acquired"] = cleanup.Acquired
	case LeaseCleanupStepRelease:
		attributes["durability"] = string(cleanup.Durability)
	}
	return attributes
}
