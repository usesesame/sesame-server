package unsubscribe

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

const (
	MaxURLLength     = 2048
	RequestTimeout   = 10 * time.Second
	maxResponseBytes = 4096
	oneClickBody     = "List-Unsubscribe=One-Click"
	userAgent        = "Sesame Mail"
)

var (
	ErrInvalidURL     = errors.New("unsubscribe: invalid url")
	ErrBlockedAddress = errors.New("unsubscribe: address is not public")
	ErrRejected       = errors.New("unsubscribe: sender did not accept the request")
)

var nonPublicPrefixes = func() []netip.Prefix {
	var prefixes []netip.Prefix
	for _, raw := range []string{
		"0.0.0.0/8",
		"100.64.0.0/10",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"192.88.99.0/24",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"240.0.0.0/4",
		"::/96",
		"::ffff:0:0:0/96",
		"64:ff9b::/96",
		"64:ff9b:1::/48",
		"100::/64",
		"2001::/23",
		"2001:db8::/32",
		"2002::/16",
		"3fff::/20",
		"5f00::/16",
		"fec0::/10",
	} {
		prefixes = append(prefixes, netip.MustParsePrefix(raw))
	}
	return prefixes
}()

func IsPublic(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsUnspecified() || addr.IsMulticast() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() {
		return false
	}
	if !addr.Is4() && !addr.IsGlobalUnicast() {
		return false
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

func ValidateURL(raw string) (*url.URL, error) {
	if raw == "" || len(raw) > MaxURLLength || strings.TrimSpace(raw) != raw {
		return nil, ErrInvalidURL
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f || r > 0x7e {
			return nil, ErrInvalidURL
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Opaque != "" || parsed.User != nil {
		return nil, ErrInvalidURL
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return nil, ErrInvalidURL
	}
	host := strings.ToLower(parsed.Hostname())
	if !validHostname(host) {
		return nil, ErrInvalidURL
	}
	parsed.Host = host
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed, nil
}

func validHostname(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if len(host) == 0 || len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '-' {
				return false
			}
		}
	}
	last := labels[len(labels)-1]
	for i := 0; i < len(last); i++ {
		if last[i] < '0' || last[i] > '9' {
			return true
		}
	}
	return false
}

type Sender struct {
	client  *http.Client
	timeout time.Duration
}

type options struct {
	allow   func(netip.Addr) bool
	roots   *tls.Config
	timeout time.Duration
}

func NewSender() *Sender {
	return newSender(options{allow: IsPublic, timeout: RequestTimeout})
}

func newSender(opts options) *Sender {
	if opts.allow == nil {
		opts.allow = IsPublic
	}
	if opts.timeout <= 0 {
		opts.timeout = RequestTimeout
	}
	dialer := &net.Dialer{
		Timeout: opts.timeout,
		Control: func(_, address string, _ syscall.RawConn) error {
			addrPort, err := netip.ParseAddrPort(address)
			if err != nil || !opts.allow(addrPort.Addr()) {
				return ErrBlockedAddress
			}
			return nil
		},
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if opts.roots != nil {
		tlsConfig = opts.roots.Clone()
		tlsConfig.MinVersion = tls.VersionTLS12
	}
	transport := &http.Transport{
		Proxy:                  nil,
		DialContext:            dialer.DialContext,
		TLSClientConfig:        tlsConfig,
		TLSHandshakeTimeout:    opts.timeout,
		ResponseHeaderTimeout:  opts.timeout,
		ExpectContinueTimeout:  time.Second,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 16 * 1024,
		ForceAttemptHTTP2:      true,
	}
	return &Sender{
		timeout: opts.timeout,
		client: &http.Client{
			Transport: transport,
			Timeout:   opts.timeout,
			Jar:       nil,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (s *Sender) Send(ctx context.Context, raw string) error {
	target, err := ValidateURL(raw)
	if err != nil {
		return err
	}
	return s.post(ctx, target)
}

func (s *Sender) post(ctx context.Context, target *url.URL) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), strings.NewReader(oneClickBody))
	if err != nil {
		return ErrInvalidURL
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("User-Agent", userAgent)
	response, err := s.client.Do(request)
	if err != nil {
		if errors.Is(err, ErrBlockedAddress) {
			return ErrBlockedAddress
		}
		return ErrRejected
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes))
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return ErrRejected
	}
	return nil
}
