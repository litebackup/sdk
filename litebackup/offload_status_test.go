package litebackup

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"net/http"
	"os"
	"testing"
)

// TestConnectDuringOffload accepts the shared status fixture with an
// unfinished offload, and leaves the database status available to callers.
func TestConnectDuringOffload(t *testing.T) {
	content, err := os.ReadFile("../testdata/contract/requests/status-page.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Response jsontext.Value `json:"response"`
	}
	if err := json.Unmarshal(content, &fixture); err != nil {
		t.Fatal(err)
	}
	daemon := newFakeDaemon(t)
	daemon.route("GET /v1/status/get", func(*fakeRequest) (int, any) {
		return http.StatusOK, fixture.Response
	})
	client, err := Connect(t.Context(), &ConnectArgs{SocketPath: daemon.socket})
	if err != nil {
		t.Fatalf("Connect() = %v, want success during offload", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	shown, err := client.Session.Status(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(shown.Databases) != 1 || shown.Databases[0].State != StateOffloading {
		t.Fatalf("Status() = %+v, want offloading database", shown)
	}
}
