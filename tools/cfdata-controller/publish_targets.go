package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

type PublishTarget struct {
	Target string         `json:"target"`
	SHA    string         `json:"sha"`
	Policy *PublishPolicy `json:"policy,omitempty"`
}
type PublishTargets struct {
	Repository  string          `json:"repository"`
	Branch      string          `json:"branch"`
	Tree        string          `json:"tree"`
	Targets     []PublishTarget `json:"targets"`
	Unsupported []string        `json:"unsupported"`
}
type githubTree struct {
	SHA       string `json:"sha"`
	Truncated bool   `json:"truncated"`
	Tree      []struct {
		Path string `json:"path"`
		Type string `json:"type"`
		Mode string `json:"mode"`
		SHA  string `json:"sha"`
	} `json:"tree"`
}

var gitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

func safeDataTarget(target string) bool {
	if !utf8.ValidString(target) || !strings.HasPrefix(target, "data/") || strings.ContainsAny(target, `\%?#`) {
		return false
	}
	for _, c := range target {
		if unicode.IsControl(c) {
			return false
		}
	}
	for _, part := range strings.Split(target, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
func githubTargetPath(target string) string {
	parts := strings.Split(target, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}
func (s *Server) publishTargets(ctx context.Context) (PublishTargets, error) {
	out := PublishTargets{Repository: "fefz/ccffip", Branch: "main", Targets: []PublishTarget{}, Unsupported: []string{}}
	var root githubTree
	code, e := s.github(ctx, "GET", "git/trees/main", nil, &root)
	if e != nil {
		return out, e
	}
	if code != 200 || root.Truncated {
		return out, errors.New("complete GitHub root tree required")
	}
	dataSHA := ""
	for _, x := range root.Tree {
		if x.Path == "data" && x.Type == "tree" && x.Mode == "040000" {
			dataSHA = x.SHA
		}
	}
	if !gitSHA.MatchString(dataSHA) {
		return out, errors.New("GitHub data/ directory missing")
	}
	var data githubTree
	code, e = s.github(ctx, "GET", "git/trees/"+dataSHA+"?recursive=1", nil, &data)
	if e != nil {
		return out, e
	}
	if code != 200 || data.Truncated {
		return out, errors.New("complete GitHub data/ tree required; truncated inventory rejected")
	}
	out.Tree = dataSHA
	for _, x := range data.Tree {
		if x.Type != "blob" || (x.Mode != "100644" && x.Mode != "100755") {
			continue
		}
		target := "data/" + x.Path
		if !safeDataTarget(target) {
			out.Unsupported = append(out.Unsupported, target)
			continue
		}
		t := PublishTarget{Target: target, SHA: x.SHA}
		for i := range publishPolicies {
			if publishPolicies[i].Target == target {
				p := publishPolicies[i]
				t.Policy = &p
			}
		}
		out.Targets = append(out.Targets, t)
	}
	sort.Slice(out.Targets, func(i, j int) bool { return out.Targets[i].Target < out.Targets[j].Target })
	sort.Strings(out.Unsupported)
	return out, nil
}
func (s *Server) publishTargetsRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		fail(w, 405, "GET required")
		return
	}
	targets, e := s.publishTargets(r.Context())
	if e != nil {
		fail(w, 502, e)
		return
	}
	respond(w, targets)
}
