package litebackup

import "testing"

// TestErrorCodeWireValues checks that the ErrorCode constants keep the wire
// values the daemon answers with.
func TestErrorCodeWireValues(t *testing.T) {
	codes := map[ErrorCode]string{
		CodeBusy:            "busy",
		CodeCancelled:       "cancelled",
		CodeFileExists:      "file_exists",
		CodeLockUnavailable: "lock_unavailable",
		CodeInvalidArgument: "invalid_argument",
		CodeNotFound:        "not_found",
		CodeRuleExists:      "rule_exists",
		CodeSDKUnsupported:  "sdk_unsupported",
		CodeStillOpen:       "still_open",
		CodeTimeout:         "timeout",
	}
	for code, expectedWireCode := range codes {
		if string(code) != expectedWireCode {
			t.Errorf("%s is %q", expectedWireCode, code)
		}
	}
}
