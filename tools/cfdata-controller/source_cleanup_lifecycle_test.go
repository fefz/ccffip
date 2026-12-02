package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type cleanupRejectNetwork struct{}

func (cleanupRejectNetwork) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("isolated test deliberately blocks network")
}
func TestCleanupNewRunOptInAndPolicyVisible(t *testing.T) {
	s := newServer(t.TempDir())
	s.client.Transport = cleanupRejectNetwork{}
	req := httptest.NewRequest("POST", "http://127.0.0.1:18091/api/run", strings.NewReader(`{"sources":["fixture-source.txt"],"concurrency":1}`))
	req.Header.Set("Origin", "http://127.0.0.1:18091")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", s.token)
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, req)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	var r *Run
	for i := 0; i < 100; i++ {
		h := s.history()
		if len(h) > 0 && h[0].State == "failed" {
			r = h[0]
			break
		}
		time.Sleep(time.Millisecond * 5)
	}
	if r == nil || r.CleanupContract == nil || r.CleanupContract.Version != 3 || !r.CleanupContract.DeleteFailed || r.CleanupContract.ThresholdMbps != 20 || r.CleanupContract.Repository != "fefz/ccffip" {
		t.Fatalf("new run missing server-owned contract: %#v", r)
	}
	if s.cleanupStatus(r.ID) != nil {
		t.Fatal("failed run cleanup attempted")
	}
	if !strings.Contains(indexHTML, "20 Mbps") || !strings.Contains(appJS, "source_cleanup") {
		t.Fatal("cleanup policy/status not visible")
	}
}
func TestCleanupCompletionHookUsesSavedNativeEvents(t *testing.T) {
	s, r, p := cleanupFixture(t)
	// Directly test completion dispatch, without relaunching a native measurement.
	s.dispatchCleanup(r)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a := s.cleanupStatus(r.ID)
		if a != nil && a.State == "verified" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("completed new-contract run was not cleaned", p.updates)
}
func TestCleanupRetryRouteRejectsHistoricalAndExposesAudit(t *testing.T) {
	s, r, _ := cleanupFixture(t)
	s.cleanupRun(context.Background(), r.ID)
	req := httptest.NewRequest("GET", "http://127.0.0.1:18091/api/run-detail?id="+r.ID, nil)
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), `"source_cleanup"`) || !strings.Contains(w.Body.String(), `"removed_rows":2`) {
		t.Fatal("missing cleanup audit", w.Body.String())
	}
	r.CleanupContract = nil
	s.save(r)
	req = httptest.NewRequest("POST", "http://127.0.0.1:18091/api/source-cleanup-retry", strings.NewReader(`{"id":"`+r.ID+`"}`))
	req.Header.Set("Origin", "http://127.0.0.1:18091")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", s.token)
	w = httptest.NewRecorder()
	s.handler().ServeHTTP(w, req)
	if w.Code != 409 {
		t.Fatal("historical retry not blocked", w.Code)
	}
}
func TestCleanupFetcherPinsActualBlob(t *testing.T) {
	s := newServer(t.TempDir())
	s.client.Transport = cleanupBadBlobTransport{}
	_, e := s.fetcher(Snapshot{Commit: strings.Repeat("a", 40), Sources: []Source{{Name: "root.txt", Type: "file", SHA: strings.Repeat("b", 40)}}}, filepath.Join(s.dir, "sources"))(context.Background(), "root.txt")
	if e == nil {
		t.Fatal("wrong GitHub blob accepted")
	}
	_ = os.ErrNotExist
}

type cleanupBadBlobTransport struct{}

func (cleanupBadBlobTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"encoding":"base64","sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","content":"YWJj"}`))}, nil
}
