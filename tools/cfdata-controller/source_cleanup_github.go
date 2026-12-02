package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var cleanupSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

type cleanupTreeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

func (s *Server) cleanupHead(ctx context.Context) (string, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	_, e := s.github(ctx, "GET", "git/ref/heads/main", nil, &ref)
	if e == nil && !cleanupSHA.MatchString(ref.Object.SHA) {
		e = errors.New("invalid GitHub main HEAD")
	}
	return ref.Object.SHA, e
}
func (s *Server) cleanupLanded(ctx context.Context, commit, head string) (bool, error) {
	if commit == head {
		return true, nil
	}
	var comparison struct {
		Status string `json:"status"`
	}
	_, e := s.github(ctx, "GET", "compare/"+commit+"..."+head, nil, &comparison)
	return comparison.Status == "ahead" || comparison.Status == "identical", e
}
func (s *Server) verifyCleanupCommit(ctx context.Context, a *CleanupAudit) error {
	for _, f := range a.Files {
		for _, ref := range []string{a.Commit, "main"} {
			var readback GitHubFile
			status, e := s.github(ctx, "GET", "contents/"+url.PathEscape(f.Path)+"?ref="+ref, nil, &readback)
			if e != nil {
				return e
			}
			text, e := decodeGitHubFile(readback)
			if e != nil {
				return e
			}
			if status != 200 || readback.Encoding != "base64" || readback.SHA != f.NewSHA || gitBlobSHA([]byte(text)) != f.NewSHA || text != string(f.After) {
				return fmt.Errorf("cleanup exact target byte/SHA readback mismatch at %s; no verified deletion claim", ref)
			}
		}
	}
	a.State = "verified"
	a.RemovedRows = a.PlannedRows
	a.Error = ""
	return nil
}
func (s *Server) cleanupCommit(ctx context.Context, r *Run, a *CleanupAudit, persist func() error) error {
	threshold, err := cleanupThreshold(r.CleanupContract)
	if err != nil {
		return err
	}
	if !cleanupSHA.MatchString(r.Commit) || len(r.CleanupContract.Sources) == 0 {
		return errors.New("missing pinned source provenance")
	}
	// Validate archived original bytes and derive per-file host scope before any write.
	scope := map[string]map[string]bool{}
	eligible := map[string]bool{}
	for host := range a.SlowHosts {
		eligible[host] = true
	}
	for _, host := range a.FailedHosts {
		eligible[host] = true
	}
	members := map[string]bool{}
	for _, n := range r.Files {
		members[n] = true
	}
	for _, f := range r.CleanupContract.Sources {
		if !members[f.Name] || !fileRE.MatchString(f.Name) || strings.HasSuffix(f.Name, "-sources.txt") || f.Type != "file" || !cleanupSHA.MatchString(f.SHA) {
			return errors.New("invalid pinned cleanup source")
		}
		b, e := os.ReadFile(filepath.Join(s.dir, "runs", r.ID, "sources", f.Name))
		if e != nil {
			return e
		}
		if gitBlobSHA(b) != f.SHA {
			return errors.New("archived source blob SHA mismatch")
		}
		hosts := map[string]bool{}
		for _, line := range strings.Split(strings.TrimPrefix(string(b), "\ufeff"), "\n") {
			ep, e := endpoint(strings.TrimSpace(line))
			if e != nil {
				continue
			}
			h, _, _ := net.SplitHostPort(ep)
			if eligible[h] {
				hosts[h] = true
			}
		}
		if len(hosts) > 0 {
			scope[f.Name] = hosts
		}
	}
	if len(scope) == 0 {
		return errors.New("measured slow hosts lack pinned tested-source membership")
	}
	head, e := s.cleanupHead(ctx)
	if e != nil {
		return e
	}
	// A lost PATCH reply or crash is reconciled against the durable commit before
	// planning another write. A later descendant main is also a successful landing.
	if a.Commit != "" {
		landed, e := s.cleanupLanded(ctx, a.Commit, head)
		if e != nil {
			return e
		}
		if landed {
			return s.verifyCleanupCommit(ctx, a)
		}
	}
	var parent struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if _, e = s.github(ctx, "GET", "git/commits/"+head, nil, &parent); e != nil {
		return e
	}
	var tree struct {
		Truncated bool               `json:"truncated"`
		Tree      []cleanupTreeEntry `json:"tree"`
	}
	if _, e = s.github(ctx, "GET", "git/trees/"+parent.Tree.SHA, nil, &tree); e != nil {
		return e
	}
	if tree.Truncated {
		return errors.New("truncated cleanup source tree")
	}
	entries := map[string]cleanupTreeEntry{}
	for _, f := range tree.Tree {
		entries[f.Path] = f
	}
	a.Parent = head
	a.Commit = ""
	a.Files = nil
	a.RemovedRows = 0
	a.PlannedRows = 0
	for _, source := range r.CleanupContract.Sources {
		hosts, ok := scope[source.Name]
		if !ok {
			continue
		}
		f, exists := entries[source.Name]
		if !exists {
			continue
		} // deleted elsewhere; never resurrect
		if f.Type != "blob" || (f.Mode != "100644" && f.Mode != "100755") {
			return errors.New("cleanup source no longer regular file")
		}
		var current GitHubFile
		status, e := s.github(ctx, "GET", "contents/"+url.PathEscape(f.Path)+"?ref="+head, nil, &current)
		if e != nil {
			return e
		}
		text, e := decodeGitHubFile(current)
		if e != nil {
			return e
		}
		if status != 200 || current.Encoding != "base64" || current.SHA != f.SHA || gitBlobSHA([]byte(text)) != f.SHA {
			return errors.New("cleanup HEAD content/SHA mismatch")
		}
		after, n := cleanupFilterHosts([]byte(text), hosts)
		if n == 0 {
			continue
		}
		a.Files = append(a.Files, CleanupChange{Path: f.Path, Mode: f.Mode, PreviousSHA: f.SHA, NewSHA: gitBlobSHA(after), Before: []byte(text), After: after, RemovedRows: n})
		a.PlannedRows += n
	}
	if len(a.Files) == 0 {
		a.State = "verified"
		return nil
	}
	if e = persist(); e != nil {
		return e
	}
	changes := []cleanupTreeEntry{}
	for _, f := range a.Files {
		var blob struct {
			SHA string `json:"sha"`
		}
		if _, e = s.github(ctx, "POST", "git/blobs", map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString(f.After)}, &blob); e != nil {
			return e
		}
		if blob.SHA != f.NewSHA {
			return errors.New("cleanup uploaded blob SHA mismatch")
		}
		changes = append(changes, cleanupTreeEntry{Path: f.Path, Mode: f.Mode, Type: "blob", SHA: blob.SHA})
	}
	var newTree struct {
		SHA string `json:"sha"`
	}
	if _, e = s.github(ctx, "POST", "git/trees", map[string]any{"base_tree": parent.Tree.SHA, "tree": changes}, &newTree); e != nil {
		return e
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	message := fmt.Sprintf("CFData manual %s: remove measured hosts below %g Mbps", r.ID, threshold)
	if r.CleanupContract.DeleteFailed {
		message += " or explicitly failed downloads"
	}
	if _, e = s.github(ctx, "POST", "git/commits", map[string]any{"message": message, "tree": newTree.SHA, "parents": []string{head}}, &commit); e != nil {
		return e
	}
	if !cleanupSHA.MatchString(commit.SHA) {
		return errors.New("invalid cleanup commit SHA")
	}
	a.Commit = commit.SHA
	if e = persist(); e != nil {
		return e
	} // fsynced full intent BEFORE branch mutation
	_, writeErr := s.github(ctx, "PATCH", "git/refs/heads/main", map[string]any{"sha": a.Commit, "force": false}, nil)
	latest, e := s.cleanupHead(ctx)
	if e != nil {
		return fmt.Errorf("cleanup branch readback after write: %w", e)
	}
	landed, e := s.cleanupLanded(ctx, a.Commit, latest)
	if e != nil {
		return e
	}
	if !landed {
		if writeErr != nil {
			return writeErr
		}
		return errors.New("cleanup commit not on main; retry fresh HEAD without rerunning measurements")
	}
	return s.verifyCleanupCommit(ctx, a)
}
