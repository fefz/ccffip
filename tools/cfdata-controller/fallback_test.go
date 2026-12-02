package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFallbackUIContract(t *testing.T) {
	for _, text := range []string{"未达标补位", "不足3", "仅已测", "可能提前停止"} {
		if !strings.Contains(indexHTML, text) {
			t.Fatalf("UI missing truthful policy %s", text)
		}
	}
	for _, text := range []string{"p.selected", "p.fallback_count", "p.shortfall", "selected.txt", "p.warning", "p.qualified_count"} {
		if !strings.Contains(appJS, text) {
			t.Fatalf("UI missing selected result field %s", text)
		}
	}
	if strings.Contains(indexHTML, "不足 3 个保留旧文件") {
		t.Fatal("obsolete strict gate")
	}
}

func TestFallbackWarningAndLabels(t *testing.T) {
	s := newServer(t.TempDir())
	r := &Run{State: "completed", Request: Request{Colo: "NRT", MinMbps: 800, SpeedLimit: 1}, Results: parseResults("8.8.8.8:443#1.00MB/s-NRT", "NRT")}
	b, _ := json.Marshal(s.resultPreview(r))
	if !strings.Contains(string(b), "可能提前停止") || !strings.Contains(string(b), "仅已测") {
		t.Fatalf("missing honest preview warning %s", b)
	}
	c, e := publicationCandidate(r, "data/ip.txt")
	b, _ = json.Marshal(c)
	if e != nil || !strings.Contains(string(b), "可能提前停止") || (strings.Contains(c.Content, "FALLBACK-UNQUALIFIED") || c.FallbackCount != 1) {
		t.Fatalf("missing candidate warning/label %s %v", b, e)
	}
	if !strings.Contains(selectedText(s.resultPreview(r)), "未达标补位") {
		t.Fatal("download missing Chinese fallback label")
	}
}

func TestFallbackSelectorContracts(t *testing.T) {
	rows := parseResults("8.8.8.8:8443#12.00MB/s-NRT\n8.8.8.8:443#13.00MB/s-NRT\n1.1.1.1:443#10.00MB/s-NRT\n9.9.9.9:443#1.00MB/s-NRT\n8.8.4.4:443#1.00MB/s-NRT\n1.0.0.1:443#999.00MB/s-HKG\n4.2.2.2:443#0.00MB/s-NRT\n4.2.2.3:443#failedMB/s-NRT", "")
	rows = append(rows, Result{Endpoint: "bad", MBs: 1000, Colo: "NRT"})
	s := newServer(t.TempDir())
	r := &Run{State: "completed", Request: Request{Colo: "NRT", MinMbps: 80}, Results: rows}
	p := s.resultPreview(r)
	c, e := publicationCandidate(r, "data/ip.txt")
	if e != nil || len(p.Selected) != 3 || c.Count != 3 || c.QualifiedCount != 2 || c.FallbackCount != 1 || c.Shortfall != 0 {
		t.Fatal(p, c, e)
	}
	for i, want := range []string{"8.8.8.8:443", "1.1.1.1:443", "8.8.4.4:443"} {
		if p.Selected[i].Endpoint != want || c.Selected[i] != p.Selected[i] {
			t.Fatal(p, c)
		}
	}
	if !p.Selected[2].Fallback || (strings.Contains(c.Content, "FALLBACK-UNQUALIFIED") || c.FallbackCount != 1) {
		t.Fatal(p, c)
	}
	r.Request.MinMbps = 0
	p = s.resultPreview(r)
	if p.FallbackCount != 0 || p.SelectedQualifiedCount != 3 {
		t.Fatal(p)
	}
	r.Results = nil
	p = s.resultPreview(r)
	if p.SelectedCount != 0 || p.Shortfall != 3 {
		t.Fatal(p)
	}
	if _, e := publicationCandidate(r, "data/ip.txt"); e == nil {
		t.Fatal("empty overwrite allowed")
	}
	for _, state := range []string{"failed", "cancelled", "running", "interrupted"} {
		r.State = state
		r.Results = rows
		if _, e := publicationCandidate(r, "data/ip.txt"); e == nil {
			t.Fatal("noncompleted publish allowed", state)
		}
	}
}

func TestFallbackCanonicalPublishReadback(t *testing.T) {
	s := newServer(t.TempDir())
	transport := &publishTransport{t: t, sha: "oldsha", content: base64.StdEncoding.EncodeToString([]byte("old\n"))}
	s.client.Transport = transport
	r := &Run{ID: "20261112T080000.000000000", State: "completed", Request: Request{Colo: "NRT", MinMbps: 800}, Results: parseResults("8.8.8.8:443#1.00MB/s-NRT\n1.1.1.1:443#0.01MB/s-NRT", "NRT")}
	s.save(r)
	target := "data/ip.txt"
	c, e := s.preparePublication(context.Background(), r.ID, target)
	if e != nil || transport.writes != 0 || c.Count != 2 || c.FallbackCount != 2 || c.Shortfall != 1 {
		t.Fatal(c, e)
	}
	if _, e = s.publish(context.Background(), PublishRequest{ID: r.ID, Target: target, Digest: c.Digest, ExpectedSHA: c.PreviousSHA, Confirm: "wrong"}); e == nil || transport.writes != 0 {
		t.Fatal("missing confirmation allowed", e)
	}
	a, e := s.publish(context.Background(), PublishRequest{ID: r.ID, Target: target, Digest: c.Digest, ExpectedSHA: c.PreviousSHA, Confirm: target})
	if e != nil || !a.Verified || transport.writes != 1 {
		t.Fatal(a, e)
	}
	b, e := os.ReadFile(filepath.Join(s.dir, "runs", r.ID, "publish-readback.txt"))
	if e != nil || string(b) != c.Content || strings.Contains(string(b), "FALLBACK-UNQUALIFIED") || c.FallbackCount != 2 || strings.Count(string(b), "\n") != 2 {
		t.Fatal(string(b), e)
	}
}

func TestFallbackRejectsInvalidSpeedsAndDeterministic(t *testing.T) {
	rows := []Result{{Endpoint: "8.8.8.8:443", MBs: 1, Colo: "NRT"}, {Endpoint: "1.1.1.1:443", MBs: 1, Colo: "NRT"}, {Endpoint: "9.9.9.9:443", MBs: math.Inf(1), Colo: "NRT"}, {Endpoint: "8.8.4.4:443", MBs: math.NaN(), Colo: "NRT"}, {Endpoint: "4.2.2.2:443", MBs: -1, Colo: "NRT"}, {Endpoint: "4.2.2.3:443", MBs: 0, Colo: "NRT"}, {Endpoint: "192.168.1.1:443", MBs: 100, Colo: "NRT"}}
	a := selectResults(rows, "NRT", 8, 3)
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	b := selectResults(rows, "NRT", 8, 3)
	if len(a) != 2 || !reflect.DeepEqual(a, b) || a[0].Endpoint != "1.1.1.1:443" || a[0].Mbps != 8 || !a[0].Qualified {
		t.Fatal(a, b)
	}
}

func TestFallbackPreviewAndDownload(t *testing.T) {
	s := newServer(t.TempDir())
	r := &Run{ID: "20261112T080000.000000000", State: "completed", Request: Request{Colo: "NRT", MinMbps: 800}, Results: parseResults("8.8.8.8:443#12.00MB/s-NRT\n1.1.1.1:443#1.00MB/s-NRT\n", "NRT")}
	s.save(r)
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18091/api/run-detail?id="+r.ID, nil))
	var detail struct {
		Preview struct {
			Selected []struct {
				Endpoint  string
				Qualified bool
				Fallback  bool
			}
			SelectedCount int `json:"selected_count"`
			FallbackCount int `json:"fallback_count"`
			Shortfall     int
		}
	}
	if e := json.Unmarshal(w.Body.Bytes(), &detail); e != nil {
		t.Fatal(e)
	}
	p := detail.Preview
	if len(p.Selected) != 2 || p.SelectedCount != 2 || p.FallbackCount != 2 || p.Shortfall != 1 || !p.Selected[0].Fallback || p.Selected[0].Qualified {
		t.Fatalf("missing actual-positive fallback preview: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	s.handler().ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18091/api/download?id="+r.ID+"&file=selected.txt", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "fallback-unqualified") || strings.Count(w.Body.String(), "MB/s-NRT") != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
}
