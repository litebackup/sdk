package litebackup

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestContractNullableValues preserves null separately from zero and empty values.
func TestContractNullableValues(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(contractRoot, "responses", "nullable-values.json"))
	if err != nil {
		t.Fatal(err)
	}
	type nullableResponses struct {
		Writer Writer `json:"writer"`
		Event  Event  `json:"event"`
	}
	var decoded struct {
		Null nullableResponses `json:"null"`
		Zero nullableResponses `json:"zero"`
	}
	if err := json.Unmarshal(content, &decoded); err != nil {
		t.Fatal(err)
	}
	absent, zero := decoded.Null, decoded.Zero
	if absent.Writer.LeaseRemainingMillis != nil || absent.Writer.LockAcquired != nil ||
		absent.Event.Name != nil || absent.Event.Role != nil || absent.Event.Path != nil {
		t.Fatalf("null values = %+v %+v, want nil fields", absent.Writer, absent.Event)
	}
	if zero.Writer.LeaseRemainingMillis == nil || *zero.Writer.LeaseRemainingMillis != 0 ||
		zero.Writer.LockAcquired == nil || !zero.Writer.LockAcquired.IsZero() ||
		zero.Event.Name == nil || *zero.Event.Name != "" ||
		zero.Event.Role == nil || *zero.Event.Role != "" ||
		zero.Event.Path == nil || *zero.Event.Path != "" {
		t.Fatalf("zero values = %+v %+v, want non-nil zero fields", zero.Writer, zero.Event)
	}
}

// TestNullableResponseFamilies decodes null and zero for every nullable response family.
func TestNullableResponseFamilies(t *testing.T) {
	content, err := os.ReadFile("../testdata/contract/responses/nullable-values.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]map[string]jsontext.Value
	if err := json.Unmarshal(content, &fixture); err != nil {
		t.Fatal(err)
	}
	models := map[string]any{
		"event":                Event{},
		"synced_state":         SyncedState{},
		"archived_version":     ArchivedVersion{},
		"database_status":      DatabaseStatus{},
		"status":               Status{},
		"database_status_list": DatabaseStatusList{},
		"restorable_version":   RestorableVersion{},
		"version_list":         VersionList{},
		"release_result":       ReleaseResult{},
		"writer":               Writer{},
		"backup_list":          BackupList{},
		"replica_result":       ReplicaResult{},
		"replica_list":         ReplicaList{},
		"event_list":           EventList{},
	}
	for name, model := range models {
		t.Run(name, func(t *testing.T) {
			for _, variant := range []string{"null", "zero"} {
				encoded, found := fixture[variant][name]
				if !found {
					t.Fatalf("missing %s.%s", variant, name)
				}
				response := reflect.New(reflect.TypeOf(model))
				if err := json.Unmarshal(encoded, response.Interface()); err != nil {
					t.Fatal(err)
				}
				var fields map[string]jsontext.Value
				if err := json.Unmarshal(encoded, &fields); err != nil {
					t.Fatal(err)
				}
				for index := range response.Elem().NumField() {
					field := response.Elem().Field(index)
					if field.Kind() != reflect.Pointer {
						continue
					}
					fieldName, _, _ := strings.Cut(
						response.Elem().Type().Field(index).Tag.Get("json"),
						",",
					)
					expected := reflect.New(field.Type())
					if err := json.Unmarshal(fields[fieldName], expected.Interface()); err != nil {
						t.Fatal(err)
					}
					if (variant == "null") != field.IsNil() ||
						!reflect.DeepEqual(field.Interface(), expected.Elem().Interface()) {
						t.Errorf("%s.%s.%s = %v, want %s", variant, name, fieldName,
							field.Interface(), fields[fieldName])
					}
				}
			}
		})
	}
}

// TestContractOlderDaemon reads a 1.21 daemon's answers, which leave out the
// fields 1.22 added, as null.
func TestContractOlderDaemon(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(contractRoot, "responses", "older-daemon.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Status         jsontext.Value `json:"status"`
		DatabaseStatus jsontext.Value `json:"database_status"`
		Expected       struct {
			Paused    *string          `json:"paused"`
			FullScans *[]FullScanCount `json:"full_scans"`
		} `json:"expected"`
	}
	if err := json.Unmarshal(content, &fixture); err != nil {
		t.Fatal(err)
	}
	version := "1.21.3"
	answer := func(request receivedRequest) (int, string, []byte) {
		if request.Path == "/v1/status/show" {
			return http.StatusOK, "application/json", fixture.Status
		}
		return http.StatusOK, "application/json", fixture.DatabaseStatus
	}
	client := newMemoryContractDaemon(t, &version, answer).connect(t)
	status, err := client.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if fixture.Expected.Paused != nil || fixture.Expected.FullScans != nil {
		t.Fatalf("expected = %+v, want null", fixture.Expected)
	}
	if status.Paused != nil || len(status.Databases) != 1 ||
		status.Databases[0].FullScans != nil {
		t.Fatalf("status = %+v, want paused and full scans nil", status)
	}
	database, err := client.Database(t.Context(), "app.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if database.FullScans != nil {
		t.Fatalf("full scans = %+v, want nil", *database.FullScans)
	}
}
