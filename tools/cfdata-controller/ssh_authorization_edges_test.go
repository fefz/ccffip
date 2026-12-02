package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSSHAuthorizationObservationIsNotExitOrLiveURLProof(t *testing.T) {
	for _, tc := range []struct{ name, state, log, exit, want, url string }{
		{"pending", "cancelling", "# Tailscale SSH requires an additional check.\n# To authenticate, visit: https://login.tailscale.com/a/old\n# Tailscale SSH requires an additional check.\n# To authenticate, visit: https://login.tailscale.com/a/latest\n", "", "waiting_ssh_authorization", "https://login.tailscale.com/a/latest"},
		{"checked", "cancelling", "# Tailscale SSH requires an additional check.\n# To authenticate, visit: https://login.tailscale.com/a/old\n# Authentication checked with Tailscale SSH.\n", "", "none", ""},
		{"terminal", "cancelled", "# Tailscale SSH requires an additional check.\n", "", "none", ""},
		{"remote exit", "cancelling", "# Tailscale SSH requires an additional check.\n", "0", "none", ""},
		{"unsafe url", "running", "# Tailscale SSH requires an additional check.\n# To authenticate, visit: https://evil.invalid/a/key\n", "", "waiting_ssh_authorization", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t.TempDir())
			r := &Run{ID: "20261113T144433.050290960", State: tc.state}
			s.save(r)
			dir := filepath.Join(s.dir, "runs", r.ID)
			if err := os.WriteFile(filepath.Join(dir, "transport.log"), []byte(tc.log), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.exit != "" {
				if err := os.WriteFile(filepath.Join(dir, "remote.exit"), []byte(tc.exit), 0600); err != nil {
					t.Fatal(err)
				}
			}
			got := s.transportObservation(r)
			if got.State != tc.want || got.LastCheckURL != tc.url || got.CheckURLCurrent {
				t.Fatal(got)
			}
		})
	}
}
