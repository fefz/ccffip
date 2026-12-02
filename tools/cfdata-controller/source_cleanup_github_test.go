package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type cleanupTransport struct {
	t         *testing.T
	head      string
	content   []byte
	candidate []byte
	updates   int
	loseReply bool
	race      bool
}

func (p *cleanupTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	path := strings.TrimPrefix(r.URL.Path, "/repos/fefz/ccffip/")
	var body any
	var q map[string]any
	if r.Body != nil {
		json.NewDecoder(r.Body).Decode(&q)
	}
	switch {
	case path == "git/ref/heads/main":
		body = map[string]any{"object": map[string]string{"sha": p.head}}
	case strings.HasPrefix(path, "git/commits/") && r.Method == "GET":
		body = map[string]any{"tree": map[string]string{"sha": "tree"}}
	case path == "git/trees/tree":
		body = map[string]any{"tree": []any{map[string]string{"path": "cm_sg_1121.txt", "type": "blob", "mode": "100644", "sha": gitBlobSHA(p.content)}, map[string]string{"path": "other.txt", "type": "blob", "mode": "100644", "sha": "unrelated"}}}
	case strings.HasPrefix(path, "contents/"):
		data := p.content
		if r.URL.Query().Get("ref") == strings.Repeat("b", 40) {
			data = p.candidate
		}
		body = GitHubFile{Encoding: "base64", SHA: gitBlobSHA(data), Content: base64.StdEncoding.EncodeToString(data)}
	case path == "git/blobs":
		var e error
		p.candidate, e = base64.StdEncoding.DecodeString(q["content"].(string))
		if e != nil {
			p.t.Fatal(e)
		}
		body = map[string]string{"sha": gitBlobSHA(p.candidate)}
	case path == "git/trees":
		entries := q["tree"].([]any)
		if len(entries) != 1 || entries[0].(map[string]any)["path"] != "cm_sg_1121.txt" {
			p.t.Fatal("write scope", q)
		}
		body = map[string]string{"sha": "newtree"}
	case path == "git/commits" && r.Method == "POST":
		body = map[string]string{"sha": strings.Repeat("b", 40)}
	case path == "git/refs/heads/main" && r.Method == "PATCH":
		if q["force"] != false {
			p.t.Fatal("unsafe forced ref update")
		}
		if p.race {
			return &http.Response{StatusCode: 422, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
		p.updates++
		p.head = strings.Repeat("b", 40)
		p.content = p.candidate
		if p.loseReply {
			return nil, fmt.Errorf("fixture lost PATCH response AFTER write")
		}
		body = map[string]string{"ok": "yes"}
	case strings.HasPrefix(path, "compare/"):
		body = map[string]string{"status": "diverged"}
	default:
		p.t.Fatalf("unexpected %s %s", r.Method, path)
	}
	b, _ := json.Marshal(body)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
}
func cleanupFixture(t *testing.T) (*Server, *Run, *cleanupTransport) {
	t.Helper()
	s := newServer(t.TempDir())
	before := []byte("# controlled fixture, NOT real measurements\r\n1.1.1.1:443#slow\r\n1.1.1.1:8443#same host\n8.8.8.8:443#unmeasured\n9.9.9.9:443#failed\n")
	p := &cleanupTransport{t: t, head: strings.Repeat("a", 40), content: before}
	s.client.Transport = p
	input := []byte("1.1.1.1 443\n8.8.8.8 443\n9.9.9.9 443\n")
	r := &Run{ID: "20261123T000000.000000003", State: "completed", Exit: 0, Ended: time.Now(), Commit: p.head, Files: []string{"cm_sg_1121.txt"}, InputSHA: fmt.Sprintf("%x", sha256.Sum256(input)), CleanupContract: &CleanupContract{Version: 1, Repository: "fefz/ccffip", Ref: "main", Sources: []Source{{Name: "cm_sg_1121.txt", SHA: gitBlobSHA(before), Type: "file"}}}}
	s.save(r)
	dir := filepath.Join(s.dir, "runs", r.ID)
	os.MkdirAll(filepath.Join(dir, "sources"), 0700)
	os.WriteFile(filepath.Join(dir, "sources", "cm_sg_1121.txt"), before, 0600)
	os.WriteFile(filepath.Join(dir, "input.txt"), input, 0600)
	os.WriteFile(filepath.Join(dir, "native.log"), []byte("[speed] [1/3 33%] 1.1.1.1:443 0.01MB/s\n[speed] [2/3 66%] 9.9.9.9:443 测速失败\n"), 0600)
	return s, r, p
}
func TestCleanupAtomicScopedCommitAndLostReplyReconciliation(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprint(lost), func(t *testing.T) {
			s, r, p := cleanupFixture(t)
			p.loseReply = lost
			if e := s.cleanupRun(context.Background(), r.ID); e != nil {
				t.Fatal(e)
			}
			a := s.cleanupStatus(r.ID)
			if a.State != "verified" || a.RemovedRows != 2 || p.updates != 1 {
				t.Fatalf("bad audit %#v updates %d", a, p.updates)
			}
			if strings.Contains(string(p.content), "1.1.1.1:") || !strings.Contains(string(p.content), "8.8.8.8:443#unmeasured") || !strings.Contains(string(p.content), "9.9.9.9:443#failed") {
				t.Fatal("wrong deletion", string(p.content))
			}
			if e := s.cleanupRun(context.Background(), r.ID); e != nil || p.updates != 1 {
				t.Fatal("not idempotent", e)
			}
		})
	}
}
func TestCleanupFreshHeadAndFailedWriteDurableRetry(t *testing.T) {
	s, r, p := cleanupFixture(t)
	p.content = append(p.content, []byte("8.8.4.4:443#new HEAD addition\n")...)
	p.race = true
	if e := s.cleanupRun(context.Background(), r.ID); e == nil {
		t.Fatal("race succeeded")
	}
	if a := s.cleanupStatus(r.ID); a == nil || a.State != "failed" || a.Error == "" || a.RemovedRows != 0 || a.PlannedRows != 2 {
		t.Fatal("failure invisible", a)
	}
	p.race = false
	if e := s.cleanupRun(context.Background(), r.ID); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(p.content), "new HEAD addition") || p.updates != 1 {
		t.Fatal("HEAD additions lost")
	}
}

type cleanupChangedMainReadback struct{ p *cleanupTransport }

func (w cleanupChangedMainReadback) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "/contents/") && r.URL.Query().Get("ref") == "main" && w.p.updates > 0 {
		b := []byte("# concurrent changed main target\n1.1.1.1:443\n")
		encoded, _ := json.Marshal(GitHubFile{Encoding: "base64", SHA: gitBlobSHA(b), Content: base64.StdEncoding.EncodeToString(b)})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(encoded)))}, nil
	}
	return w.p.RoundTrip(r)
}
func TestCleanupRequiresCurrentMainExactReadback(t *testing.T) {
	s, r, p := cleanupFixture(t)
	s.client.Transport = cleanupChangedMainReadback{p}
	if e := s.cleanupRun(context.Background(), r.ID); e == nil {
		t.Fatal("reported verified based only on historical commit despite changed main readback")
	}
	a := s.cleanupStatus(r.ID)
	if a.State != "failed" || a.RemovedRows != 0 || a.Commit == "" {
		t.Fatal("ambiguous/current mismatch audit not visible", a)
	}
}

func TestCleanupRejectsTamperedSnapshotAndMissingProvenance(t *testing.T) {
	for _, tamper := range []bool{true, false} {
		s, r, p := cleanupFixture(t)
		if tamper {
			os.WriteFile(filepath.Join(s.dir, "runs", r.ID, "sources", "cm_sg_1121.txt"), []byte("changed"), 0600)
		} else {
			r.CleanupContract.Sources = nil
			s.save(r)
		}
		if e := s.cleanupRun(context.Background(), r.ID); e == nil || p.updates != 0 {
			t.Fatal("unproven source mutated", e)
		}
	}
}
