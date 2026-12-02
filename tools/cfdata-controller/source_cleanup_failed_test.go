package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Isolated transport fixture; no public network and no claimed real measurements.
func TestCleanupFailedDownloadIsDeletedWithoutInventingZeroMbps(t *testing.T) {
	s, r, p := cleanupFixture(t)
	raw, _ := json.Marshal(r.CleanupContract)
	var policy map[string]any
	json.Unmarshal(raw, &policy)
	policy["version"] = 3
	policy["threshold_mbps"] = 20
	policy["delete_failed"] = true
	raw, _ = json.Marshal(policy)
	json.Unmarshal(raw, r.CleanupContract)
	s.save(r)
	if err := s.cleanupRun(context.Background(), r.ID); err != nil {
		t.Fatal(err)
	}
	a := s.cleanupStatus(r.ID)
	if a.State != "verified" || a.RemovedRows != 3 || p.updates != 1 {
		t.Fatalf("wrong failure deletion audit: %#v", a)
	}
	if strings.Contains(string(p.content), "9.9.9.9:") {
		t.Fatal("explicit failed endpoint retained")
	}
	if !strings.Contains(string(p.content), "8.8.8.8:443#unmeasured") {
		t.Fatal("untested endpoint deleted")
	}
	if _, ok := a.SlowHosts["9.9.9.9"]; ok {
		t.Fatal("failed download fabricated as a numeric speed")
	}
	raw, _ = json.Marshal(a)
	var audit map[string]any
	json.Unmarshal(raw, &audit)
	failures, ok := audit["failed_hosts"].([]any)
	if !ok || len(failures) != 1 || failures[0] != "9.9.9.9" || audit["delete_failed"] != true {
		t.Fatalf("failure evidence not separately audited: %s", raw)
	}
	if err := s.cleanupRun(context.Background(), r.ID); err != nil || p.updates != 1 {
		t.Fatal("non-idempotent failure cleanup", err)
	}
}

func TestCleanupFailedPortDoesNotDeleteHostWithTwentyMbpsSuccess(t *testing.T) {
	s, r, p := cleanupFixture(t)
	raw, _ := json.Marshal(r.CleanupContract)
	var policy map[string]any
	json.Unmarshal(raw, &policy)
	policy["version"] = 3
	policy["threshold_mbps"] = 20
	policy["delete_failed"] = true
	raw, _ = json.Marshal(policy)
	json.Unmarshal(raw, r.CleanupContract)
	s.save(r)
	dir := filepath.Join(s.dir, "runs", r.ID)
	log := "[speed] [1/3 33%] 1.1.1.1:443 0.01MB/s\n[speed] [2/3 66%] 9.9.9.9:443 测速失败\n[speed] [3/3 100%] 9.9.9.9:443 2.5MB/s\n"
	if err := os.WriteFile(filepath.Join(dir, "native.log"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.cleanupRun(context.Background(), r.ID); err != nil {
		t.Fatal(err)
	}
	if s.cleanupStatus(r.ID).RemovedRows != 2 || !strings.Contains(string(p.content), "9.9.9.9:") {
		t.Fatal("successful retry did not protect host")
	}
}

func TestCleanupFailureOnlyLogStillCleansExplicitFailure(t *testing.T) {
	s, r, p := cleanupFixture(t)
	raw, _ := json.Marshal(r.CleanupContract)
	var policy map[string]any
	json.Unmarshal(raw, &policy)
	policy["version"] = 3
	policy["threshold_mbps"] = 20
	policy["delete_failed"] = true
	raw, _ = json.Marshal(policy)
	json.Unmarshal(raw, r.CleanupContract)
	s.save(r)
	path := filepath.Join(s.dir, "runs", r.ID, "native.log")
	if err := os.WriteFile(path, []byte("[speed] [1/3 33%] 9.9.9.9:443 测速失败\nSSH transport timeout\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.cleanupRun(context.Background(), r.ID); err != nil {
		t.Fatal(err)
	}
	a := s.cleanupStatus(r.ID)
	if a.State != "verified" || a.RemovedRows != 1 || len(a.SlowHosts) != 0 || len(a.FailedHosts) != 1 || p.updates != 1 {
		t.Fatalf("failure-only cleanup missing: %#v", a)
	}
	if !strings.Contains(string(p.content), "1.1.1.1:443") {
		t.Fatal("unmeasured host lost")
	}
}

func TestCleanupFailedDownloadOutsideInputIsFailClosed(t *testing.T) {
	s, r, p := cleanupFixture(t)
	raw, _ := json.Marshal(r.CleanupContract)
	var policy map[string]any
	json.Unmarshal(raw, &policy)
	policy["version"] = 3
	policy["threshold_mbps"] = 20
	policy["delete_failed"] = true
	raw, _ = json.Marshal(policy)
	json.Unmarshal(raw, r.CleanupContract)
	s.save(r)
	path := filepath.Join(s.dir, "runs", r.ID, "native.log")
	if err := os.WriteFile(path, []byte("[speed] [1/1 100%] 203.0.113.9:443 测速失败\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.cleanupRun(context.Background(), r.ID); err == nil || p.updates != 0 {
		t.Fatal("outside-input failure admitted", err)
	}
}
