package litebackup

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestDefaultEndsWithItsContext holds the first caller's real handshake open
// until the second caller returns on cancellation, without releasing the first.
func TestDefaultEndsWithItsContext(t *testing.T) {
	directory := shortDirectory(t)
	t.Setenv("HOME", directory)
	t.Setenv("XDG_RUNTIME_DIR", directory)
	t.Setenv(SessionEnvironment, "stalled")
	t.Setenv(APIKeyEnvironment, "")
	previousConfiguration := SystemConfigurationPath
	SystemConfigurationPath = filepath.Join(directory, "client.json")
	t.Cleanup(func() { SystemConfigurationPath = previousConfiguration })
	_, socket, err := SessionSocket("")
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
	pending := defaultClient.connecting
	defaultClient.client = nil
	defaultClient.connecting = nil
	defaultClient.mutex.Unlock()
	first, cancelFirst := context.WithCancel(t.Context())
	firstDone := make(chan error, 1)
	var secondDone chan struct{}
	go func() {
		client, err := Default(first)
		if client != nil {
			_ = client.Close()
		}
		firstDone <- err
	}()
	defer func() {
		close(finishHandshake)
		cancelFirst()
		<-firstDone
		if secondDone != nil {
			<-secondDone
		}
		defaultClient.mutex.Lock()
		defaultClient.client = previous
		defaultClient.connecting = pending
		defaultClient.mutex.Unlock()
	}()
	select {
	case <-connecting:
	case err := <-firstDone:
		firstDone <- err
		t.Fatalf("first Default returned %v before reaching the handshake", err)
	case <-time.After(5 * time.Second):
		t.Fatal("first Default did not reach the handshake")
	}

	second, cancelSecond := context.WithCancel(t.Context())
	defer cancelSecond()
	secondDone = make(chan struct{})
	var secondError error
	go func() {
		_, secondError = Default(second)
		close(secondDone)
	}()
	cancelSecond()
	// The timeout only bounds a broken implementation. The first handshake
	// stays blocked throughout the assertion, regardless of scheduling speed.
	select {
	case <-secondDone:
		if !IsCode(secondError, CodeCancelled) {
			t.Fatalf("second Default error = %v, want cancelled", secondError)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second Default waited for the first caller instead of its cancellation")
	}
}
