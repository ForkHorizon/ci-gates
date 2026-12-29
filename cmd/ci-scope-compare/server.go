// The stand-in for the CI Scope server: it gives both sides the same fixture and keeps what they send.
package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const fakeToken = "ci-scope-compare" // no secret: it opens only the stand-in

// fixture is the three replies `record` saved, decoded with their numbers as written.
type fixture struct{ config, baseline, approved map[string]any }

func loadFixture(folder string) (fixture, error) {
	var found fixture
	for at, into := range []*map[string]any{&found.config, &found.baseline, &found.approved} {
		raw, err := os.ReadFile(filepath.Join(folder, replies[at].file))
		if err != nil {
			return found, err
		}
		value, err := decode(raw)
		if err != nil {
			return found, errors.New(replies[at].file + " is not JSON")
		}
		reply, object := value.(map[string]any)
		if !object {
			return found, errors.New(replies[at].file + " is not a JSON object")
		}
		*into = reply
	}
	sum, err := digest(found.config["config"]) // of the config as it is now: a fixture may be edited by hand
	found.config["digest"] = sum
	return found, err
}

// fakeServer serves one comparison. Its address stays the same for both sides.
type fakeServer struct {
	address    string
	repository string
	known      fixture
	http       *http.Server

	mu    sync.Mutex
	posts []string
}

func startServer(repository string, known fixture) (*fakeServer, error) {
	listener, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		return nil, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	s := &fakeServer{address: "http://localhost:" + strconv.Itoa(port), repository: repository, known: known}
	s.http = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.http.Serve(listener) }()
	return s, nil
}

func (s *fakeServer) close() { _ = s.http.Close() }

func (s *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(tokenHeader) != fakeToken {
		answer(w, http.StatusUnauthorized, map[string]any{"error": "invalid_token"})
		return
	}
	if r.Method == http.MethodPost {
		s.keep(w, r)
		return
	}
	if !strings.EqualFold(r.URL.Query().Get("repository"), s.repository) {
		answer(w, http.StatusNotFound, map[string]any{"error": "project_not_found"})
		return
	}
	switch r.URL.Path {
	case replies[0].path:
		answer(w, http.StatusOK, s.known.config)
	case replies[1].path:
		answer(w, http.StatusOK, s.known.baseline)
	case replies[2].path:
		answer(w, http.StatusOK, s.known.approved)
	default:
		answer(w, http.StatusNotFound, map[string]any{"error": "not_found"})
	}
}

// keep keeps the address and the JSON of a request, not its bytes: Python and Go space them differently.
func (s *fakeServer) keep(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	body := string(raw)
	if value, invalid := decode(raw); err == nil && invalid == nil {
		body = compact(value)
	}
	s.mu.Lock()
	s.posts = append(s.posts, r.URL.RequestURI()+" "+body)
	s.mu.Unlock()
	answer(w, http.StatusOK, map[string]any{"id": 1})
}

// take gives what one side sent and forgets it.
func (s *fakeServer) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	taken := s.posts
	s.posts = nil
	return taken
}

func answer(w http.ResponseWriter, status int, reply any) {
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(reply)
}

// compact is a value as JSON with sorted keys and readable placeholders.
func compact(value any) string {
	var text strings.Builder
	encoder := json.NewEncoder(&text)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "not JSON: " + err.Error()
	}
	return strings.TrimSuffix(text.String(), "\n")
}
