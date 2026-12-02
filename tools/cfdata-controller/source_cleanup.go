package main

import (
	"fmt"
	"math"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Remove only parseable endpoint rows; retain every other byte, including BOM.
func cleanupFilter(before []byte, slow map[string]float64) ([]byte, int) {
	hosts := map[string]bool{}
	for host := range slow {
		hosts[host] = true
	}
	return cleanupFilterHosts(before, hosts)
}

func cleanupFilterHosts(before []byte, hosts map[string]bool) ([]byte, int) {
	text := string(before)
	prefix := ""
	if strings.HasPrefix(text, "\ufeff") {
		prefix = "\ufeff"
		text = strings.TrimPrefix(text, "\ufeff")
	}
	out := prefix
	removed := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		ep, e := endpoint(strings.TrimSpace(line))
		if e == nil {
			h, _, _ := net.SplitHostPort(ep)
			if hosts[h] {
				removed++
				continue
			}
		}
		out += line
	}
	return []byte(out), removed
}

var cleanupSpeedRE = regexp.MustCompile(`^\[speed\]\s+\[[^\]\r\n]+\]\s+(\S+)\s+([0-9]+(?:\.[0-9]+)?)(MB/s|Mbps)\s*$`)
var cleanupFailureRE = regexp.MustCompile(`^\[speed\]\s+\[[^\]\r\n]+\]\s+(\S+)\s+测速失败\s*$`)

// Failures have no numeric speed. Keep their evidence separate from slow Mbps.
// A host with numeric evidence is classified by its fastest speed elsewhere.
func cleanupFailureHosts(input, log []byte) ([]string, error) {
	members := map[string]bool{}
	for _, line := range strings.Split(string(input), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return nil, fmt.Errorf("invalid cleanup input")
		}
		ep, err := endpoint(net.JoinHostPort(fields[0], fields[1]))
		if err != nil {
			return nil, err
		}
		members[ep] = true
	}
	measured := map[string]bool{}
	failed := map[string]bool{}
	for _, line := range strings.Split(string(log), "\n") {
		if numeric := cleanupSpeedRE.FindStringSubmatch(strings.TrimSpace(line)); numeric != nil {
			ep, err := endpoint(numeric[1])
			if err != nil || !members[ep] {
				return nil, fmt.Errorf("native measurement outside input")
			}
			host, _, _ := net.SplitHostPort(ep)
			measured[host] = true
		}
		if failure := cleanupFailureRE.FindStringSubmatch(strings.TrimSpace(line)); failure != nil {
			ep, err := endpoint(failure[1])
			if err != nil || !members[ep] {
				return nil, fmt.Errorf("native failed download outside input: %s", failure[1])
			}
			host, _, _ := net.SplitHostPort(ep)
			failed[host] = true
		}
	}
	var hosts []string
	for host := range failed {
		if !measured[host] {
			hosts = append(hosts, host)
		}
	}
	sort.Strings(hosts)
	return hosts, nil
}

// Only numeric native download events are measurements. A failed or absent
// event is never zero. Protect a host if any measured port/attempt meets the cutoff.
// Omitted cutoff retains the original v1 helper's 5 Mbps semantics.
func cleanupSlowHosts(input, log []byte, thresholds ...float64) (map[string]float64, error) {
	cutoff := float64(5)
	if len(thresholds) > 1 {
		return nil, fmt.Errorf("one cleanup cutoff is required")
	}
	if len(thresholds) == 1 {
		cutoff = thresholds[0]
	}
	if cutoff <= 0 || math.IsNaN(cutoff) || math.IsInf(cutoff, 0) {
		return nil, fmt.Errorf("invalid cleanup cutoff")
	}
	members := map[string]bool{}
	for _, line := range strings.Split(string(input), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return nil, fmt.Errorf("invalid cleanup input")
		}
		ep, e := endpoint(net.JoinHostPort(fields[0], fields[1]))
		if e != nil {
			return nil, e
		}
		members[ep] = true
	}
	fastest := map[string]float64{}
	for _, line := range strings.Split(string(log), "\n") {
		m := cleanupSpeedRE.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		ep, e := endpoint(m[1])
		if e != nil || !members[ep] {
			return nil, fmt.Errorf("numeric native measurement outside input: %s", m[1])
		}
		v, e := strconv.ParseFloat(m[2], 64)
		if e != nil || math.IsNaN(v) || math.IsInf(v, 0) || v > 1e12 {
			return nil, fmt.Errorf("invalid measured speed")
		}
		if m[3] == "MB/s" {
			v *= 8
		}
		host, _, _ := net.SplitHostPort(ep)
		if old, ok := fastest[host]; !ok || v > old {
			fastest[host] = v
		}
	}
	slow := map[string]float64{}
	for h, v := range fastest {
		if v < cutoff {
			slow[h] = v
		}
	}
	return slow, nil
}
