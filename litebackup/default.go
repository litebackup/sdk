package litebackup

import (
	"context"
	"sync"
)

// defaultClient is the client Default shares, created on first use with
// LITEBACKUP_API_KEY and LITEBACKUP_SESSION.
var defaultClient struct {
	mutex  sync.Mutex
	client *Client
}

// Default returns the process's shared client, created on first use. Like
// Connect, it does not start the daemon: the client's first call that needs
// the daemon does. A failed creation, such as a malformed
// LITEBACKUP_API_KEY, is tried again by the next caller.
func Default(ctx context.Context) (*Client, error) {
	defaultClient.mutex.Lock()
	defer defaultClient.mutex.Unlock()
	if defaultClient.client != nil {
		return defaultClient.client, nil
	}
	client, err := Connect(ctx, nil)
	if err != nil {
		return nil, err
	}
	defaultClient.client = client
	return client, nil
}
