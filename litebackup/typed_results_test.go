package litebackup

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/protocol"
)

// TestContractTypedValues decodes responses/typed-values.json's cases into
// the result types and checks their Go values.
func TestContractTypedValues(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(contractRoot, "responses", "typed-values.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Model  string                    `json:"model"`
			Body   jsontext.Value            `json:"body"`
			Expect map[string]jsontext.Value `json:"expect"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(content, &fixture); err != nil {
		t.Fatal(err)
	}
	for index, typedCase := range fixture.Cases {
		var fields map[string]any
		switch typedCase.Model {
		case "Writer":
			writer := decodeWire(t, typedCase.Body, writerValue)
			fields = map[string]any{
				"lease_remaining":      writer.LeaseRemaining,
				"lease_expires":        writer.LeaseExpires,
				"writer_machine_label": writer.WriterMachineLabel,
			}
		case "DatabaseStatus":
			database := decodeWire(t, typedCase.Body, databaseStatusValue)
			fields = map[string]any{
				"role":               string(database.Role),
				"state":              string(database.State),
				"draining":           database.Draining,
				"maintenance":        database.Maintenance,
				"offload_on_release": database.OffloadOnRelease,
			}
		case "Event":
			event := decodeWire(t, typedCase.Body, eventValue)
			fields = map[string]any{
				"type": string(event.Type),
				"role": string(event.Role),
				"time": event.Time,
			}
		case "WriterReadiness":
			readiness := decodeWire(
				t,
				typedCase.Body,
				func(wire *protocol.WriterReadiness) WriterReadiness {
					return writerReadinessValue(wire)
				},
			)
			fields = map[string]any{
				"ready":           readiness.Ready,
				"reason":          string(readiness.Reason),
				"lease_remaining": readiness.LeaseRemaining,
			}
		default:
			t.Fatalf("case %d: no Go mapping for %s", index, typedCase.Model)
		}
		for key, expected := range typedCase.Expect {
			actual, mapped := fields[key]
			if !mapped {
				t.Fatalf("case %d: %s.%s has no Go mapping", index, typedCase.Model, key)
			}
			if problem := typedValueProblem(actual, expected); problem != "" {
				t.Errorf("case %d: %s.%s %s", index, typedCase.Model, key, problem)
			}
		}
	}
}

// typedValueProblem compares a Go value with a typed-values expectation and
// says how they differ, or returns "".
func typedValueProblem(actual any, expected jsontext.Value) string {
	var decoded any
	if err := json.Unmarshal(expected, &decoded); err != nil {
		return err.Error()
	}
	// An enum got this SDK does not know is kept as the string.
	unknownEnum, isUnknownEnum := decoded.(map[string]any)
	if isUnknownEnum {
		decoded = unknownEnum["wire"]
	}
	switch got := actual.(type) {
	case time.Duration:
		if decoded == nil {
			return problemUnless(got == 0, got, "none")
		}
		duration, err := time.ParseDuration(decoded.(string))
		return problemUnless(err == nil && got == duration, got, decoded)
	case time.Time:
		if decoded == nil {
			return problemUnless(got.IsZero(), got, "none")
		}
		moment, err := time.Parse(time.RFC3339, decoded.(string))
		return problemUnless(err == nil && got.Equal(moment), got, decoded)
	case *string:
		if decoded == nil {
			return problemUnless(got == nil, got, "nil")
		}
		return problemUnless(got != nil && *got == decoded, got, decoded)
	case string:
		if decoded == nil {
			return problemUnless(got == "", got, "none")
		}
		return problemUnless(got == decoded, got, decoded)
	case bool:
		return problemUnless(got == decoded, got, decoded)
	}
	return "has no comparison"
}

// problemUnless describes a mismatch unless matched.
func problemUnless(matched bool, actual any, expected any) string {
	if matched {
		return ""
	}
	pointer, isPointer := actual.(*string)
	if isPointer && pointer != nil {
		actual = *pointer
	}
	return fmt.Sprintf("is %v, want %v", actual, expected)
}
