// Package litebackup backs up, replicates, and restores SQLite databases with
// Litebackup from a Go program. It talks to the litebackup daemon of a session
// over its unix socket, as the litebackup command does, and starts the
// daemon when it is not running, with the credential in LITEBACKUP_API_KEY.
//
// A Client holds the calls in groups: Backups, Databases, Failovers,
// Replicas, Events, and Session. Default returns the process's shared client:
//
//	client, err := litebackup.Default(ctx)
//	if err != nil {
//		return err
//	}
//	rule, err := client.Backups.Start(ctx, "/var/lib/app/main.db", nil)
//
// NewPool runs code against databases it opens, acquires, and releases, and
// NewLifecycle acquires an app's databases at startup and drains them at
// shutdown.
package litebackup

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
	"github.com/litebackup/sdk/v2/litebackup/internal/session"
)

// SDKVersion is the version sent with every call. Daemons refuse SDKs older
// than their minimum with sdk_unsupported.
const SDKVersion = "2.1.0-beta.1"

// MinimumDaemonVersion is the oldest daemon this SDK talks to. Connect
// refuses an older one with daemon_unsupported.
const MinimumDaemonVersion = "2.0.0"

const (
	sdkVersionHeader    = "Litebackup-SDK-Version"
	clientVersionHeader = "Litebackup-Client-Version"
	requestIDHeader     = "Litebackup-Request-ID"
	// responseLimit bounds one decoded response.
	responseLimit = 64 << 20
	// deadlineGrace is added to a call's server-side timeout for its
	// client-side deadline, so the daemon's own timeout answer arrives first.
	deadlineGrace = 30 * time.Second
)

// ConnectArgs selects the session a Client talks to.
type ConnectArgs struct {
	// APIKey is the credential the daemon uses when it starts: an API key,
	// or a join token it exchanges once for a key of this machine, then @
	// and the server's address. It overrides LITEBACKUP_API_KEY. The daemon
	// keeps the key it saved unless this holds a different credential, which
	// the launch refuses with CodeDrainRequired while the client holds write
	// locks; a daemon already running keeps its key until it restarts.
	// Foreground backups use it too.
	APIKey string
	// Session names the session; LITEBACKUP_SESSION, then "default", when empty.
	Session string
	// SocketPath connects to this socket and never starts a daemon.
	SocketPath string
	// BinaryPath is the litebackup binary that starts the daemon. When it
	// is empty, LITEBACKUP_PATH names it, then litebackup on PATH, then
	// ~/.local/bin/litebackup.
	BinaryPath string
}

// Client talks to the daemon of one session. Its fields are the groups of
// calls; a Client is safe for concurrent use.
type Client struct {
	// Backups holds continuous backup rules and one-shot backup jobs.
	Backups *Backups
	// Databases holds the databases on this machine and on the server.
	Databases *Databases
	// Failovers runs databases on several machines, one writer at a time.
	Failovers *Failovers
	// Replicas holds the readonly copies kept on this machine.
	Replicas *Replicas
	// Events reads the daemon's event log.
	Events *Events
	// Session holds the session and its daemon.
	Session *Session

	now          func() time.Time
	customSocket bool
	session      string
	socketPath   string
	binaryPath   string
	// apiKey is ConnectArgs.APIKey, passed to foreground backups.
	apiKey string
	http   *http.Client

	mutex         sync.Mutex
	daemonVersion string
	// daemonChecked is set once a call started the daemon if needed and
	// found its version supported; until then each call tries again.
	daemonChecked bool
	// checking is closed when the daemon check under way ends; nil when no
	// check is under way.
	checking  chan struct{}
	failovers map[*Failover]struct{}
	closed    bool
	followers sync.WaitGroup
	// lifetime ends with Close, which aborts calls in flight.
	lifetime context.Context
	end      context.CancelFunc
}

// Connect returns a client of a session's daemon. It checks its arguments and
// finds the session's socket, but neither starts nor asks the daemon: the
// first call that needs the daemon starts it like the litebackup command does
// when nothing listens on the socket, then refuses a daemon older than
// MinimumDaemonVersion with daemon_unsupported. That call returns any error
// of starting or checking the daemon, such as launch_failed, and the next
// call tries again. Backups.Once never needs the daemon. Connect does no
// network I/O, so ctx only matches the calls that do.
func Connect(ctx context.Context, args *ConnectArgs) (*Client, error) {
	if args == nil {
		args = &ConnectArgs{}
	}
	if _, err := checkCredential(apiKeyCredential(args)); err != nil {
		return nil, err
	}
	sessionName := args.Session
	socket := args.SocketPath
	if socket == "" {
		resolved, path, err := session.Socket(args.Session)
		if err != nil {
			return nil, invalidArgument(err.Error())
		}
		sessionName, socket = resolved, path
	}
	lifetime, end := context.WithCancel(context.Background())
	client := &Client{
		customSocket: args.SocketPath != "",
		session:      sessionName,
		socketPath:   socket,
		binaryPath:   args.BinaryPath,
		apiKey:       args.APIKey,
		lifetime:     lifetime,
		end:          end,
		// The contract's one resend is net/http's own: when the reused pooled
		// connection a GET went out on is found closed before any answer
		// arrives, the Transport sends the GET once more on another connection
		// (Transport.roundTrip and persistConn.shouldRetryRequest). A failure on
		// a newly dialled connection is never resent, and call clears GetBody
		// so a POST is never resent, even one whose bytes were never written.
		// One idle connection at most keeps it to once: the second attempt
		// always dials a new connection, which is never resent. No loop in
		// this SDK retries a call.
		http: &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _ string, _ string) (net.Conn, error) {
					var dialer net.Dialer
					return dialer.DialContext(ctx, "unix", socket)
				},
				MaxIdleConns:        1,
				MaxIdleConnsPerHost: 1,
			}},
	}
	client.addGroups()
	return client, nil
}

// readyDaemon starts the daemon when nothing listens on the session's socket,
// unless launch is false, and checks its version, once per client. One caller
// checks at a time; the others wait for it, each only as long as its own
// context allows. A failed check is tried again by the next call.
func (c *Client) readyDaemon(ctx context.Context, launch bool) error {
	for {
		c.mutex.Lock()
		if c.daemonChecked {
			c.mutex.Unlock()
			return nil
		}
		checking := c.checking
		if checking == nil {
			break
		}
		c.mutex.Unlock()
		select {
		case <-checking:
		case <-ctx.Done():
			return &Error{
				Code:    CodeCancelled,
				Message: "the call was cancelled while another call started the daemon",
				Err:     ctx.Err(),
			}
		case <-c.lifetime.Done():
			return closedError()
		}
	}
	checking := make(chan struct{})
	c.checking = checking
	c.mutex.Unlock()
	var err error
	if launch {
		err = c.startDaemon(ctx)
	} else {
		err = c.checkDaemon(ctx)
	}
	c.mutex.Lock()
	c.checking = nil
	c.daemonChecked = err == nil
	c.mutex.Unlock()
	close(checking)
	if err != nil {
		c.http.CloseIdleConnections()
	}
	return err
}

// startDaemon launches the session's daemon when needed, then checks it.
// Close ends a launch under way.
func (c *Client) startDaemon(ctx context.Context) error {
	if !c.customSocket {
		launchContext, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(c.lifetime, cancel)
		defer stop()
		err := launchDaemon(launchContext, c.session, c.socketPath, c.apiKey, c.binaryPath)
		if err != nil {
			if ctx.Err() == nil && c.isClosed() {
				return closedError()
			}
			return err
		}
	}
	return c.checkDaemon(ctx)
}

// addGroups sets the client's clock and its groups of calls.
func (c *Client) addGroups() {
	c.now = time.Now
	c.Backups = &Backups{client: c}
	c.Databases = &Databases{client: c}
	c.Failovers = &Failovers{client: c}
	c.Replicas = &Replicas{client: c}
	c.Events = &Events{client: c}
	c.Session = &Session{client: c}
}

// firstVersion is Litebackup 2.0.0, which works with no 1.x peer; a daemon
// older than it is a 1.x daemon.
const firstVersion = "2.0.0"

// checkDaemon sends the connect probe; send refuses a daemon older than
// MinimumDaemonVersion before it decodes the answer.
func (c *Client) checkDaemon(ctx context.Context) error {
	var status protocol.Status
	if err := c.send(ctx, &callArgs{
		method:        http.MethodGet,
		path:          "/v1/status/get?limit=1",
		body:          nil,
		answer:        &status,
		serverTimeout: 0,
		probe:         true,
	}); err != nil {
		return err
	}
	c.mutex.Lock()
	if c.session == "" {
		c.session = status.Session
	}
	c.mutex.Unlock()
	return nil
}

// supportedDaemon reports whether a daemon that reported version, "" for
// none, is MinimumDaemonVersion or later.
func supportedDaemon(version string) bool {
	return version != "" && compareVersions(version, MinimumDaemonVersion) >= 0
}

// daemonUnsupported is the daemon_unsupported error for a daemon that
// reported version, "" for none. sent says the refused answer was to a call
// the daemon received, which it may have carried out.
func (c *Client) daemonUnsupported(version string, sent bool) *Error {
	reported := "does not report its version"
	if version != "" {
		reported = "is version " + version
	}
	acted := ""
	if sent {
		acted = "The request was sent, and the daemon may have acted on it. "
	}
	// A 1.x daemon cannot be upgraded in place: 2.0.0 reads nothing 1.x wrote.
	freshInstall := ""
	if version != "" && compareVersions(version, firstVersion) < 0 {
		freshInstall = "Litebackup 2.0.0 does not work with 1.x daemons and does not " +
			"upgrade data written by 1.x, so start a fresh installation. "
	}
	c.mutex.Lock()
	sessionName := c.session
	c.mutex.Unlock()
	drain := "litebackup drain"
	if sessionName != "" {
		drain = "litebackup drain --session " + sessionName
	}
	return &Error{
		Code: CodeDaemonUnsupported,
		Message: fmt.Sprintf(
			"the litebackup daemon %s, and this SDK needs %s or later. %s%s"+
				"Upgrade the server and all clients together. First stop the daemon with `%s`, "+
				"or stop the service if `litebackup install service` runs it; "+
				"then install litebackup %s on the server and all clients "+
				"and restart them",
			reported,
			MinimumDaemonVersion,
			acted,
			freshInstall,
			drain,
			MinimumDaemonVersion,
		),
	}
}

// compareVersions orders dotted numeric versions, ignoring any -suffix;
// unparsable parts count as zero.
func compareVersions(left string, right string) int {
	leftParts := strings.Split(strings.SplitN(left, "-", 2)[0], ".")
	rightParts := strings.Split(strings.SplitN(right, "-", 2)[0], ".")
	for index := range max(len(leftParts), len(rightParts)) {
		var leftNumber, rightNumber int
		if index < len(leftParts) {
			leftNumber, _ = strconv.Atoi(leftParts[index])
		}
		if index < len(rightParts) {
			rightNumber, _ = strconv.Atoi(rightParts[index])
		}
		if leftNumber != rightNumber {
			return leftNumber - rightNumber
		}
	}
	return 0
}

// SocketPath is the daemon's socket.
func (c *Client) SocketPath() string { return c.socketPath }

// DaemonVersion is the version of the daemon this client last heard from;
// empty before the first call that reached it.
func (c *Client) DaemonVersion() string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.daemonVersion
}

// Close stops following the client's failovers, ends its calls in flight, and
// closes its connections. The daemon keeps running, and so do the failovers
// and any acquired databases. Calls after Close fail with closed. Close waits
// for followers to exit. From a failover callback it requests their stop
// without waiting, so callbacks can close their own client.
func (c *Client) Close() error {
	id := goroutineID()
	c.mutex.Lock()
	failovers := make([]*Failover, 0, len(c.failovers))
	insideFollower := false
	for failover := range c.failovers {
		failovers = append(failovers, failover)
		insideFollower = insideFollower || failover.follower.Load() == id
	}
	c.closed = true
	c.mutex.Unlock()
	c.end()
	for _, failover := range failovers {
		failover.cancelFollowing()
	}
	// A callback cannot join itself, or another callback also closing us.
	// All followers remain registered until they exit, so an outside Close
	// still joins them even after a callback called Stop or Close.
	if !insideFollower {
		c.followers.Wait()
	}
	c.http.CloseIdleConnections()
	return nil
}

// isClosed reports whether Close ran.
func (c *Client) isClosed() bool {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.closed
}

// closedError is the error of a call on a closed client.
func closedError() *Error {
	return &Error{Code: CodeClosed, Message: "the client is closed"}
}

// startFollowing records and starts a follower under the same lock that
// closes admission. A stopped failover remains registered until its follower exits.
func (c *Client) startFollowing(ctx context.Context, failover *Failover, cursor int64) bool {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.closed {
		return false
	}
	if c.failovers == nil {
		c.failovers = map[*Failover]struct{}{}
	}
	c.failovers[failover] = struct{}{}
	c.followers.Go(func() {
		defer c.removeFailover(failover)
		failover.follow(ctx, cursor)
	})
	return true
}

// removeFailover forgets a stopped failover.
func (c *Client) removeFailover(failover *Failover) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	delete(c.failovers, failover)
}

// callArgs describes one daemon request and its response destination.
type callArgs struct {
	method        string
	path          string
	body          any
	answer        any
	serverTimeout time.Duration
	// probe marks the connect probe, a read the daemon acts on nothing
	// for, so an older daemon's refusal of it says no request was sent.
	probe bool
}

// call readies the daemon on the client's first call, then sends one request
// and decodes its JSON answer, as send does.
func (c *Client) call(ctx context.Context, args *callArgs) error {
	if c.isClosed() {
		return closedError()
	}
	if err := c.readyDaemon(ctx, true); err != nil {
		return err
	}
	return c.send(ctx, args)
}

// callWithoutLaunch is call for a daemon that must already be running: it
// checks the daemon on the client's first call but never starts one, so a
// call with no daemon fails with connection_failed.
func (c *Client) callWithoutLaunch(ctx context.Context, args *callArgs) error {
	if c.isClosed() {
		return closedError()
	}
	if err := c.readyDaemon(ctx, false); err != nil {
		return err
	}
	return c.send(ctx, args)
}

// send sends one request and decodes its JSON answer into result. A positive
// serverTimeout gives the call a client-side deadline of that plus
// deadlineGrace; otherwise only ctx and Close end the wait.
func (c *Client) send(ctx context.Context, args *callArgs) error {
	method := args.method
	path := args.path
	body := args.body
	answer := args.answer
	serverTimeout := args.serverTimeout

	if c.isClosed() {
		return closedError()
	}
	callContext, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.lifetime, cancel)
	defer stop()
	if serverTimeout > 0 {
		var cancelDeadline context.CancelFunc
		callContext, cancelDeadline = context.WithTimeout(callContext, serverTimeout+deadlineGrace)
		defer cancelDeadline()
	}
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return invalidArgument(err.Error())
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(
		callContext,
		method,
		"http://litebackup"+path,
		reader,
	)
	if err != nil {
		return invalidArgument(err.Error())
	}
	if method != http.MethodGet {
		// Without GetBody the Transport cannot rewind the body, so it never
		// resends this request; only a GET is sent once more.
		request.GetBody = nil
	}
	request.Header.Set(sdkVersionHeader, "go/"+SDKVersion)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return c.transportError(ctx, callContext, err)
	}
	defer response.Body.Close()
	version := response.Header.Get(clientVersionHeader)
	c.mutex.Lock()
	c.daemonVersion = version
	c.mutex.Unlock()
	// Every answer is checked, not only the connect probe's: a daemon
	// replaced by an older one after the first call is refused before its
	// answer is decoded or reported as a success. The request has already
	// been sent, so the older daemon may have acted on it. The headers
	// decide, and nothing of the body is read: an older daemon that holds
	// it open would otherwise keep the caller waiting.
	if !supportedDaemon(version) {
		return c.daemonUnsupported(version, !args.probe)
	}
	content, err := io.ReadAll(io.LimitReader(response.Body, responseLimit))
	if err != nil {
		return c.transportError(ctx, callContext, err)
	}
	if response.StatusCode != http.StatusOK {
		return responseError(response.StatusCode, response.Header.Get(requestIDHeader), content)
	}
	if answer == nil {
		return nil
	}
	if err := json.Unmarshal(content, answer); err != nil {
		return &Error{
			Code:    CodeInvalidResponse,
			Message: fmt.Sprintf("decoding %s: %v", path, err),
			Status:  response.StatusCode,
			Err:     err,
		}
	}
	return nil
}

// transportError names why a call ended without an answer: the caller
// cancelled, the client closed, the deadline passed, or the connection failed.
func (c *Client) transportError(ctx context.Context, callContext context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return &Error{
			Code:    CodeCancelled,
			Message: "the call was cancelled; the daemon may still finish the operation",
			Err:     ctx.Err(),
		}
	case c.isClosed():
		return closedError()
	case callContext.Err() != nil:
		return &Error{
			Code: CodeTimeout,
			Message: "the daemon did not answer within the call's timeout; it " +
				"may still finish the operation",
			Err: context.DeadlineExceeded,
		}
	default:
		return &Error{Code: CodeConnectionFailed, Message: err.Error(), Err: err}
	}
}

// absolutePath resolves a relative path against the working directory and
// cleans it; the daemon needs absolute paths.
func absolutePath(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	directory, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(directory, path), nil
}

// millis renders a duration as the API's milliseconds, refusing a negative one.
func millis(duration time.Duration, name string) (int64, error) {
	if duration < 0 {
		return 0, invalidArgument(name + " must not be negative")
	}
	return duration.Milliseconds(), nil
}

// roundedMillis is a duration that is not negative in milliseconds, rounded
// half up: an event wait's wait_millis, which is 0, and not sent, only for
// a wait under half a millisecond.
func roundedMillis(duration time.Duration) int64 {
	rounded := duration.Milliseconds()
	if duration%time.Millisecond >= time.Millisecond/2 {
		rounded++
	}
	return rounded
}
