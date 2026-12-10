package litebackup

import (
	"context"
	"net"
	"net/http"
	"sync"
	"testing"
)

// pipeListener serves HTTP over in-memory connections so synctest can account
// for every blocked read and write while advancing the clock.
type pipeListener struct {
	connections chan net.Conn
	closed      chan struct{}
	closeOnce   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{connections: make(chan net.Conn), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case connection := <-l.connections:
		return connection, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddress{} }

type pipeAddress struct{}

func (pipeAddress) Network() string { return "pipe" }
func (pipeAddress) String() string  { return "litebackup" }

func (l *pipeListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	select {
	case <-l.closed:
		return nil, net.ErrClosed
	default:
	}
	client, server := net.Pipe()
	select {
	case l.connections <- server:
		return client, nil
	case <-l.closed:
		_ = client.Close()
		_ = server.Close()
		return nil, net.ErrClosed
	case <-ctx.Done():
		_ = client.Close()
		_ = server.Close()
		return nil, ctx.Err()
	}
}

// connectPipe uses the production HTTP transport and handshake over a pipe.
func connectPipe(
	t *testing.T,
	dial func(context.Context, string, string) (net.Conn, error),
) *Client {
	t.Helper()
	client := unprobedPipeClient(t, dial)
	if err := client.checkDaemon(t.Context()); err != nil {
		t.Fatalf("connect pipe error = %v, want nil", err)
	}
	return client
}

// unprobedPipeClient is a client over a pipe that has sent nothing yet, as
// Connect returns one: its first call sends the connect probe.
func unprobedPipeClient(
	t *testing.T,
	dial func(context.Context, string, string) (net.Conn, error),
) *Client {
	t.Helper()
	lifetime, end := context.WithCancel(context.Background())
	client := &Client{
		customSocket: true,
		lifetime:     lifetime,
		end:          end,
		http: &http.Client{
			Transport: &http.Transport{
				DialContext: dial, MaxIdleConns: 1, MaxIdleConnsPerHost: 1,
			}},
	}
	client.addGroups()
	t.Cleanup(func() { _ = client.Close() })
	return client
}
