package litebackup

import (
	json "encoding/json/v2"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// sdkNames is testdata/contract/names/sdk-names.json: the name of each
// operation and type in every SDK.
type sdkNames struct {
	Operations []struct {
		Operation string `json:"operation"`
		// Go is Group.Method for a method of one of the Client's groups,
		// Failover.Method for a method of the failover handle, and a bare
		// name for a package function.
		Go string `json:"go"`
	} `json:"operations"`
	Types []string `json:"types"`
	// Spellings are the concepts each language spells its own way: Go's is
	// Type.Name for a field or method of an exported type, a bare name for a
	// package-level export, or null where Go has none.
	Spellings []map[string]*string `json:"spellings"`
	// Removed lists, per language, the 1.x names 2.0.0 must not have.
	Removed map[string][]string `json:"removed"`
}

// readSDKNames reads the cross-SDK name fixture.
func readSDKNames(t *testing.T) *sdkNames {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(contractRoot, "names", "sdk-names.json"))
	if err != nil {
		t.Fatal(err)
	}
	var names sdkNames
	if err := json.Unmarshal(text, &names); err != nil {
		t.Fatal(err)
	}
	return &names
}

// TestSDKNames checks the Go SDK against the names every SDK shares: every
// listed operation is a method of a Client group, of the failover handle, or
// a package function; every listed type is exported; and every operation a
// contract fixture runs is listed.
func TestSDKNames(t *testing.T) {
	names := readSDKNames(t)
	clientType := reflect.TypeFor[Client]()
	declared := exportedDeclarations(t)
	listed := map[string]bool{}
	for _, operation := range names.Operations {
		listed[operation.Operation] = true
		group, method, isMethod := strings.Cut(operation.Go, ".")
		if !isMethod {
			if !declared.functions[operation.Go] {
				t.Errorf("%s: the package has no function %s", operation.Operation, operation.Go)
			}
			continue
		}
		receiver := reflect.TypeFor[*Failover]()
		if group != "Failover" {
			field, found := clientType.FieldByName(group) // vocabulary:allow reflect's name
			if !found || !field.IsExported() {
				t.Errorf("%s: Client has no group %s", operation.Operation, group)
				continue
			}
			receiver = field.Type
		}
		if _, found := receiver.MethodByName(method); !found {
			t.Errorf("%s: %s has no method %s", operation.Operation, receiver, method)
		}
	}
	for _, typeName := range names.Types {
		if !declared.types[typeName] {
			t.Errorf("the package exports no type %s", typeName)
		}
	}
	for _, spelling := range names.Spellings {
		name := spelling["go"]
		if name != nil && !declared.has(*name) {
			t.Errorf("%s: the package has no %s", *spelling["concept"], *name)
		}
	}
	if len(names.Removed["go"]) == 0 {
		t.Error("sdk-names.json lists no removed Go names")
	}
	for _, name := range names.Removed["go"] {
		if declared.has(name) {
			t.Errorf("the package still has %s, which 2.0.0 removed", name)
		}
	}
	fixturePaths, err := filepath.Glob(filepath.Join(contractRoot, "*", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, fixturePath := range fixturePaths {
		text, err := os.ReadFile(fixturePath)
		if err != nil {
			t.Fatal(err)
		}
		var fixture struct {
			Operation string `json:"operation"`
		}
		// Fixtures that are not one JSON object, and fixtures without an
		// operation, run no operation.
		if json.Unmarshal(text, &fixture) != nil || fixture.Operation == "" {
			continue
		}
		if !listed[fixture.Operation] {
			t.Errorf(
				"%s runs %s, which sdk-names.json does not list",
				filepath.Base(fixturePath),
				fixture.Operation,
			)
		}
	}
}

// packageDeclarations are the exported names a package declares.
type packageDeclarations struct {
	types     map[string]bool
	functions map[string]bool
	// values are the exported package-level variables and constants.
	values map[string]bool
	// fieldsAndMethods are the exported fields and methods of each type, as
	// Type.Name.
	fieldsAndMethods map[string]bool
}

// has reports whether the package declares name: Type.Name for a field or
// method, or a bare name for a type, function, variable, or constant.
func (d *packageDeclarations) has(name string) bool {
	if strings.Contains(name, ".") {
		return d.fieldsAndMethods[name]
	}
	return d.types[name] || d.functions[name] || d.values[name]
}

// receiverName is the type name of a method's receiver, without a pointer
// or type parameters.
func receiverName(expression ast.Expr) string {
	switch receiver := expression.(type) {
	case *ast.StarExpr:
		return receiverName(receiver.X)
	case *ast.IndexExpr:
		return receiverName(receiver.X)
	case *ast.IndexListExpr:
		return receiverName(receiver.X)
	case *ast.Ident:
		return receiver.Name
	}
	return ""
}

// exportedDeclarations lists the exported types and package functions the
// package declares.
func exportedDeclarations(t *testing.T) *packageDeclarations {
	t.Helper()
	files := token.NewFileSet()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("list Go sources error = %v, want nil", err)
	}
	declared := &packageDeclarations{
		types:            map[string]bool{},
		functions:        map[string]bool{},
		values:           map[string]bool{},
		fieldsAndMethods: map[string]bool{},
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s error = %v, want nil", path, err)
		}
		for _, declaration := range file.Decls {
			function, isFunction := declaration.(*ast.FuncDecl)
			if isFunction && function.Name.IsExported() {
				if function.Recv == nil {
					declared.functions[function.Name.Name] = true
				} else {
					receiver := receiverName(function.Recv.List[0].Type)
					declared.fieldsAndMethods[receiver+"."+function.Name.Name] = true
				}
			}
			general, isGeneral := declaration.(*ast.GenDecl)
			if !isGeneral {
				continue
			}
			for _, spec := range general.Specs {
				switch spec := spec.(type) {
				case *ast.ValueSpec:
					for _, name := range spec.Names {
						if name.IsExported() {
							declared.values[name.Name] = true
						}
					}
				case *ast.TypeSpec:
					if !spec.Name.IsExported() {
						continue
					}
					declared.types[spec.Name.Name] = true
					structure, isStruct := spec.Type.(*ast.StructType)
					if !isStruct {
						continue
					}
					for _, field := range structure.Fields.List {
						for _, name := range field.Names {
							if name.IsExported() {
								declared.fieldsAndMethods[spec.Name.Name+"."+name.Name] = true
							}
						}
					}
				}
			}
		}
	}
	return declared
}
