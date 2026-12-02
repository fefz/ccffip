package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Controlled local GitHub transport; these values are fixtures, not measurements.
func TestCleanupTwentyMbpsContractUsesStrictBoundaryAndProtectsFastestHost(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			s, r, p := cleanupFixture(t)
			before := []byte("\xef\xbb\xbf# controlled fixture, NOT real measurements\r\n1.1.1.1:443#below20\r\n1.1.1.1:8443#same host\n8.8.8.8:443#exact20\n8.8.8.8:8443#slower port protected\n9.9.9.9:443#failed\n8.8.4.4:443#unmeasured\n1.0.0.1:443#numeric zero\n")
			input := []byte("1.1.1.1 443\n8.8.8.8 443\n8.8.8.8 8443\n9.9.9.9 443\n8.8.4.4 443\n1.0.0.1 443\n")
			log := []byte("# CONTROLLED FIXTURE, NOT REAL MEASUREMENTS\n[speed] [1/6 10%] 1.1.1.1:443 2.499MB/s\n[speed] [2/6 20%] 8.8.8.8:443 2.5MB/s\n[speed] [3/6 30%] 8.8.8.8:8443 1Mbps\n[speed] [4/6 40%] 9.9.9.9:443 测速失败\n[speed] [5/6 50%] 1.0.0.1:443 0.00MB/s\n")
			p.content = before
			r.CleanupContract.Version = version
			if version == 2 {
				r.CleanupContract.ThresholdMbps = 20
			}
			r.CleanupContract.Sources[0].SHA = gitBlobSHA(before)
			r.InputSHA = fmt.Sprintf("%x", sha256.Sum256(input))
			s.save(r)
			dir := filepath.Join(s.dir, "runs", r.ID)
			for name, data := range map[string][]byte{"sources/cm_sg_1121.txt": before, "input.txt": input, "native.log": log} {
				if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.cleanupRun(context.Background(), r.ID); err != nil {
				t.Fatal(err)
			}
			removed := 1
			if version == 2 {
				removed = 3
			}
			a := s.cleanupStatus(r.ID)
			if a.State != "verified" || a.RemovedRows != removed || p.updates != 1 {
				t.Fatalf("wrong v%d audit: %#v writes=%d", version, a, p.updates)
			}
			if strings.Contains(string(p.content), "1.1.1.1:") != (version == 1) {
				t.Fatalf("v%d cutoff not respected: %s", version, p.content)
			}
			for _, keep := range []string{"8.8.8.8:443#exact20", "8.8.8.8:8443#slower port protected", "9.9.9.9:443#failed", "8.8.4.4:443#unmeasured"} {
				if !strings.Contains(string(p.content), keep) {
					t.Fatal("protected row lost", keep)
				}
			}
			if !strings.HasPrefix(string(p.content), "\ufeff# controlled fixture, NOT real measurements\r\n") {
				t.Fatal("BOM/comment/newline changed")
			}
			raw, _ := json.Marshal(a)
			var audit map[string]any
			json.Unmarshal(raw, &audit)
			want := float64(5)
			if version == 2 {
				want = 20
			}
			if audit["threshold_mbps"] != want {
				t.Fatalf("audit cutoff missing: %s", raw)
			}
			if err := s.cleanupRun(context.Background(), r.ID); err != nil || p.updates != 1 {
				t.Fatal("retry not idempotent", err, p.updates)
			}
		})
	}
}

func TestCleanupContractCutoffCannotSilentlyChangeLegacyOrAcceptUnknownPolicy(t *testing.T) {
	for _, c := range []CleanupContract{
		{Version: 1, ThresholdMbps: 20, Repository: "fefz/ccffip", Ref: "main"},
		{Version: 2, ThresholdMbps: 0, Repository: "fefz/ccffip", Ref: "main"},
		{Version: 2, ThresholdMbps: 19, Repository: "fefz/ccffip", Ref: "main"},
		{Version: 3, ThresholdMbps: 20, Repository: "fefz/ccffip", Ref: "main"},
	} {
		s, r, p := cleanupFixture(t)
		r.CleanupContract = &c
		s.save(r)
		if err := s.cleanupRun(context.Background(), r.ID); err == nil || p.updates != 0 {
			t.Fatalf("invalid contract admitted: %#v err=%v", c, err)
		}
	}
}
