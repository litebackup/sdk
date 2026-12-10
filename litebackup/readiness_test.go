package litebackup

import (
	"crypto/rand"
	"encoding/json/jsontext"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// readinessFixture is one file of testdata/contract/readiness.
type readinessFixture struct {
	Operation string            `json:"operation"`
	Role      string            `json:"role"`
	Client    string            `json:"client"`
	Skip      map[string]string `json:"skip"`
	Args      fixtureArgs       `json:"args"`
	Request   *contractRequest  `json:"request"`
	Response  *struct {
		Status int            `json:"status"`
		Body   jsontext.Value `json:"body"`
		Delay  string         `json:"delay"`
	} `json:"response"`
	Expect struct {
		Ready                 bool           `json:"ready"`
		Reason                *string        `json:"reason"`
		ReasonUnknown         bool           `json:"reason_unknown"`
		Error                 bool           `json:"error"`
		ErrorCode             string         `json:"error_code"`
		LeaseRemaining        jsontext.Value `json:"lease_remaining"`
		LeaseRemainingMaximum string         `json:"lease_remaining_maximum"`
		LeaseRemainingMinimum string         `json:"lease_remaining_minimum"`
		Raises                *struct {
			Code string `json:"code"`
		} `json:"raises"`
	} `json:"expect"`
}

// TestContractReadiness runs testdata/contract/readiness: what a
// WriterReady call sends, and the readiness or the error it gives for the
// daemon's answer, delays included, in a bubble whose clock the delays move.
func TestContractReadiness(t *testing.T) {
	for name, fixture := range contractFixtures[readinessFixture](t, "readiness", "/") {
		t.Run(name, func(t *testing.T) {
			skipInGo(t, fixture.Skip)
			if fixture.Client == "no_daemon" {
				checkReadinessWithoutDaemon(t, &fixture)
				return
			}
			synctest.Test(t, func(t *testing.T) {
				version := "2.0.0"
				daemon := newMemoryContractDaemon(
					t,
					&version,
					func(receivedRequest) (int, string, []byte) {
						if fixture.Response == nil {
							t.Error("the call sent a request, want none")
							return http.StatusInternalServerError, "text/plain", nil
						}
						if fixture.Response.Delay != "" {
							delay, err := time.ParseDuration(fixture.Response.Delay)
							if err != nil {
								t.Error(err)
							}
							time.Sleep(delay)
						}
						return fixture.Response.Status, "application/json", fixture.Response.Body
					},
				)
				client := daemon.connect(t)
				sentBeforeClose := daemon.requestCount()
				if fixture.Client == "closed" {
					if err := client.Close(); err != nil {
						t.Fatal(err)
					}
				}
				readyArgs := &WriterReadyArgs{
					MinimumLease: fixture.Args.duration(t, "minimum_lease"),
					Timeout:      fixture.Args.duration(t, "timeout"),
				}
				var readiness *WriterReadiness
				var err error
				switch fixture.Operation {
				case "databases.writer_ready":
					readiness, err = client.Databases.WriterReady(
						t.Context(),
						fixture.Args.text(t, "name"),
						readyArgs,
					)
				case "failover.writer_ready":
					handle := &Failover{
						client: client,
						name:   "main.sqlite",
						role:   Role(fixture.Role),
					}
					readiness, err = handle.WriterReady(t.Context(), readyArgs)
				default:
					t.Fatalf("no Go mapping for %s", fixture.Operation)
				}
				// A closed client sends nothing at all, connect probes included; the
				// pause lets a request the socket took reach the count.
				if fixture.Client == "closed" {
					time.Sleep(100 * time.Millisecond)
					if daemon.requestCount() != sentBeforeClose {
						t.Fatal("a closed client sent a request")
					}
				}
				sent := daemon.requests()
				if fixture.Request == nil && len(sent) != 0 ||
					fixture.Request != nil && len(sent) != 1 {
					t.Fatalf("sent %d requests, want the fixture's", len(sent))
				}
				if fixture.Request != nil {
					checkRequest(t, sent[0], *fixture.Request)
				}
				if fixture.Expect.Raises != nil {
					if !IsCode(err, ErrorCode(fixture.Expect.Raises.Code)) || readiness != nil {
						t.Fatalf(
							"WriterReady = %+v, %v, want %s",
							readiness, err, fixture.Expect.Raises.Code,
						)
					}
					return
				}
				if err != nil {
					t.Fatalf("WriterReady error = %v, want nil", err)
				}
				checkReadiness(t, readiness, &fixture)
			})
		})
	}
}

// checkReadinessWithoutDaemon checks a no_daemon fixture: a client that could
// launch litebackup asks with no daemon running, and must launch nothing.
func checkReadinessWithoutDaemon(t *testing.T, fixture *readinessFixture) {
	binary, calls := credentialStandIn(t)
	// A temporary HOME and a session of its own keep a daemon installed on
	// this machine out of reach.
	t.Setenv("HOME", t.TempDir())
	session := "readiness-" + strings.ToLower(rand.Text())
	client, err := Connect(t.Context(), &ConnectArgs{Session: session, BinaryPath: binary})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if fixture.Operation != "databases.writer_ready" {
		t.Fatalf("no Go mapping for a no_daemon %s", fixture.Operation)
	}
	readiness, err := client.Databases.WriterReady(
		t.Context(),
		fixture.Args.text(t, "name"),
		&WriterReadyArgs{
			MinimumLease: fixture.Args.duration(t, "minimum_lease"),
			Timeout:      fixture.Args.duration(t, "timeout"),
		},
	)
	if err != nil {
		t.Fatalf("WriterReady error = %v, want nil", err)
	}
	if ran := standInCalls(t, calls); len(ran) != 0 {
		t.Fatalf("WriterReady ran litebackup %q, want nothing", ran)
	}
	checkReadiness(t, readiness, fixture)
}

// checkReadiness compares a readiness with a fixture's expect.
func checkReadiness(t *testing.T, readiness *WriterReadiness, fixture *readinessFixture) {
	t.Helper()
	expect := fixture.Expect
	expectedReason := ReadinessReason("")
	if expect.Reason != nil {
		expectedReason = ReadinessReason(*expect.Reason)
	}
	if readiness.Ready != expect.Ready || readiness.Reason != expectedReason {
		t.Fatalf(
			"readiness %v %q, want %v %q",
			readiness.Ready, readiness.Reason, expect.Ready, expectedReason,
		)
	}
	// Every fixture asks about main.sqlite, answered by the daemon or not.
	if readiness.Name != "main.sqlite" {
		t.Fatalf("readiness name %q, want main.sqlite", readiness.Name)
	}
	if expect.ReasonUnknown {
		switch readiness.Reason {
		case ReasonNotOrigin, ReasonLapsed, ReasonNotWriter, ReasonDraining, ReasonNotSynced,
			ReasonLeaseShort, ReasonUnknownRole, ReasonUnavailable:
			t.Fatalf("reason %q is a known one, want the unknown string kept", readiness.Reason)
		}
	}
	if (readiness.Err != nil) != expect.Error {
		t.Fatalf("readiness error %v, want one attached: %v", readiness.Err, expect.Error)
	}
	if expect.ErrorCode != "" && !IsCode(readiness.Err, ErrorCode(expect.ErrorCode)) {
		t.Fatalf("readiness error %v, want %s", readiness.Err, expect.ErrorCode)
	}
	if string(expect.LeaseRemaining) == "null" && readiness.LeaseRemaining != 0 {
		t.Fatalf("lease remaining %s, want none", readiness.LeaseRemaining)
	}
	if expect.LeaseRemainingMaximum != "" {
		maximum, err := time.ParseDuration(expect.LeaseRemainingMaximum)
		if err != nil {
			t.Fatal(err)
		}
		if readiness.LeaseRemaining > maximum {
			t.Fatalf("lease remaining %s, want no more than %s", readiness.LeaseRemaining, maximum)
		}
	}
	if expect.LeaseRemainingMinimum != "" {
		minimum, err := time.ParseDuration(expect.LeaseRemainingMinimum)
		if err != nil {
			t.Fatal(err)
		}
		if readiness.LeaseRemaining < minimum {
			t.Fatalf("lease remaining %s, want no less than %s", readiness.LeaseRemaining, minimum)
		}
	}
}

// TestHealthHandler answers 200 for a ready origin and 503 with the reason
// otherwise, without asking the daemon for a replica.
func TestHealthHandler(t *testing.T) {
	answers := map[string]string{
		"ready": `{"name":"main.sqlite","ready":true,"reason":null,` +
			`"lease_remaining_millis":20000}`,
		"not_synced": `{"name":"main.sqlite","ready":false,"reason":"not_synced",` +
			`"lease_remaining_millis":20000}`,
	}
	for _, test := range []struct {
		name   string
		role   Role
		answer string
		status int
		body   string
	}{
		{"a synced origin holding its lease is ready", RoleOrigin, "ready", 200, "ready\n"},
		{"an unsynced origin is not ready", RoleOrigin, "not_synced", 503, "not_synced\n"},
		{"a replica is not the origin", RoleReplica, "", 503, "not_origin\n"},
		{"an unknown role is not ready", RoleUnknown, "", 503, "unknown_role\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			version := "2.0.0"
			answer := func(receivedRequest) (int, string, []byte) {
				return http.StatusOK, "application/json", []byte(answers[test.answer])
			}
			daemon := newMemoryContractDaemon(t, &version, answer)
			client := daemon.connect(t)
			handle := &Failover{client: client, name: "main.sqlite", role: test.role}
			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(
				t.Context(),
				http.MethodGet,
				"/health/origin",
				nil,
			)
			handle.HealthHandler(nil).ServeHTTP(recorder, request)
			body, _ := io.ReadAll(recorder.Result().Body)
			if recorder.Code != test.status || string(body) != test.body {
				t.Fatalf("HealthHandler = %d %q, want %d %q",
					recorder.Code, body, test.status, test.body)
			}
			if test.answer == "" && len(daemon.requests()) != 0 {
				t.Fatalf("HealthHandler sent %d requests, want none", len(daemon.requests()))
			}
		})
	}
}

// TestHealthHandlerUnavailableDaemon answers 503 unavailable for a daemon
// that does not answer, and 500 for a negative minimum lease.
func TestHealthHandlerUnavailableDaemon(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		version := "2.0.0"
		daemon := newMemoryContractDaemon(t, &version, func(receivedRequest) (int, string, []byte) {
			time.Sleep(time.Second)
			return http.StatusOK, "application/json", []byte(`{"name":"main.sqlite","ready":true}`)
		})
		handle := &Failover{client: daemon.connect(t), name: "main.sqlite", role: RoleOrigin}
		for _, test := range []struct {
			args   *HealthHandlerArgs
			status int
			body   string
		}{
			{nil, 503, "unavailable\n"},
			{&HealthHandlerArgs{MinimumLease: -time.Second}, 500, "invalid_argument\n"},
		} {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			handle.HealthHandler(test.args).ServeHTTP(recorder, request)
			if recorder.Code != test.status || recorder.Body.String() != test.body {
				t.Fatalf("HealthHandler(%+v) = %d %q, want %d %q",
					test.args, recorder.Code, recorder.Body.String(), test.status, test.body)
			}
		}
	})
}
