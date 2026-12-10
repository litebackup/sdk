package litebackup

import (
	"context"
	"net/http"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
)

// Replicas holds the readonly copies kept on this machine: Client.Replicas.
type Replicas struct {
	client *Client
}

// StartReplicaArgs configures a replica.
type StartReplicaArgs struct {
	// WriteProtection is how the replica keeps app writes out; the daemon's
	// default, WriteProtectionLock, when empty.
	WriteProtection WriteProtection
	// Timeout bounds downloading the first version.
	Timeout time.Duration
}

// Start keeps a live readonly replica of a database at path, streaming from
// the server, and returns once its first version is local. An empty path is
// the path this machine already uses; a relative one resolves against the
// working directory.
func (r *Replicas) Start(
	ctx context.Context,
	name string,
	path string,
	args *StartReplicaArgs,
) (*DatabaseStatus, error) {
	if args == nil {
		args = &StartReplicaArgs{}
	}
	if err := validateWriteProtection(args.WriteProtection); err != nil {
		return nil, err
	}
	absolute, err := absolutePath(path)
	if err != nil {
		return nil, err
	}
	timeout, err := millis(args.Timeout, "the replica timeout")
	if err != nil {
		return nil, err
	}
	body := protocol.ReplicaRequest{
		Name:            name,
		Path:            absolute,
		WriteProtection: protocol.ReplicaRequestWriteProtection(args.WriteProtection),
		TimeoutMillis:   timeout,
	}
	var answer protocol.ReplicaResult
	if err := r.client.call(ctx, &callArgs{
		method:        http.MethodPost,
		path:          "/v1/replicas/start",
		body:          body,
		answer:        &answer,
		serverTimeout: args.Timeout,
	}); err != nil {
		return nil, err
	}
	if answer.Database == nil || answer.Database.Name == "" {
		return nil, &Error{
			Code:    CodeInvalidResponse,
			Message: "the daemon did not return the replica",
			Status:  http.StatusOK,
		}
	}
	status := databaseStatusValue(answer.Database)
	return &status, nil
}

// validateWriteProtection refuses a write protection the daemon does not know.
func validateWriteProtection(protection WriteProtection) error {
	switch protection {
	case "", WriteProtectionLock, WriteProtectionDetect, WriteProtectionNone:
		return nil
	}
	return invalidArgument("write protection must be lock, detect, or none")
}

// StartPrefixReplicaArgs configures live replicas of a namespace.
type StartPrefixReplicaArgs struct {
	// WriteProtection is how each replica keeps app writes out; the
	// daemon's default, WriteProtectionLock, when empty.
	WriteProtection WriteProtection
}

// replicaPrefixRequest starts or stops a prefix replica. Unlike the generated
// request types it always sends name_prefix, so an empty prefix reads as all
// databases.
type replicaPrefixRequest struct {
	NamePrefix      string          `json:"name_prefix"`
	Directory       string          `json:"directory"`
	WriteProtection WriteProtection `json:"write_protection,omitempty"`
}

// StartPrefix registers live readonly replicas of current and future
// databases under prefix, each in directory at its name relative to the
// prefix. An empty prefix follows all databases. Downloads happen in the
// background; returning does not mean every replica is local.
func (r *Replicas) StartPrefix(
	ctx context.Context,
	prefix string,
	directory string,
	args *StartPrefixReplicaArgs,
) (*PrefixReplica, error) {
	if args == nil {
		args = &StartPrefixReplicaArgs{}
	}
	if directory == "" {
		return nil, invalidArgument("replicating a prefix needs a directory")
	}
	if err := validateWriteProtection(args.WriteProtection); err != nil {
		return nil, err
	}
	absolute, err := absolutePath(directory)
	if err != nil {
		return nil, err
	}
	body := replicaPrefixRequest{
		NamePrefix:      prefix,
		Directory:       absolute,
		WriteProtection: args.WriteProtection,
	}
	var answer protocol.ReplicaResult
	if err := r.client.call(ctx, &callArgs{
		method: http.MethodPost,
		path:   "/v1/replicas/start",
		body:   body,
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	if answer.PrefixReplica == nil || answer.PrefixReplica.ID == "" {
		return nil, &Error{
			Code:    CodeInvalidResponse,
			Message: "the daemon did not return the prefix replica",
			Status:  http.StatusOK,
		}
	}
	replica := prefixReplicaValue(answer.PrefixReplica)
	return &replica, nil
}

// List returns the prefix replicas and every replica on this machine,
// reading every page of the list.
func (r *Replicas) List(ctx context.Context) (*ReplicaList, error) {
	list := &ReplicaList{Prefixes: []PrefixReplica{}, Replicas: []DatabaseStatus{}}
	cursor := ""
	for {
		query, err := cursorQuery(cursor, maximumPageLimit)
		if err != nil {
			return nil, err
		}
		var page protocol.ReplicaList
		if err := r.client.call(ctx, &callArgs{
			method: http.MethodGet,
			path:   "/v1/replicas/list?" + query,
			answer: &page,
		}); err != nil {
			return nil, err
		}
		for index := range page.Prefixes {
			list.Prefixes = append(list.Prefixes, prefixReplicaValue(&page.Prefixes[index]))
		}
		list.Replicas = append(list.Replicas, databaseStatusValues(page.Replicas)...)
		next, more := nextCursor(page.NextCursor, cursor)
		if !more {
			return list, nil
		}
		cursor = next
	}
}

// Stop stops a replica. The file stays, unlocked, at its last version.
func (r *Replicas) Stop(ctx context.Context, name string) error {
	return r.client.call(ctx, &callArgs{
		method: http.MethodPost,
		path:   "/v1/replicas/stop",
		body:   protocol.StopReplicaRequest{Name: name},
	})
}

// StopPrefix stops a prefix replica and its replicas. Files stay, unlocked,
// at their last versions. Pass the prefix and directory it started with.
func (r *Replicas) StopPrefix(ctx context.Context, prefix string, directory string) error {
	if directory == "" {
		return invalidArgument("stopping a prefix replica needs a directory")
	}
	absolute, err := absolutePath(directory)
	if err != nil {
		return err
	}
	return r.client.call(ctx, &callArgs{
		method: http.MethodPost,
		path:   "/v1/replicas/stop",
		body:   replicaPrefixRequest{NamePrefix: prefix, Directory: absolute},
	})
}
