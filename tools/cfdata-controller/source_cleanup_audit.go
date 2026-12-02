package main

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Set by the server only at creation of NEW manual jobs. Never backfilled.
type CleanupContract struct {
	DeleteFailed  bool     `json:"delete_failed,omitempty"`
	ThresholdMbps float64  `json:"threshold_mbps,omitempty"`
	Version       int      `json:"version"`
	Repository    string   `json:"repository"`
	Ref           string   `json:"ref"`
	Sources       []Source `json:"sources"`
}
type CleanupChange struct {
	Path        string `json:"path"`
	Mode        string `json:"mode"`
	PreviousSHA string `json:"previous_sha"`
	NewSHA      string `json:"new_sha"`
	Before      []byte `json:"before"`
	After       []byte `json:"after"`
	RemovedRows int    `json:"removed_rows"`
}
type CleanupAudit struct {
	DeleteFailed  bool               `json:"delete_failed,omitempty"`
	FailedHosts   []string           `json:"failed_hosts,omitempty"`
	ThresholdMbps float64            `json:"threshold_mbps,omitempty"`
	PlannedRows   int                `json:"planned_rows"`
	Version       int                `json:"version"`
	State         string             `json:"state"`
	Error         string             `json:"error,omitempty"`
	Attempts      int                `json:"attempts"`
	Updated       time.Time          `json:"updated"`
	SlowHosts     map[string]float64 `json:"slow_hosts_mbps"`
	Parent        string             `json:"parent,omitempty"`
	Commit        string             `json:"commit,omitempty"`
	Files         []CleanupChange    `json:"files"`
	RemovedRows   int                `json:"removed_rows"`
}

var cleanupMu sync.Mutex

func gitBlobSHA(b []byte) string {
	return fmt.Sprintf("%x", sha1.Sum(append([]byte(fmt.Sprintf("blob %d\x00", len(b))), b...)))
}
func durableJSON(path string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	f, e := os.OpenFile(path+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = os.Rename(path+".tmp", path); e != nil {
		return e
	}
	d, e := os.Open(filepath.Dir(path))
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}
func (s *Server) cleanupStatus(id string) *CleanupAudit {
	if !idRE.MatchString(id) {
		return nil
	}
	b, e := os.ReadFile(filepath.Join(s.dir, "runs", id, "source-cleanup.json"))
	if os.IsNotExist(e) {
		return nil
	}
	a := &CleanupAudit{}
	if e != nil || json.Unmarshal(b, a) != nil {
		a.State = "failed"
		a.Error = "cleanup audit unreadable; fail closed"
	}
	return a
}
func cleanupThreshold(c *CleanupContract) (float64, error) {
	if c != nil {
		if c.Version == 1 && !c.DeleteFailed && (c.ThresholdMbps == 0 || c.ThresholdMbps == 5) {
			return 5, nil
		}
		if c.Version == 2 && !c.DeleteFailed && c.ThresholdMbps == 20 {
			return 20, nil
		}
		if c.Version == 3 && c.DeleteFailed && c.ThresholdMbps == 20 {
			return 20, nil
		}
	}
	return 0, errors.New("unsupported or changed source cleanup cutoff")
}
func cleanupEligible(r *Run) bool {
	c := r.CleanupContract
	_, err := cleanupThreshold(c)
	return err == nil && c.Repository == "fefz/ccffip" && c.Ref == "main" && (r.State == "completed" || r.State == "completed_zero_positive") && r.Exit == 0 && !r.Ended.IsZero()
}
func (s *Server) cleanupRun(ctx context.Context, id string) (err error) {
	cleanupMu.Lock()
	defer cleanupMu.Unlock()
	publicationMu.Lock()
	defer publicationMu.Unlock()
	r, e := s.load(id)
	if e != nil {
		return e
	}
	if !cleanupEligible(r) {
		return errors.New("source cleanup requires a successful new-contract manual run")
	}
	dir := filepath.Join(s.dir, "runs", id)
	threshold, e := cleanupThreshold(r.CleanupContract)
	if e != nil {
		return e
	}
	a := s.cleanupStatus(id)
	if a == nil {
		a = &CleanupAudit{Version: r.CleanupContract.Version, ThresholdMbps: threshold, DeleteFailed: r.CleanupContract.DeleteFailed}
	}
	if a.Version != r.CleanupContract.Version || a.DeleteFailed != r.CleanupContract.DeleteFailed || (!a.DeleteFailed && len(a.FailedHosts) != 0) || (a.ThresholdMbps != 0 && a.ThresholdMbps != threshold) || (a.Version >= 2 && a.ThresholdMbps != threshold) {
		return errors.New("unsupported/unreadable cleanup audit; no write")
	}
	if a.State == "verified" {
		return nil
	}
	a.Attempts++
	a.State = "pending"
	a.Error = ""
	a.Updated = time.Now().UTC()
	persist := func() error { return durableJSON(filepath.Join(dir, "source-cleanup.json"), a) }
	if e = persist(); e != nil {
		return e
	}
	defer func() {
		a.Updated = time.Now().UTC()
		if err != nil {
			a.State = "failed"
			a.Error = err.Error()
		}
		if e := persist(); e != nil {
			err = fmt.Errorf("cleanup audit durability: %w", e)
		}
	}()
	input, e := os.ReadFile(filepath.Join(dir, "input.txt"))
	if e != nil {
		return e
	}
	if fmt.Sprintf("%x", sha256.Sum256(input)) != r.InputSHA {
		return errors.New("cleanup input SHA mismatch")
	}
	log, e := os.ReadFile(filepath.Join(dir, "native.log"))
	if e != nil {
		return e
	}
	slow, e := cleanupSlowHosts(input, log, threshold)
	if e != nil {
		return e
	}
	a.SlowHosts = slow
	a.FailedHosts = nil
	if r.CleanupContract.DeleteFailed {
		a.FailedHosts, e = cleanupFailureHosts(input, log)
		if e != nil {
			return e
		}
	}
	if len(slow) == 0 && len(a.FailedHosts) == 0 {
		a.State = "verified"
		return nil
	}
	return s.cleanupCommit(ctx, r, a, persist)
}
