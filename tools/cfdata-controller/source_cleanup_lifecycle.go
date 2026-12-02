package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func (s *Server) dispatchCleanup(r *Run) {
	if !cleanupEligible(r) {
		return
	}
	id := r.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if e := s.cleanupRun(ctx, id); e != nil {
			log.Printf("source cleanup %s failed: %v", id, e)
		}
	}()
}

// Scan durable job records, not the 100-entry UI history. No measurement or
// historical opt-in is ever replayed. Five automatic attempts; manual retry
// remains available after that, without launching any native process.
func (s *Server) cleanupLoop() {
	scan := func() {
		dirs, _ := os.ReadDir(filepath.Join(s.dir, "runs"))
		for _, d := range dirs {
			r, e := s.load(d.Name())
			if e != nil || !cleanupEligible(r) {
				continue
			}
			a := s.cleanupStatus(r.ID)
			if a != nil && (a.State == "verified" || a.Attempts >= 5 || time.Since(a.Updated) < time.Minute) {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			e = s.cleanupRun(ctx, r.ID)
			cancel()
			if e != nil {
				log.Printf("source cleanup retry %s failed: %v", r.ID, e)
			}
		}
	}
	scan()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		scan()
	}
}
func (s *Server) cleanupRetryRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		fail(w, 405, "POST required")
		return
	}
	var q struct {
		ID string `json:"id"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if e := d.Decode(&q); e != nil {
		fail(w, 400, e)
		return
	}
	if e := d.Decode(new(any)); e != io.EOF {
		fail(w, 400, "one JSON object required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	if e := s.cleanupRun(ctx, q.ID); e != nil {
		fail(w, 409, e)
		return
	}
	respond(w, s.cleanupStatus(q.ID))
}
