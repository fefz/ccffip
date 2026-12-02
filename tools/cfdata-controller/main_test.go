package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHostAuthenticationAndHTTPSOrigin(t *testing.T) {
	s := newServer(t.TempDir())
	s.user = "cfdata"
	s.password = "unit-test-password"
	s.allowed["test.trycloudflare.com"] = true
	h := s.handler()
	r := httptest.NewRequest("GET", "http://test.trycloudflare.com/api/status", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
	r = httptest.NewRequest("POST", "http://test.trycloudflare.com/api/cancel", strings.NewReader(`{}`))
	r.SetBasicAuth(s.user, s.password)
	r.Header.Set("Origin", "https://test.trycloudflare.com")
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-CSRF-Token", s.token)
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestNativeExplicitZeroRequiresCompleteStageEvidence(t *testing.T) {
	good := "开始非标优选：/work/input.txt\n输入 1 条记录，解析为 1 个地址\n开始扫描：1 个地址，目标上限=20001\n未发现有效 IP\n[nsb] 已保留任务原生 TXT 结果，不执行二次导出\n"
	if !nativeNoValid(good) {
		t.Fatal("explicit native zero rejected")
	}
	for _, bad := range []string{"", "未发现有效 IP", good + "CLI 执行失败: 已取消"} {
		if nativeNoValid(bad) {
			t.Fatal("incomplete/cancelled accepted")
		}
	}
}
func TestProgressUsesNativeCandidateDenominator(t *testing.T) {
	p := progress("开始扫描：9 个地址，目标上限=20001\n[scan-result] [1/9] test\n开始测速：2 条记录，线程数=1，目标上限=20001\n[speed] [1/20001] 8.8.8.8:443 1.00MB/s\n[speed] [2/20001] 1.1.1.1:443 failed\n")
	if p["speed_candidates"] != 2 || p["speed_events"] != 2 || p["scan_valid"] != 1 {
		t.Fatal(p)
	}
}

type blockTransport struct{}

func (blockTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}
func TestAPIRunCancelAndHistory(t *testing.T) {
	s := newServer(t.TempDir())
	s.client.Transport = blockTransport{}
	h := s.handler()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost:8081"+path, strings.NewReader(body))
		r.Header.Set("Origin", "http://localhost:8081")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", s.token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := call("POST", "/api/run", `{"sources":["a.txt"]}`)
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	var accepted map[string]string
	json.Unmarshal(w.Body.Bytes(), &accepted)
	if w = call("POST", "/api/run", `{"sources":["a.txt"]}`); w.Code != 409 {
		t.Fatal("concurrent run allowed", w.Code)
	}
	if w = call("POST", "/api/cancel", `{}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
	var r *Run
	for i := 0; i < 100; i++ {
		r, _ = s.load(accepted["id"])
		if r.State == "cancelled" {
			break
		}
		time.Sleep(time.Millisecond * 10)
	}
	if r == nil || r.State != "cancelled" {
		t.Fatal(r)
	}
	if len(s.history()) != 1 {
		t.Fatal(s.history())
	}
	if w = call("GET", "/api/download?id="+accepted["id"]+"&file=../../etc/passwd", ""); w.Code != 400 {
		t.Fatal("download traversal", w.Code)
	}
	if w = call("GET", "/api/download?id="+accepted["id"]+"&file=run.json", ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

type errorTransport struct{}

func (errorTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("test source transport unavailable")
}
func TestSourceFailureRemainsFailed(t *testing.T) {
	s := newServer(t.TempDir())
	s.client.Transport = errorTransport{}
	r := &Run{ID: "20261112T080000.000000000", State: "fetching", Request: Request{Sources: []string{"a.txt"}}}
	s.active = r
	s.work(context.Background(), r)
	if r.State != "failed" {
		t.Fatal("fetch failure mislabeled", r.State, r.Error)
	}
}
func TestMutationSecurity(t *testing.T) {
	s := newServer(t.TempDir())
	h := s.handler()
	for _, origin := range []string{"", "http://evil.test"} {
		r := httptest.NewRequest("POST", "http://localhost:8081/api/run", strings.NewReader(`{"sources":["a.txt"]}`))
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest("GET", "http://evil.test/api/status", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("DNS rebinding", w.Code)
	}
	r = httptest.NewRequest("GET", "http://localhost:8081/api/status", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestExpansionDedupAndReject(t *testing.T) {
	files := map[string]string{"hk-sources.txt": "https://raw.githubusercontent.com/fefz/ccffip/main/a.txt\nhttps://raw.githubusercontent.com/fefz/ccffip/main/b.txt\n", "a.txt": "8.8.8.8:443#HKG\n1.1.1.1:8443\n", "b.txt": "8.8.8.8:443#NRT\n"}
	fetch := func(_ context.Context, n string) ([]byte, error) { return []byte(files[n]), nil }
	eps, names, e := expand(context.Background(), []string{"hk-sources.txt", "a.txt"}, fetch)
	if e != nil || len(eps) != 2 || len(names) != 3 {
		t.Fatal(eps, names, e)
	}
	files["b.txt"] = "127.0.0.1:22\n"
	if _, _, e = expand(context.Background(), []string{"b.txt"}, fetch); e == nil {
		t.Fatal("private allowed")
	}
	files["hk-sources.txt"] = "http://169.254.169.254/latest.txt"
	if _, _, e = expand(context.Background(), []string{"hk-sources.txt"}, fetch); e == nil {
		t.Fatal("SSRF allowed")
	}
}
func TestNativeNumericSpeedOnly(t *testing.T) {
	rows := parseResults("8.8.8.8:443#32.16MB/s-NRT\n1.1.1.1:443#未测速-SIN\n8.8.4.4:443#0.00MB/s-HKG\n", "NRT")
	if len(rows) != 1 || rows[0].Mbps != 257.28 || rows[0].Colo != "NRT" {
		t.Fatal(rows)
	}
	if len(parseResults("8.8.8.8:443#32.16MB/s-NRT", "HKG")) != 0 {
		t.Fatal("wrong colo")
	}
	if strings.Contains(nativeArgs("/work", "")[0], "github=true") {
		t.Fatal("upload")
	}
}
func TestSourceBoundary(t *testing.T) {
	for _, s := range []string{"hk-sources.txt", "ali_NRT.txt", "https://raw.githubusercontent.com/fefz/ccffip/main/ali_NRT.txt"} {
		if _, e := sourceName(s); e != nil {
			t.Fatal(s, e)
		}
	}
	for _, s := range []string{"http://127.0.0.1/evil.txt", "https://raw.githubusercontent.com/evil/ccffip/main/a.txt", "../a.txt", "data/a.txt", "https://github.com/fefz/ccffip/blob/main/a.txt?x=y"} {
		if _, e := sourceName(s); e == nil {
			t.Fatal("accepted", s)
		}
	}
}
