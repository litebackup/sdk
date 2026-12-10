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

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
)

// TestContractNullableValues reads null and zero wire values into the one
// "none" each result field has, and keeps an empty event name or path apart
// from an absent one.
func TestContractNullableValues(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(contractRoot, "responses", "nullable-values.json"))
	if err != nil {
		t.Fatal(err)
	}
	type nullableResponses struct {
		Writer protocol.Writer `json:"writer"`
		Event  protocol.Event  `json:"event"`
	}
	var decoded struct {
		Null nullableResponses `json:"null"`
		Zero nullableResponses `json:"zero"`
	}
	if err := json.Unmarshal(content, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, variant := range []struct {
		name      string
		responses nullableResponses
	}{
		{name: "null", responses: decoded.Null},
		{name: "zero", responses: decoded.Zero},
	} {
		writer := writerValue(&variant.responses.Writer)
		if writer.LeaseRemaining != 0 || !writer.LockAcquired.IsZero() ||
			writer.WriterMachineLabel != nil {
			t.Errorf("%s writer = %+v, want zero fields", variant.name, writer)
		}
		event := eventValue(&variant.responses.Event)
		if event.Role != "" {
			t.Errorf("%s event role = %q, want empty", variant.name, event.Role)
		}
	}
	absent, zero := eventValue(&decoded.Null.Event), eventValue(&decoded.Zero.Event)
	if absent.Name != nil || absent.Path != nil {
		t.Fatalf("null event = %+v, want nil name and path", absent)
	}
	if zero.Name == nil || *zero.Name != "" || zero.Path == nil || *zero.Path != "" {
		t.Fatalf("zero event = %+v, want empty name and path", zero)
	}
}

// TestNullableResponseFamilies decodes null and zero for every nullable
// response family into the wire types the results are read from.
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
		"event":                protocol.Event{},
		"synced_state":         protocol.SyncedState{},
		"archived_version":     protocol.ArchivedVersion{},
		"database_status":      protocol.DatabaseStatus{},
		"status":               protocol.Status{},
		"database_status_list": protocol.DatabaseStatusList{},
		"restorable_version":   protocol.RestorableVersion{},
		"version_list":         protocol.VersionList{},
		"release_result":       protocol.ReleaseResult{},
		"writer":               protocol.Writer{},
		"backup_list":          protocol.BackupList{},
		"replica_result":       protocol.ReplicaResult{},
		"replica_list":         protocol.ReplicaList{},
		"event_list":           protocol.EventList{},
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

// TestContractOlderDaemon reads answers without the nullable fields paused
// and full_scans, as a daemon gives before a release adds them, as null.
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
	version := "2.0.0"
	answer := func(request receivedRequest) (int, string, []byte) {
		if request.Path == "/v1/status/get" {
			return http.StatusOK, "application/json", fixture.Status
		}
		return http.StatusOK, "application/json", fixture.DatabaseStatus
	}
	client := newMemoryContractDaemon(t, &version, answer).connect(t)
	status, err := client.Session.Status(t.Context(), nil)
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
	database, err := client.Databases.Get(t.Context(), "app.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if database.FullScans != nil {
		t.Fatalf("full scans = %+v, want nil", database.FullScans)
	}
}
