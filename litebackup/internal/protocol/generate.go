// Package protocol holds the socket API's schemas, generated from
// sdk/client-openapi.yaml with their wire names. The litebackup package
// decodes the daemon's answers into these types and returns its own result
// types; nothing here is public API.
package protocol

// protocol.gen.go holds the generated types. The second command drops the
// generator's package comment, which would replace this package's own.
//go:generate -command oapi go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.8.2
//go:generate oapi --config protocol-codegen.yaml ../../../client-openapi.yaml
//go:generate go -C ../../../tools run ./stripdoc ../litebackup/internal/protocol/protocol.gen.go
