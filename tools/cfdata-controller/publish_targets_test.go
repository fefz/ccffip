package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type targetsTransport struct{ truncated bool }

func (p targetsTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `{"sha":"root","tree":[{"path":"data","mode":"040000","type":"tree","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`
	if strings.Contains(r.URL.Path, "/aaaaaaaa") {
		body = `{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","truncated":false,"tree":[{"path":"my.txt","type":"blob","mode":"100644","sha":"one"},{"path":"HK-family.json","type":"blob","mode":"100755","sha":"two"},{"path":"sub","type":"tree","mode":"040000","sha":"sub"},{"path":"sub/nrt.csv","type":"blob","mode":"100644","sha":"three"},{"path":"link.txt","type":"blob","mode":"120000","sha":"link"},{"path":"module","type":"commit","mode":"160000","sha":"module"}]}`
		if p.truncated {
			body = strings.Replace(body, `"truncated":false`, `"truncated":true`, 1)
		}
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func TestGenericPublicationMeasuredColoAndBoundDigest(t *testing.T) {
	s := newServer(t.TempDir())
	p := &dynamicPublishTransport{publishTransport: publishTransport{t: t, sha: "oldsha", content: base64.StdEncoding.EncodeToString([]byte("old\n"))}}
	s.client.Transport = p
	r := &Run{ID: "20261112T080000.000000000", State: "completed", Request: Request{Colo: "NRT", MinMbps: 800, SpeedLimit: 1}, Results: parseResults("8.8.8.8:443#1.00MB/s-NRT\n1.1.1.1:443#20.00MB/s-HKG", "")}
	s.save(r)
	c, e := s.preparePublication(context.Background(), r.ID, "data/my.txt")
	if e != nil || c.Count != 1 || c.FallbackCount != 1 || c.Shortfall != 2 || c.Policy.Colo != "NRT" || !strings.Contains(c.Content, "Mine-NRT") {
		t.Fatal("generic measured-Colo target rejected/mislabelled", c, e)
	}
	other, e := s.preparePublication(context.Background(), r.ID, "data/HK-family.json")
	if e != nil || other.Digest == c.Digest {
		t.Fatal("digest not bound to exact target", other, e)
	}
	r.Request.Colo = ""
	s.save(r)
	if _, e = s.preparePublication(context.Background(), r.ID, "data/my.txt"); e == nil {
		t.Fatal("ambiguous generic region accepted")
	}
	c, e = s.preparePublication(context.Background(), r.ID, "data/my.txt", "HKG")
	if e != nil || c.Policy.Colo != "HKG" || c.Count != 1 {
		t.Fatal(c, e)
	}
	p.removed = true
	_, e = s.publish(context.Background(), PublishRequest{ID: r.ID, Target: c.Target, Colo: "HKG", Digest: c.Digest, ExpectedSHA: c.PreviousSHA, Confirm: c.Target})
	if e == nil || p.writes != 0 {
		t.Fatal("removed directory member wrote", e)
	}
	p.removed = false
	for _, path := range []string{"data/../root.txt", "data/%2e%2e/root.txt", "data/my.txt?ref=x", "data/my.txt#x", "data/link.txt", "root.txt", "data/new.txt", "data/sub/../../root"} {
		if _, e = s.preparePublication(context.Background(), r.ID, path, "HKG"); e == nil {
			t.Fatal("unsafe or unlisted target allowed", path)
		}
	}
	c, e = s.preparePublication(context.Background(), r.ID, "data/my.txt", "HKG")
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.publish(context.Background(), PublishRequest{ID: r.ID, Target: c.Target, Colo: "HKG", Digest: c.Digest, ExpectedSHA: c.PreviousSHA, Confirm: c.Target})
	if e != nil || !a.Verified || p.writes != 1 {
		t.Fatal(a, e)
	}
}

type dynamicPublishTransport struct {
	publishTransport
	removed bool
}

func (p *dynamicPublishTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "/git/trees/") {
		res, e := (targetsTransport{}).RoundTrip(r)
		if strings.Contains(r.URL.Path, "/aaaaaaaa") {
			b, _ := io.ReadAll(res.Body)
			body := strings.ReplaceAll(strings.ReplaceAll(string(b), `"sha":"one"`, `"sha":"`+p.sha+`"`), `"sha":"two"`, `"sha":"`+p.sha+`"`)
			res.Body = io.NopCloser(strings.NewReader(body))
		}
		if p.removed && strings.Contains(r.URL.Path, "/aaaaaaaa") {
			res.Body = io.NopCloser(strings.NewReader(`{"tree":[]}`))
		}
		return res, e
	}
	return p.publishTransport.RoundTrip(r)
}

func TestCanonicalPublishPoliciesRemainMeasured(t *testing.T) {
	for _, policy := range publishPolicies {
		r := &Run{State: "completed", Request: Request{Colo: policy.Colo}, Results: parseResults("8.8.8.8:443#0.001MB/s-"+policy.Colo, "")}
		c, e := publicationCandidate(r, policy.Target, policy.Colo)
		if e != nil || c.Policy != policy || c.Count != 1 || c.FallbackCount != 1 || c.Shortfall != 2 {
			t.Fatal("canonical policy changed", policy, c, e)
		}
	}
}
func TestDataPathLiteralBoundaries(t *testing.T) {
	for _, path := range []string{"data/../x", "data/a/../../x", "data//x", "data/./x", "data/x/", "data/%2Ffoo", "data/x%252e", "data/x?ref=y", "data/x#z", "data/xx\\yy", "data/x\x00.txt", "data/x\n.txt", "DATA/x", "data"} {
		if safeDataTarget(path) {
			t.Fatal("unsafe path accepted", path)
		}
	}
	for _, path := range []string{"data/x.csv", "data/sub/name.json", "data/地区 文件.txt"} {
		if !safeDataTarget(path) {
			t.Fatal("regular non-TXT/Unicode path rejected", path)
		}
	}
	if githubTargetPath("data/地区 文件.txt") == "data/地区 文件.txt" {
		t.Fatal("path segments not escaped")
	}
}
func TestGenericPreviewDigestAndMembershipRaces(t *testing.T) {
	s := newServer(t.TempDir())
	p := &dynamicPublishTransport{publishTransport: publishTransport{t: t, sha: "oldsha", content: base64.StdEncoding.EncodeToString([]byte("old"))}}
	s.client.Transport = p
	r := &Run{ID: "20261112T080000.000000000", State: "completed", Request: Request{Colo: "NRT"}, Results: parseResults("8.8.8.8:443#1.00MB/s-NRT", "")}
	s.save(r)
	c, e := s.preparePublication(context.Background(), r.ID, "data/my.txt")
	if e != nil {
		t.Fatal(e)
	}
	q := PublishRequest{ID: r.ID, Target: c.Target, Colo: "NRT", Digest: c.Digest, ExpectedSHA: c.PreviousSHA, Confirm: c.Target}
	// Same candidate bytes and target, but changed previous blob must invalidate digest.
	p.sha = "external-change"
	fresh, e := s.preparePublication(context.Background(), r.ID, q.Target)
	if e != nil || fresh.Digest == c.Digest {
		t.Fatal("previous SHA absent from digest", fresh, e)
	}
	q.ExpectedSHA = p.sha
	if _, e = s.publish(context.Background(), q); e == nil || p.writes != 0 {
		t.Fatal("old digest allowed changed prior blob", e)
	}
	q.Digest = fresh.Digest
	q.Colo = "HKG"
	if _, e = s.publish(context.Background(), q); e == nil || p.writes != 0 {
		t.Fatal("changed measured Colo allowed", e)
	}
}
func TestPreviousBinaryContentIsNotSilentlyReplaced(t *testing.T) {
	if _, e := decodeGitHubFile(GitHubFile{Content: base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe})}); e == nil {
		t.Fatal("binary previous content silently displayed as text")
	}
}
func TestDynamicPublishUI(t *testing.T) {
	for _, control := range []string{`id="publish-refresh"`, `id="publish-colo"`, `id="publish-target-status"`} {
		if !strings.Contains(indexHTML, control) {
			t.Fatal("missing dynamic publication control", control)
		}
	}
	if strings.Contains(indexHTML, `<option value="data/hk.txt">`) || !strings.Contains(appJS, "api('publish-targets')") {
		t.Fatal("hardcoded targets remain")
	}
}
func TestPublishTargetsDynamicAllRegularFiles(t *testing.T) {
	s := newServer(t.TempDir())
	s.client.Transport = targetsTransport{}
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18091/api/publish-targets", nil))
	if w.Code != 200 {
		t.Fatalf("live target listing absent: %d %s", w.Code, w.Body)
	}
	var x struct {
		Targets []struct {
			Target string `json:"target"`
		}
	}
	if e := json.Unmarshal(w.Body.Bytes(), &x); e != nil {
		t.Fatal(e)
	}
	got := []string{}
	for _, v := range x.Targets {
		got = append(got, v.Target)
	}
	if strings.Join(got, ",") != "data/HK-family.json,data/my.txt,data/sub/nrt.csv" {
		t.Fatalf("not complete regular-file inventory: %v", got)
	}
	s.client.Transport = targetsTransport{truncated: true}
	w = httptest.NewRecorder()
	s.handler().ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18091/api/publish-targets", nil))
	if w.Code != 502 {
		t.Fatal("partial inventory accepted", w.Code)
	}
}
