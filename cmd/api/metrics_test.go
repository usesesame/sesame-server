package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/httpapi"
)

func noUrgentReports(context.Context) (count, newest int64, err error) { return 0, 0, nil }

func TestMetricsStayOffWithoutAnAddress(t *testing.T) {
	config := httpapi.Config{}
	server, err := startMetricsServer("", &config, func() sql.DBStats { return sql.DBStats{} }, nil, noUrgentReports)
	if err != nil || server != nil || config.Metrics != nil {
		t.Fatalf("no address = %v, %v, %v; want nothing started", server, err, config.Metrics)
	}
}

func TestMetricsServeOnTheirOwnListener(t *testing.T) {
	config := httpapi.Config{}
	server, err := startMetricsServer("127.0.0.1:0", &config, func() sql.DBStats { return sql.DBStats{MaxOpenConnections: 25} }, func() sql.DBStats { return sql.DBStats{MaxOpenConnections: 6} }, func(context.Context) (int64, int64, error) { return 2, 1766577600, nil })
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
		"# TYPE sesame_urgent_reports_waiting gauge\nsesame_urgent_reports_waiting 2\n",
		"# TYPE sesame_urgent_report_newest_timestamp_seconds gauge\nsesame_urgent_report_newest_timestamp_seconds 1766577600\n",
	} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("metrics lack %q:\n%s", want, body)
		}
	}
}

func TestMetricsRefuseAnAddressThatCannotBeOpened(t *testing.T) {
	config := httpapi.Config{}
	if server, err := startMetricsServer("127.0.0.1:not-a-port", &config, func() sql.DBStats { return sql.DBStats{} }, nil, noUrgentReports); err == nil {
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

func TestAnUnreadableUrgentCountIsLeftOutInsteadOfReportingZero(t *testing.T) {
	config := httpapi.Config{}
	var bounded bool
	server, err := startMetricsServer("127.0.0.1:0", &config, func() sql.DBStats { return sql.DBStats{} }, nil, func(ctx context.Context) (int64, int64, error) {
		_, bounded = ctx.Deadline()
		return 0, 0, errors.New("fictional database failure")
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	response, err := http.Get("http://" + metricsAddressOf(t, server) + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "sesame_go_goroutines ") {
		t.Fatalf("a failed count broke the other metrics: %d", response.StatusCode)
	}
	if strings.Contains(string(body), "sesame_urgent_report") {
		t.Fatalf("a failed count still reported a value:\n%s", body)
	}
	if !bounded {
		t.Fatal("the count has no deadline")
	}
}
