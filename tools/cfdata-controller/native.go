package main

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type Fetch func(context.Context, string) ([]byte, error)

func endpoint(s string) (string, error) {
	s = strings.TrimSpace(strings.SplitN(s, "#", 2)[0])
	h, p, e := net.SplitHostPort(s)
	if e != nil {
		return "", fmt.Errorf("invalid endpoint %q", s)
	}
	ip := net.ParseIP(h)
	n, e := strconv.Atoi(p)
	if e != nil || n < 1 || n > 65535 || ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return "", fmt.Errorf("non-public or invalid endpoint %q", s)
	}
	// Avoid benchmark, CGNAT, documentation and multicast/reserved ranges.
	for _, cidr := range []string{"100.64.0.0/10", "198.18.0.0/15", "192.0.0.0/24", "192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32"} {
		_, b, _ := net.ParseCIDR(cidr)
		if b.Contains(ip) {
			return "", fmt.Errorf("reserved endpoint %s", s)
		}
	}
	return net.JoinHostPort(ip.String(), strconv.Itoa(n)), nil
}
func expand(ctx context.Context, selected []string, fetch Fetch) ([]string, []string, error) {
	seen := map[string]bool{}
	eps := map[string]bool{}
	names := []string{}
	var visit func(string, int) error
	visit = func(s string, depth int) error {
		if depth > 4 {
			return fmt.Errorf("manifest nesting too deep")
		}
		n, e := sourceName(s)
		if e != nil {
			return e
		}
		if seen[n] {
			return nil
		}
		seen[n] = true
		names = append(names, n)
		if len(names) > 200 {
			return fmt.Errorf("too many sources")
		}
		b, e := fetch(ctx, n)
		if e != nil {
			return e
		}
		if len(b) == 0 {
			return fmt.Errorf("empty source %s", n)
		}
		for i, line := range strings.Split(strings.ReplaceAll(string(b), "\r", ""), "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if strings.HasSuffix(n, "-sources.txt") {
				if !strings.HasPrefix(line, "https://raw.githubusercontent.com/fefz/ccffip/main/") {
					return fmt.Errorf("invalid manifest URL %s", line)
				}
				if e = visit(line, depth+1); e != nil {
					return e
				}
			} else {
				ep, e := endpoint(line)
				if e != nil {
					return fmt.Errorf("%s:%d: %w", n, i+1, e)
				}
				eps[ep] = true
				if len(eps) > 20000 {
					return fmt.Errorf("endpoint limit 20000")
				}
			}
		}
		return nil
	}
	for _, s := range selected {
		if e := visit(s, 0); e != nil {
			return nil, names, e
		}
	}
	out := []string{}
	for ep := range eps {
		out = append(out, ep)
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil, names, fmt.Errorf("no endpoints")
	}
	return out, names, nil
}

type Result struct {
	Endpoint string  `json:"endpoint"`
	MBs      float64 `json:"MBs"`
	Mbps     float64 `json:"Mbps"`
	Colo     string  `json:"colo"`
}

var speedRE = regexp.MustCompile(`^([^#]+)#([0-9]+(?:\.[0-9]+)?)MB/s-([A-Z]{3})$`)

func parseResults(s, colo string) []Result {
	out := []Result{}
	seen := map[string]bool{}
	for _, l := range strings.Split(s, "\n") {
		m := speedRE.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			continue
		}
		ep, e := endpoint(m[1])
		if e != nil || seen[ep] {
			continue
		}
		v, speedError := strconv.ParseFloat(m[2], 64)
		if speedError != nil || v > 1e12 || v <= 0 || (colo != "" && m[3] != colo) {
			continue
		}
		seen[ep] = true
		out = append(out, Result{ep, v, v * 8, m[3]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MBs > out[j].MBs })
	return out
}
func nativeArgs(dir, colo string) []string {
	a := []string{"-cli", "-config", filepath.Join(dir, "config.json"), "-github=false", "-mode", "nsb", "-nsbfile", filepath.Join(dir, "input.txt"), "-nsbiptype", "ipv4", "-nsbthreads", "30", "-nsbdelay", "99999", "-nsbfallbackport", "443", "-nsbtls=true", "-nsbresultlimit", "20001", "-nsbspeedtest", "1", "-nsbspeedmin", "0", "-nsbspeedlimit", "20001", "-nsbqualified=false", "-nsburl", "https://speed.cloudflare.com/__down?bytes=99999999", "-format", "txt", "-fields", "ipport,dc", "-nsbout", filepath.Join(dir, "native.txt"), "-progress=true", "-nocolor=true"}
	if colo != "" {
		a = append(a, "-nsbdc", colo)
	}
	return a
}
