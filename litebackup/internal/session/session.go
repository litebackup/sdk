// Package session resolves a Litebackup session's name and the daemon's
// socket exactly as the litebackup command does.
package session

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

const (
	// Environment names the session when the caller names none.
	Environment = "LITEBACKUP_SESSION"
	// Default is the session used when nothing names one.
	Default = "default"
	// socketName is the daemon's socket inside a session's runtime directory.
	socketName = "client.sock"
	// serviceFormat is the newest format of a service install this package
	// reads. Formats are ordered integers; Litebackup 2.0.0 wrote the first,
	// 1. It is the service records' own number, not the daemon's state
	// format, and rises only when these records change.
	serviceFormat = 1
)

// SystemConfigurationPath records a `litebackup install service` install.
// While it exists, root and the service's user reach the service's socket.
// Tests point it elsewhere.
var SystemConfigurationPath = "/etc/litebackup/client.json"

// serviceConfiguration is the part of a service install this package reads:
// the system's, or this user's ~/.config/litebackup/service.json.
type serviceConfiguration struct {
	Format           int    `json:"format"`
	UID              int    `json:"uid"`
	RuntimeDirectory string `json:"runtime_directory"`
}

// loadServiceConfiguration reads a service install, or returns nil when
// there is none. It refuses one of a format before Litebackup 2.0.0's or
// newer than serviceFormat, so a caller never reaches another socket.
func loadServiceConfiguration(path string) (*serviceConfiguration, error) {
	content, err := os.ReadFile(path)
	if missingPath(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	notService := fmt.Errorf(
		"%s is not a Litebackup 2.0.0 service configuration; "+
			"start a fresh installation of Litebackup 2.0.0",
		path,
	)
	// The format is read and checked first: a newer one may change every
	// other field.
	var format struct {
		Format int `json:"format"`
	}
	if json.Unmarshal(content, &format) != nil || format.Format < 1 {
		return nil, notService
	}
	if format.Format > serviceFormat {
		return nil, fmt.Errorf(
			"%s has service format %d, newer than this SDK reads (%d); upgrade the SDK",
			path, format.Format, serviceFormat,
		)
	}
	var configuration serviceConfiguration
	if json.Unmarshal(content, &configuration) != nil || configuration.RuntimeDirectory == "" {
		return nil, notService
	}
	return &configuration, nil
}

// Socket resolves a session's name and socket. An empty name is
// LITEBACKUP_SESSION, then "default". Where `litebackup install service` ran
// as root, root and the service's user use the service's socket; where a
// user installed a service of their own, that user uses the directory it
// recorded, whatever this process's environment. Everyone else uses
// $XDG_RUNTIME_DIR/litebackup/<session>/client.sock, or a per-user directory
// under the temporary directory, which must be this user's alone.
func Socket(name string) (string, string, error) {
	if name == "" {
		name = os.Getenv(Environment)
	}
	if name == "" {
		name = Default
	}
	for index, character := range name {
		letterOrDigit := character >= 'a' && character <= 'z' ||
			character >= '0' && character <= '9'
		if index == 0 && !letterOrDigit ||
			!letterOrDigit && character != '-' && character != '_' && character != '.' {
			return "", "", fmt.Errorf(
				"session names use [a-z0-9._-] and start with a letter or digit, got %q",
				name,
			)
		}
	}
	uid := os.Getuid()
	system, err := loadServiceConfiguration(SystemConfigurationPath)
	if err != nil {
		return "", "", err
	}
	if system != nil && (uid == 0 || uid == system.UID) {
		return name, filepath.Join(system.RuntimeDirectory, name, socketName), nil
	}
	home, err := os.UserHomeDir()
	if err == nil && !filepath.IsAbs(home) {
		// As the litebackup command refuses it: files under a relative HOME
		// would depend on the working directory.
		return "", "", fmt.Errorf(
			"no home directory to keep Litebackup's files in (HOME is %q); set HOME to an "+
				"absolute directory",
			home,
		)
	}
	if err == nil {
		path := filepath.Join(home, ".config", "litebackup", "service.json")
		user, err := loadServiceConfiguration(path)
		if err != nil {
			return "", "", err
		}
		if user != nil {
			return name, filepath.Join(user.RuntimeDirectory, name, socketName), nil
		}
	}
	// A relative $XDG_RUNTIME_DIR is ignored, as the XDG specification says
	// and as the litebackup command does.
	runtimeRoot := os.Getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(runtimeRoot) {
		temporary := os.TempDir()
		if !filepath.IsAbs(temporary) {
			return "", "", fmt.Errorf(
				"no temporary directory for the client socket (TMPDIR is %q); set "+
					"XDG_RUNTIME_DIR or TMPDIR to an absolute directory",
				temporary,
			)
		}
		runtimeRoot = filepath.Join(temporary, "litebackup-"+strconv.Itoa(uid))
		if err := privateRuntimeDirectory(runtimeRoot); err != nil {
			return "", "", err
		}
	}
	return name, filepath.Join(runtimeRoot, "litebackup", name, socketName), nil
}

// missingPath reports whether a read failed because nothing is at the path:
// it, or a directory on its way, does not exist. A permission error is not
// a missing path.
func missingPath(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
