package litebackup

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestClosedSetsCoverTheSpec checks that every value the spec gives a closed
// set has a constant of the public type, so a caller never compares against a
// bare string the package does not name.
func TestClosedSetsCoverTheSpec(t *testing.T) {
	publicTypes := map[string]string{
		"AcquireResultDecision":         "AcquireDecision",
		"BackupRequestWatch":            "WatchMethod",
		"DatabaseStatusRole":            "Role",
		"DatabaseStatusState":           "DatabaseState",
		"Durability":                    "Durability",
		"ErrorCode":                     "ErrorCode",
		"EventType":                     "EventType",
		"ReadinessReason":               "ReadinessReason",
		"ReplicaRequestWriteProtection": "WriteProtection",
		"ShutdownRequestDurability":     "Durability",
	}
	wire := typedConstants(t, []string{filepath.Join("internal", "protocol", "protocol.gen.go")})
	for wireType := range wire {
		if _, found := publicTypes[wireType]; !found {
			t.Errorf("the spec's closed set %s has no public type", wireType)
		}
	}
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	sources = slices.DeleteFunc(sources, func(path string) bool {
		return strings.HasSuffix(path, "_test.go")
	})
	public := typedConstants(t, sources)
	for wireType, publicType := range publicTypes {
		if len(wire[wireType]) == 0 {
			t.Errorf("the spec has no closed set %s", wireType)
		}
		for _, wireValue := range wire[wireType] {
			if !slices.Contains(public[publicType], wireValue) {
				t.Errorf("%s %q has no %s constant", wireType, wireValue, publicType)
			}
		}
	}
}

// typedConstants returns the string values of the exported constants the
// files declare, by their declared type. A value may be another constant in
// the same files, such as an unexported spec code.
func typedConstants(t *testing.T, paths []string) map[string][]string {
	t.Helper()
	files := token.NewFileSet()
	texts := map[string]string{}
	typed := map[string][]string{}
	var named []*ast.ValueSpec
	for _, path := range paths {
		file, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, declaration := range file.Decls {
			general, isGeneral := declaration.(*ast.GenDecl)
			if !isGeneral || general.Tok != token.CONST {
				continue
			}
			for _, spec := range general.Specs {
				constant := spec.(*ast.ValueSpec)
				if len(constant.Names) != 1 || len(constant.Values) != 1 {
					continue
				}
				literal, isLiteral := constant.Values[0].(*ast.BasicLit)
				if isLiteral && literal.Kind == token.STRING {
					text, err := strconv.Unquote(literal.Value)
					if err != nil {
						t.Fatal(err)
					}
					texts[constant.Names[0].Name] = text
				}
				named = append(named, constant)
			}
		}
	}
	for _, constant := range named {
		typeName, isNamed := constant.Type.(*ast.Ident)
		if !isNamed || !constant.Names[0].IsExported() {
			continue
		}
		text, found := texts[constant.Names[0].Name]
		reference, isReference := constant.Values[0].(*ast.Ident)
		if isReference {
			text, found = texts[reference.Name]
		}
		if found {
			typed[typeName.Name] = append(typed[typeName.Name], text)
		}
	}
	return typed
}
