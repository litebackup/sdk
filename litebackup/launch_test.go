package litebackup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// firstCall connects without starting the daemon, then makes the first call,
// which starts it, and returns that call's error.
func firstCall(ctx context.Context, t *testing.T, args *ConnectArgs) error {
	t.Helper()
	client, err := Connect(ctx, args)
	if err != nil {
		return err
	}
	defer client.Close()
	_, err = client.Session.Summary(ctx)
	return err
}

// TestCancelledCallStopsLaunch checks that the call that starts the daemon
// returns cancelled soon after its context ends while litebackup launch
// stalls, even when a process the launch started keeps its output open.
func TestCancelledCallStopsLaunch(t *testing.T) {
	directory := t.TempDir()
	binary := filepath.Join(directory, "litebackup")
	// The shell's child sleep keeps the output pipe open after the shell is killed.
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := firstCall(ctx, t, &ConnectArgs{Session: "stalled", BinaryPath: binary})
	if !IsCode(err, CodeCancelled) {
		t.Fatalf("the first call returned %v, want cancelled", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the first call waited %s after its context ended", elapsed)
	}
}

// credentialStandIn writes a litebackup stand-in that appends its command
// and the LITEBACKUP_API_KEY it was given ("unset" when it had none) to a
// file, and returns both paths. Its launch exits without a daemon.
func credentialStandIn(t *testing.T) (string, string) {
	t.Helper()
	directory := t.TempDir()
	binary := filepath.Join(directory, "litebackup")
	calls := filepath.Join(directory, "calls")
	script := "#!/bin/sh\nprintf '%s %s\\n' \"$1\" \"${LITEBACKUP_API_KEY-unset}\" >> '" +
		calls + "'\n"
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	return binary, calls
}

// standInCalls reads what the stand-in was run with, one line per run.
func standInCalls(t *testing.T, calls string) []string {
	t.Helper()
	content, err := os.ReadFile(calls)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
}

// TestLaunchPassesTheCredential checks what litebackup launch receives on
// the first call:
// ConnectArgs.APIKey, a join token or an API key, over LITEBACKUP_API_KEY;
// the variable when APIKey is empty; and no credential when neither is set,
// so the daemon uses the key it saved. The daemon replaces a saved key only
// when the credential it receives differs, which the client's own tests
// check.
func TestLaunchPassesTheCredential(t *testing.T) {
	const (
		joinToken = "litebackup_join_019f6391-ab47-7a60-980f-7027b891bdc7_01234" +
			"56789abcdef0123456789abcdef0123456789abcdef0123456789abcde" +
			"f@backups.example.com"
		apiKey = "litebackup_key_019f6391-ab47-7a60-980f-7027b891bdc7_012345" +
			"6789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" +
			"@backups.example.com"
	)
	connects := []struct {
		environment    string
		apiKeyArgument string
		launched       string
	}{
		{environment: "", apiKeyArgument: joinToken, launched: "launch " + joinToken},
		{environment: joinToken, apiKeyArgument: apiKey, launched: "launch " + apiKey},
		{environment: apiKey, apiKeyArgument: "", launched: "launch " + apiKey},
		{environment: joinToken, apiKeyArgument: "", launched: "launch " + joinToken},
	}
	for _, connect := range connects {
		binary, calls := credentialStandIn(t)
		t.Setenv(APIKeyEnvironment, connect.environment)
		err := firstCall(
			t.Context(),
			t,
			&ConnectArgs{Session: "unit", BinaryPath: binary, APIKey: connect.apiKeyArgument},
		)
		if err == nil {
			t.Fatal("the first call succeeded without a daemon")
		}
		launched := standInCalls(t, calls)
		if len(launched) != 1 || launched[0] != connect.launched {
			t.Fatalf("launch ran with %q, want %q", launched, connect.launched)
		}
	}

	binary, calls := credentialStandIn(t)
	if err := os.Unsetenv(APIKeyEnvironment); err != nil {
		t.Fatal(err)
	}
	err := firstCall(t.Context(), t, &ConnectArgs{Session: "unit", BinaryPath: binary})
	if err == nil {
		t.Fatal("the first call succeeded without a daemon")
	}
	if launched := standInCalls(t, calls); len(launched) != 1 || launched[0] != "launch unset" {
		t.Fatalf("launch ran with %q, want no credential", launched)
	}
}

// TestConnectDeniesInviteCredentials checks that an invite token, in
// ConnectArgs.APIKey or LITEBACKUP_API_KEY, fails with invalid_argument
// before litebackup runs, as a malformed variable does for a foreground
// backup.
func TestConnectDeniesInviteCredentials(t *testing.T) {
	const invite = "litebackup_invite_019f6391-ab47-7a60-980f-7027b891bdc7_012" +
		"3456789abcdef0123456789abcdef0123456789abcdef0123456789abc" +
		"def@backups.example.com"
	binary, calls := credentialStandIn(t)
	t.Setenv(APIKeyEnvironment, "")
	_, err := Connect(
		t.Context(),
		&ConnectArgs{Session: "unit", BinaryPath: binary, APIKey: invite},
	)
	if !IsCode(err, CodeInvalidArgument) {
		t.Fatalf("an invite in APIKey: %v, want invalid_argument", err)
	}
	t.Setenv(APIKeyEnvironment, invite)
	_, err = Connect(t.Context(), &ConnectArgs{Session: "unit", BinaryPath: binary})
	if !IsCode(err, CodeInvalidArgument) {
		t.Fatalf("an invite in %s: %v, want invalid_argument", APIKeyEnvironment, err)
	}
	t.Setenv(
		APIKeyEnvironment,
		"litebackup_key_019f6391-ab47-7a60-980f-7027b891bdc7_012345"+
			"6789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	)
	t.Setenv(BinaryPathEnvironment, binary)
	err = backupWithBinary(t.Context(), &backupWithBinaryArgs{path: "/var/lib/app/main.sqlite"})
	if !IsCode(err, CodeInvalidArgument) {
		t.Fatalf("a key without a host for a foreground backup: %v, want invalid_argument", err)
	}
	if launched := standInCalls(t, calls); launched != nil {
		t.Fatalf("litebackup ran with %q", launched)
	}
}

// TestBackupPassesTheCredential checks that a foreground backup gets
// LITEBACKUP_API_KEY, from the environment or from the client's APIKey.
func TestBackupPassesTheCredential(t *testing.T) {
	const apiKey = "litebackup_key_019f6391-ab47-7a60-980f-7027b891bdc7_012345" +
		"6789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" +
		"@backups.example.com"
	binary, calls := credentialStandIn(t)
	t.Setenv(APIKeyEnvironment, apiKey)
	t.Setenv(BinaryPathEnvironment, binary)
	fromEnvironment := &backupWithBinaryArgs{path: "/var/lib/app/main.sqlite"}
	if err := backupWithBinary(t.Context(), fromEnvironment); err != nil {
		t.Fatal(err)
	}
	t.Setenv(APIKeyEnvironment, "")
	const joinToken = "litebackup_join_019f6391-ab47-7a60-980f-7027b891bdc7_01234" +
		"56789abcdef0123456789abcdef0123456789abcdef0123456789abcde" +
		"f@backups.example.com"
	err := backupWithBinary(t.Context(), &backupWithBinaryArgs{
		session:    "unit",
		binaryPath: binary,
		apiKey:     joinToken,
		path:       "/var/lib/app/main.sqlite",
	})
	if err != nil {
		t.Fatal(err)
	}
	launched := standInCalls(t, calls)
	expected := []string{"backup " + apiKey, "backup " + joinToken}
	if strings.Join(launched, "\n") != strings.Join(expected, "\n") {
		t.Fatalf("backup ran with %q, want %q", launched, expected)
	}
}

// TestBackupOnceStartsNoDaemon checks that Backups.Once on a fresh client,
// from Connect or Default, runs litebackup backup and never launch, so a
// scheduled job on a fresh worker leaves no daemon behind.
func TestBackupOnceStartsNoDaemon(t *testing.T) {
	const apiKey = "litebackup_key_019f6391-ab47-7a60-980f-7027b891bdc7_012345" +
		"6789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" +
		"@backups.example.com"
	binary, calls := credentialStandIn(t)
	t.Setenv(APIKeyEnvironment, apiKey)
	t.Setenv(BinaryPathEnvironment, binary)
	t.Setenv(SessionEnvironment, "unit")
	client, err := Connect(t.Context(), &ConnectArgs{Session: "unit", BinaryPath: binary})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Backups.Once(t.Context(), "/var/lib/app/main.sqlite", nil); err != nil {
		t.Fatal(err)
	}
	defaultClient.mutex.Lock()
	previous := defaultClient.client
	defaultClient.client = nil
	defaultClient.mutex.Unlock()
	t.Cleanup(func() {
		defaultClient.mutex.Lock()
		defaultClient.client = previous
		defaultClient.mutex.Unlock()
	})
	shared, err := Default(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()
	if err := shared.Backups.Once(t.Context(), "/var/lib/app/main.sqlite", nil); err != nil {
		t.Fatal(err)
	}
	ran := standInCalls(t, calls)
	expected := []string{"backup " + apiKey, "backup " + apiKey}
	if strings.Join(ran, "\n") != strings.Join(expected, "\n") {
		t.Fatalf("litebackup ran with %q, want two backups and no launch", ran)
	}
	if socketListening(client.SocketPath()) {
		t.Fatalf("a daemon listens on %s", client.SocketPath())
	}
}

// TestWriterReadyStartsNoDaemon checks that WriterReady on a fresh client
// never runs litebackup launch: with no daemon it answers unavailable with
// connection_failed attached, and a later call still starts the daemon.
func TestWriterReadyStartsNoDaemon(t *testing.T) {
	binary, calls := credentialStandIn(t)
	client, err := Connect(t.Context(), &ConnectArgs{Session: "unit", BinaryPath: binary})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	readiness, err := client.Databases.WriterReady(t.Context(), "main.sqlite", nil)
	if err != nil {
		t.Fatalf("WriterReady error = %v, want nil", err)
	}
	if readiness.Ready || readiness.Reason != ReasonUnavailable ||
		!IsCode(readiness.Err, CodeConnectionFailed) {
		t.Fatalf("WriterReady = %+v, want unavailable with connection_failed", readiness)
	}
	if ran := standInCalls(t, calls); len(ran) != 0 {
		t.Fatalf("WriterReady ran litebackup %q, want nothing", ran)
	}
	_, _ = client.Session.Summary(t.Context())
	if ran := standInCalls(t, calls); len(ran) == 0 || !strings.HasPrefix(ran[0], "launch") {
		t.Fatalf("the next call ran litebackup %q, want a launch", ran)
	}
}

// TestLaunchFailedCarriesTheCommandMessage reports launch_failed with the
// launch command's own message, not its whole error line, and passes
// --stdout-format json so that line is JSON.
func TestLaunchFailedCarriesTheCommandMessage(t *testing.T) {
	directory := t.TempDir()
	arguments := filepath.Join(directory, "arguments")
	binary := filepath.Join(directory, "litebackup")
	script := "#!/bin/sh\n" +
		`echo "$@" > "` + arguments + `"` + "\n" +
		`echo '{"event":"warning","code":"` + specCodeNotConfigured + `",` +
		`"message":"the server waits for setup"}' >&2` + "\n" +
		`echo '{"code":"` + specCodeUnauthenticated + `",` +
		`"message":"this machine has not joined a server"}' >&2` + "\n" +
		"exit 1\n"
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	err := launchDaemon(t.Context(), "unit", filepath.Join(directory, "client.sock"), "", binary)
	if !IsCode(err, CodeLaunchFailed) {
		t.Fatalf("launch: %v", err)
	}
	var launchError *Error
	if !errors.As(err, &launchError) {
		t.Fatalf("launch: %v", err)
	}
	if launchError.Message != "starting Litebackup failed: this machine has not joined a server" {
		t.Fatalf("message %q", launchError.Message)
	}
	launchArguments, err := os.ReadFile(arguments)
	if err != nil {
		t.Fatal(err)
	}
	if string(launchArguments) != "launch --session unit --stdout-format json\n" {
		t.Fatalf("arguments %q", launchArguments)
	}
	code, denial := launchDenial([]byte("plain text\n"))
	if code != CodeLaunchFailed || denial != "plain text" {
		t.Fatalf("plain output %s %q", code, denial)
	}
}

// TestLaunchDrainRequiredReportsItsCode launches with a credential the launch
// command refuses because the session's client holds write locks: the error
// keeps drain_required and the command's message.
func TestLaunchDrainRequiredReportsItsCode(t *testing.T) {
	directory := t.TempDir()
	binary := filepath.Join(directory, "litebackup")
	script := "#!/bin/sh\n" +
		`echo '{"code":"` + CodeDrainRequired + `",` +
		`"message":"drain it first with litebackup drain, then change the key"}' >&2` + "\n" +
		"exit 1\n"
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	err := launchDaemon(t.Context(), "unit", filepath.Join(directory, "client.sock"), "", binary)
	if !IsCode(err, CodeDrainRequired) {
		t.Fatalf("launch: %v", err)
	}
	var launchError *Error
	if !errors.As(err, &launchError) || !strings.HasSuffix(
		launchError.Message,
		"drain it first with litebackup drain, then change the key",
	) {
		t.Fatalf("launch: %v", err)
	}
}

// TestUnusableBinaryNamesItsInterpreter launches with a binary that is there
// but cannot run: launch_failed names its first line, and a file without
// one names its interpreter or dynamic loader.
func TestUnusableBinaryNamesItsInterpreter(t *testing.T) {
	directory := t.TempDir()
	binary := filepath.Join(directory, "litebackup")
	if err := os.WriteFile(
		binary,
		[]byte("#!/nonexistent/litebackup-interpreter\n"),
		0o755,
	); err != nil {
		t.Fatal(err)
	}
	unusableBinary := "starting " + binary + " failed: it cannot run because the interpreter " +
		"its first line names is not on this machine: #!/nonexistent/litebackup-interpreter"
	err := launchDaemon(t.Context(), "unit", filepath.Join(directory, "client.sock"), "", binary)
	if !IsCode(err, CodeLaunchFailed) || !strings.Contains(err.Error(), unusableBinary) {
		t.Fatalf("a launch with a script whose interpreter is missing: %v", err)
	}
	if message := startFailureMessage(binary, syscall.ENOTDIR); message != unusableBinary {
		t.Fatalf("ENOTDIR on a script: %q", message)
	}
	native := filepath.Join(directory, "native")
	if err := os.WriteFile(native, []byte("\x7fELF"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := "starting " + native + " failed: it cannot run because its interpreter or dynamic " +
		"loader " +
		"is not on this machine"
	if message := startFailureMessage(native, fs.ErrNotExist); message != want {
		t.Fatalf("a file without a #! line: %q", message)
	}
}
