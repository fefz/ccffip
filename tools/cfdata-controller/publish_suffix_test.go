package main

import (
	"strings"
	"testing"
)

func TestPublishedNodeLabelsExcludeFallbackSuffix(t *testing.T) {
	r := &Run{State: "completed", Request: Request{Colo: "NRT", MinMbps: 800}, Results: parseResults("8.8.8.8:443#1.00MB/s-NRT", "NRT")}
	c, err := publicationCandidate(r, "data/ip.txt")
	if err != nil {
		t.Fatal(err)
	}
	if c.Content != "8.8.8.8:443#Mine-NRT-01-8.00Mbps\n" {
		t.Fatalf("node labels must retain endpoint/speed without fallback suffix: %q", c.Content)
	}
	if c.FallbackCount != 1 || c.QualifiedCount != 0 || len(c.Selected) != 1 || !c.Selected[0].Fallback || c.Selected[0].Qualified || !strings.Contains(c.Warning, "仅已测") {
		t.Fatalf("omitting suffix must not alter measured selection or audit: %+v", c)
	}
}
