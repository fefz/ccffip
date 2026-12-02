package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestSSHAuthorizationVisibleWithoutClearingCancellation(t *testing.T) {
	s := newServer(t.TempDir())
	r := &Run{ID: "20261113T144433.050290960", State: "cancelling", Results: []Result{}}
	s.active = r
	s.save(r)
	d := filepath.Join(s.dir, "runs", r.ID)
	log := "# Tailscale SSH requires an additional check.\n# To authenticate, visit: https://login.tailscale.com/a/test123\n"
	if err := os.WriteFile(filepath.Join(d, "transport.log"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"status", "run-detail?id=" + r.ID} {
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:18091/api/"+path, nil))
		var x map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &x); err != nil {
			t.Fatal(err)
		}
		var tr map[string]any
		if err := json.Unmarshal(x["transport"], &tr); err != nil {
			t.Fatalf("%s: missing explicit SSH authorization visibility: %s", path, w.Body.String())
		}
		if tr["state"] != "waiting_ssh_authorization" || tr["last_check_url"] != "https://login.tailscale.com/a/test123" || tr["check_url_current"] != false {
			t.Fatal(tr)
		}
	}
	if s.active != r || r.State != "cancelling" {
		t.Fatal("authorization observation must not release active run")
	}
}
