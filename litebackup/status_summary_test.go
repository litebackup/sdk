package litebackup

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"net/http"
	"reflect"
	"testing"
)

// TestContractStatusSummary checks decoded counts through the public SDK call.
func TestContractStatusSummary(t *testing.T) {
	type summaryFixture struct {
		Response jsontext.Value `json:"response"`
	}
	fixtures := contractFixtures[summaryFixture](t, "requests", "/")
	for _, name := range []string{"status-summary-empty", "status-summary-mixed"} {
		t.Run(name, func(t *testing.T) {
			fixture := fixtures[name]
			daemon := newContractDaemon(
				t,
				new(MinimumDaemonVersion),
				func(request receivedRequest) (int, string, []byte) {
					if request.Path != "/v1/status/get-summary" {
						t.Errorf("path = %q, want summary", request.Path)
					}
					return http.StatusOK, "application/json", fixture.Response
				},
			)
			summary, err := daemon.connect(t).Session.Summary(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			decoded := map[string]int64{
				"total":            summary.Total,
				"pending_count":    summary.PendingCount,
				"syncing_count":    summary.SyncingCount,
				"retrying_count":   summary.RetryingCount,
				"synced_count":     summary.SyncedCount,
				"waiting_count":    summary.WaitingCount,
				"offloading_count": summary.OffloadingCount,
				"offloaded_count":  summary.OffloadedCount,
				"stopped_count":    summary.StoppedCount,
				"conflicted_count": summary.ConflictedCount,
				"error_count":      summary.ErrorCount,
			}
			var expected map[string]int64
			if err := json.Unmarshal(fixture.Response, &expected); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(decoded, expected) {
				t.Fatalf("summary = %v, want %v", decoded, expected)
			}
		})
	}
}
