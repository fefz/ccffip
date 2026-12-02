package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type publishTransport struct {
	t            *testing.T
	content, sha string
	writes       int
}

func (p *publishTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	code := 200
	body := ""
	if strings.Contains(r.URL.Path, "/git/trees/") {
		body = `{"tree":[{"path":"data","type":"tree","mode":"040000","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`
		if strings.Contains(r.URL.Path, "/aaaaaaaa") {
			body = `{"tree":[{"path":"ip.txt","type":"blob","mode":"100644","sha":"` + p.sha + `"}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	if r.Method == "PUT" {
		p.writes++
		var x map[string]string
		json.NewDecoder(r.Body).Decode(&x)
		if x["branch"] != "main" || x["sha"] != p.sha {
			p.t.Fatal(x)
		}
		p.content = x["content"]
		p.sha = "newsha"
		body = `{"content":{"sha":"newsha"},"commit":{"sha":"commitsha"}}`
	} else if p.sha == "" {
		code = 404
		body = `{}`
	} else {
		body = `{"sha":"` + p.sha + `","content":"` + p.content + `"}`
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func TestPublishCreateReadbackAndRace(t *testing.T) {
	s := newServer(t.TempDir())
	p := &publishTransport{t: t}
	s.client.Transport = p
	r := &Run{ID: "20261112T080000.000000000", State: "completed", Request: Request{Colo: "NRT"}, Results: parseResults("8.8.8.8:443#10.00MB/s-NRT", "NRT")}
	s.save(r)
	target := "data/web-controller-smoke-" + r.ID + ".txt"
	c, e := s.preparePublication(context.Background(), r.ID, target)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.publish(context.Background(), PublishRequest{ID: r.ID, Target: target, Digest: c.Digest, ExpectedSHA: "stale", Confirm: target}); e == nil || p.writes != 0 {
		t.Fatal("race not rejected", e)
	}
	audit, e := s.publish(context.Background(), PublishRequest{ID: r.ID, Target: target, Digest: c.Digest, Confirm: target})
	if e != nil || !audit.Verified || p.writes != 1 {
		t.Fatal(audit, e)
	}
}

func TestPublishUpdateAndNoOp(t *testing.T) {
	s := newServer(t.TempDir())
	p := &publishTransport{t: t, sha: "oldsha", content: base64.StdEncoding.EncodeToString([]byte("old\n"))}
	s.client.Transport = p
	r := &Run{ID: "20261112T080000.000000000", State: "completed", Results: parseResults("8.8.8.8:443#10.00MB/s-NRT", "NRT")}
	s.save(r)
	target := "data/web-controller-smoke-" + r.ID + ".txt"
	c, e := s.preparePublication(context.Background(), r.ID, target)
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.publish(context.Background(), PublishRequest{ID: r.ID, Target: target, Digest: c.Digest, ExpectedSHA: c.PreviousSHA, Confirm: target})
	if e != nil || a.PreviousSHA != "oldsha" || !a.Verified {
		t.Fatal(a, e)
	}
	c, e = s.preparePublication(context.Background(), r.ID, target)
	if e != nil {
		t.Fatal(e)
	}
	os.Remove(filepath.Join(s.dir, "runs", r.ID, "publish-readback.txt"))
	a, e = s.publish(context.Background(), PublishRequest{ID: r.ID, Target: target, Digest: c.Digest, ExpectedSHA: c.PreviousSHA, Confirm: target})
	if e != nil || !a.Verified || p.writes != 1 {
		t.Fatal(a, e)
	}
	b, e := os.ReadFile(filepath.Join(s.dir, "runs", r.ID, "publish-readback.txt"))
	if e != nil || string(b) != c.Content {
		t.Fatal("no-op must save exact readback", e)
	}
}
func TestPublishRefusesWithoutAudit(t *testing.T) {
	s := newServer(t.TempDir())
	p := &publishTransport{t: t}
	s.client.Transport = p
	r := &Run{ID: "20261112T080000.000000000", State: "completed", Results: parseResults("8.8.8.8:443#10.00MB/s-NRT", "NRT")}
	s.save(r)
	target := "data/web-controller-smoke-" + r.ID + ".txt"
	c, e := s.preparePublication(context.Background(), r.ID, target)
	if e != nil {
		t.Fatal(e)
	}
	os.Mkdir(filepath.Join(s.dir, "runs", r.ID, "publication.jsonl"), 0700)
	_, e = s.publish(context.Background(), PublishRequest{ID: r.ID, Target: target, Digest: c.Digest, Confirm: target})
	if e == nil || p.writes != 0 {
		t.Fatal("unaudited write", e, p.writes)
	}
}
func TestSettingsRejectNullAndTrailingJSON(t *testing.T) {
	for _, body := range []string{`{"sources":["a.txt"],"concurrency":null}`, `{"sources":["a.txt"],"min_mbps":null}`, `{"sources":["a.txt"]} {"limit":1}`} {
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		if _, e := decodeRequest(httptest.NewRecorder(), req); e == nil {
			t.Fatal("accepted", body)
		}
	}
}
func TestResultRejectsOverflowSpeed(t *testing.T) {
	if len(parseResults("8.8.8.8:443#"+strings.Repeat("9", 400)+"MB/s-NRT", "NRT")) != 0 {
		t.Fatal("infinite speed accepted")
	}
}
func TestQualifiedDownload(t *testing.T) {
	s := newServer(t.TempDir())
	r := &Run{ID: "20261112T080000.000000000", State: "completed", Request: Request{MinMbps: 80}, Results: parseResults("8.8.8.8:443#12.00MB/s-NRT\n1.1.1.1:443#1.00MB/s-NRT", "")}
	s.save(r)
	req := httptest.NewRequest("GET", "http://127.0.0.1:18091/api/download?id="+r.ID+"&file=qualified.txt", nil)
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, req)
	if w.Code != 200 || w.Body.String() != "8.8.8.8:443#12.00MB/s-NRT\n" {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestEnhancementUIControls(t *testing.T) {
	for _, s := range []string{`id="concurrency"`, `id="min-mbps"`, `id="source-preview"`, `id="publish-preview"`, `id="publish-confirm"`} {
		if !strings.Contains(indexHTML, s) {
			t.Fatalf("missing control %s", s)
		}
	}
	if strings.Contains(appJS, "innerHTML") || !strings.Contains(appJS, "x.preview.rows") {
		t.Fatal("unsafe or missing result preview")
	}
}

func TestPublishSelectionContract(t *testing.T) {
	r := &Run{ID: "20261112T080000.000000000", State: "completed", Request: Request{MinMbps: 8}, Results: parseResults("8.8.8.8:443#20.00MB/s-SIN\n8.8.8.8:8443#19.00MB/s-SIN\n1.1.1.1:443#18.00MB/s-SIN\n9.9.9.9:443#17.00MB/s-SIN\n8.8.4.4:443#99.00MB/s-NRT\n", "")}
	c, err := publicationCandidate(r, "data/sg.txt")
	if err != nil || c.Count != 3 || strings.Contains(c.Content, ":8443") || !strings.Contains(c.Content, "#Mine-SG-03-136.00Mbps") {
		t.Fatal(c, err)
	}
	r.Results = parseResults("8.8.8.8:443#0.05MB/s-SIN", "SIN")
	if c, e := publicationCandidate(r, "data/sg.txt"); e != nil || c.Count != 1 {
		t.Fatal("actual-positive shortfall should be explicit and publishable", c, e)
	}
	if _, err = publicationCandidate(r, "data/SIN.txt"); err == nil {
		t.Fatal("unapproved target allowed")
	}
	r.State = "failed"
	if _, err = publicationCandidate(r, "data/ip.txt"); err == nil {
		t.Fatal("failed run allowed")
	}
}

func TestLiveResultPreviewThreshold(t *testing.T) {
	s := newServer(t.TempDir())
	r := &Run{ID: "20261112T080000.000000000", State: "running", Request: Request{Colo: "NRT", MinMbps: 80}, Results: []Result{}}
	s.save(r)
	os.WriteFile(filepath.Join(s.dir, "runs", r.ID, "native.txt"), []byte("8.8.8.8:443#12.00MB/s-NRT\n1.1.1.1:443#1.00MB/s-NRT\n8.8.4.4:443#99.00MB/s-HKG\n"), 0600)
	p := s.resultPreview(r)
	if len(p.Rows) != 2 || p.QualifiedCount != 1 || !p.Rows[0].Qualified || p.Rows[1].Qualified {
		t.Fatal(p)
	}
}

type previewTransport struct{ t *testing.T }

func (p previewTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Query().Get("ref") != strings.Repeat("a", 40) {
		p.t.Fatalf("unpinned %s", r.URL)
	}
	sha := gitBlobSHA([]byte("8.8.8.8:443#<script>\r\n"))
	body := `[{"name":"a.txt","type":"file","sha":"` + sha + `"}]`
	if strings.HasSuffix(r.URL.Path, "/a.txt") {
		body = `{"encoding":"base64","sha":"` + sha + `","content":"` + base64.StdEncoding.EncodeToString([]byte("8.8.8.8:443#<script>\r\n")) + `"}`
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func TestPreviewExactPinnedContents(t *testing.T) {
	s := newServer(t.TempDir())
	s.client.Transport = previewTransport{t}
	p, err := s.previewSources(context.Background(), Request{Sources: []string{"a.txt"}, Commit: strings.Repeat("a", 40)})
	if err != nil || p.Count != 1 || len(p.Contents) != 1 || p.Contents[0].Content != "8.8.8.8:443#<script>\r\n" {
		t.Fatal(p, err)
	}
}

func TestSettingsValidatedAndConverted(t *testing.T) {
	for _, body := range []string{`{"sources":["a.txt"],"concurrency":0,"min_mbps":8}`, `{"sources":["a.txt"],"concurrency":501}`, `{"sources":["a.txt"],"min_mbps":-1}`, `{"sources":["a.txt"],"commit":"main"}`} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		_, err := decodeRequest(httptest.NewRecorder(), r)
		if err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"sources":["a.txt"],"concurrency":77,"min_mbps":80}`))
	q, err := decodeRequest(httptest.NewRecorder(), r)
	if err != nil {
		t.Fatal(err)
	}
	a := strings.Join(configuredArgs("/x", q), " ")
	if !strings.Contains(a, "-nsbthreads 77") || !strings.Contains(a, "-nsbspeedmin 10") || !strings.Contains(a, "-nsbspeedtest 1") {
		t.Fatal(a)
	}
}
