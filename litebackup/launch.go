package litebackup

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/session"
)

const (
	// APIKeyEnvironment holds the credential the daemon uses when it starts,
	// when ConnectArgs.APIKey is empty: an API key, or a join token the
	// daemon exchanges once for a key of the machine, then @ and the
	// server's address.
	APIKeyEnvironment = "LITEBACKUP_API_KEY"
	// SessionEnvironment names the session when ConnectArgs.Session is empty.
	SessionEnvironment = session.Environment
	// BinaryPathEnvironment overrides the litebackup binary the SDK starts.
	BinaryPathEnvironment = "LITEBACKUP_PATH"
	// DefaultSession is the session used when nothing names one.
	DefaultSession = session.Default
	// launchTimeout bounds litebackup launch.
	launchTimeout = 30 * time.Second
	// launchOutputDelay is how long launch waits for its output once its
	// context ended and the command was killed.
	launchOutputDelay = time.Second
)

// installCommand is the one line that installs the litebackup command on
// Linux and macOS for whoever runs it: into ~/.local/bin, or /usr/local/bin
// as root.
const installCommand = "curl -fsSL https://litebackup.com/cli.sh | bash"

// resolveBinary finds the litebackup binary: the override, then
// LITEBACKUP_PATH, then litebackup on PATH, then ~/.local/bin/litebackup,
// where installCommand puts it for a user other than root, which an app's
// PATH may not include. It fails with binary_not_found and the install
// command when there is none. An override, the option or LITEBACKUP_PATH,
// that names no file is binary_not_found; it never falls back to another
// binary.
func resolveBinary(override string) (string, error) {
	if override = strings.TrimSpace(override); override != "" {
		return existingOverride(override)
	}
	if override = strings.TrimSpace(os.Getenv(BinaryPathEnvironment)); override != "" {
		return existingOverride(override)
	}
	found, err := exec.LookPath("litebackup")
	if err == nil {
		return found, nil
	}
	home, err := os.UserHomeDir()
	if err == nil {
		local := filepath.Join(home, ".local", "bin", "litebackup")
		stat, statErr := os.Stat(local)
		if statErr == nil && !stat.IsDir() && stat.Mode()&0o111 != 0 {
			return local, nil
		}
	}
	return "", &Error{
		Code: CodeBinaryNotFound,
		Message: fmt.Sprintf(
			"the litebackup command is not installed; set %s or install it with: %s",
			BinaryPathEnvironment,
			installCommand,
		),
	}
}

// existingOverride returns an explicit binary path, or binary_not_found when
// no file is there. A file that cannot run fails later, as launch_failed.
func existingOverride(override string) (string, error) {
	_, err := os.Stat(override)
	if missingPath(err) {
		return "", &Error{
			Code: CodeBinaryNotFound,
			Message: fmt.Sprintf(
				"the litebackup binary %s does not exist; "+
					"set BinaryPath or %s to it, or install it with: %s",
				override,
				BinaryPathEnvironment,
				installCommand,
			),
		}
	}
	return override, nil
}

// socketListening reports whether something accepts connections on the socket.
func socketListening(path string) bool {
	connection, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return false
	}
	return connection.Close() == nil
}

// launchDenial is the code and message of the last error the launch
// command reported as JSON, or launch_failed and its whole output when it
// reported none. The code is drain_required when the launch refused another
// credential for a client that holds write locks, and launch_failed
// otherwise.
func launchDenial(output []byte) (code ErrorCode, message string) {
	code = CodeLaunchFailed
	var denial string
	for line := range strings.SplitSeq(string(output), "\n") {
		var launchDiagnostic struct {
			Event   string `json:"event"`
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(line), &launchDiagnostic) != nil {
			continue
		}
		// A warning carries an event; an error does not.
		if launchDiagnostic.Event == "" && launchDiagnostic.Code != "" &&
			launchDiagnostic.Message != "" {
			denial = launchDiagnostic.Message
			code = CodeLaunchFailed
			if ErrorCode(launchDiagnostic.Code) == CodeDrainRequired {
				code = CodeDrainRequired
			}
		}
	}
	if denial == "" {
		return CodeLaunchFailed, strings.TrimSpace(string(output))
	}
	return code, denial
}

// launchDaemon starts the session daemon when nothing listens. It runs
// `litebackup launch --session`, which takes the session's launch lock and
// starts `litebackup daemon`, so concurrent processes start one daemon. The
// daemon uses apiKey, when set, as LITEBACKUP_API_KEY. Where `litebackup install
// service` ran, systemd or launchd owns the daemon and the launch command says how to
// reach or start the service instead.
func launchDaemon(
	ctx context.Context,
	sessionName string,
	socket string,
	apiKey string,
	binaryPath string,
) error {
	if socketListening(socket) {
		return nil
	}
	binary, err := resolveBinary(binaryPath)
	if err != nil {
		return err
	}
	launchContext, cancel := context.WithTimeout(ctx, launchTimeout)
	defer cancel()
	command := exec.CommandContext(
		launchContext,
		binary,
		"launch",
		"--session",
		sessionName,
		"--stdout-format",
		"json",
	)
	// Once the context ends and the command is killed, stop waiting for its
	// output too: a process it started may still hold the pipes open.
	command.WaitDelay = launchOutputDelay
	command.Env = append(os.Environ(), BinaryPathEnvironment+"="+binary)
	if apiKey != "" {
		command.Env = append(command.Env, APIKeyEnvironment+"="+apiKey)
	}
	output, err := command.CombinedOutput()
	if err != nil && ctx.Err() != nil {
		return &Error{
			Code:    CodeCancelled,
			Message: "starting Litebackup was cancelled: " + ctx.Err().Error(),
			Err:     ctx.Err(),
		}
	}
	if err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) && len(strings.TrimSpace(string(output))) > 0 {
			code, denial := launchDenial(output)
			return &Error{
				Code:    code,
				Message: "starting Litebackup failed: " + denial,
				Err:     err,
			}
		}
		return &Error{
			Code:    CodeLaunchFailed,
			Message: startFailureMessage(binary, err),
			Err:     err,
		}
	}
	return nil
}

// missingPath reports whether a stat failed because nothing is at the path:
// it, or a directory on its way, does not exist. A permission error is not
// a missing path.
func missingPath(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
