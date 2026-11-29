package litebackup

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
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
