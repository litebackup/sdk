package litebackup

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/litebackup/sdk/v2/litebackup/internal/session"
)

// TestDaemonCheckEndsWithItsContext checks that Default returns without
// asking the daemon, then holds the first call's real handshake open until a
// second call returns on its own cancellation, without releasing the first.
func TestDaemonCheckEndsWithItsContext(t *testing.T) {
	directory := shortDirectory(t)
	t.Setenv("HOME", directory)
	t.Setenv("XDG_RUNTIME_DIR", directory)
	t.Setenv(SessionEnvironment, "stalled")
	t.Setenv(APIKeyEnvironment, "")
	previousConfiguration := session.SystemConfigurationPath
	session.SystemConfigurationPath = filepath.Join(directory, "client.json")
	t.Cleanup(func() { session.SystemConfigurationPath = previousConfiguration })
	_, socket, err := session.Socket("")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	connecting := make(chan struct{})
	finishHandshake := make(chan struct{})
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(connecting)
			<-finishHandshake
			w.Header().Set(clientVersionHeader, SDKVersion)
			_, _ = w.Write([]byte(`{"session":"stalled"}`))
		})}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = server.Serve(listener)
	}()
	defer func() {
		_ = server.Close()
		<-served
	}()

	defaultClient.mutex.Lock()
	previous := defaultClient.client
	defaultClient.client = nil
	defaultClient.mutex.Unlock()
	t.Cleanup(func() {
		defaultClient.mutex.Lock()
		defaultClient.client = previous
		defaultClient.mutex.Unlock()
	})
	client, err := Default(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-connecting:
		t.Fatal("Default asked the daemon before any call")
	default:
	}
	first, cancelFirst := context.WithCancel(t.Context())
	firstDone := make(chan error, 1)
	var secondDone chan struct{}
	go func() {
		_, err := client.Session.Summary(first)
		firstDone <- err
	}()
	defer func() {
		close(finishHandshake)
		cancelFirst()
		<-firstDone
		if secondDone != nil {
			<-secondDone
		}
		_ = client.Close()
	}()
	select {
	case <-connecting:
	case err := <-firstDone:
		firstDone <- err
		t.Fatalf("the first call returned %v before reaching the handshake", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the first call did not reach the handshake")
	}

	second, cancelSecond := context.WithCancel(t.Context())
	defer cancelSecond()
	secondDone = make(chan struct{})
	var secondError error
	go func() {
		_, secondError = client.Session.Summary(second)
		close(secondDone)
	}()
	cancelSecond()
	// The timeout only bounds a broken implementation. The first handshake
	// stays blocked throughout the assertion, regardless of scheduling speed.
	select {
	case <-secondDone:
		if !IsCode(secondError, CodeCancelled) {
			t.Fatalf("second call error = %v, want cancelled", secondError)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second call waited for the first instead of its cancellation")
	}
}
