package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSSHJumpAdmission(t *testing.T) {
	s := newServer(t.TempDir())
	s.client.Transport = blockTransport{}
	t.Setenv("CFDATA_REMOTE_WORKER", "/not-executed.py")
	t.Setenv("CFDATA_STANDBY_SSH_HOST", "standby.example.invalid")
	t.Setenv("CREDENTIALS_DIRECTORY", t.TempDir())
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:18091"+path, strings.NewReader(body))
		r.Header.Set("Origin", "http://127.0.0.1:18091")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", s.token)
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		return w
	}
	bootstrap := func() bool {
		w := call("GET", "/api/bootstrap", "")
		var v struct {
			Available *bool `json:"ssh_standby_available"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Available == nil || strings.Contains(w.Body.String(), "standby.example.invalid") {
			t.Fatalf("unexpected bootstrap: %s", w.Body.String())
		}
		return *v.Available
	}
	payload := func(jump string) string { return `{"sources":["a.txt"],"ssh_jump":` + jump + `}` }
	for _, bad := range []string{`null`, `""`, `42`, `"Standby"`, `"root@standby.example.invalid"`, `"domestic2"`} {
		if w := call("POST", "/api/run", payload(bad)); w.Code != 400 {
			t.Fatalf("invalid ID %s: %d", bad, w.Code)
		}
	}
	if w := call("POST", "/api/run", payload(`"standby"`)); w.Code != 503 {
		t.Fatalf("unconfigured standby: %d %s", w.Code, w.Body)
	}
	if bootstrap() || len(s.history()) != 0 {
		t.Fatal("unconfigured standby advertised or created run")
	}
	for _, name := range []string{"cfdata-standby-password", "cfdata-standby-known-hosts"} {
		if err := os.WriteFile(filepath.Join(os.Getenv("CREDENTIALS_DIRECTORY"), name), []byte("non-secret fixture placeholder\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !bootstrap() {
		t.Fatal("configured standby unavailable")
	}
	w := call("POST", "/api/run", payload(`"standby"`))
	if w.Code != 202 {
		t.Fatalf("standby run: %d %s", w.Code, w.Body)
	}
	t.Cleanup(func() {
		call("POST", "/api/cancel", `{}`)
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
			s.mu.Lock()
			idle := s.active == nil
			s.mu.Unlock()
			if idle {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Error("fixture run did not exit")
	})
	var accepted map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	if w := call("POST", "/api/run", payload(`"domestic1"`)); w.Code != 409 {
		t.Fatalf("second run: %d", w.Code)
	}
	for _, path := range []string{"/api/run-detail?id=", "/api/download?file=run.json&id="} {
		w := call("GET", path+accepted["id"], "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"ssh_jump":"standby"`) && !strings.Contains(w.Body.String(), `"ssh_jump": "standby"`) {
			t.Fatalf("missing immutable route: %d %s", w.Code, w.Body)
		}
	}
}

func TestSSHJumpRequestDefaults(t *testing.T) {
	for _, fields := range []string{"", `,"ssh_jump":"domestic1"`} {
		q, e := decodeRequest(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/run", strings.NewReader(`{"sources":["a.txt"]`+fields+`}`)))
		encoded, _ := json.Marshal(q)
		if e != nil || !strings.Contains(string(encoded), `"ssh_jump":"domestic1"`) {
			t.Fatalf("missing default: %s %v", encoded, e)
		}
	}
}

func TestSSHJumpStandbyWorkerInvocationFailsClosedWithOldHelper(t *testing.T) {
	s, r, fixture := cleanupFixture(t)
	s.client.Transport = cleanupWorkTransport{fixture}
	r.Request = Request{SSHJump: "standby", Commit: r.Commit, Sources: []string{"cm_sg_1121.txt"}, Concurrency: 1}
	r.CleanupContract = nil
	s.active = r
	dir := filepath.Join(s.dir, "runs", r.ID)
	os.Remove(filepath.Join(dir, "native.log"))
	creds := t.TempDir()
	t.Setenv("CREDENTIALS_DIRECTORY", creds)
	t.Setenv("CFDATA_STANDBY_SSH_HOST", "standby.example.invalid")
	for _, name := range []string{"cfdata-standby-password", "cfdata-standby-known-hosts"} {
		if err := os.WriteFile(filepath.Join(creds, name), []byte("fixture placeholder\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	helper := filepath.Join(t.TempDir(), "capture.py")
	if err := os.WriteFile(helper, []byte("import json, pathlib, sys\npathlib.Path('argv.json').write_text(json.dumps(sys.argv[1:]))\nsys.exit(1)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CFDATA_REMOTE_WORKER", helper)
	s.work(context.Background(), r)
	b, err := os.ReadFile(filepath.Join(dir, "argv.json"))
	var argv []string
	if err != nil || json.Unmarshal(b, &argv) != nil || len(argv) != 7 || argv[0] != "--ssh-jump" || argv[1] != "standby" || argv[2] != dir {
		t.Fatalf("standby must use an explicit, non-legacy CLI shape: %s, %v; run error: %s", b, err, r.Error)
	}
}

// Opt-in export of the compiled UI for a browser fixture with intercepted APIs.
func TestExportSSHJumpBrowserFixture(t *testing.T) {
	dir := os.Getenv("CFDATA_TEST_UI_EXPORT")
	if dir == "" {
		t.Skip("browser fixture export not requested")
	}
	for name, content := range map[string]string{"index.html": indexHTML, "app.js": appJS} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
}
