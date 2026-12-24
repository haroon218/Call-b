// Package outhttp makes requests to addresses that customers typed in. It refuses private networks.
package outhttp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"

	"github.com/haroon218/call-b/internal/flow"
)

type Client struct {
	http *http.Client
	// Dial connects to other services with the same protection.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

var blocked = func() []netip.Prefix {
	out := []netip.Prefix{}
	for _, p := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "2002::/16", "2001::/32"} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

// Private says whether an address must not be reached by customer requests.
func Private(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return true
	}
	for _, p := range blocked {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func New(allowPrivate bool) *Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	if !allowPrivate {
		// Checked on the resolved address, so DNS tricks do not help.
		d.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || Private(ap.Addr()) {
				return errors.New("this address is not allowed")
			}
			return nil
		}
	}
	return &Client{Dial: d.DialContext, http: &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{DialContext: d.DialContext, Proxy: nil, TLSHandshakeTimeout: 5 * time.Second, MaxIdleConns: 50, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 3 || r.URL.Host != via[0].URL.Host {
				return http.ErrUseLastResponse // never carry headers to another host
			}
			return nil
		}}}
}

func (c *Client) Do(ctx context.Context, method, url string, headers []flow.Header, body string) (int, []byte, error) {
	switch method {
	case "GET", "POST", "PUT", "PATCH", "DELETE":
	default:
		return 0, nil, fmt.Errorf("method %q is not allowed", method)
	}
	r, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader([]byte(body)))
	if err != nil {
		return 0, nil, err
	}
	if r.URL.Scheme != "http" && r.URL.Scheme != "https" {
		return 0, nil, errors.New("only http and https addresses are allowed")
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("User-Agent", "Switchyard/1.0")
	for _, h := range headers {
		if h.Name != "" {
			r.Header.Set(h.Name, h.Value)
		}
	}
	res, err := c.http.Do(r)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return res.StatusCode, b, err
}

// Get reads a larger file, up to max bytes.
func (c *Client) Get(ctx context.Context, url string, max int64) (int, []byte, error) {
	r, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return 0, nil, err
	}
	if r.URL.Scheme != "http" && r.URL.Scheme != "https" {
		return 0, nil, errors.New("only http and https addresses are allowed")
	}
	r.Header.Set("User-Agent", "Switchyard/1.0")
	res, err := c.http.Do(r)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err == nil && int64(len(b)) > max {
		err = errors.New("the file is too large")
	}
	return res.StatusCode, b, err
}

// HTTP is a client with the same protection for longer requests.
func (c *Client) HTTP(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: c.http.Transport, CheckRedirect: c.http.CheckRedirect}
}
