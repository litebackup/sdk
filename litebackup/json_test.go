package litebackup

import (
	json "encoding/json/v2"
	"net/http"
	"testing"

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
)

// TestResponseJSONNames checks exact matching and duplicate rejection while
// preserving the SDK contract that unknown response fields are ignored.
func TestResponseJSONNames(t *testing.T) {
	for _, test := range []struct {
		name     string
		document string
		database string
		invalid  bool
	}{
		{name: "unknown field", document: `{"name":"main","future":true}`, database: "main"},
		{name: "exact case", document: `{"Name":"main"}`},
		{name: "duplicate", document: `{"name":"main","name":"second"}`, invalid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			version := MinimumDaemonVersion
			daemon := newMemoryContractDaemon(
				t, &version,
				func(receivedRequest) (int, string, []byte) {
					return http.StatusOK, "application/json", []byte(test.document)
				},
			)
			database, err := daemon.connect(t).Databases.Get(t.Context(), "main")
			if test.invalid {
				if !IsCode(err, CodeInvalidResponse) {
					t.Fatalf("Database error = %v, want invalid_response", err)
				}
				return
			}
			if err != nil || database == nil || database.Name != test.database {
				t.Fatalf(
					"Database = %+v, %v, want name %q and nil error",
					database, err, test.database,
				)
			}
		})
	}
}

// TestRequestJSONBytes pins optional zero omission, a supplied zero umask,
// and JSON v2's literal HTML characters in a request string.
func TestRequestJSONBytes(t *testing.T) {
	umask := int32(0)
	encoded, err := json.Marshal(protocol.AcquireRequest{Name: "<main>&", Umask: &umask})
	if err != nil {
		t.Fatalf("marshal acquire error = %v, want nil", err)
	}
	const want = `{"name":"<main>&","umask":0}`
	if string(encoded) != want {
		t.Errorf("acquire JSON = %s, want %s", encoded, want)
	}
}

// TestRestoreRevertOmitZeroTime pins requests that select a version without a time.
func TestRestoreRevertOmitZeroTime(t *testing.T) {
	for _, test := range []struct {
		name    string
		request any
		want    string
	}{
		{
			name:    "restore",
			request: protocol.RestoreRequest{Name: "main", Path: "/restored.sqlite", Version: 7},
			want:    `{"name":"main","path":"/restored.sqlite","version":7}`,
		},
		{
			name:    "revert",
			request: protocol.RevertRequest{Name: "main", Version: 7},
			want:    `{"name":"main","version":7}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			encoded, err := json.Marshal(test.request)
			if err != nil || string(encoded) != test.want {
				t.Fatalf("request JSON = %s, %v, want %s and nil error", encoded, err, test.want)
			}
		})
	}
}
