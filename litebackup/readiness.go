package litebackup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
)

const (
	// defaultMinimumLease is the least lease a ready answer leaves, the daemon's
	// default, so it is not sent.
	defaultMinimumLease = 5 * time.Second
	// defaultReadinessTimeout bounds a WriterReady call when its Timeout is 0.
	defaultReadinessTimeout = 500 * time.Millisecond
)

// WriterReadyArgs configures a writer readiness check. Nil uses the defaults.
type WriterReadyArgs struct {
	// MinimumLease is the least lease that must be left, after the daemon's
	// checks and this call's round trip, for the answer to be ready; 5s
	// when 0. Negative is invalid_argument.
	MinimumLease time.Duration
	// Timeout bounds the whole call, connecting included; 500ms when 0.
	// Negative is invalid_argument. A daemon that does not answer within it
	// is not ready, with ReasonUnavailable.
	Timeout time.Duration
}

// readinessSettings are WriterReadyArgs checked, with defaults applied.
type readinessSettings struct {
	minimumLease time.Duration
	timeout      time.Duration
}

// readinessSettingsFrom checks args and applies the defaults.
func readinessSettingsFrom(args *WriterReadyArgs) (readinessSettings, error) {
	settings := readinessSettings{
		minimumLease: defaultMinimumLease,
		timeout:      defaultReadinessTimeout,
	}
	if args == nil {
		return settings, nil
	}
	if args.MinimumLease < 0 {
		return settings, invalidArgument("the minimum lease must not be negative")
	}
	if args.Timeout < 0 {
		return settings, invalidArgument("the writer readiness timeout must not be negative")
	}
	if args.MinimumLease > 0 {
		settings.minimumLease = args.MinimumLease
	}
	if args.Timeout > 0 {
		settings.timeout = args.Timeout
	}
	return settings, nil
}

// WriterReady answers whether this machine may take a write to a database
// now: the daemon's decision, with this call's round trip taken off the
// lease. It never starts the daemon, and Timeout bounds the whole call,
// connecting included. It returns an error only for invalid_argument (a
// negative MinimumLease or Timeout, or the daemon's 400), not_found (a name
// this machine does not track), and closed (the client was closed). Every
// other failure, such as a daemon that is not running, does not answer
// within Timeout, or answers with another error, and a cancelled ctx, gives
// Ready false with ReasonUnavailable and Err set.
func (d *Databases) WriterReady(
	ctx context.Context,
	name string,
	args *WriterReadyArgs,
) (*WriterReadiness, error) {
	settings, err := readinessSettingsFrom(args)
	if err != nil {
		return nil, err
	}
	return d.client.writerReady(ctx, name, settings)
}

// writerReady asks the daemon and takes the round trip off its lease.
func (c *Client) writerReady(
	ctx context.Context,
	name string,
	settings readinessSettings,
) (*WriterReadiness, error) {
	query := url.Values{"name": {name}}
	if settings.minimumLease != defaultMinimumLease {
		minimumLeaseMillis := settings.minimumLease.Milliseconds()
		query.Set("minimum_lease_millis", strconv.FormatInt(minimumLeaseMillis, 10))
	}
	readyContext, cancel := context.WithTimeout(ctx, settings.timeout)
	defer cancel()
	started := c.now()
	var answer protocol.WriterReadiness
	err := c.callWithoutLaunch(readyContext, &callArgs{
		method: http.MethodGet,
		path:   "/v1/databases/check-writer-readiness?" + query.Encode(),
		answer: &answer,
	})
	roundTrip := c.now().Sub(started)
	if err != nil {
		var failed *Error
		deadlinePassed := ctx.Err() == nil && readyContext.Err() != nil
		if deadlinePassed && errors.As(err, &failed) && failed.Status == 0 &&
			failed.Code == CodeCancelled {
			err = &Error{
				Code: CodeTimeout,
				Message: "the daemon did not answer within " + settings.timeout.String() +
					", so this machine is not ready to write",
				Err: context.DeadlineExceeded,
			}
		}
		if readinessRaises(err) {
			return nil, err
		}
		return &WriterReadiness{
			Name:   name,
			Ready:  false,
			Reason: ReasonUnavailable,
			Err:    err,
		}, nil
	}
	readiness := writerReadinessValue(&answer)
	if answer.LeaseRemainingMillis == nil {
		if readiness.Ready {
			readiness.Ready = false
			readiness.Reason = ReasonLeaseShort
		}
		return &readiness, nil
	}
	readiness.LeaseRemaining -= roundTrip
	if readiness.Ready && readiness.LeaseRemaining <= settings.minimumLease {
		readiness.Ready = false
		readiness.Reason = ReasonLeaseShort
	}
	return &readiness, nil
}

// readinessRaises reports a failure a writer readiness check returns as an
// error: a bad argument, a name this machine does not track, or a closed
// client. It answers every other failure as not ready.
func readinessRaises(err error) bool {
	for _, code := range []ErrorCode{CodeInvalidArgument, CodeNotFound, CodeClosed} {
		if IsCode(err, code) {
			return true
		}
	}
	return false
}

// WriterReady answers whether this machine may take a write to the
// failover's database now. It checks args first, then the role this handle
// heard, without a request: RoleReplica is ReasonNotOrigin, and RoleUnknown
// or a role this SDK does not recognize is ReasonUnknownRole. For
// RoleOrigin it asks the daemon, as Databases.WriterReady does.
func (f *Failover) WriterReady(
	ctx context.Context,
	args *WriterReadyArgs,
) (*WriterReadiness, error) {
	settings, err := readinessSettingsFrom(args)
	if err != nil {
		return nil, err
	}
	if f.client.isClosed() {
		return nil, closedError()
	}
	switch f.Role() {
	case RoleOrigin:
		return f.client.writerReady(ctx, f.name, settings)
	case RoleReplica:
		return &WriterReadiness{Name: f.name, Ready: false, Reason: ReasonNotOrigin}, nil
	default:
		return &WriterReadiness{Name: f.name, Ready: false, Reason: ReasonUnknownRole}, nil
	}
}

// HealthHandlerArgs configures a health check. Nil uses the defaults.
type HealthHandlerArgs struct {
	// MinimumLease is WriterReadyArgs.MinimumLease; 5s when 0.
	MinimumLease time.Duration
	// Timeout is WriterReadyArgs.Timeout; 500ms when 0.
	Timeout time.Duration
}

// HealthHandler returns an HTTP health check of this machine as the
// failover's writer, for a load balancer that sends writes only to the
// origin. Each request asks WriterReady under the request's context and
// answers 200 with "ready" when this machine may take a write, and 503 with
// the reason, such as "not_origin", as plain text otherwise. A failed check
// answers 503 with its error code, or 500 for invalid_argument, an args
// mistake no retry fixes.
func (f *Failover) HealthHandler(args *HealthHandlerArgs) http.Handler {
	readyArgs := &WriterReadyArgs{}
	if args != nil {
		readyArgs.MinimumLease, readyArgs.Timeout = args.MinimumLease, args.Timeout
	}
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
		writer.Header().Set("Cache-Control", "no-store")
		readiness, err := f.WriterReady(request.Context(), readyArgs)
		switch {
		case IsCode(err, CodeInvalidArgument):
			writer.WriteHeader(http.StatusInternalServerError)
			fmt.Fprintln(writer, CodeInvalidArgument)
		case err != nil:
			writer.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprintln(writer, errorCode(err))
		case readiness.Ready:
			writer.WriteHeader(http.StatusOK)
			fmt.Fprintln(writer, "ready")
		default:
			writer.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprintln(writer, readiness.Reason)
		}
	})
}

// errorCode is the code of an *Error, or internal for another error.
func errorCode(err error) ErrorCode {
	var answered *Error
	if errors.As(err, &answered) && answered != nil {
		return answered.Code
	}
	return CodeInternal
}
