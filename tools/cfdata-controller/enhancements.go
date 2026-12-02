package main

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
)

type PreviewRow struct {
	Result
	Qualified bool `json:"qualified"`
	Fallback  bool `json:"fallback"`
}
type ResultPreview struct {
	Warning                string       `json:"warning"`
	Rows                   []PreviewRow `json:"rows"`
	QualifiedCount         int          `json:"qualified_count"`
	MinMbps                float64      `json:"min_mbps"`
	Selected               []PreviewRow `json:"selected"`
	SelectedCount          int          `json:"selected_count"`
	SelectedQualifiedCount int          `json:"selected_qualified_count"`
	FallbackCount          int          `json:"fallback_count"`
	Shortfall              int          `json:"shortfall"`
}

func (s *Server) resultPreview(r *Run) ResultPreview {
	rows := r.Results
	if r.State == "running" || r.State == "cancelling" {
		if b, e := os.ReadFile(filepath.Join(s.dir, "runs", r.ID, "native.txt")); e == nil {
			rows = parseResults(string(b), r.Request.Colo)
		}
	}
	p := ResultPreview{Rows: []PreviewRow{}, MinMbps: r.Request.MinMbps, Warning: selectionWarning(r)}
	for _, x := range rows {
		ok := x.Mbps >= r.Request.MinMbps
		p.Rows = append(p.Rows, PreviewRow{Result: x, Qualified: ok})
		if ok {
			p.QualifiedCount++
		}
	}
	p.Selected = selectResults(rows, r.Request.Colo, r.Request.MinMbps, 3)
	p.SelectedCount = len(p.Selected)
	p.Shortfall = 3 - p.SelectedCount
	for _, x := range p.Selected {
		if x.Qualified {
			p.SelectedQualifiedCount++
		} else {
			p.FallbackCount++
		}
	}
	return p
}

type SourceContent struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}
type SourcePreview struct {
	Commit    string          `json:"commit"`
	Files     []string        `json:"files"`
	Count     int             `json:"count"`
	Endpoints []string        `json:"endpoints"`
	Contents  []SourceContent `json:"contents"`
}

func (s *Server) snapshotAt(ctx context.Context, commit string) (Snapshot, error) {
	if commit == "" {
		return s.snapshot(ctx)
	}
	var entries []Source
	if err := s.apiGet(ctx, "contents/?ref="+url.QueryEscape(commit), &entries); err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{Commit: commit, Sources: []Source{}}
	for _, x := range entries {
		if x.Type == "file" && fileRE.MatchString(x.Name) {
			snap.Sources = append(snap.Sources, x)
		}
	}
	sort.Slice(snap.Sources, func(i, j int) bool { return snap.Sources[i].Name < snap.Sources[j].Name })
	return snap, nil
}
func (s *Server) previewSources(ctx context.Context, q Request) (SourcePreview, error) {
	snap, err := s.snapshotAt(ctx, q.Commit)
	if err != nil {
		return SourcePreview{}, err
	}
	p := SourcePreview{Commit: snap.Commit, Contents: []SourceContent{}}
	fetch := s.fetcher(snap, "")
	p.Endpoints, p.Files, err = expand(ctx, q.Sources, func(c context.Context, n string) ([]byte, error) {
		b, e := fetch(c, n)
		if e == nil {
			p.Contents = append(p.Contents, SourceContent{n, string(b)})
		}
		return b, e
	})
	p.Count = len(p.Endpoints)
	return p, err
}

func configuredArgs(dir string, q Request) []string {
	a := nativeArgs(dir, q.Colo)
	n := q.Concurrency
	if n == 0 {
		n = 30
	}
	for i := 0; i < len(a)-1; i++ {
		switch a[i] {
		case "-nsbthreads":
			a[i+1] = strconv.Itoa(n)
		case "-nsbspeedlimit":
			// Native zero disables downloads; 20001 exceeds our 20000 inputs.
			if q.SpeedLimit > 0 {
				a[i+1] = strconv.Itoa(q.SpeedLimit)
			}
		case "-nsbspeedmin":
			a[i+1] = strconv.FormatFloat(q.MinMbps/8, 'f', -1, 64)
		}
	}
	return a
}
