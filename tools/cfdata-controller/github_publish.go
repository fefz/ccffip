package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var publicationMu sync.Mutex

type GitHubFile struct {
	Encoding string `json:"encoding"`
	SHA      string `json:"sha"`
	Content  string `json:"content"`
}
type PublishRequest struct {
	Colo        string `json:"colo,omitempty"`
	ID          string `json:"id"`
	Target      string `json:"target"`
	Digest      string `json:"digest"`
	ExpectedSHA string `json:"expected_sha"`
	Confirm     string `json:"confirm"`
}
type PublicationPreview struct {
	PublicationCandidate
	PreviousSHA     string `json:"previous_sha"`
	PreviousContent string `json:"previous_content"`
	Overwrite       bool   `json:"overwrite"`
}
type PublicationAudit struct {
	Target      string    `json:"target"`
	PreviousSHA string    `json:"previous_sha"`
	NewSHA      string    `json:"new_sha"`
	Commit      string    `json:"commit"`
	Digest      string    `json:"digest"`
	Count       int       `json:"count"`
	Time        time.Time `json:"time"`
	Verified    bool      `json:"verified"`
	Error       string    `json:"error,omitempty"`
}

func (s *Server) github(ctx context.Context, method, path string, body any, out any) (int, error) {
	var input io.Reader
	if body != nil {
		b, e := json.Marshal(body)
		if e != nil {
			return 0, e
		}
		input = bytes.NewReader(b)
	}
	r, e := http.NewRequestWithContext(ctx, method, "https://api.github.com/repos/fefz/ccffip/"+path, input)
	if e != nil {
		return 0, e
	}
	r.Header.Set("Accept", "application/vnd.github+json")
	r.Header.Set("User-Agent", "CFData-host-controller")
	r.Header.Set("Content-Type", "application/json")
	token := os.Getenv("GH_TOKEN")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	res, e := s.client.Do(r)
	if e != nil {
		return 0, e
	}
	defer res.Body.Close()
	if res.StatusCode == 404 && method == "GET" {
		return 404, nil
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return res.StatusCode, fmt.Errorf("GitHub %s HTTP %d (no automatic overwrite/retry)", method, res.StatusCode)
	}
	if out != nil {
		e = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
	}
	return res.StatusCode, e
}
func decodeGitHubFile(f GitHubFile) (string, error) {
	if f.Encoding != "" && f.Encoding != "base64" {
		return "", errors.New("GitHub previous content unavailable as base64; unsupported preview, no write")
	}
	b, e := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
	if e == nil && !utf8.Valid(b) {
		return "", errors.New("binary/non-UTF-8 file: text publication preview unsupported; no write")
	}
	return string(b), e
}
func (s *Server) preparePublication(ctx context.Context, id, target string, selectedColo ...string) (PublicationPreview, error) {
	r, e := s.load(id)
	if e != nil {
		return PublicationPreview{}, e
	}
	if !safeDataTarget(target) {
		return PublicationPreview{}, errors.New("unsafe data/ target")
	}
	smoke := target == "data/web-controller-smoke-"+r.ID+".txt"
	memberSHA := ""
	if !smoke {
		targets, err := s.publishTargets(ctx)
		if err != nil {
			return PublicationPreview{}, err
		}
		for _, x := range targets.Targets {
			if x.Target == target {
				memberSHA = x.SHA
			}
		}
		if memberSHA == "" {
			return PublicationPreview{}, errors.New("target is not a current regular file in GitHub data/")
		}
	}
	colo := ""
	if len(selectedColo) > 0 {
		colo = selectedColo[0]
	}
	c, e := publicationCandidate(r, target, colo)
	if e != nil {
		return PublicationPreview{}, e
	}
	p := PublicationPreview{PublicationCandidate: c}
	var f GitHubFile
	status, e := s.github(ctx, "GET", "contents/"+githubTargetPath(target)+"?ref=main", nil, &f)
	if e != nil {
		return p, e
	}
	if !smoke && (status != 200 || f.SHA != memberSHA) {
		return p, errors.New("GitHub target changed since directory listing; preview again")
	}
	if status == 200 {
		p.PreviousSHA = f.SHA
		p.Overwrite = true
		p.PreviousContent, e = decodeGitHubFile(f)
	}
	if e == nil {
		binding, _ := json.Marshal([]string{target, c.Policy.Colo, p.PreviousSHA, c.Content})
		sum := sha256.Sum256(binding)
		p.Digest = hex.EncodeToString(sum[:])
	}
	return p, e
}
func (s *Server) publish(ctx context.Context, q PublishRequest) (a PublicationAudit, err error) {
	publicationMu.Lock()
	defer publicationMu.Unlock()
	p, e := s.preparePublication(ctx, q.ID, q.Target, q.Colo)
	if e != nil {
		return a, e
	}
	if q.Confirm != q.Target || q.Digest != p.Digest || q.ExpectedSHA != p.PreviousSHA {
		return a, errors.New("confirmation, candidate digest or previous SHA changed; preview again")
	}
	a = PublicationAudit{Target: q.Target, PreviousSHA: p.PreviousSHA, Digest: p.Digest, Count: p.Count, Time: time.Now().UTC()}
	path := filepath.Join(s.dir, "runs", q.ID)
	// Preserve the intended bytes and pending evidence before the external write.
	if e = os.WriteFile(filepath.Join(path, "publish-candidate.txt"), []byte(p.Content), 0600); e != nil {
		return a, e
	}
	persist := func() error {
		b, e := json.Marshal(a)
		if e != nil {
			return e
		}
		f, e := os.OpenFile(filepath.Join(path, "publication.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		defer f.Close()
		if _, e = f.Write(append(b, '\n')); e != nil {
			return e
		}
		return f.Sync()
	}
	if e = persist(); e != nil {
		return a, e
	}
	defer func() {
		if err != nil {
			a.Error = err.Error()
		}
		if e := persist(); e != nil && err == nil {
			err = fmt.Errorf("publication readback established but audit persistence failed: %w", e)
		}
	}()
	if p.PreviousContent == p.Content {
		a.NewSHA = p.PreviousSHA
		if e = os.WriteFile(filepath.Join(path, "publish-readback.txt"), []byte(p.PreviousContent), 0600); e != nil {
			return a, e
		}
		a.Verified = true
		return a, nil
	}
	payload := map[string]string{"message": "manual CFData controller " + q.ID + " -> " + q.Target, "branch": "main", "content": base64.StdEncoding.EncodeToString([]byte(p.Content))}
	if p.PreviousSHA != "" {
		payload["sha"] = p.PreviousSHA
	}
	var result struct {
		Content GitHubFile `json:"content"`
		Commit  struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	_, e = s.github(ctx, "PUT", "contents/"+githubTargetPath(q.Target), payload, &result)
	if e != nil {
		return a, e
	}
	a.NewSHA = result.Content.SHA
	a.Commit = result.Commit.SHA
	var readback GitHubFile
	status, e := s.github(ctx, "GET", "contents/"+githubTargetPath(q.Target)+"?ref=main", nil, &readback)
	if e != nil {
		return a, e
	}
	actual, e := decodeGitHubFile(readback)
	if e != nil {
		return a, e
	}
	if status != 200 || actual != p.Content || readback.SHA != a.NewSHA {
		return a, errors.New("GitHub exact-target byte/SHA readback mismatch; publication not verified")
	}
	if e = os.WriteFile(filepath.Join(path, "publish-readback.txt"), []byte(actual), 0600); e != nil {
		return a, e
	}
	a.Verified = true
	return a, nil
}
func (s *Server) publicationRoute(w http.ResponseWriter, r *http.Request, write bool) {
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	var q PublishRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	d.DisallowUnknownFields()
	if e := d.Decode(&q); e != nil {
		fail(w, 400, e)
		return
	}
	if e := d.Decode(new(any)); e != io.EOF {
		fail(w, 400, "exactly one JSON object required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if write {
		a, e := s.publish(ctx, q)
		if e != nil {
			fail(w, 409, e)
			return
		}
		respond(w, a)
	} else {
		p, e := s.preparePublication(ctx, q.ID, q.Target, q.Colo)
		if e != nil {
			fail(w, 409, e)
			return
		}
		respond(w, p)
	}
}
