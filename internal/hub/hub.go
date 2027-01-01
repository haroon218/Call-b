// Package hub sends live events to connected browsers.
package hub

import (
	"encoding/json"
	"github.com/haroon218/call-b/internal/safe"
	"sync"
	"sync/atomic"
	"time"
)

type Client struct {
	Company, User int64
	Can           func(perm string) bool
	May           func(typ string, data any, ask bool) (ok, sure bool) // whether they see what an event is about; only with ask it may look into the database
	Out           chan []byte
	Close         func()
	Guest         bool         // somebody of the platform inside a company
	seen          atomic.Int64 // when somebody last did something in this tab; 0 after it was hidden
}

// DropGuests closes the panels of the platform inside a company. Whoever may still come in connects again.
func (h *Hub) DropGuests(company int64) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		if c.Guest && c.Company == company {
			go func() { defer safe.Catch(); c.Close() }()
		}
	}
}

// Saw notes that somebody looks at this tab now, or no longer.
func (c *Client) Saw(on bool) {
	if on {
		c.seen.Store(time.Now().Unix())
	} else {
		c.seen.Store(0)
	}
}

type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type Hub struct {
	mu      sync.RWMutex
	clients map[*Client]struct{}
	// OnUser runs when a user's first tab connects (true) or last tab disconnects (false).
	OnUser func(company, user int64, online bool)
	// OnNotice keeps what somebody was told: for one person, or for everybody of a company with a permission.
	OnNotice func(company, user int64, perm string, data any)
}

func New() *Hub { return &Hub{clients: map[*Client]struct{}{}} }

func (h *Hub) count(user int64) (n int) {
	for c := range h.clients {
		if c.User == user {
			n++
		}
	}
	return
}

func (h *Hub) Add(c *Client) {
	h.mu.Lock()
	first := h.count(c.User) == 0
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	if first && h.OnUser != nil {
		h.OnUser(c.Company, c.User, true)
	}
}

func (h *Hub) Remove(c *Client) {
	h.mu.Lock()
	_, ok := h.clients[c]
	delete(h.clients, c)
	last := ok && h.count(c.User) == 0
	h.mu.Unlock()
	if last && h.OnUser != nil {
		h.OnUser(c.Company, c.User, false)
	}
}

func (h *Hub) Online(user int64) bool { h.mu.RLock(); defer h.mu.RUnlock(); return h.count(user) > 0 }

// Awake says whether somebody looks at the panel now. Then a notice on their devices would only disturb.
func (h *Hub) Awake(user int64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		if c.User == user && time.Now().Unix()-c.seen.Load() < 100 {
			return true
		}
	}
	return false
}

func (h *Hub) send(match func(*Client) bool, e Event) {
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		if !match(c) {
			continue
		}
		select {
		case c.Out <- b:
		default: // too slow: drop the connection, the browser reconnects and reloads
			go func() { defer safe.Catch(); c.Close() }()
		}
	}
}

// ToUser sends to all tabs of one user.
func (h *Hub) ToUser(user int64, typ string, data any) {
	h.send(func(c *Client) bool { return c.User == user }, Event{typ, data})
	if typ == "notice" && h.OnNotice != nil {
		h.OnNotice(0, user, "", data)
	}
}

// ToPerm sends to everyone in the company who holds perm.
func (h *Hub) ToPerm(company int64, perm, typ string, data any) {
	if typ == "notice" && h.OnNotice != nil {
		h.OnNotice(company, 0, perm, data)
	}
	slow := []*Client{}
	h.send(func(c *Client) bool {
		if c.Company != company || !c.Can(perm) {
			return false
		}
		if c.May == nil {
			return true
		}
		ok, sure := c.May(typ, data, false)
		if !sure {
			slow = append(slow, c)
		}
		return ok && sure
	}, Event{typ, data})
	if len(slow) > 0 {
		go func() {
			defer safe.Catch()
			for _, c := range slow {
				if ok, _ := c.May(typ, data, true); ok {
					h.send(func(x *Client) bool { return x == c }, Event{typ, data})
				}
			}
		}()
	}
}

// ToAll sends to everybody who is signed in, in every company.
func (h *Hub) ToAll(typ string, data any) {
	h.send(func(*Client) bool { return true }, Event{typ, data})
}

// HasPerm says whether anyone online in the company would receive such an event.
func (h *Hub) HasPerm(company int64, perm string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		if c.Company == company && c.Can(perm) {
			return true
		}
	}
	return false
}
