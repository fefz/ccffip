package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
)

type PublishPolicy struct {
	Target   string  `json:"target"`
	Colo     string  `json:"colo"`
	Label    string  `json:"label"`
	Required int     `json:"required"`
	FloorMBs float64 `json:"floor_MBs"`
}

var publishPolicies = []PublishPolicy{{"data/hk.txt", "HKG", "HK", 3, 0.1}, {"data/sg.txt", "SIN", "SG", 3, 0.1}, {"data/kr.txt", "ICN", "KR", 3, 0.1}, {"data/tw.txt", "TPE", "TW", 3, 0.1}, {"data/ip.txt", "NRT", "NRT", 3, 0.01}}

type PublicationCandidate struct {
	Warning          string        `json:"warning"`
	Target           string        `json:"target"`
	Content          string        `json:"content"`
	Digest           string        `json:"digest"`
	Count            int           `json:"count"`
	Policy           PublishPolicy `json:"policy"`
	MinMbps          float64       `json:"min_mbps"`
	Selected         []PreviewRow  `json:"selected"`
	QualifiedCount   int           `json:"qualified_count"`
	FallbackCount    int           `json:"fallback_count"`
	Shortfall        int           `json:"shortfall"`
	EffectiveMinMbps float64       `json:"effective_min_mbps"`
}

func publicationCandidate(r *Run, target string, selectedColo ...string) (PublicationCandidate, error) {
	c := PublicationCandidate{Target: target, MinMbps: r.Request.MinMbps, Warning: selectionWarning(r)}
	if r.State != "completed" {
		return c, errors.New("only a completed positive native run may publish")
	}
	found := false
	for _, p := range publishPolicies {
		if p.Target == target {
			c.Policy = p
			found = true
		}
	}
	if idRE.MatchString(r.ID) && target == "data/web-controller-smoke-"+r.ID+".txt" {
		c.Policy = PublishPolicy{target, "NRT", "WEB-SMOKE-NRT", 1, 0.01}
		found = true
	}
	if !found && len(selectedColo) > 0 && safeDataTarget(target) {
		colo := selectedColo[0]
		if colo == "" {
			colo = r.Request.Colo
		}
		if !regexp.MustCompile(`^[A-Z]{3}$`).MatchString(colo) {
			return c, errors.New("generic target requires an explicit measured Colo when run Colo is blank")
		}
		c.Policy = PublishPolicy{target, colo, colo, 3, 0}
		found = true
	}
	if !found {
		return c, errors.New("target is not an allowed data/ publication path")
	}
	if len(selectedColo) > 0 && selectedColo[0] != "" && selectedColo[0] != c.Policy.Colo {
		return c, errors.New("selected Colo does not match canonical publication policy")
	}
	if r.Request.Colo != "" && r.Request.Colo != c.Policy.Colo {
		return c, errors.New("requested Colo does not match publication target")
	}
	c.EffectiveMinMbps = math.Max(c.Policy.FloorMBs*8, r.Request.MinMbps)
	c.Selected = selectResults(r.Results, c.Policy.Colo, c.EffectiveMinMbps, c.Policy.Required)
	for _, x := range c.Selected {
		c.Count++
		if x.Qualified {
			c.QualifiedCount++
		} else {
			c.FallbackCount++
		}
		c.Content += fmt.Sprintf("%s#Mine-%s-%02d-%.2fMbps\n", x.Endpoint, c.Policy.Label, c.Count, x.Mbps)
	}
	c.Shortfall = c.Policy.Required - c.Count
	if c.Count == 0 {
		return c, errors.New("no measured positive unique-IP results; preserve previous file (no empty overwrite)")
	}
	sum := sha256.Sum256([]byte(c.Content))
	c.Digest = hex.EncodeToString(sum[:])
	return c, nil
}
