package session

import (
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestSocket(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("HOME", filepath.Join(directory, "user"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(directory, "home"))
	t.Setenv(Environment, "")
	configuration := filepath.Join(directory, "client.json")
	previous := SystemConfigurationPath
	SystemConfigurationPath = configuration
	t.Cleanup(func() { SystemConfigurationPath = previous })

	session, socket, err := Socket("")
	if err != nil {
		t.Fatal(err)
	}
	if session != Default ||
		socket != filepath.Join(directory, "home", "litebackup", "default", "client.sock") {
		t.Fatalf("session %s socket %s", session, socket)
	}
	content, err := json.Marshal(
		map[string]any{
			"format":            serviceFormat,
			"user":              "app",
			"uid":               os.Getuid(),
			"state_directory":   "/var/lib/litebackup-client",
			"runtime_directory": filepath.Join(directory, "run"),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configuration, content, 0o600); err != nil {
		t.Fatal(err)
	}
	_, socket, err = Socket("reports")
	if err != nil {
		t.Fatal(err)
	}
	if socket != filepath.Join(directory, "run", "reports", "client.sock") {
		t.Fatalf("service socket %s", socket)
	}
	if _, _, err := Socket("Bad Name"); err == nil {
		t.Fatal("an invalid session name passed")
	}
}

func TestSocketUsesUserService(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("HOME", directory)
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv(Environment, "")
	previous := SystemConfigurationPath
	SystemConfigurationPath = filepath.Join(directory, "client.json")
	t.Cleanup(func() { SystemConfigurationPath = previous })
	serviceFile := filepath.Join(directory, ".config", "litebackup", "service.json")
	if err := os.MkdirAll(filepath.Dir(serviceFile), 0o700); err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(
		map[string]any{
			"format":            serviceFormat,
			"session":           "default",
			"state_directory":   "/var/lib/app/state/litebackup",
			"runtime_directory": "/run/user/1000/litebackup",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(serviceFile, content, 0o644); err != nil {
		t.Fatal(err)
	}
	_, socket, err := Socket("")
	if err != nil {
		t.Fatal(err)
	}
	if socket != "/run/user/1000/litebackup/default/client.sock" {
		t.Fatalf("user service socket %s", socket)
	}
	for _, name := range []string{"..", ".", ".hidden"} {
		if _, _, err := Socket(name); err == nil {
			t.Fatalf("session %q passed", name)
		}
	}
}

func TestUnsupportedServiceFormat(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("HOME", directory)
	t.Setenv("XDG_RUNTIME_DIR", directory)
	previous := SystemConfigurationPath
	SystemConfigurationPath = filepath.Join(directory, "client.json")
	t.Cleanup(func() { SystemConfigurationPath = previous })
	serviceFile := filepath.Join(directory, ".config", "litebackup", "service.json")
	if err := os.MkdirAll(filepath.Dir(serviceFile), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{SystemConfigurationPath, serviceFile} {
		for _, content := range []string{
			`{"runtime_directory":"/run/litebackup"}`,
			`{"format":"1.10.0","uid":0,"runtime_directory":"/run/litebackup"}`,
			`{"format":"1.12.0","runtime_directory":"/run/litebackup"}`,
			`{"format":1}`,
			`not JSON`,
		} {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			_, socket, err := Socket("")
			if err == nil || !strings.Contains(
				err.Error(), "start a fresh installation of Litebackup 2.0.0",
			) {
				t.Fatalf("%s holding %s: socket %q, error %v", path, content, socket, err)
			}
		}
		// A newer format is refused as newer whatever shape its other
		// fields take.
		for _, newer := range []string{
			`{"format":2,"runtime_directory":{"default":"/run/litebackup"}}`,
			`{"format":2,"runtime_directories":["/run/litebackup"]}`,
			`{"format":2,"uid":0,"runtime_directory":"/run/litebackup"}`,
		} {
			if err := os.WriteFile(path, []byte(newer), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := Socket(""); err == nil ||
				!strings.Contains(err.Error(), "upgrade the SDK") {
				t.Fatalf("%s holding %s: error %v, want upgrade the SDK", path, newer, err)
			}
		}
		// A field a later release adds at this format is ignored.
		optional := `{"format":1,"uid":0,"runtime_directory":"/run/litebackup","future":true}`
		if err := os.WriteFile(path, []byte(optional), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Socket(""); err != nil {
			t.Fatalf("%s holding %s: error %v, want nil", path, optional, err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSocketIgnoresRelativeRuntimeDirectory checks that a relative
// $XDG_RUNTIME_DIR is ignored, as the litebackup command ignores it, so the
// SDK looks for the daemon where the daemon put its socket.
func TestSocketIgnoresRelativeRuntimeDirectory(t *testing.T) {
	temporary := t.TempDir()
	t.Setenv("HOME", filepath.Join(temporary, "user"))
	t.Setenv("XDG_RUNTIME_DIR", "run")
	t.Setenv("TMPDIR", temporary)
	t.Setenv(Environment, "")
	previous := SystemConfigurationPath
	SystemConfigurationPath = filepath.Join(temporary, "client.json")
	t.Cleanup(func() { SystemConfigurationPath = previous })
	runtimeRoot := filepath.Join(temporary, "litebackup-"+strconv.Itoa(os.Getuid()))

	_, socket, err := Socket("")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(runtimeRoot, "litebackup", "default", "client.sock"); socket != want {
		t.Fatalf("socket %s, want %s", socket, want)
	}
}

// TestSocketDeniesRelativeHomeAndTemporaryDirectory checks that a relative
// HOME, and without XDG_RUNTIME_DIR a relative TMPDIR, are refused, as the
// litebackup command refuses them, rather than finding the socket relative
// to the working directory.
func TestSocketDeniesRelativeHomeAndTemporaryDirectory(t *testing.T) {
	temporary := t.TempDir()
	t.Setenv(Environment, "")
	previous := SystemConfigurationPath
	SystemConfigurationPath = filepath.Join(temporary, "client.json")
	t.Cleanup(func() { SystemConfigurationPath = previous })
	t.Setenv("XDG_RUNTIME_DIR", temporary)
	t.Setenv("HOME", "user")
	_, socket, err := Socket("")
	if err == nil {
		t.Errorf("Socket with HOME user = %q, want an error", socket)
	}
	t.Setenv("HOME", filepath.Join(temporary, "user"))
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("TMPDIR", "tmp")
	_, socket, err = Socket("")
	if err == nil {
		t.Errorf("Socket with TMPDIR tmp = %q, want an error", socket)
	}
}

func TestSocketDeniesSharedRuntimeDirectory(t *testing.T) {
	temporary := t.TempDir()
	t.Setenv("HOME", filepath.Join(temporary, "user"))
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("TMPDIR", temporary)
	t.Setenv(Environment, "")
	previous := SystemConfigurationPath
	SystemConfigurationPath = filepath.Join(temporary, "client.json")
	t.Cleanup(func() { SystemConfigurationPath = previous })
	runtimeRoot := filepath.Join(temporary, "litebackup-"+strconv.Itoa(os.Getuid()))

	_, socket, err := Socket("")
	if err != nil {
		t.Fatal(err)
	}
	if socket != filepath.Join(runtimeRoot, "litebackup", "default", "client.sock") {
		t.Fatalf("socket %s", socket)
	}
	created, err := os.Lstat(runtimeRoot)
	if err != nil || created.Mode().Perm() != 0o700 {
		t.Fatalf("the created runtime directory: %v %v", created, err)
	}
	if err := os.Chmod(runtimeRoot, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Socket(""); err == nil {
		t.Fatal("a runtime directory open to others was used")
	}
}
