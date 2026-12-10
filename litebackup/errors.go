package litebackup

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"strconv"
	"strings"

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
)

// ErrorCode is what went wrong, in one word: a code the daemon answers with,
// or one the SDK raises itself. A code this SDK does not know is kept as the
// string.
type ErrorCode string

// Codes the SDK raises itself. Their Status is 0.
const (
	// CodeInvalidArgument means an argument failed local validation; nothing was sent.
	CodeInvalidArgument ErrorCode = specCodeInvalidArgument
	// CodeBinaryNotFound means no litebackup binary was found to start the daemon or a foreground
	// backup.
	CodeBinaryNotFound ErrorCode = "binary_not_found"
	// CodeLaunchFailed means litebackup launch ran and failed.
	CodeLaunchFailed ErrorCode = specCodeLaunchFailed
	// CodeDrainRequired means litebackup launch refused APIKey, a credential
	// other than the one the session's client took its write locks with:
	// a shutdown with the current credential releases them first.
	CodeDrainRequired ErrorCode = specCodeDrainRequired
	// CodeConnectionFailed means the socket refused the connection or closed it mid-call.
	CodeConnectionFailed ErrorCode = "connection_failed"
	// CodeDaemonUnsupported means the daemon is older than MinimumDaemonVersion.
	CodeDaemonUnsupported ErrorCode = "daemon_unsupported"
	// CodeCancelled means the caller cancelled the wait; the daemon may still finish the operation.
	CodeCancelled ErrorCode = specCodeCancelled
	// CodeClosed means the client was closed.
	CodeClosed ErrorCode = "closed"
	// CodeInvalidResponse means the daemon answered 200 with a body the SDK cannot decode.
	CodeInvalidResponse ErrorCode = "invalid_response"
	// CodeLeaseCleanupFailed means a pool could not close or release a leased
	// database; the error's LeaseCleanup says which step failed.
	CodeLeaseCleanupFailed ErrorCode = "lease_cleanup_failed"
	// CodeBackupFailed means a foreground backup failed without a code of
	// its own; the message is the end of the job's error output.
	CodeBackupFailed ErrorCode = "backup_failed"
)

// Codes the daemon answers with. Codes not listed here are kept verbatim too.
const (
	// CodeBusy means another job or a continuous backup holds a foreground backup's writer lock.
	CodeBusy ErrorCode = specCodeBusy
	// CodeChanged means an offload or acquire was refused because the local
	// file changed under it.
	CodeChanged ErrorCode = specCodeChanged
	// CodeClientUnsupported means the server needs a newer daemon on this machine.
	CodeClientUnsupported ErrorCode = specCodeClientUnsupported
	// CodeConflict means this machine's file holds writes the server lacks;
	// it is left as it is.
	CodeConflict ErrorCode = specCodeConflict
	// CodeCursorExpired means an events cursor is older than the oldest event
	// the daemon keeps; a watch ends with it, and the caller picks a new cursor.
	CodeCursorExpired ErrorCode = specCodeCursorExpired
	// CodeFileExists means the file a restore or an acquire would write, or a
	// journal file beside it, already exists.
	CodeFileExists ErrorCode = specCodeFileExists
	// CodeForbidden means the machine's key may not do this.
	CodeForbidden ErrorCode = specCodeForbidden
	// CodeIntegrity means a version's bucket objects, or the restored
	// database, failed an integrity check.
	CodeIntegrity ErrorCode = specCodeIntegrity
	// CodeInternal means the daemon or the server failed unexpectedly.
	CodeInternal ErrorCode = specCodeInternal
	// CodeLimitExceeded means a request went past one of the daemon's limits.
	CodeLimitExceeded ErrorCode = specCodeLimitExceeded
	// CodeLockLost means this machine lost the database's write lock: another
	// machine acquired it or an admin broke it. The copy is conflicted, its
	// file as it was.
	CodeLockLost ErrorCode = specCodeLockLost
	// CodeLockUnavailable means another machine holds the database's write lock.
	CodeLockUnavailable ErrorCode = specCodeLockUnavailable
	// CodeMethodNotAllowed means the route does not take the request's method.
	CodeMethodNotAllowed ErrorCode = specCodeMethodNotAllowed
	// CodeNotConfigured means the server waits for setup.
	CodeNotConfigured ErrorCode = specCodeNotConfigured
	// CodeNotDurable means an offload waits until the server, or the bucket,
	// holds the synced version.
	CodeNotDurable ErrorCode = specCodeNotDurable
	// CodeNotFound means the database or rule does not exist.
	CodeNotFound ErrorCode = specCodeNotFound
	// CodePlanLimit means the server's plan has no room for another database.
	CodePlanLimit ErrorCode = specCodePlanLimit
	// CodeRateLimited means the server limits requests and asks to be tried later.
	CodeRateLimited ErrorCode = specCodeRateLimited
	// CodeRuleDatabase means a backup rule on this machine keeps the database
	// and its write lock, so it cannot be released; stop its backup instead.
	CodeRuleDatabase ErrorCode = specCodeRuleDatabase
	// CodeRuleExists means the path already has a backup rule with other
	// settings; Error.Rule returns the saved rule.
	CodeRuleExists ErrorCode = specCodeRuleExists
	// CodeSDKUnsupported means this SDK is older than the daemon accepts.
	CodeSDKUnsupported ErrorCode = specCodeSDKUnsupported
	// CodeStillOpen means a process still has the database open, so it cannot be released.
	CodeStillOpen ErrorCode = specCodeStillOpen
	// CodeTimeout means the operation's timeout ran out.
	CodeTimeout ErrorCode = specCodeTimeout
	// CodeUnauthenticated means this machine has not joined a server, or the
	// server no longer accepts its key.
	CodeUnauthenticated ErrorCode = specCodeUnauthenticated
	// CodeUnavailable means the server, the bucket, or the daemon could not
	// finish the operation for now, such as a drain that left databases.
	CodeUnavailable ErrorCode = specCodeUnavailable
	// CodeWrongServer means the server this machine reached is not the one
	// its session joined, or does not own the database.
	CodeWrongServer ErrorCode = specCodeWrongServer
)

// Error is every failure the SDK returns: the daemon's answer, or an error
// the SDK raised itself with Status 0.
type Error struct {
	// Code is the daemon's code verbatim, or one of the Code constants.
	Code    ErrorCode
	Message string
	// Status is the HTTP status of the answer, or 0 for errors the SDK raised.
	Status int
	// RequestID is the ID to quote when reporting a problem: the answer's
	// request_id, else its Litebackup-Request-ID header, else "".
	RequestID string
	// Field is the request field at fault, or "" for none.
	Field string
	// Err is the underlying error, such as the context's error for cancelled.
	Err error
	// LeaseCleanup is the close or release that failed, on a
	// lease_cleanup_failed error from a pool, and nil on every other error.
	LeaseCleanup *LeaseCleanup

	// attributes holds the answer's other fields that are not null, under
	// their wire names; rule decodes the one rule_exists carries.
	attributes map[string]any
	rule       *BackupRule
}

// Error returns the code and message.
func (e *Error) Error() string {
	return string(e.Code) + ": " + e.Message
}

// Unwrap returns the underlying error.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Rule is the saved rule a rule_exists answer carries, or nil.
func (e *Error) Rule() *BackupRule {
	if e == nil {
		return nil
	}
	return e.rule
}

// IsCode reports whether the first *Error in err's chain, as errors.As
// finds it through %w wrapping and errors.Join, has the given code. A code
// this SDK does not list matches by its string.
func IsCode(err error, code ErrorCode) bool {
	var found *Error
	return errors.As(err, &found) && found != nil && found.Code == code
}

// invalidArgument returns the error for a failed local check.
func invalidArgument(message string) *Error {
	return &Error{Code: CodeInvalidArgument, Message: message}
}

// responseError decodes a non-200 answer: a JSON object's code, message, and
// remaining fields that are not null, or http_<status> with the body's text.
// Any JSON object gives its request_id and field, with a code or without one.
// requestIDHeader is the Litebackup-Request-ID response header, used when the
// body has no request_id or an empty one; an empty ID is none.
func responseError(httpStatus int, requestIDHeader string, content []byte) *Error {
	answered := &Error{
		Code:       ErrorCode("http_" + strconv.Itoa(httpStatus)),
		Message:    strings.TrimSpace(string(content)),
		Status:     httpStatus,
		RequestID:  requestIDHeader,
		attributes: map[string]any{},
	}
	var fields map[string]jsontext.Value
	if json.Unmarshal(content, &fields) != nil || fields == nil {
		return answered
	}
	var requestID, field string
	if json.Unmarshal(fields["request_id"], &requestID) == nil && requestID != "" {
		answered.RequestID = requestID
	}
	if json.Unmarshal(fields["field"], &field) == nil {
		answered.Field = field
	}
	var code, message string
	codeErr := json.Unmarshal(fields["code"], &code)
	messageErr := json.Unmarshal(fields["message"], &message)
	if codeErr != nil || code == "" {
		if messageErr == nil {
			answered.Message = message
		}
		return answered
	}
	answered.Code = ErrorCode(code)
	answered.Message = message
	for key, raw := range fields {
		if key == "code" || key == "message" || key == "request_id" || key == "field" {
			continue
		}
		var decoded any
		if json.Unmarshal(raw, &decoded) == nil && decoded != nil {
			answered.attributes[key] = decoded
		}
	}
	var rule protocol.BackupRule
	if answered.attributes["rule"] != nil && json.Unmarshal(fields["rule"], &rule) == nil {
		saved := backupRuleValue(&rule)
		answered.rule = &saved
	}
	return answered
}
