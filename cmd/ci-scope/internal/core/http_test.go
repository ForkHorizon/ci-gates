// Tests settings safety and HTTP deadlines.
package core

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestDeviceSettingsRejectFIFOAndInsecureFiles(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".config/ci-scope/device.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readDevice(path); err == nil {
		t.Fatal("FIFO accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"url":"https://example.com","token":"read","agentToken":"agent"}`), 0644); err != nil {
		t.Fatal(err)
	}
	_, secure, err := readDevice(path)
	if err != nil || secure {
		t.Fatalf("secure=%v err=%v", secure, err)
	}
}

func TestActionKeeps202WhenResponseBodyTimesOut(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer ts.Close()
	api := Server{}
	status, body, err := api.Request(http.MethodPost, ts.URL, Credential{Header: AgentHeader, Token: "secret"}, map[string]any{"headSha": testHead}, 20*time.Millisecond)
	if err != nil {
		t.Fatalf("accepted response should be preserved: %v", err)
	}
	if status != http.StatusAccepted {
		t.Fatalf("status=%d", status)
	}
	if body != nil {
		t.Fatalf("incomplete JSON body should be ignored: %#v", body)
	}
}

func TestResponseDeadlineBoundsTricklingBody(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			_, _ = fmt.Fprint(w, " ")
			flusher.Flush()
			select {
			case <-ticker.C:
			case <-r.Context().Done():
				return
			}
		}
	}))
	defer ts.Close()
	start := time.Now()
	_, _, err := (Server{}).Request(http.MethodGet, ts.URL, Credential{Header: configHeader, Token: "secret"}, nil, 35*time.Millisecond)
	if err == nil {
		t.Fatal("trickling response should time out")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("total timeout was not enforced: %s", elapsed)
	}
}
