package main

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Transport observations are advisory, never proof of remote process exit or
// that a previously emitted authorization URL still has a live SSH request.
type TransportObservation struct {
	State           string `json:"state"`
	LastCheckURL    string `json:"last_check_url,omitempty"`
	CheckURLCurrent bool   `json:"check_url_current"`
}

var sshCheckURL = regexp.MustCompile(`(?m)^# To authenticate, visit: (https://login\.tailscale\.com/a/[A-Za-z0-9]+)\r?$`)

func (s *Server) transportObservation(r *Run) TransportObservation {
	out := TransportObservation{State: "none"}
	if r == nil || !idRE.MatchString(r.ID) {
		return out
	}
	switch r.State {
	case "starting", "running", "cancelling":
	default:
		return out
	}
	dir := filepath.Join(s.dir, "runs", r.ID)
	if _, err := os.Stat(filepath.Join(dir, "remote.exit")); err == nil {
		return out
	}
	f, err := os.Open(filepath.Join(dir, "transport.log"))
	if err != nil {
		return out
	}
	defer f.Close()
	// Logs may accumulate while a human is away. Bound work per two-second poll.
	if st, err := f.Stat(); err == nil && st.Size() > 64<<10 {
		f.Seek(-(64 << 10), io.SeekEnd)
	}
	b, _ := io.ReadAll(io.LimitReader(f, 64<<10))
	text := string(b)
	pending := strings.LastIndex(text, "# Tailscale SSH requires an additional check.")
	checked := strings.LastIndex(text, "# Authentication checked with Tailscale SSH.")
	if pending >= 0 && pending > checked {
		out.State = "waiting_ssh_authorization"
		matches := sshCheckURL.FindAllStringSubmatch(text[pending:], -1)
		if len(matches) > 0 {
			out.LastCheckURL = matches[len(matches)-1][1]
		}
	}
	return out
}
