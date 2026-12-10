package litebackup

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestIntegrationWriterReadiness asks a real daemon whether a failover's
// machine may take a write: a synced origin holding its lease is ready and its
// health handler answers 200; a lease shorter than the minimum, a replica, a
// role lost with the daemon, and an unreachable daemon answer not ready and
// 503 with the reason.
func TestIntegrationWriterReadiness(t *testing.T) {
	server := startDevelopmentServer(t)
	ctx := t.Context()
	origin := server.connect("ready-origin")
	replica := server.connect("ready-replica")
	const name = "ready.db"
	originPath := server.path("ready-origin", "ready.db")
	addItems(t, originPath, 3)
	originFailover, err := origin.Failovers.Start(ctx, originPath, &FailoverArgs{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	if !originFailover.IsOrigin() {
		t.Fatalf("the first machine is %s, want origin", originFailover.Role())
	}
	if _, err := origin.Databases.Sync(ctx, name, nil); err != nil {
		t.Fatal(err)
	}
	replicaFailover, err := replica.Failovers.Start(
		ctx,
		server.path("ready-replica", "ready.db"),
		&FailoverArgs{Name: name},
	)
	if err != nil {
		t.Fatal(err)
	}
	if replicaFailover.Role() != RoleReplica {
		t.Fatalf("the second machine is %s, want replica", replicaFailover.Role())
	}

	// The test server's lease is shorter than the default minimum of 5s, so
	// a minimum under it lets a synced origin be ready.
	ready := &WriterReadyArgs{MinimumLease: integrationLease / 6, Timeout: 2 * time.Second}
	health := &HealthHandlerArgs{MinimumLease: ready.MinimumLease, Timeout: ready.Timeout}
	eventually(t, 30*time.Second, func() error {
		readiness, err := originFailover.WriterReady(ctx, ready)
		if err != nil {
			return err
		}
		if !readiness.Ready || readiness.Reason != "" || readiness.Err != nil {
			return fmt.Errorf("the synced origin answered %+v, want ready", readiness)
		}
		if readiness.LeaseRemaining <= ready.MinimumLease ||
			readiness.LeaseRemaining > integrationLease {
			return fmt.Errorf("lease remaining %s, want over %s", readiness.LeaseRemaining,
				ready.MinimumLease)
		}
		return checkHealth(originFailover.HealthHandler(health), http.StatusOK, "ready")
	})

	// With the default minimum the 3s lease is too short to take a write.
	readiness, err := originFailover.WriterReady(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if readiness.Ready || readiness.Reason != ReasonLeaseShort {
		t.Fatalf("the default minimum answered %+v, want lease_short", readiness)
	}
	err = checkHealth(
		originFailover.HealthHandler(nil),
		http.StatusServiceUnavailable,
		string(ReasonLeaseShort),
	)
	if err != nil {
		t.Fatal(err)
	}

	// A replica is never ready, from the handle and from the daemon.
	readiness, err = replicaFailover.WriterReady(ctx, ready)
	if err != nil {
		t.Fatal(err)
	}
	if readiness.Ready || readiness.Reason != ReasonNotOrigin {
		t.Fatalf("the replica answered %+v, want not_origin", readiness)
	}
	err = checkHealth(
		replicaFailover.HealthHandler(health),
		http.StatusServiceUnavailable,
		string(ReasonNotOrigin),
	)
	if err != nil {
		t.Fatal(err)
	}
	readiness, err = replica.Databases.WriterReady(ctx, name, ready)
	if err != nil {
		t.Fatal(err)
	}
	if readiness.Ready || readiness.Reason == "" || readiness.Err != nil {
		t.Fatalf("the replica's daemon answered %+v, want a reason", readiness)
	}

	// The origin's daemon dies: the handle's role is unknown, and a request
	// to the gone daemon answers unavailable with the error.
	server.kill("ready-origin")
	eventually(t, 5*time.Second, func() error {
		return checkHealth(
			originFailover.HealthHandler(health),
			http.StatusServiceUnavailable,
			string(ReasonUnknownRole),
		)
	})
	readiness, err = origin.Databases.WriterReady(ctx, name, ready)
	if err != nil {
		t.Fatal(err)
	}
	if readiness.Ready || readiness.Reason != ReasonUnavailable || readiness.Err == nil {
		t.Fatalf("a gone daemon answered %+v, want unavailable with its error", readiness)
	}
}

// checkHealth serves one GET through handler and checks its status and the
// first line of its body.
func checkHealth(handler http.Handler, status int, body string) error {
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health/origin", nil))
	answered := strings.TrimSpace(recorder.Body.String())
	if recorder.Code != status || answered != body {
		return fmt.Errorf(
			"health answered %d %q, want %d %q",
			recorder.Code, answered, status, body,
		)
	}
	return nil
}
