package unsubscribe

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidateURLAcceptsOnlyPublicHTTPSNames(t *testing.T) {
	good := map[string]string{
		"https://list.example.test/u?id=1":           "https://list.example.test/u?id=1",
		"https://LIST.Example.test:443/u#ignored":    "https://list.example.test/u",
		"https://news-letter.example.test/x/y?a=b&c": "https://news-letter.example.test/x/y?a=b&c",
	}
	for raw, want := range good {
		got, err := ValidateURL(raw)
		if err != nil {
			t.Fatalf("ValidateURL(%q) err=%v", raw, err)
		}
		if got.String() != want {
			t.Fatalf("ValidateURL(%q)=%q, want %q", raw, got.String(), want)
		}
	}
	bad := []string{
		"",
		"http://list.example.test/u",
		"ftp://list.example.test/u",
		"https://user:pass@list.example.test/u",
		"https://user@list.example.test/u",
		"https://list.example.test:8443/u",
		"https://list.example.test:80/u",
		"https://127.0.0.1/u",
		"https://[::1]/u",
		"https://10.0.0.8/u",
		"https://2130706433/u",
		"https://1.2.3/u",
		"https://localhost/u",
		"https://metadata/u",
		"https://-bad.example.test/u",
		"https://bad_.example.test/u",
		"https://list.example.test/u u",
		"https://list.example.test/u\n",
		" https://list.example.test/u",
		"https://list.example.test/é",
		"https://xn--list.example.test‮/u",
		"mailto:leave@list.example.test",
		"https:list.example.test",
		"https://list.example.test/" + strings.Repeat("a", MaxURLLength),
	}
	for _, raw := range bad {
		if _, err := ValidateURL(raw); !errors.Is(err, ErrInvalidURL) {
			t.Fatalf("ValidateURL(%q) err=%v, want ErrInvalidURL", raw, err)
		}
	}
}

func TestIsPublicRefusesEveryNonPublicRange(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "100.64.0.1", "169.254.169.254",
		"0.0.0.0", "0.1.2.3", "224.0.0.1", "255.255.255.255", "240.0.0.1", "192.0.2.1", "198.18.0.1",
		"198.51.100.7", "203.0.113.9", "192.0.0.8", "192.88.99.1",
		"::", "::1", "fc00::1", "fd12::1", "fe80::1", "fec0::1", "ff02::1",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "64:ff9b::7f00:1", "64:ff9b:1::1", "2002:7f00:1::1",
		"2001::1", "2001:db8::1", "100::1", "3fff::1", "5f00::1", "::127.0.0.1", "::ffff:0:a00:1",
	}
	for _, raw := range blocked {
		if IsPublic(netip.MustParseAddr(raw)) {
			t.Fatalf("IsPublic(%s)=true", raw)
		}
	}
	if IsPublic(netip.MustParseAddr("fe80::1%eth0")) {
		t.Fatal("zoned address is public")
	}
	public := []string{"93.184.216.34", "8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "2a00:1450:4001::200e", "::ffff:93.184.216.34"}
	for _, raw := range public {
		if !IsPublic(netip.MustParseAddr(raw)) {
			t.Fatalf("IsPublic(%s)=false", raw)
		}
	}
}

type seen struct {
	mu       sync.Mutex
	requests []*http.Request
	bodies   []string
}

func (s *seen) record(r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r)
	s.bodies = append(s.bodies, string(body))
}

func (s *seen) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func trusting(server *httptest.Server, timeout time.Duration) *Sender {
	roots := server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	return newSender(options{
		allow:   func(netip.Addr) bool { return true },
		roots:   &tls.Config{RootCAs: roots},
		timeout: timeout,
	})
}

func targetURL(t *testing.T, server *httptest.Server, path string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(server.URL + path)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return parsed
}

func TestSendRefusesLoopbackAtConnectTime(t *testing.T) {
	var log seen
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
	}))
	defer server.Close()
	sender := NewSender()
	port := targetURL(t, server, "/").Port()
	for _, host := range []string{"localhost", "127.0.0.1"} {
		target, _ := url.Parse("https://" + host + ":" + port + "/u")
		if err := sender.post(context.Background(), target); !errors.Is(err, ErrBlockedAddress) {
			t.Fatalf("post %s err=%v, want ErrBlockedAddress", host, err)
		}
	}
	if log.count() != 0 {
		t.Fatalf("server saw %d requests", log.count())
	}
}

func TestSendPostsOneClickWithNothingElse(t *testing.T) {
	var log seen
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		http.SetCookie(w, &http.Cookie{Name: "tracker", Value: "fictional", Path: "/"})
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	sender := trusting(server, time.Second)
	for range 2 {
		if err := sender.post(context.Background(), targetURL(t, server, "/u?id=7")); err != nil {
			t.Fatalf("post err=%v", err)
		}
	}
	if log.count() != 2 {
		t.Fatalf("requests=%d", log.count())
	}
	if got := log.requests[1].Header.Get("Cookie"); got != "" {
		t.Fatalf("second request carried cookie %q", got)
	}
	r := log.requests[0]
	if r.Method != http.MethodPost || r.URL.RequestURI() != "/u?id=7" {
		t.Fatalf("got %s %s", r.Method, r.URL.RequestURI())
	}
	if log.bodies[0] != "List-Unsubscribe=One-Click" {
		t.Fatalf("body=%q", log.bodies[0])
	}
	if got := r.Header.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
		t.Fatalf("content type=%q", got)
	}
	for _, name := range []string{"Cookie", "Authorization", "Referer", "Origin", "X-Forwarded-For"} {
		if r.Header.Get(name) != "" {
			t.Fatalf("header %s=%q", name, r.Header.Get(name))
		}
	}
	if r.Header.Get("User-Agent") != "Sesame Mail" {
		t.Fatalf("user agent=%q", r.Header.Get("User-Agent"))
	}
}

func TestSendNeverFollowsRedirects(t *testing.T) {
	var followed atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/next" {
			followed.Add(1)
			return
		}
		http.Redirect(w, r, "/next", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	if err := trusting(server, time.Second).post(context.Background(), targetURL(t, server, "/u")); !errors.Is(err, ErrRejected) {
		t.Fatalf("redirect err=%v, want ErrRejected", err)
	}
	if followed.Load() != 0 {
		t.Fatal("redirect was followed")
	}
}

func TestSendReportsRefusalsAndStopsOnSlowOrLargeAnswers(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/refuse":
			w.WriteHeader(http.StatusForbidden)
		case "/hang":
			<-release
		case "/drip":
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-release
		case "/endless":
			w.WriteHeader(http.StatusOK)
			chunk := strings.Repeat("x", 64*1024)
			for {
				if _, err := io.WriteString(w, chunk); err != nil {
					return
				}
				w.(http.Flusher).Flush()
				select {
				case <-release:
					return
				case <-time.After(10 * time.Millisecond):
				}
			}
		case "/large":
			w.WriteHeader(http.StatusOK)
			chunk := strings.Repeat("x", 64*1024)
			for i := 0; i < 64; i++ {
				if _, err := io.WriteString(w, chunk); err != nil {
					return
				}
			}
		}
	}))
	defer server.Close()
	defer close(release)
	sender := trusting(server, 300*time.Millisecond)
	if err := sender.post(context.Background(), targetURL(t, server, "/refuse")); !errors.Is(err, ErrRejected) {
		t.Fatalf("refuse err=%v", err)
	}
	started := time.Now()
	if err := sender.post(context.Background(), targetURL(t, server, "/hang")); !errors.Is(err, ErrRejected) {
		t.Fatalf("hang err=%v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("hang took %s", elapsed)
	}
	started = time.Now()
	_ = sender.post(context.Background(), targetURL(t, server, "/drip"))
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("drip took %s", elapsed)
	}
	if err := sender.post(context.Background(), targetURL(t, server, "/large")); err != nil {
		t.Fatalf("large err=%v", err)
	}
	started = time.Now()
	if err := trusting(server, 20*time.Second).post(context.Background(), targetURL(t, server, "/endless")); err != nil {
		t.Fatalf("endless err=%v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("endless body took %s", elapsed)
	}
}

func TestSendValidatesBeforeAnyRequest(t *testing.T) {
	var log seen
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
	}))
	defer server.Close()
	sender := trusting(server, time.Second)
	if err := sender.Send(context.Background(), server.URL+"/u"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("Send to IP literal with port err=%v", err)
	}
	if log.count() != 0 {
		t.Fatalf("server saw %d requests", log.count())
	}
}

func TestErrorsNeverCarryTheURL(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	err := trusting(server, time.Second).post(context.Background(), targetURL(t, server, "/secret-token-path"))
	if err == nil || strings.Contains(err.Error(), "secret-token-path") {
		t.Fatalf("err=%v", err)
	}
	closed := httptest.NewTLSServer(http.NotFoundHandler())
	gone := targetURL(t, closed, "/secret-token-path")
	closed.Close()
	err = trusting(server, time.Second).post(context.Background(), gone)
	if err == nil || strings.Contains(err.Error(), "secret-token-path") {
		t.Fatalf("connect err=%v", err)
	}
	err = NewSender().post(context.Background(), &url.URL{Scheme: "https", Host: "localhost:1", Path: "/secret-token-path"})
	if err == nil || strings.Contains(err.Error(), "secret-token-path") {
		t.Fatalf("blocked err=%v", err)
	}
}

func TestSendNeverUsesAProxy(t *testing.T) {
	transport, ok := NewSender().client.Transport.(*http.Transport)
	if !ok || transport.Proxy != nil {
		t.Fatal("the sender must connect directly so the address check sees the real destination")
	}
}
