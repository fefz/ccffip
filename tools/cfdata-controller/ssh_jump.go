package main

import (
	"os"
	"path/filepath"
	"regexp"
)

const (
	primaryJump = "domestic1"
	standbyJump = "standby"
)

// This is local configuration readiness, not an SSH health check.
var sshHostRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

func standbyAvailable() bool {
	host := os.Getenv("CFDATA_STANDBY_SSH_HOST")
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	if os.Getenv("CFDATA_REMOTE_WORKER") == "" || len(host) > 253 || !sshHostRE.MatchString(host) || !filepath.IsAbs(dir) {
		return false
	}
	for _, name := range []string{"cfdata-standby-password", "cfdata-standby-known-hosts"} {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return false
		}
		f, err := os.Open(path)
		if err != nil {
			return false
		}
		f.Close()
	}
	return true
}

func (q Request) jumpID() string {
	if q.SSHJump == "" { // Older persisted requests predate the selector.
		return primaryJump
	}
	return q.SSHJump
}
