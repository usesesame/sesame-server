package main

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/httpapi"
)

func TestMetricsStayOffWithoutAnAddress(t *testing.T) {
	config := httpapi.Config{}
	server, err := startMetricsServer("", &config, func() sql.DBStats { return sql.DBStats{} }, nil)
	if err != nil || server != nil || config.Metrics != nil {
		t.Fatalf("no address = %v, %v, %v; want nothing started", server, err, config.Metrics)
	}
}

func TestMetricsServeOnTheirOwnListener(t *testing.T) {
	config := httpapi.Config{}
	server, err := startMetricsServer("127.0.0.1:0", &config, func() sql.DBStats { return sql.DBStats{MaxOpenConnections: 25} }, func() sql.DBStats { return sql.DBStats{MaxOpenConnections: 6} })
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	})
	if config.Metrics == nil {
		t.Fatal("the API was not given the request observer")
	}
	config.Metrics.ObserveRequest("GET /livez", 200, time.Millisecond)
	address := metricsAddressOf(t, server)
	response, err := http.Get("http://" + address + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	for _, want := range []string{
		`sesame_http_requests_total{route="GET /livez",status="2xx"} 1`,
		`sesame_db_max_open_connections{pool="accounts"} 25`,
		`sesame_db_max_open_connections{pool="admin"} 6`,
		"sesame_sync_conflict_retries_total ",
	} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("metrics lack %q:\n%s", want, body)
		}
	}
}

func TestMetricsRefuseAnAddressThatCannotBeOpened(t *testing.T) {
	config := httpapi.Config{}
	if server, err := startMetricsServer("127.0.0.1:not-a-port", &config, func() sql.DBStats { return sql.DBStats{} }, nil); err == nil {
		_ = server.Close()
		t.Fatal("a bad metrics address was accepted")
	}
	if config.Metrics != nil {
		t.Fatal("a failed metrics start still attached the observer")
	}
}

func metricsAddressOf(t *testing.T, server *http.Server) string {
	t.Helper()
	if server.Addr == "" || strings.HasSuffix(server.Addr, ":0") {
		t.Fatalf("the metrics server did not record its bound address: %q", server.Addr)
	}
	return server.Addr
}
