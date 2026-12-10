package litebackup

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"io"
	"iter"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
)

// Backups holds continuous backup rules and one-shot backup jobs:
// Client.Backups.
type Backups struct {
	client *Client
}

// StartBackupArgs maps matching files to remote names.
type StartBackupArgs struct {
	// Name is the exact remote name of a single file; the file name when
	// empty. It cannot go with Prefix.
	Name string
	// Prefix puts each backed-up file under this namespace.
	Prefix string
	// Exclude skips files and directories matching a source-relative or absolute pattern.
	Exclude []string
	// Latency is how long a change may wait before the daemon sends it to the
	// server, up to MaximumLatency. The daemon sends at most one version per
	// database per latency period. Zero uses the server's backup latency.
	Latency time.Duration
	// Watch is how the daemon notices changes; the daemon's choice when empty.
	Watch WatchMethod
	// MaximumLocalDatabases, when positive, offloads the least recently
	// changed idle databases past this count once OffloadDurability holds them.
	MaximumLocalDatabases int64
	// OffloadDurability is what MaximumLocalDatabases waits for: DurabilityServer,
	// the default when empty, once the server holds a copy's last version,
	// or DurabilityBucket once the bucket holds it too.
	OffloadDurability Durability
	// OffloadRollbackJournal lets MaximumLocalDatabases offload rollback-journal
	// databases too. Set it only when nothing keeps them open while idle: no
	// lock shows an idle rollback-journal connection. WAL databases are
	// offloaded either way.
	OffloadRollbackJournal bool
}

// MaximumLatency is the longest backup latency a rule may set.
const MaximumLatency = 24 * time.Hour

// Start saves a continuous backup rule for a file, directory, or glob and
// returns once the daemon saved it; listing and uploads run in the
// background. Starting the same path again with the same settings returns
// the saved rule, so call it on every start. Other settings for a saved path
// fail with rule_exists, and the error's Rule is the saved rule.
func (b *Backups) Start(
	ctx context.Context,
	path string,
	args *StartBackupArgs,
) (*BackupRule, error) {
	if args == nil {
		args = &StartBackupArgs{}
	}
	if err := validateStartBackup(path, args); err != nil {
		return nil, err
	}
	latency, err := millis(args.Latency, "latency")
	if err != nil {
		return nil, err
	}
	absolute, err := absolutePath(path)
	if err != nil {
		return nil, err
	}
	body := protocol.BackupRequest{
		LatencyMillis:          latency,
		Path:                   absolute,
		Name:                   args.Name,
		NamePrefix:             args.Prefix,
		Exclude:                args.Exclude,
		Watch:                  protocol.BackupRequestWatch(args.Watch),
		MaximumLocalDatabases:  args.MaximumLocalDatabases,
		OffloadRollbackJournal: args.OffloadRollbackJournal,
	}
	if args.OffloadDurability == DurabilityBucket {
		body.OffloadDurability = protocol.DurabilityBucket
	}
	var answer protocol.BackupRule
	if err := b.client.call(ctx, &callArgs{
		method: http.MethodPost,
		path:   "/v1/backup-rules/start",
		body:   body,
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	rule := backupRuleValue(&answer)
	return &rule, nil
}

// validateStartBackup checks what Start needs before anything is sent.
func validateStartBackup(path string, args *StartBackupArgs) error {
	if path == "" {
		return invalidArgument("backup needs a path")
	}
	if args.Name != "" && args.Prefix != "" {
		return invalidArgument("choose a name or a prefix")
	}
	if args.Latency > MaximumLatency {
		return invalidArgument("a backup latency must be at most 24h")
	}
	if args.Watch != "" && args.Watch != WatchMethodInotify && args.Watch != WatchMethodPoll {
		return invalidArgument("watch must be inotify or poll")
	}
	return validateOffloadDurability(args.OffloadDurability)
}

// Stop stops the single-file backup for an exact remote name on this machine.
func (b *Backups) Stop(ctx context.Context, name string) (*StopBackupResult, error) {
	if name == "" {
		return nil, invalidArgument("stopping a backup needs its database name")
	}
	return b.stop(ctx, protocol.StopBackupRequest{Name: name})
}

// StopRule stops a whole rule and its future listings using its saved ID.
func (b *Backups) StopRule(ctx context.Context, id string) (*StopBackupResult, error) {
	if id == "" {
		return nil, invalidArgument("stopping a backup rule needs its ID")
	}
	return b.stop(ctx, protocol.StopBackupRequest{RuleID: id})
}

func (b *Backups) stop(
	ctx context.Context,
	selector protocol.StopBackupRequest,
) (*StopBackupResult, error) {
	var answer protocol.StopBackupResult
	if err := b.client.call(ctx, &callArgs{
		method: http.MethodPost,
		path:   "/v1/backup-rules/stop",
		body:   selector,
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	return &StopBackupResult{LeasePending: answer.LeasePending}, nil
}

// List iterates every backup and failover rule on this machine, reading
// pages of the most the daemon returns at a time. It ends after yielding an
// error.
func (b *Backups) List(ctx context.Context) iter.Seq2[BackupRule, error] {
	return func(yield func(BackupRule, error) bool) {
		cursor := ""
		for {
			page, err := b.Page(ctx, &PageArgs{Cursor: cursor, Limit: maximumPageLimit})
			if err != nil {
				yield(BackupRule{}, err)
				return
			}
			for _, rule := range page.Items {
				if !yield(rule, nil) {
					return
				}
			}
			next, more := nextCursor(page.NextCursor, cursor)
			if !more {
				return
			}
			cursor = next
		}
	}
}

// Page returns one page of the backup and failover rules on this machine.
func (b *Backups) Page(ctx context.Context, args *PageArgs) (*Page[BackupRule], error) {
	if args == nil {
		args = &PageArgs{}
	}
	query, err := cursorQuery(args.Cursor, args.Limit)
	if err != nil {
		return nil, err
	}
	var answer protocol.BackupList
	if err := b.client.call(ctx, &callArgs{
		method: http.MethodGet,
		path:   "/v1/backup-rules/list?" + query,
		answer: &answer,
	}); err != nil {
		return nil, err
	}
	rules := make([]BackupRule, 0, len(answer.Rules))
	for index := range answer.Rules {
		rules = append(rules, backupRuleValue(&answer.Rules[index]))
	}
	return &Page[BackupRule]{Items: rules, NextCursor: answer.NextCursor}, nil
}

// BackupOnceArgs configures a foreground backup job.
type BackupOnceArgs struct {
	// Name is the exact remote name of a single file; the file name when empty.
	Name string
	// Prefix puts each backed-up file under this namespace.
	Prefix string
	// Durability is DurabilityServer, the default and enough in most cases,
	// or DurabilityBucket to wait for the bucket too.
	Durability Durability
	// Timeout bounds the job, which then fails with timeout. A job that does
	// not answer within Timeout plus 30 seconds is stopped.
	Timeout time.Duration
}

// Once backs a file, directory, or glob up once, in the foreground with the
// litebackup binary, for this session, and returns once the server, or the
// bucket with DurabilityBucket, holds it. Close ends a job in flight, as
// cancelling ctx does. A database another job or a continuous backup writes
// fails with busy.
func (b *Backups) Once(ctx context.Context, path string, args *BackupOnceArgs) error {
	c := b.client
	if c.isClosed() {
		return closedError()
	}
	if c.customSocket {
		return invalidArgument(
			"foreground backup needs a named session and cannot target SocketPath",
		)
	}
	backupContext, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.lifetime, cancel)
	defer stop()
	err := backupWithBinary(backupContext, &backupWithBinaryArgs{
		session:    c.session,
		binaryPath: c.binaryPath,
		apiKey:     c.apiKey,
		path:       path,
		backup:     args,
	})
	if ctx.Err() == nil && IsCode(err, CodeCancelled) && c.isClosed() {
		return closedError()
	}
	return err
}

// foregroundGrace is how long past its timeout a foreground job may run
// before it is stopped, so it can report its own timeout first.
var foregroundGrace = deadlineGrace

// stopGrace is how long a stopped foreground job has to exit after SIGTERM
// before it gets SIGKILL.
var stopGrace = 15 * time.Second

// stderrTail bounds how much of a failed job's error output a message keeps.
const stderrTail = 4096

// maximumFileDiagnostics is how many of the job's file diagnostics a failed
// backup's message lists.
const maximumFileDiagnostics = 20

// failureLines reads a job's error output line by line and keeps its
// structured error lines wherever they fall, however much log output lies
// between them: the first file diagnostics and the last line, the job's
// final report. It keeps the output's end for a job that wrote none.
type failureLines struct {
	pending     []byte
	diagnostics []Error
	last        *Error
	tail        []byte
}

// Write takes the next part of the job's error output.
func (f *failureLines) Write(output []byte) (int, error) {
	f.tail = append(f.tail, output...)
	if len(f.tail) > stderrTail {
		f.tail = f.tail[len(f.tail)-stderrTail:]
	}
	f.pending = append(f.pending, output...)
	for {
		end := bytes.IndexByte(f.pending, '\n')
		if end < 0 {
			break
		}
		f.parse(f.pending[:end])
		f.pending = f.pending[end+1:]
	}
	// A line this long is log output; only its end is kept, and it does not parse.
	if len(f.pending) > stderrPart {
		f.pending = f.pending[len(f.pending)-stderrPart:]
	}
	return len(output), nil
}

// stderrPart bounds an unfinished line failureLines keeps.
const stderrPart = 32 << 10

// parse keeps line when it is a structured error.
func (f *failureLines) parse(line []byte) {
	var diagnostic struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Field   string `json:"field"`
	}
	if json.Unmarshal(line, &diagnostic) != nil ||
		diagnostic.Code == "" || diagnostic.Message == "" {
		return
	}
	failure := Error{
		Code:    ErrorCode(diagnostic.Code),
		Message: diagnostic.Message,
		Field:   diagnostic.Field,
	}
	f.last = &failure
	// A file reported twice is listed once, so the limit counts distinct files.
	if len(f.diagnostics) < maximumFileDiagnostics &&
		!slices.ContainsFunc(f.diagnostics, func(diagnostic Error) bool {
			return diagnostic.Message == failure.Message
		}) {
		f.diagnostics = append(f.diagnostics, failure)
	}
}

// failure is the final report, followed by each file diagnostic the job
// printed before it, or nil when the job printed no structured error.
func (f *failureLines) failure() *Error {
	f.parse(f.pending)
	f.pending = nil
	if f.last == nil {
		return nil
	}
	final := *f.last
	listed := map[string]bool{final.Message: true}
	for _, diagnostic := range f.diagnostics {
		if listed[diagnostic.Message] {
			continue
		}
		listed[diagnostic.Message] = true
		final.Message += "\n" + diagnostic.Message
	}
	return &final
}

// backupWithBinaryArgs configures backupWithBinary: which job to run, and
// where and with what credential.
type backupWithBinaryArgs struct {
	// session names the session; the job's default when empty.
	session string
	// binaryPath is the litebackup binary; see resolveBinary when empty.
	binaryPath string
	// apiKey is set as LITEBACKUP_API_KEY when not empty; the job inherits
	// the environment's otherwise.
	apiKey string
	// path is the source to back up; required.
	path string
	// backup holds the caller's options; nil uses the defaults.
	backup *BackupOnceArgs
}

// backupWithBinary runs one foreground backup with the litebackup binary.
// nil args fail with invalid_argument, as a missing path does.
func backupWithBinary(ctx context.Context, args *backupWithBinaryArgs) error {
	if args == nil {
		args = &backupWithBinaryArgs{}
	}
	path := args.path
	backup := args.backup
	if backup == nil {
		backup = &BackupOnceArgs{}
	}
	if path == "" || (backup.Name != "" && backup.Prefix != "") ||
		strings.HasSuffix(backup.Name, "/") {
		return invalidArgument("expected a source and either a name or a prefix")
	}
	if backup.Timeout < 0 {
		return invalidArgument("the backup timeout must not be negative")
	}
	if backup.Durability != "" && backup.Durability != DurabilityServer &&
		backup.Durability != DurabilityBucket {
		return invalidArgument("backup durability must be server or bucket")
	}
	if args.apiKey == "" {
		if _, err := checkCredential(os.Getenv(APIKeyEnvironment)); err != nil {
			return err
		}
	}
	binary, err := resolveBinary(args.binaryPath)
	if err != nil {
		return err
	}
	commandArgs := []string{"backup", "--stdout-format", "json"}
	if args.session != "" {
		commandArgs = append(commandArgs, "--session", args.session)
	}
	if backup.Durability != "" {
		commandArgs = append(commandArgs, "--durability", string(backup.Durability))
	}
	if backup.Timeout > 0 {
		commandArgs = append(commandArgs, "--timeout", backup.Timeout.String())
	}
	commandArgs = append(commandArgs, "--", path)
	if backup.Name != "" {
		commandArgs = append(commandArgs, backup.Name)
	}
	if backup.Prefix != "" {
		commandArgs = append(commandArgs, strings.TrimSuffix(backup.Prefix, "/")+"/")
	}
	// The job answers its own timeout; the local deadline only ends a job
	// that never does.
	jobContext, cancel := ctx, context.CancelFunc(func() {})
	if backup.Timeout > 0 {
		jobContext, cancel = context.WithTimeout(ctx, backup.Timeout+foregroundGrace)
	}
	defer cancel()
	cmd := exec.CommandContext(jobContext, binary, commandArgs...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = stopGrace
	if args.apiKey != "" {
		cmd.Env = append(os.Environ(), APIKeyEnvironment+"="+args.apiKey)
	}
	lines := &failureLines{}
	cmd.Stderr = lines
	err = cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return &Error{Code: CodeCancelled, Message: "the backup was cancelled", Err: ctx.Err()}
	}
	if jobContext.Err() != nil {
		return &Error{
			Code:    CodeTimeout,
			Message: "the foreground backup did not finish within its timeout",
			Err:     context.DeadlineExceeded,
		}
	}
	var exited *exec.ExitError
	if !errors.As(err, &exited) {
		code := CodeLaunchFailed
		if errors.Is(err, exec.ErrNotFound) || binaryMissing(binary, err) {
			code = CodeBinaryNotFound
		}
		return &Error{
			Code:    code,
			Message: startFailureMessage(binary, err),
			Err:     err,
		}
	}
	// The job reports each file's error, the writer of a busy one included,
	// before its final report.
	finalFailure := lines.failure()
	if finalFailure != nil {
		return finalFailure
	}
	message := string(bytes.TrimSpace(lines.tail))
	if message == "" {
		message = "foreground backup failed with " + exited.ProcessState.String()
	}
	return &Error{Code: CodeBackupFailed, Message: message, Err: err}
}

// binaryMissing reports whether starting binary failed because no file is
// there. A start can fail with ENOENT while the file exists, when its script
// interpreter is missing; that file cannot run, which is launch_failed.
func binaryMissing(binary string, startErr error) bool {
	if !missingPath(startErr) {
		return false
	}
	_, err := os.Stat(binary)
	return missingPath(err)
}

// startFailureMessage says why starting binary failed. A file that is there
// but fails to start as missing cannot run: the interpreter its #! line
// names, or its dynamic loader, is not on this machine. The message names
// that line rather than repeating the file's path as if it were missing.
func startFailureMessage(binary string, startErr error) string {
	if !missingPath(startErr) || binaryMissing(binary, startErr) {
		return "starting " + binary + " failed: " + startErr.Error()
	}
	interpreterLine := scriptInterpreterLine(binary)
	if interpreterLine == "" {
		return "starting " + binary + " failed: it cannot run because " +
			"its interpreter or dynamic loader is not on this machine"
	}
	return "starting " + binary + " failed: it cannot run because " +
		"the interpreter its first line names is not on this machine: " + interpreterLine
}

// scriptInterpreterLine is the #! line that starts the file at path, or ""
// when it starts with none or cannot be read.
func scriptInterpreterLine(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	start := make([]byte, 256)
	count, _ := io.ReadFull(file, start)
	firstLine, _, _ := strings.Cut(string(start[:count]), "\n")
	if !strings.HasPrefix(firstLine, "#!") {
		return ""
	}
	return strings.TrimSpace(firstLine)
}
