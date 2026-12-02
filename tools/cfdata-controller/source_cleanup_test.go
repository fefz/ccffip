package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestCleanupContractGatesAndDurableNoop(t *testing.T) {
	s := newServer(t.TempDir())
	r := &Run{ID: "20261123T000000.000000001", State: "completed", Exit: 0, Ended: time.Now(), CleanupContract: &CleanupContract{Version: 1, Repository: "fefz/ccffip", Ref: "main"}}
	dir := filepath.Join(s.dir, "runs", r.ID)
	s.save(r)
	input := []byte("1.1.1.1 443\n")
	r.InputSHA = fmt.Sprintf("%x", sha256.Sum256(input))
	s.save(r)
	os.WriteFile(filepath.Join(dir, "input.txt"), input, 0600)
	os.WriteFile(filepath.Join(dir, "native.log"), []byte("[speed] [1/1 100%] 1.1.1.1:443 测速失败\n"), 0600)
	if e := s.cleanupRun(context.Background(), r.ID); e != nil {
		t.Fatal(e)
	}
	a := s.cleanupStatus(r.ID)
	if a == nil || a.State != "verified" || a.RemovedRows != 0 {
		t.Fatalf("failed/unmeasured must be no-op: %#v", a)
	}
	os.WriteFile(filepath.Join(dir, "native.log"), []byte("[speed] [1/1 100%] 1.1.1.1:443 0.01MB/s\n"), 0600)
	if e := s.cleanupRun(context.Background(), r.ID); e != nil {
		t.Fatal(e)
	}
	if s.cleanupStatus(r.ID).Attempts != 1 {
		t.Fatal("verified cleanup rerun")
	}
	for _, state := range []string{"failed", "cancelled", "running", "interrupted"} {
		r.ID = "20261123T000000.000000002"
		r.State = state
		s.save(r)
		if e := s.cleanupRun(context.Background(), r.ID); e == nil {
			t.Fatalf("ineligible %s accepted", state)
		}
	}
	r.State = "completed"
	r.CleanupContract = nil
	s.save(r)
	if e := s.cleanupRun(context.Background(), r.ID); e == nil {
		t.Fatal("historical contract-less run accepted")
	}
}

func TestCleanupPreservesBytesAndScopesHostToTestedSource(t *testing.T) {
	before := []byte("\xef\xbb\xbf# comment\r\n1.1.1.1:443#slow\r\n1.1.1.1:8443#same host\n8.8.8.8:443#untested\r\nmalformed\n1.0.0.1:443")
	got, n := cleanupFilter(before, map[string]float64{"1.1.1.1": 1})
	want := "\xef\xbb\xbf# comment\r\n8.8.8.8:443#untested\r\nmalformed\n1.0.0.1:443"
	if string(got) != want || n != 2 {
		t.Fatalf("bytes changed beyond host lines: %q rows=%d", got, n)
	}
	got, n = cleanupFilter([]byte("\xef\xbb\xbf1.1.1.1:443\r\n"), map[string]float64{"1.1.1.1": 1})
	if string(got) != "\xef\xbb\xbf" || n != 1 {
		t.Fatalf("BOM lost: %q", got)
	}
}

func TestCleanupNativeMeasurementOnlyAndFastestHost(t *testing.T) {
	input := "8.8.8.8 443\n8.8.8.8 8443\n1.1.1.1 443\n9.9.9.9 443\n8.8.4.4 443\n1.0.0.1 443\n"
	log := "[speed] [1/6 10%] 8.8.8.8:443 0.01MB/s\n[speed] [2/6 20%] 8.8.8.8:8443 5Mbps\n[speed] [3/6 30%] 1.1.1.1:443 0.624MB/s\n[speed] [4/6 40%] 9.9.9.9:443 测速失败\n[speed] [5/6 50%] 8.8.4.4:443 0.00MB/s\n"
	got, err := cleanupSlowHosts([]byte(input), []byte(log))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"1.1.1.1": 4.992, "8.8.4.4": 0}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("actual numeric <5 only; fastest host protects exact5, failures/unmeasured excluded: got %#v", got)
	}
}
