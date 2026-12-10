package litebackup

import (
	"context"
	"net/http"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
)

// Session holds the session and its daemon: Client.Session.
type Session struct {
	client *Client
}

// Name is the session this client talks to.
func (s *Session) Name() string {
	s.client.mutex.Lock()
	defer s.client.mutex.Unlock()
	return s.client.session
}

// SessionStatusArgs selects the page of databases Status returns. Nil reads
// the first page of 100.
type SessionStatusArgs struct {
	// Cursor reads the page after the one that returned it as NextCursor;
	// "" reads the first page.
	Cursor string
	// Limit returns at most this many databases, up to 1000; 100 when 0.
	Limit int
}

// Status returns the session, its server, and one page of the databases on
// this machine; NextCursor continues it.
func (s *Session) Status(ctx context.Context, args *SessionStatusArgs) (*Status, error) {
	if args == nil {
		args = &SessionStatusArgs{}
	}
	query, err := cursorQuery(args.Cursor, args.Limit)
	if err != nil {
		return nil, err
	}
	var answer protocol.Status
	if err := s.client.call(ctx, &callArgs{
		method: http.MethodGet,
		path:   "/v1/status/get?" + query,
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	status := statusValue(&answer)
	return &status, nil
}

// Summary returns counts of all tracked databases by state.
func (s *Session) Summary(ctx context.Context) (*StatusSummary, error) {
	var answer protocol.StatusSummary
	if err := s.client.call(ctx, &callArgs{
		method: http.MethodGet,
		path:   "/v1/status/get-summary",
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	summary := statusSummaryValue(&answer)
	return &summary, nil
}

// ShutdownArgs configures a shutdown.
type ShutdownArgs struct {
	// Durability is how far every final sync must reach: DurabilityNone,
	// DurabilityServer, or DurabilityBucket; the daemon's default when empty.
	Durability Durability
	// Timeout bounds the shutdown.
	Timeout time.Duration
}

// Shutdown syncs every database a final time, releases every write lock,
// ends the session, and stops the daemon. A backup another machine writes
// holds no lock and stays waiting. Each database it could not sync or
// release is in Failures, with its code, and keeps any write lock it holds;
// the session and the daemon then stay. An empty Failures is the only
// complete shutdown. Client.Close never does this.
func (s *Session) Shutdown(ctx context.Context, args *ShutdownArgs) (*ShutdownResult, error) {
	if args == nil {
		args = &ShutdownArgs{}
	}
	switch args.Durability {
	case "", DurabilityNone, DurabilityServer, DurabilityBucket:
	default:
		return nil, invalidArgument("shutdown durability must be none, server, or bucket")
	}
	timeout, err := millis(args.Timeout, "the shutdown timeout")
	if err != nil {
		return nil, err
	}
	body := protocol.ShutdownRequest{
		Durability:    protocol.ShutdownRequestDurability(args.Durability),
		TimeoutMillis: timeout,
	}
	var answer protocol.ShutdownResult
	if err := s.client.call(ctx, &callArgs{
		method:        http.MethodPost,
		path:          "/v1/sessions/shutdown",
		body:          body,
		answer:        &answer,
		serverTimeout: args.Timeout,
	}); err != nil {
		return nil, err
	}
	shutdown := shutdownResultValue(&answer)
	return &shutdown, nil
}
