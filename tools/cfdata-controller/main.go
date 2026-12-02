package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8081", "bind address")
	dir := flag.String("data", "/data/cfdata/controller", "persistent data")
	target := flag.String("proxy-target", "", "reverse proxy to container; fixed URL only")
	flag.Parse()
	var handler http.Handler
	var s *Server
	if *target != "" {
		u, e := url.Parse(*target)
		if e != nil {
			log.Fatal(e)
		}
		handler = httputil.NewSingleHostReverseProxy(u)
	} else {
		os.MkdirAll(*dir, 0700)
		f, e := os.OpenFile(filepath.Join(*dir, "service.lock"), os.O_CREATE|os.O_RDWR, 0600)
		if e != nil {
			log.Fatal(e)
		}
		defer f.Close()
		if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
			log.Fatal("controller already running")
		}
		s = newServer(*dir)
		if authfile := os.Getenv("CFDATA_AUTH_PASSWORD_FILE"); authfile != "" {
			b, e := os.ReadFile(authfile)
			if e != nil || len(strings.TrimSpace(string(b))) < 12 {
				log.Fatal("missing/short authentication password")
			}
			s.password = strings.TrimSpace(string(b))
			s.user = os.Getenv("CFDATA_AUTH_USER")
			if s.user == "" {
				s.user = "cfdata"
			}
		}
		os.WriteFile(filepath.Join(*dir, "service.pid"), []byte(fmt.Sprint(os.Getpid())), 0600)
		defer os.Remove(filepath.Join(*dir, "service.pid"))
		s.recover()
		go s.cleanupLoop()
		handler = s.handler()
	}
	srv := &http.Server{Addr: *listen, Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-signals
		if s != nil {
			s.mu.Lock()
			if s.cancel != nil {
				s.cancel()
			}
			s.mu.Unlock()
			for i := 0; i < 60; i++ {
				s.mu.Lock()
				active := s.active != nil
				s.mu.Unlock()
				if !active {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()
	log.Printf("CFData controller listening %s", *listen)
	if e := srv.ListenAndServe(); e != nil && e != http.ErrServerClosed {
		log.Fatal(e)
	}
}

var fileRE = regexp.MustCompile(`^[A-Za-z0-9_-]+\.txt$`)

func sourceName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "https://raw.githubusercontent.com/fefz/ccffip/main/") {
		s = strings.TrimPrefix(s, "https://raw.githubusercontent.com/fefz/ccffip/main/")
	}
	if !fileRE.MatchString(s) {
		return "", fmt.Errorf("source not allowed: %s", s)
	}
	return s, nil
}
