package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This executable is an isolated native-worker FIXTURE, not a real measurement.
// It exercises the actual work -> success -> automatic dispatch integration.
func TestCleanupWorkSuccessAutomaticallyDispatches(t *testing.T) {
	s, r, p := cleanupFixture(t)
	s.client.Transport = cleanupWorkTransport{p}
	r.State = "fetching"
	r.Ended = time.Time{}
	r.Request = Request{Sources: []string{"cm_sg_1121.txt"}, Commit: r.Commit, Concurrency: 1, Colo: "SIN"}
	r.CleanupContract.Sources = nil
	s.active = r
	s.save(r)
	dir := filepath.Join(s.dir, "runs", r.ID)
	os.Remove(filepath.Join(dir, "native.log"))
	helper := filepath.Join(t.TempDir(), "controlled_fixture.py")
	source := `# CONTROLLED FIXTURE: NOT REAL MEASUREMENTS; never invokes network/native CLI.
import pathlib,sys
p=pathlib.Path(sys.argv[1])
(p/'native.log').write_text('# CONTROLLED FIXTURE - NOT REAL MEASUREMENTS\n[nsb] isolated fixture\n[speed] [1/3 33%] 1.1.1.1:443 0.01MB/s\n[speed] [2/3 66%] 9.9.9.9:443 测速失败\n[nsb] 任务结束\n')
(p/'native.txt').write_text('1.1.1.1:443#0.01MB/s-SIN\n')
`
	os.WriteFile(helper, []byte(source), 0600)
	t.Setenv("CFDATA_REMOTE_WORKER", helper)
	s.work(context.Background(), r)
	if r.State != "completed" || r.Exit != 0 || len(r.CleanupContract.Sources) != 1 {
		t.Fatal("fixture work completion/provenance", r)
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		a := s.cleanupStatus(r.ID)
		if a != nil && a.State == "verified" {
			if a.RemovedRows != 2 {
				t.Fatal(a)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("work completion failed to automatically clean its fixture source")
}

type cleanupWorkTransport struct{ p *cleanupTransport }

func (w cleanupWorkTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/contents/") {
		b, _ := json.Marshal([]Source{{Name: "cm_sg_1121.txt", Type: "file", SHA: gitBlobSHA(w.p.content)}})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
	}
	return w.p.RoundTrip(r)
}
