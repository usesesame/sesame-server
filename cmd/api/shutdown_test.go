package main

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"usesesame.app/backend/internal/httpapi"
)

func TestWaitForBackgroundJobsReturnsWhenJobsStop(t *testing.T) {
	var jobs sync.WaitGroup
	jobs.Add(1)
	go func() {
		defer jobs.Done()
		time.Sleep(10 * time.Millisecond)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if !waitForBackgroundJobs(ctx, &jobs) {
		t.Fatal("waitForBackgroundJobs gave up while the jobs were still stopping")
	}
}

func TestWaitForBackgroundJobsStopsAtTheDeadline(t *testing.T) {
	var jobs sync.WaitGroup
	jobs.Add(1)
	defer jobs.Done()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if waitForBackgroundJobs(ctx, &jobs) {
		t.Fatal("waitForBackgroundJobs reported completion while a job was still running")
	}
}

func TestWriteTimeoutOutlastsTheHandlerDeadline(t *testing.T) {
	server := newAPIServer("127.0.0.1:0", http.NotFoundHandler())
	if server.WriteTimeout <= httpapi.RequestDeadline {
		t.Fatalf("WriteTimeout = %s, want more than the %s handler deadline", server.WriteTimeout, httpapi.RequestDeadline)
	}
	if server.ReadHeaderTimeout <= 0 || server.ReadTimeout <= 0 || server.IdleTimeout <= 0 {
		t.Fatalf("server timeouts = header %s read %s idle %s", server.ReadHeaderTimeout, server.ReadTimeout, server.IdleTimeout)
	}
}
