package main

import (
	"fmt"
	"math"
	"net"
	"sort"
	"strings"
)

// selectResults uses measured speed/Colo only; ports never occupy two slots
// for one host. Recompute Mbps from the native MB/s source of truth.
func selectResults(rows []Result, colo string, minMbps float64, count int) []PreviewRow {
	valid := []Result{}
	for _, x := range rows {
		if x.MBs <= 0 || math.IsNaN(x.MBs) || math.IsInf(x.MBs, 0) || math.IsInf(x.MBs*8, 0) || (colo != "" && x.Colo != colo) {
			continue
		}
		ep, e := endpoint(x.Endpoint)
		if e != nil {
			continue
		}
		x.Endpoint = ep
		x.Mbps = x.MBs * 8
		valid = append(valid, x)
	}
	sort.Slice(valid, func(i, j int) bool {
		if valid[i].MBs != valid[j].MBs {
			return valid[i].MBs > valid[j].MBs
		}
		if valid[i].Endpoint != valid[j].Endpoint {
			return valid[i].Endpoint < valid[j].Endpoint
		}
		return valid[i].Colo < valid[j].Colo
	})
	selected := []PreviewRow{}
	seen := map[string]bool{}
	for _, x := range valid {
		host, _, _ := net.SplitHostPort(x.Endpoint)
		host = net.ParseIP(host).String()
		if seen[host] {
			continue
		}
		seen[host] = true
		ok := x.Mbps >= minMbps
		selected = append(selected, PreviewRow{Result: x, Qualified: ok, Fallback: !ok})
		if len(selected) == count {
			break
		}
	}
	return selected
}

func selectionWarning(r *Run) string {
	warning := "仅已测正速结果；不足3保留实际数量，不补未测端点。"
	if r.Request.SpeedLimit > 0 {
		warning += "达标数量上限可能提前停止下载；不代表已测完全部候选。"
	}
	if r.State != "completed" {
		warning += "任务尚未成功完成，此为临时预览，不可发布。"
	}
	return warning
}

func selectedText(p ResultPreview) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# measured-only unique-host top3: selected=%d qualified=%d fallback-unqualified=%d shortfall=%d minimum=%.2fMbps; untested endpoints are not results\n", p.SelectedCount, p.SelectedQualifiedCount, p.FallbackCount, p.Shortfall, p.MinMbps)
	fmt.Fprintf(&b, "# %s\n", p.Warning)
	for _, x := range p.Selected {
		status := "qualified"
		if x.Fallback {
			status = "fallback-unqualified; 未达标补位"
		}
		fmt.Fprintf(&b, "%s#%.2fMB/s-%s [%s; %.2fMbps]\n", x.Endpoint, x.MBs, x.Colo, status, x.Mbps)
	}
	return b.String()
}
