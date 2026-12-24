package ari

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Manager asks the Asterisk manager interface over HTTP. It is used for status only: ARI does not know registrations or answer times.
type Manager struct {
	base, user, pass string
	http             *http.Client
	mu               sync.Mutex
}

func NewManager(base, user, pass string) *Manager {
	jar, _ := cookiejar.New(nil)
	return &Manager{base: base, user: user, pass: pass, http: &http.Client{Timeout: 8 * time.Second, Jar: jar, Transport: &http.Transport{Proxy: nil}}}
}

// Ask runs an action and returns its events. The first entry is the response itself.
func (m *Manager) Ask(ctx context.Context, action string, args map[string]string) ([]map[string]string, error) {
	f := url.Values{}
	for k, v := range args {
		f.Set(k, v)
	}
	return m.AskAll(ctx, action, f)
}

// AskAll is Ask for actions that take one name several times.
func (m *Manager) AskAll(ctx context.Context, action string, args url.Values) ([]map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out, err := m.do(ctx, action, args)
	if err == nil && len(out) > 0 && out[0]["Response"] != "Error" {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	in, err := m.do(ctx, "Login", url.Values{"Username": {m.user}, "Secret": {m.pass}})
	if err != nil {
		return nil, err
	}
	if len(in) == 0 || in[0]["Response"] != "Success" {
		return nil, errors.New("the manager interface refused the sign-in")
	}
	if out, err = m.do(ctx, action, args); err != nil {
		return nil, err
	}
	if len(out) == 0 || out[0]["Response"] == "Error" {
		msg := "no answer"
		if len(out) > 0 {
			msg = out[0]["Message"]
		}
		if strings.HasPrefix(msg, "No ") { // "No Contacts found" is an empty list
			return out[:1], nil
		}
		return nil, errors.New(msg)
	}
	return out, nil
}

func (m *Manager) do(ctx context.Context, action string, args url.Values) ([]map[string]string, error) {
	f := url.Values{"action": {action}}
	for k, v := range args {
		f[k] = v
	}
	req, err := http.NewRequestWithContext(ctx, "POST", m.base+"/rawman", strings.NewReader(f.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := m.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode != 200 {
		return nil, errors.New("the manager interface answers " + res.Status)
	}
	return parseManager(string(b)), nil
}

func parseManager(s string) []map[string]string {
	out := []map[string]string{}
	for _, block := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n\n") {
		e := map[string]string{}
		for _, l := range strings.Split(block, "\n") {
			if k, v, ok := strings.Cut(l, ":"); ok {
				e[k] = strings.TrimSpace(v)
			}
		}
		if len(e) > 0 {
			out = append(out, e)
		}
	}
	return out
}
