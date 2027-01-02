// Package ari is a small client for the Asterisk REST Interface.
package ari

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
)

type Caller struct {
	Name   string `json:"name"`
	Number string `json:"number"`
}
type Channel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	State    string `json:"state"`
	Caller   Caller `json:"caller"`
	Dialplan struct {
		Context string `json:"context"`
		Exten   string `json:"exten"`
	} `json:"dialplan"`
}
type Event struct {
	Type     string   `json:"type"`
	Args     []string `json:"args"`
	Channel  *Channel `json:"channel"`
	Digit    string   `json:"digit"`
	Cause    int      `json:"cause"`
	CauseTxt string   `json:"cause_txt"`
	Playback *struct {
		ID    string `json:"id"`
		State string `json:"state"`
	} `json:"playback"`
	Recording *struct {
		Name     string `json:"name"`
		State    string `json:"state"`
		Duration int    `json:"duration"`
		Cause    string `json:"cause"`
	} `json:"recording"`
	Result   string   `json:"result"`
	Variable string   `json:"variable"`
	Value    string   `json:"value"`
	Exten    string   `json:"exten"`
	First    *Channel `json:"transferer_first_leg"`
	Second   *Channel `json:"transferer_second_leg"`
	Endpoint *struct {
		Technology string `json:"technology"`
		Resource   string `json:"resource"`
		State      string `json:"state"`
	} `json:"endpoint"`
	ContactInfo *struct {
		AOR    string `json:"aor"`
		Status string `json:"contact_status"`
	} `json:"contact_info"`
}

type Client struct {
	base, app, auth string
	http            *http.Client
}

func New(base, app, user, pass string) *Client {
	return &Client{base: base, app: app, auth: "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass)),
		http: &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 64, Proxy: nil}}}
}

type Error struct {
	Status int
	Path   string
	Body   string
}

func (e *Error) Error() string { return fmt.Sprintf("ari %s: %d %s", e.Path, e.Status, e.Body) }

// Gone says that the channel, bridge or playback no longer exists. During hangups that is normal.
func Gone(err error) bool {
	e, ok := err.(*Error)
	return ok && (e.Status == 404 || e.Status == 409 || e.Status == 412)
}

type Q map[string]string

func (c *Client) Do(ctx context.Context, method, path string, q Q, body, out any) error {
	v := url.Values{}
	for k, x := range q {
		if x != "" {
			v.Set(k, x)
		}
	}
	u := c.base + "/ari" + path
	if len(v) > 0 {
		u += "?" + v.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", c.auth)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode >= 300 {
		return &Error{res.StatusCode, method + " " + path, strings.TrimSpace(string(b))}
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

func (c *Client) Post(ctx context.Context, path string, q Q) error {
	return c.Do(ctx, "POST", path, q, nil, nil)
}
func (c *Client) Delete(ctx context.Context, path string, q Q) error {
	return c.Do(ctx, "DELETE", path, q, nil, nil)
}

// Listen reads events until ctx ends and reconnects when the link drops. onUp runs after every (re)connect.
func (c *Client) Listen(ctx context.Context, onUp func(), onDown func(error), onEvent func(Event)) {
	u := "ws" + strings.TrimPrefix(c.base, "http") + "/ari/events?subscribeAll=true&app=" + url.QueryEscape(c.app)
	wait := time.Second
	for ctx.Err() == nil {
		conn, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {c.auth}}, HTTPClient: &http.Client{Transport: &http.Transport{Proxy: nil}}})
		if err == nil {
			wait = time.Second
			conn.SetReadLimit(16 << 20)
			go func() { defer safe.Catch(); onUp() }()
			for {
				var b []byte
				if _, b, err = conn.Read(ctx); err != nil {
					break
				}
				var e Event
				if json.Unmarshal(b, &e) == nil {
					onEvent(e)
				}
			}
			conn.CloseNow()
		}
		if ctx.Err() != nil {
			return
		}
		onDown(err)
		slog.Warn("Asterisk connection lost, retrying", "err", err, "in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, 15*time.Second)
	}
}
