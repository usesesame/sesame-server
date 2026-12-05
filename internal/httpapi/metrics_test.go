package httpapi

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type observation struct {
	route  string
	status int
	busy   bool
}

type recordingObserver struct {
	mutex sync.Mutex
	seen  []observation
}

func (r *recordingObserver) ObserveRequest(route string, status int, elapsed time.Duration) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.seen = append(r.seen, observation{route: route, status: status})
}

func TestEveryAnsweredRequestIsObservedWithItsRouteAndStatus(t *testing.T) {
	observer := &recordingObserver{}
	handler := New(Config{Version: "1.2.3", Metrics: observer})
	for _, path := range []string{"/livez", "/no-such-route"} {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}
	observer.mutex.Lock()
	defer observer.mutex.Unlock()
	if len(observer.seen) != 2 {
		t.Fatalf("observations = %+v, want two", observer.seen)
	}
	if observer.seen[0] != (observation{route: "GET /livez", status: http.StatusOK}) {
		t.Fatalf("first observation = %+v", observer.seen[0])
	}
	if observer.seen[1].route != "unmatched" || observer.seen[1].status != http.StatusNotFound {
		t.Fatalf("an unknown path = %+v, want unmatched 404", observer.seen[1])
	}
}

func TestNoObserverMeansNoMetricsWork(t *testing.T) {
	response := httptest.NewRecorder()
	New(Config{Version: "1.2.3"}).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("livez without metrics = %d", response.Code)
	}
}
