package litebackup

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// readmeExampleSteps returns the Litebackup calls of the Go example in
// ../README.md: from the StartBackup call to the last line of main.
func readmeExampleSteps(t *testing.T) string {
	t.Helper()
	readme, err := os.ReadFile(filepath.Join("..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile("(?s)<summary>Go</summary>\\s*```go\n(.*?)\n```").
		FindSubmatch(readme)
	if block == nil {
		t.Fatal("README.md has no Go example")
	}
	text := string(block[1])
	start := strings.Index(text, "\trule, err := litebackup.StartBackup")
	end := strings.LastIndex(text, "\n}")
	if start < 0 || end < start {
		t.Fatal("the README's Go example has no StartBackup call")
	}
	return text[start:end]
}

// TestReadmeExample runs the README's Go example against the fake daemon. The
// example's calls are in readmeExample below, and the test fails when the
// README's text differs from them, so the README cannot drift from a call
// that works. The example's database setup needs a SQLite driver this module
// does not depend on, so it is not run here; examples/goapp builds it.
func TestReadmeExample(t *testing.T) {
	want := readmeExampleSource(t)
	if got := readmeExampleSteps(t); got != want {
		t.Fatalf(
			"the README's Go example calls differ from readmeExample:\n%s\nwant:\n%s",
			got,
			want,
		)
	}
	daemon := newFakeDaemon(t)
	daemon.route("POST /v1/backup-rules/start", func(*fakeRequest) (int, any) {
		return http.StatusOK, map[string]any{
			"id":   "r1",
			"name": "main.sqlite",
			"path": "data/main.sqlite",
		}
	})
	daemon.route("POST /v1/databases/sync", func(*fakeRequest) (int, any) {
		return http.StatusOK, databaseStatus("main.sqlite", "origin", "synced", 3, 3)
	})
	client, err := Connect(t.Context(), &ConnectArgs{SocketPath: daemon.socket})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	defaultClient.mutex.Lock()
	defaultClient.client = client
	defaultClient.mutex.Unlock()
	t.Cleanup(func() {
		defaultClient.mutex.Lock()
		defaultClient.client = nil
		defaultClient.mutex.Unlock()
	})

	readmeExample(context.Background(), "data/main.sqlite")

	if started := daemon.received("/v1/backup-rules/start"); len(started) != 1 ||
		!strings.HasSuffix(fmt.Sprint(started[0].Body["path"]), "/data/main.sqlite") {
		t.Fatalf("the example started %v", started)
	}
	if synced := daemon.received("/v1/databases/sync"); len(synced) != 1 ||
		synced[0].Body["name"] != "main.sqlite" {
		t.Fatalf("the example synced %v", synced)
	}
}

// readmeExample is the README example after its database setup.
func readmeExample(ctx context.Context, path string) {
	rule, err := StartBackup(ctx, path, nil)
	if err != nil {
		log.Fatal(err)
	}
	client, err := Default(ctx) // the client the package functions share
	if err != nil {
		log.Fatal(err)
	}
	synced, err := client.Sync(ctx, rule.Name) // optional: wait until your server has it
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s version %d is on your server\n", rule.Name, synced.SyncedServer.Version)
}

// readmeExampleSource returns readmeExample's body as the README writes it:
// the package name, which the README spells litebackup., is the difference.
func readmeExampleSource(t *testing.T) string {
	t.Helper()
	source, err := os.ReadFile("readme_example_test.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	_, body, _ := strings.Cut(text, "func readmeExample(ctx context.Context, path string) {\n")
	body, _, _ = strings.Cut(body, "\n}\n")
	body = strings.NewReplacer(
		"StartBackup(", "litebackup.StartBackup(",
		"Default(", "litebackup.Default(",
	).Replace(body)
	return body
}
