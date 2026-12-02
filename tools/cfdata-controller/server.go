package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Source struct {
	Name string `json:"name"`
	SHA  string `json:"sha"`
	Type string `json:"type"`
}
type Snapshot struct {
	Commit  string   `json:"commit"`
	Sources []Source `json:"sources"`
}
type Request struct {
	Sources     []string `json:"sources"`
	Colo        string   `json:"colo"`
	Limit       int      `json:"limit"`
	SpeedLimit  int      `json:"speed_limit"`
	Concurrency int      `json:"concurrency"`
	MinMbps     float64  `json:"min_mbps"`
	Commit      string   `json:"commit,omitempty"`
	SSHJump     string   `json:"ssh_jump,omitempty"`
}
type Run struct {
	CleanupContract *CleanupContract `json:"source_cleanup_contract,omitempty"`
	ID              string           `json:"id"`
	State           string           `json:"state"`
	Error           string           `json:"error,omitempty"`
	Started         time.Time        `json:"started"`
	Ended           time.Time        `json:"ended"`
	Request         Request          `json:"request"`
	Commit          string           `json:"commit"`
	Files           []string         `json:"files"`
	InputCount      int              `json:"input_count"`
	InputSHA        string           `json:"input_sha256"`
	Results         []Result         `json:"results"`
	PID             int              `json:"pid"`
	Exit            int              `json:"exit"`
}
type Server struct {
	mu             sync.Mutex
	dir, token     string
	user, password string
	active         *Run
	cancel         context.CancelFunc
	client         *http.Client
	allowed        map[string]bool
	fetchOverride  Fetch
}

func newServer(dir string) *Server {
	b := make([]byte, 32)
	rand.Read(b)
	return &Server{dir: dir, token: hex.EncodeToString(b), client: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(r *http.Request, v []*http.Request) error { return errors.New("redirect forbidden") }}, allowed: map[string]bool{"127.0.0.1:8081": true, "localhost:8081": true, "127.0.0.1:18091": true, "localhost:18091": true}}
}
func (s *Server) apiGet(ctx context.Context, path string, out any) error {
	r, e := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/fefz/ccffip/"+path, nil)
	if e != nil {
		return e
	}
	r.Header.Set("User-Agent", "CFData-LAN-controller")
	r.Header.Set("Accept", "application/vnd.github+json")
	// Runtime-only GitHub credential; never copy deployment token files into the package.
	if token := os.Getenv("GH_TOKEN"); token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	res, e := s.client.Do(r)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("GitHub GET %s HTTP %d", path, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
}
func (s *Server) snapshot(ctx context.Context) (Snapshot, error) {
	var c struct {
		SHA string `json:"sha"`
	}
	if e := s.apiGet(ctx, "commits/main", &c); e != nil {
		return Snapshot{}, e
	}
	var entries []Source
	if e := s.apiGet(ctx, "contents/?ref="+c.SHA, &entries); e != nil {
		return Snapshot{}, e
	}
	snap := Snapshot{Commit: c.SHA, Sources: []Source{}}
	for _, x := range entries {
		if x.Type == "file" && fileRE.MatchString(x.Name) {
			snap.Sources = append(snap.Sources, x)
		}
	}
	sort.Slice(snap.Sources, func(i, j int) bool { return snap.Sources[i].Name < snap.Sources[j].Name })
	return snap, nil
}
func (s *Server) fetcher(snap Snapshot, dir string) Fetch {
	allowed := map[string]string{}
	for _, x := range snap.Sources {
		allowed[x.Name] = x.SHA
	}
	return func(ctx context.Context, n string) ([]byte, error) {
		if allowed[n] == "" {
			return nil, fmt.Errorf("source absent from pinned root: %s", n)
		}
		var x struct {
			Content  string `json:"content"`
			Encoding string `json:"encoding"`
			SHA      string `json:"sha"`
		}
		if e := s.apiGet(ctx, "contents/"+url.PathEscape(n)+"?ref="+snap.Commit, &x); e != nil {
			return nil, e
		}
		b, e := base64.StdEncoding.DecodeString(strings.ReplaceAll(x.Content, "\n", ""))
		if e != nil || len(b) > 1<<20 || x.Encoding != "base64" || x.SHA != allowed[n] || gitBlobSHA(b) != x.SHA {
			return nil, fmt.Errorf("invalid/oversized source %s", n)
		}
		if dir != "" {
			os.WriteFile(filepath.Join(dir, n), b, 0600)
		}
		return b, nil
	}
}
func respond(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, n int, e any) {
	w.WriteHeader(n)
	respond(w, map[string]any{"error": fmt.Sprint(e)})
}
func (s *Server) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		if s.password != "" {
			u, p, ok := r.BasicAuth()
			if !ok || u != s.user || p != s.password {
				w.Header().Set("WWW-Authenticate", `Basic realm="CFData remote controller"`)
				fail(w, 401, "authentication required")
				return
			}
		}
		hostAllowed := s.allowed[r.Host]
		if b, e := os.ReadFile(os.Getenv("CFDATA_PUBLIC_HOST_FILE")); e == nil && strings.TrimSpace(string(b)) == r.Host {
			hostAllowed = true
		}
		if !hostAllowed {
			fail(w, 403, "Host not allowed")
			return
		}
		if r.Method != "GET" {
			if r.Method != "POST" {
				fail(w, 405, "POST required")
				return
			}
			scheme := "http"
			if r.Header.Get("X-Forwarded-Proto") == "https" {
				scheme = "https"
			}
			if r.Header.Get("Origin") != scheme+"://"+r.Host || r.Header.Get("X-CSRF-Token") != s.token || r.Header.Get("Content-Type") != "application/json" {
				fail(w, 403, "same-origin JSON and CSRF token required")
				return
			}
		}
		switch r.URL.Path {
		case "/":
			if r.Method != "GET" {
				fail(w, 405, "GET required")
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, indexHTML)
		case "/app.js":
			w.Header().Set("Content-Type", "application/javascript")
			io.WriteString(w, appJS)
		case "/api/source-cleanup-retry":
			s.cleanupRetryRoute(w, r)
		case "/api/publish-targets":
			s.publishTargetsRoute(w, r)
		case "/api/publish-preview":
			s.publicationRoute(w, r, false)
		case "/api/publish":
			s.publicationRoute(w, r, true)
		case "/api/bootstrap":
			respond(w, map[string]any{"csrf": s.token, "repository": "fefz/ccffip", "branch": "main", "publish_policies": publishPolicies, "ssh_standby_available": standbyAvailable()})
		case "/api/sources":
			snap, e := s.snapshot(r.Context())
			if e != nil {
				fail(w, 502, e)
				return
			}
			respond(w, snap)
		case "/api/status":
			s.mu.Lock()
			var active *Run
			if s.active != nil {
				x := *s.active
				active = &x
			}
			s.mu.Unlock()
			respond(w, map[string]any{"active": active, "transport": s.transportObservation(active), "native_conflicts": nativeConflicts(), "history": s.history()})
		case "/api/expand":
			if r.Method != "POST" {
				fail(w, 405, "POST required")
				return
			}
			q, e := decodeRequest(w, r)
			if e != nil {
				fail(w, 400, e)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
			defer cancel()
			preview, e := s.previewSources(ctx, q)
			if e != nil {
				fail(w, 400, e)
				return
			}
			respond(w, preview)
		case "/api/run":
			if r.Method != "POST" {
				fail(w, 405, "POST required")
				return
			}
			q, e := decodeRequest(w, r)
			if e != nil {
				fail(w, 400, e)
				return
			}
			if q.SSHJump == standbyJump && !standbyAvailable() {
				fail(w, 503, "standby SSH jump is not configured")
				return
			}
			s.mu.Lock()
			if s.active != nil {
				s.mu.Unlock()
				fail(w, 409, "another controller run is active")
				return
			}
			if p := nativeConflicts(); len(p) > 0 {
				s.mu.Unlock()
				fail(w, 409, fmt.Sprint("existing native CLI ", p))
				return
			}
			id := time.Now().UTC().Format("20060102T150405.000000000")
			run := &Run{ID: id, State: "fetching", Started: time.Now().UTC(), Request: q, Results: []Result{}, CleanupContract: &CleanupContract{Version: 3, ThresholdMbps: 20, DeleteFailed: true, Repository: "fefz/ccffip", Ref: "main"}}
			ctx, cancel := context.WithCancel(context.Background())
			s.active = run
			s.cancel = cancel
			s.save(run)
			s.mu.Unlock()
			go s.work(ctx, run)
			w.WriteHeader(202)
			respond(w, map[string]string{"id": id})
		case "/api/cancel":
			if r.Method != "POST" {
				fail(w, 405, "POST required")
				return
			}
			s.mu.Lock()
			if s.active == nil {
				s.mu.Unlock()
				fail(w, 409, "no active run")
				return
			}
			s.active.State = "cancelling"
			s.cancel()
			s.mu.Unlock()
			respond(w, map[string]bool{"cancel_requested": true})
		case "/api/run-detail":
			id := r.URL.Query().Get("id")
			run, e := s.load(id)
			if e != nil {
				fail(w, 404, e)
				return
			}
			b, _ := os.ReadFile(filepath.Join(s.dir, "runs", id, "native.log"))
			if len(b) > 512<<10 {
				b = b[len(b)-(512<<10):]
			}
			text := string(b)
			respond(w, map[string]any{"run": run, "transport": s.transportObservation(run), "log": text, "progress": progress(text), "preview": s.resultPreview(run), "source_cleanup": s.cleanupStatus(run.ID)})
		case "/api/download":
			id := r.URL.Query().Get("id")
			if _, e := s.load(id); e != nil {
				fail(w, 404, e)
				return
			}
			f := r.URL.Query().Get("file")
			if f == "selected.txt" {
				run, _ := s.load(id)
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.Header().Set("Content-Disposition", `attachment; filename="`+id+`-selected.txt"`)
				io.WriteString(w, selectedText(s.resultPreview(run)))
				return
			}
			if f == "qualified.txt" {
				run, _ := s.load(id)
				p := s.resultPreview(run)
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.Header().Set("Content-Disposition", `attachment; filename="`+id+`-qualified.txt"`)
				for _, x := range p.Rows {
					if x.Qualified {
						fmt.Fprintf(w, "%s#%.2fMB/s-%s\n", x.Endpoint, x.MBs, x.Colo)
					}
				}
				return
			}
			ok := false
			for _, n := range []string{"native.txt", "native.log", "input.txt", "result.txt", "run.json", "command.json", "publication.jsonl", "publish-candidate.txt", "publish-readback.txt", "source-cleanup.json"} {
				if n == f {
					ok = true
				}
			}
			if !ok {
				fail(w, 400, "file not allowed")
				return
			}
			w.Header().Set("Content-Disposition", `attachment; filename="`+id+"-"+f+`"`)
			http.ServeFile(w, r, filepath.Join(s.dir, "runs", id, f))
		default:
			fail(w, 404, "not found")
		}
	})
}
func decodeRequest(w http.ResponseWriter, r *http.Request) (Request, error) {
	q := Request{Concurrency: 30, SSHJump: primaryJump}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	d.DisallowUnknownFields()
	var raw json.RawMessage
	if e := d.Decode(&raw); e != nil {
		return q, e
	}
	if e := d.Decode(new(any)); e != io.EOF {
		return q, errors.New("exactly one JSON object required")
	}
	var fields map[string]json.RawMessage
	if e := json.Unmarshal(raw, &fields); e != nil {
		return q, e
	}
	for key := range fields {
		if strings.EqualFold(key, "ssh_jump") && key != "ssh_jump" {
			return q, errors.New("use exact field name ssh_jump")
		}
	}
	for _, key := range []string{"concurrency", "min_mbps", "limit", "speed_limit", "commit", "colo", "ssh_jump"} {
		if string(fields[key]) == "null" {
			return q, fmt.Errorf("%s cannot be null", key)
		}
	}
	d = json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if e := d.Decode(&q); e != nil {
		return q, e
	}
	if q.SSHJump != primaryJump && q.SSHJump != standbyJump {
		return q, errors.New("ssh_jump must be domestic1 or standby")
	}
	if len(q.Sources) == 0 || len(q.Sources) > 100 {
		return q, errors.New("select 1..100 sources")
	}
	for _, x := range q.Sources {
		if _, e := sourceName(x); e != nil {
			return q, e
		}
	}
	q.Colo = strings.ToUpper(strings.TrimSpace(q.Colo))
	if q.Colo != "" && !regexp.MustCompile(`^[A-Z]{3}$`).MatchString(q.Colo) {
		return q, errors.New("Colo must be blank or 3-letter measured code")
	}
	if q.Limit < 0 || q.Limit > 20000 {
		return q, errors.New("limit 0..20000")
	}
	if q.SpeedLimit < 0 || q.SpeedLimit > 20000 {
		return q, errors.New("speed_limit 0..20000")
	}
	if q.Concurrency < 1 || q.Concurrency > 500 {
		return q, errors.New("scan concurrency 1..500")
	}
	if q.MinMbps < 0 || q.MinMbps > 1000000 {
		return q, errors.New("minimum Mbps 0..1000000")
	}
	if q.Commit != "" && !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(q.Commit) {
		return q, errors.New("commit must be a 40-character GitHub SHA")
	}
	return q, nil
}
func nativeConflicts() []int {
	out := []int{}
	ds, _ := os.ReadDir("/proc")
	for _, d := range ds {
		n, e := strconv.Atoi(d.Name())
		if e != nil {
			continue
		}
		b, _ := os.ReadFile("/proc/" + d.Name() + "/cmdline")
		args := strings.Split(string(b), "\x00")
		if len(args) == 0 || filepath.Base(args[0]) != "cfdata-web" {
			continue
		}
		for _, a := range args[1:] {
			if a == "-cli" || a == "-cli=true" {
				out = append(out, n)
				break
			}
		}
	}
	return out
}

var idRE = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}\.[0-9]{9}$`)

func (s *Server) save(r *Run) {
	dir := filepath.Join(s.dir, "runs", r.ID)
	os.MkdirAll(dir, 0700)
	b, _ := json.MarshalIndent(r, "", "  ")
	os.WriteFile(filepath.Join(dir, "run.json.tmp"), b, 0600)
	os.Rename(filepath.Join(dir, "run.json.tmp"), filepath.Join(dir, "run.json"))
}
func (s *Server) load(id string) (*Run, error) {
	if !idRE.MatchString(id) {
		return nil, errors.New("invalid run ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil && s.active.ID == id {
		x := *s.active
		return &x, nil
	}
	b, e := os.ReadFile(filepath.Join(s.dir, "runs", id, "run.json"))
	if e != nil {
		return nil, e
	}
	var r Run
	e = json.Unmarshal(b, &r)
	return &r, e
}
func (s *Server) history() []*Run {
	ds, _ := os.ReadDir(filepath.Join(s.dir, "runs"))
	out := []*Run{}
	for i := len(ds) - 1; i >= 0 && len(out) < 100; i-- {
		if r, e := s.load(ds[i].Name()); e == nil {
			out = append(out, r)
		}
	}
	return out
}
func (s *Server) update(r *Run, f func()) { s.mu.Lock(); defer s.mu.Unlock(); f(); s.save(r) }
func (s *Server) work(ctx context.Context, r *Run) {
	parentCtx := ctx
	dir := filepath.Join(s.dir, "runs", r.ID)
	var err error
	exit := -1
	defer func() {
		s.update(r, func() {
			r.Ended = time.Now().UTC()
			r.Exit = exit
			if parentCtx.Err() != nil {
				r.State = "cancelled"
				r.Error = "cancelled by user or shutdown"
			} else if err != nil {
				r.State = "failed"
				r.Error = err.Error()
			} else if len(r.Results) == 0 {
				r.State = "completed_zero_positive"
			} else {
				r.State = "completed"
			}
		})
		s.mu.Lock()
		s.active = nil
		s.cancel = nil
		s.mu.Unlock()
		s.dispatchCleanup(r)
	}()
	ctx, timeout := context.WithTimeout(ctx, 24*time.Hour)
	defer timeout()
	snap, e := s.snapshotAt(ctx, r.Request.Commit)
	if e != nil {
		err = e
		return
	}
	os.MkdirAll(filepath.Join(dir, "sources"), 0700)
	eps, names, e := expand(ctx, r.Request.Sources, s.fetcher(snap, filepath.Join(dir, "sources")))
	if e != nil {
		err = e
		return
	}
	if r.Request.Limit > 0 && len(eps) > r.Request.Limit {
		eps = eps[:r.Request.Limit]
	}
	input := ""
	for _, ep := range eps {
		h, p, _ := strings.Cut(ep, ":")
		if strings.HasPrefix(ep, "[") {
			err = errors.New("IPv6 currently unsupported by deployed IPv4 export")
			return
		}
		input += h + " " + p + "\n"
	}
	sum := sha256.Sum256([]byte(input))
	os.WriteFile(filepath.Join(dir, "input.txt"), []byte(input), 0600)
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"_config_version":"dev","config":{"cli":true,"github":false}}`), 0600)
	for _, name := range []string{"locations.json", "GeoLite2-ASN.mmdb"} {
		b, e := os.ReadFile(filepath.Join("/data/cfdata", name))
		if e == nil {
			os.WriteFile(filepath.Join(dir, name), b, 0600)
		}
	}
	s.update(r, func() {
		r.Commit = snap.Commit
		r.Files = names
		if r.CleanupContract != nil {
			c := *r.CleanupContract
			c.Sources = nil
			selected := map[string]bool{}
			for _, n := range names {
				selected[n] = true
			}
			for _, f := range snap.Sources {
				if selected[f.Name] && !strings.HasSuffix(f.Name, "-sources.txt") {
					c.Sources = append(c.Sources, f)
				}
			}
			r.CleanupContract = &c
		}
		r.InputCount = len(eps)
		r.InputSHA = hex.EncodeToString(sum[:])
		r.State = "starting"
	})
	if ctx.Err() != nil {
		err = ctx.Err()
		return
	}
	if p := nativeConflicts(); len(p) > 0 {
		err = fmt.Errorf("existing native CLI conflict %v", p)
		return
	}
	args := configuredArgs(dir, r.Request)
	b, _ := json.MarshalIndent(append([]string{"/usr/local/bin/cfdata-web"}, args...), "", "  ")
	os.WriteFile(filepath.Join(dir, "command.json"), b, 0600)
	log, e := os.OpenFile(filepath.Join(dir, "native.log"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if e != nil {
		err = e
		return
	}
	defer log.Close()
	cmd := exec.Command("/usr/local/bin/cfdata-web", args...)
	helper := os.Getenv("CFDATA_REMOTE_WORKER")
	if r.Request.jumpID() == standbyJump && !standbyAvailable() {
		err = errors.New("standby SSH jump is not configured")
		return
	}
	if helper != "" {
		workerArgs := []string{helper}
		if r.Request.jumpID() == standbyJump {
			// Prefix the positional arguments so an old helper fails parsing instead
			// of ignoring the selection and launching through the primary.
			workerArgs = append(workerArgs, "--ssh-jump", standbyJump)
		}
		workerArgs = append(workerArgs, dir, r.Request.Colo, strconv.Itoa(r.Request.Concurrency), strconv.FormatFloat(r.Request.MinMbps/8, 'f', -1, 64), strconv.Itoa(r.Request.SpeedLimit))
		cmd = exec.Command("/usr/bin/python3", workerArgs...)
	}
	cmd.Dir = dir
	cmd.Stdout = log
	cmd.Stderr = log
	cmd.Stdin = nil
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/debian", "LANG=C.UTF-8"}
	if helper != "" {
		cmd.Env = os.Environ()
		cmd.Stdout = nil
		cmd.Stderr = nil
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if e = cmd.Start(); e != nil {
		err = e
		return
	}
	s.update(r, func() { r.PID = cmd.Process.Pid; r.State = "running" })
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case e = <-done:
	case <-ctx.Done():
		syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		if helper != "" {
			e = <-done
			err = ctx.Err()
			return
		}
		select {
		case e = <-done:
		case <-time.After(90 * time.Second):
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			e = <-done
		}
		err = ctx.Err()
		return
	}
	exit = cmd.ProcessState.ExitCode()
	if e != nil {
		err = fmt.Errorf("native exit %d: %w", exit, e)
		return
	}
	raw, e := os.ReadFile(filepath.Join(dir, "native.txt"))
	lb, _ := os.ReadFile(filepath.Join(dir, "native.log"))
	lt := string(lb)
	if strings.Contains(lt, "CLI 执行失败") || strings.Contains(lt, "已取消") {
		err = errors.New("native reported failure/cancellation despite exit status")
		return
	}
	if e != nil {
		if os.IsNotExist(e) && nativeNoValid(lt) {
			os.WriteFile(filepath.Join(dir, "result.txt"), nil, 0600)
			return
		}
		err = fmt.Errorf("native did not create fresh result: %w", e)
		return
	}
	if !strings.Contains(lt, "[nsb") && !strings.Contains(lt, "测速") {
		err = errors.New("native stages not established")
		return
	}
	rows := parseResults(string(raw), r.Request.Colo)
	members := map[string]bool{}
	for _, ep := range eps {
		members[ep] = true
	}
	for _, row := range rows {
		if !members[row.Endpoint] {
			err = errors.New("native output not in current input")
			return
		}
	}
	result := ""
	for _, x := range rows {
		result += fmt.Sprintf("%s#%.2fMB/s-%s\n", x.Endpoint, x.MBs, x.Colo)
	}
	os.WriteFile(filepath.Join(dir, "result.txt"), []byte(result), 0600)
	s.update(r, func() { r.Results = rows })
}
func nativeNoValid(log string) bool {
	return strings.Contains(log, "开始非标优选：") && strings.Contains(log, "解析为 ") && strings.Contains(log, "开始扫描：") && strings.Contains(log, "\n未发现有效 IP\n") && strings.Contains(log, "[nsb] 已保留任务原生 TXT 结果") && !strings.Contains(log, "CLI 执行失败") && !strings.Contains(log, "已取消")
}
func progress(log string) map[string]any {
	p := map[string]any{"stage": "initializing", "speed_candidates": 0, "speed_events": 0, "scan_valid": 0}
	re := regexp.MustCompile(`开始测速[：:]\s*(\d+)`)
	if m := re.FindStringSubmatch(log); len(m) > 1 {
		n, _ := strconv.Atoi(m[1])
		p["speed_candidates"] = n
		p["stage"] = "speed"
	} else if strings.Contains(log, "扫描") || strings.Contains(log, "nsb") {
		p["stage"] = "scan"
	}
	lines := strings.Split(log, "\n")
	n, scan := 0, 0
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "[scan-result]") {
			scan++
		}
		if strings.HasPrefix(strings.TrimSpace(l), "[speed]") {
			n++
		}
	}
	p["scan_valid"] = scan
	if strings.Contains(log, "[nsb] 任务结束") {
		p["stage"] = "native_finished"
	}
	p["speed_events"] = n
	return p
}
func (s *Server) recover() {
	for _, r := range s.history() {
		if r.State == "running" || r.State == "fetching" || r.State == "starting" || r.State == "cancelling" {
			if r.PID > 0 {
				b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", r.PID))
				if strings.Contains(string(b), filepath.Join(s.dir, "runs", r.ID, "input.txt")) && strings.Contains(string(b), "-cli") {
					syscall.Kill(-r.PID, syscall.SIGKILL)
				}
			}
			r.State = "interrupted"
			r.Error = "controller restarted"
			r.Ended = time.Now().UTC()
			s.save(r)
		}
	}
}
