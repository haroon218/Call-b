// Package pbx is the call engine. It controls every call through ARI: routing, queues, agents, transfers, dialer and robo calls.
package pbx

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/haroon218/call-b/internal/safe"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/haroon218/call-b/internal/ari"
	"github.com/haroon218/call-b/internal/config"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/hub"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/haroon218/call-b/internal/tts"
)

type Engine struct {
	callerMu    sync.Mutex
	callerBooks map[int64]*callerBook // what is known about the caller numbers, for some seconds

	ARI *ari.Client
	DB  *db.DB
	Hub *hub.Hub
	Cfg *config.Config
	Box *secure.Box
	TTS *tts.Engine
	// Emit queues a webhook event for the customer.
	Emit func(company int64, event string, data any)
	// SendTemplate sends a WhatsApp template (set by the Meta module).
	SendTemplate func(ctx context.Context, company, template int64, phone string, vars []string) error
	// HTTP is the outbound client that refuses private addresses.
	HTTP func(ctx context.Context, method, url string, headers []flow.Header, body string) (int, []byte, error)

	// OnOrder runs after an order got its result: write-back to the shop, webhooks, WhatsApp.
	OnOrder func(order int64, by string)
	// OrderNote keeps what else a customer said about an order: a new address, an offer.
	OrderNote func(ctx context.Context, order int64, what, value string) error

	// Office does the steps of a call flow that need the AI, the CRM, orders or payments.
	Office Office

	// WAArrived finds or makes the chat of a WhatsApp caller. WAEnded writes the call into that chat.
	WAArrived func(w *WACall)
	WAEnded   func(call int64, w *WACall, dir, result string, talk int, user int64)
	// WebArrived finds or makes the contact of somebody who calls from the website. WebEnded writes the call into the chat it came from.
	WebArrived func(w *WebCall, company int64)
	// VideoEnded runs when the last one has left a video meeting, VideoHeard when its sound is kept.
	VideoEnded, VideoHeard func(meeting int64)
	WebEnded               func(call int64, w *WebCall, company int64, result string, talk int, user int64)

	// A practice call has the agent -1 times its number.
	// AIReady says whether this agent of the AI can take the call now, its name, and whether it is recorded. free gives the place back.
	AIReady func(ctx context.Context, company, agent, call int64) (name string, record bool, free func(), err error)
	// AIRoom says how many more calls this agent of the AI can take now, or why it takes none.
	AIRoom func(ctx context.Context, company, agent int64) (int, error)
	// AI talks to the caller until it is done, or until ctx ends.
	AI func(ctx context.Context, x *AICall) AIEnd

	// OnDesk runs when someone sat down at a shared phone or left it. SetGreeting keeps a recorded greeting for an extension.
	OnDesk      func(company int64)
	SetGreeting func(company, ext int64, file string) error

	// FaxCame keeps a fax that arrived. FaxSent runs when a fax got through, or when no more tries are left.
	FaxCame func(f FaxIn)
	FaxSent func(id int64)

	// Reach says how a person can be reached while the app is closed: by calls to their own number, and by calls of their queues.
	Reach func(user int64) (calls, stay bool)
	// Ring shows a call on the devices of a person, and that it is over.
	Ring  func(r Rings)
	rings map[ringKey]chan struct{} // who can refuse which call, guarded by mu

	lampsDue atomic.Bool
	tries    map[string][]time.Time  // wrong codes, guarded by mu
	mix      map[int64]map[int64]int // calls of a campaign by list, guarded by mu

	ctx                   context.Context
	online                atomic.Bool
	mu                    sync.Mutex // guards the maps and all agent fields
	legs                  map[string]*Leg
	waits                 map[string]chan ari.Event
	calls                 map[int64]*Call
	agents                map[int64]*Agent
	queues                map[int64]*Queue
	parked                map[int64]map[int]*Call
	dirty                 map[int64]bool
	roomMu                sync.Mutex
	rooms                 map[int64]*room
	videoMu               sync.Mutex
	videoNews             map[int64]*videoNews
	kick, faxKick         chan struct{}
	orderMu               sync.Mutex
	unsent                map[int64]bool // agents whose state Asterisk's queues do not know yet, guarded by mu
	mirrorKick, mirrorAll chan struct{}
	cos                   sync.Map // company cache
	version               string

	AMI      *ari.Manager // status, and what ARI cannot do: queues
	health   atomic.Pointer[Health]
	healthMu sync.Mutex
	stray    map[string]bool // guarded by healthMu
}

func New(cfg *config.Config, d *db.DB, h *hub.Hub, box *secure.Box) *Engine {
	return &Engine{ctx: context.Background(), AMI: ari.NewManager(cfg.ARIURL, cfg.ARIUser, cfg.ARIPass), ARI: ari.New(cfg.ARIURL, "switchyard", cfg.ARIUser, cfg.ARIPass), DB: d, Hub: h, Cfg: cfg, Box: box, TTS: tts.New(cfg.SoundsDir, cfg.TTSCommand),
		Emit: func(int64, string, any) {}, legs: map[string]*Leg{}, waits: map[string]chan ari.Event{}, calls: map[int64]*Call{}, agents: map[int64]*Agent{}, queues: map[int64]*Queue{}, rings: map[ringKey]chan struct{}{},
		parked: map[int64]map[int]*Call{}, dirty: map[int64]bool{}, rooms: map[int64]*room{}, videoNews: map[int64]*videoNews{}, tries: map[string][]time.Time{}, kick: make(chan struct{}, 1), faxKick: make(chan struct{}, 1), unsent: map[int64]bool{}, mirrorKick: make(chan struct{}, 1), mirrorAll: make(chan struct{}, 1)}
}

func (e *Engine) Start(ctx context.Context) error {
	e.ctx = ctx
	// Calls that were open when the last process stopped.
	if _, err := e.DB.Sys.Exec(ctx, "UPDATE calls SET ended_at=now(), status='ended', result=CASE WHEN result='' THEN 'interrupted' ELSE result END WHERE ended_at IS NULL"); err != nil {
		return err
	}
	for _, q := range []string{
		"UPDATE agent_state_log SET ended_at=now() WHERE ended_at IS NULL",
		"UPDATE campaign_contacts SET status='pending' WHERE status='dialing'",
		"UPDATE orders SET status='pending' WHERE status='calling'",
		"UPDATE callbacks SET status='pending' WHERE status='dialing'"} {
		if _, err := e.DB.Sys.Exec(ctx, q); err != nil {
			return err
		}
	}
	e.settleOld()
	e.cutFaxes()
	e.cutVideo()
	first := true
	go safe.Loop(ctx, func() {
		e.ARI.Listen(ctx, func() {
			if first {
				first = false
				e.cleanAsterisk()
			} else {
				e.reconcile()
			}
			e.online.Store(true)
			e.clearStates()
			select {
			case e.mirrorAll <- struct{}{}:
			default:
			}
			slog.Info("Asterisk connected")
		}, func(error) { e.online.Store(false) }, e.onEvent)
	})
	go safe.Loop(ctx, e.dispatchLoop)
	go safe.Loop(ctx, e.mirrorLoop)
	go safe.Loop(ctx, e.queueDayLoop)
	go safe.Loop(ctx, e.dialerLoop)
	go safe.Loop(ctx, e.orderLoop)
	go safe.Loop(ctx, e.roboLoop)
	go safe.Loop(ctx, e.faxLoop)
	go safe.Loop(ctx, e.callbackLoop)
	go safe.Loop(ctx, e.pushLoop)
	go safe.Loop(ctx, e.billingLoop)
	go safe.Loop(ctx, e.phoneLoop)
	go safe.Loop(ctx, e.qualityLoop)
	go safe.Loop(ctx, e.healthLoop)
	go safe.Loop(ctx, e.deskLoop)
	go safe.Loop(ctx, e.lampLoop)
	return nil
}

var ours = regexp.MustCompile(`^(PJSIP/[ct][0-9]+([xd][0-9]+)?-|Snoop/|UnicastRTP/|Local/_attended@|Local/[qa][0-9]+l?@sy-)`)

// cleanAsterisk ends channels and bridges left behind by a previous process.
func (e *Engine) cleanAsterisk() {
	var chans []ari.Channel
	if e.ARI.Do(e.ctx, "GET", "/channels", nil, nil, &chans) == nil {
		for _, c := range chans {
			if e.leg(c.ID) == nil && ours.MatchString(c.Name) {
				e.ARI.Delete(e.ctx, "/channels/"+c.ID, nil)
			}
		}
	}
	var bridges []struct{ ID, Name string }
	if e.ARI.Do(e.ctx, "GET", "/bridges", nil, nil, &bridges) == nil {
		for _, b := range bridges {
			if strings.HasPrefix(b.Name, "sy-") {
				e.ARI.Delete(e.ctx, "/bridges/"+b.ID, nil)
			}
		}
	}
	var info struct {
		System struct{ Version string }
	}
	e.ARI.Do(e.ctx, "GET", "/asterisk/info", nil, nil, &info)
	e.version = info.System.Version
}

// reconcile ends legs whose hangup we missed while the event link was down.
func (e *Engine) reconcile() {
	var chans []ari.Channel
	if e.ARI.Do(e.ctx, "GET", "/channels", nil, nil, &chans) != nil {
		return
	}
	live := map[string]bool{}
	for _, c := range chans {
		live[c.ID] = true
	}
	e.mu.Lock()
	gone := []*Leg{}
	for id, l := range e.legs {
		if !live[id] && time.Since(l.made) > 5*time.Second {
			gone = append(gone, l)
		}
	}
	e.mu.Unlock()
	for _, l := range gone {
		e.dropLeg(l, 0)
	}
}

func (e *Engine) Online() bool { return e.online.Load() }

func (e *Engine) Health(ctx context.Context) map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	return map[string]any{"online": e.Online(), "version": e.version, "calls": len(e.calls), "channels": len(e.legs)}
}

func (e *Engine) ReloadModule(ctx context.Context, name string) error {
	return e.ARI.Do(ctx, "PUT", "/asterisk/modules/"+name, nil, nil, nil)
}

func (e *Engine) leg(id string) *Leg { e.mu.Lock(); defer e.mu.Unlock(); return e.legs[id] }

func (e *Engine) expect(id string) chan ari.Event {
	ch := make(chan ari.Event, 4)
	e.mu.Lock()
	e.waits[id] = ch
	e.mu.Unlock()
	return ch
}
func (e *Engine) unexpect(id string) { e.mu.Lock(); delete(e.waits, id); e.mu.Unlock() }

func (e *Engine) onEvent(ev ari.Event) {
	switch ev.Type {
	case "StasisStart":
		e.onStart(ev)
	case "ChannelDestroyed":
		if l := e.leg(ev.Channel.ID); l != nil {
			e.dropLeg(l, ev.Cause)
		}
	case "ChannelStateChange":
		if l := e.leg(ev.Channel.ID); l != nil && ev.Channel.State == "Ringing" {
			l.ringing.Store(true)
		}
	case "ChannelDtmfReceived":
		if l := e.leg(ev.Channel.ID); l != nil {
			select {
			case l.digits <- ev.Digit:
			default:
			}
		}
	case "ChannelVarset":
		if ev.Channel != nil && faxWord(ev.Variable) {
			if l := e.leg(ev.Channel.ID); l != nil {
				l.said.Store(ev.Variable, ev.Value)
			}
		}
	case "ChannelTalkingStarted", "ChannelTalkingFinished":
		if ev.Channel != nil {
			go e.guard(func() { e.talks(ev.Channel.ID, ev.Type == "ChannelTalkingStarted") })
		}
	case "PlaybackFinished":
		e.wake(ev.Playback.ID, ev)
	case "RecordingFinished", "RecordingFailed":
		e.wake("rec:"+ev.Recording.Name, ev)
	case "BridgeBlindTransfer": // the phone hangs up in a moment, while its other side is on the way
		if ev.Channel != nil {
			if l := e.leg(ev.Channel.ID); l != nil && ev.Result == "Success" {
				l.referred.Store(true)
				go e.guard(func() { e.transferred(l, ev.Exten) })
			}
		}
	case "BridgeAttendedTransfer":
		if ev.First != nil && ev.Second != nil && ev.Result == "Success" {
			if a, b := e.leg(ev.First.ID), e.leg(ev.Second.ID); a != nil && b != nil {
				a.referred.Store(true)
				b.referred.Store(true)
				go e.guard(func() { e.joined(a, b) })
			}
		}
	case "ContactStatusChange", "EndpointStateChange":
		if ev.Endpoint != nil && strings.HasPrefix(ev.Endpoint.Resource, "c") {
			go func() { defer safe.Catch(); e.refreshPhone(ev.Endpoint.Resource) }()
			if co, n, ok := strings.Cut(ev.Endpoint.Resource[1:], "d"); ok && n != "" && e.OnDesk != nil { // the list shows who is connected
				go func() { defer safe.Catch(); e.OnDesk(atoi(co)) }()
			}
		}
	}
}

func (e *Engine) wake(id string, ev ari.Event) {
	e.mu.Lock()
	ch := e.waits[id]
	e.mu.Unlock()
	if ch != nil {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (e *Engine) onStart(ev ari.Event) {
	kind, arg := "", ""
	if len(ev.Args) > 0 {
		kind = ev.Args[0]
	}
	if len(ev.Args) > 1 {
		arg = ev.Args[1]
	}
	if kind == "" && strings.HasPrefix(ev.Channel.Name, "UnicastRTP/") { // a channel for sound comes without a word
		kind = "leg"
	}
	if strings.HasPrefix(ev.Channel.Name, "Local/_attended@") { // Asterisk's own link between two calls that a phone joined. We put the people together ourselves, see joined
		time.AfterFunc(time.Second, func() { defer safe.Catch(); e.ARI.Delete(e.ctx, "/channels/"+ev.Channel.ID, nil) })
		return
	}
	switch kind {
	case "leg", "snoop":
		if l := e.leg(ev.Channel.ID); l != nil {
			l.markUp()
		} else {
			go func() { defer safe.Catch(); e.ARI.Delete(e.ctx, "/channels/"+ev.Channel.ID, nil) }()
		}
	case "amd":
		if l := e.leg(ev.Channel.ID); l != nil {
			select {
			case l.amd <- arg:
			default:
			}
		}
	case "left": // the queue let the caller go
		e.wake("left:"+ev.Channel.ID, ev)
		go func() { defer safe.Catch(); e.ARI.Delete(e.ctx, "/channels/"+ev.Channel.ID, nil) }()
	case "agent": // the queue chose somebody
		call := int64(0)
		if len(ev.Args) > 2 {
			call = atoi(ev.Args[2])
		}
		go e.guard(func() { e.chosen(ev.Channel.ID, atoi(strings.TrimPrefix(arg, "a")), call) })
	case "fax": // a fax machine on a line for calls
		go e.guard(func() { e.faxHeard(ev.Channel) })
	case "transfer":
		if e.leg(ev.Channel.ID) == nil { // Asterisk's own link to a conversation of several. We move the caller ourselves, see transferred
			go func() { defer safe.Catch(); e.ARI.Delete(e.ctx, "/channels/"+ev.Channel.ID, nil) }()
		}
	case "trunk", "extension", "web", "video":
		if e.leg(ev.Channel.ID) != nil { // a channel comes in once
			return
		}
		l := e.newLeg(ev.Channel.ID, endpointOf(ev.Channel.Name))
		if kind == "trunk" {
			go e.guard(func() { e.fromTrunk(l, ev.Channel, arg) }, l)
		} else if kind == "video" {
			go e.guard(func() { e.fromVideo(l, ev.Channel) }, l)
		} else if kind == "web" {
			go e.guard(func() { e.fromWeb(l, ev.Channel) }, l)
		} else {
			go e.guard(func() { e.fromExtension(l, ev.Channel, arg) }, l)
		}
	}
}

// guard keeps one broken call from taking the whole engine down.
func (e *Engine) guard(fn func(), legs ...*Leg) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("call handler panicked", "err", p, "stack", stack())
			for _, l := range legs {
				e.hangup(l)
			}
		}
	}()
	fn()
}

// endpointOf takes "t5" out of "PJSIP/t5-0000001a".
func endpointOf(name string) string {
	s := strings.TrimPrefix(name, "PJSIP/")
	if i := strings.LastIndexByte(s, '-'); i > 0 {
		s = s[:i]
	}
	return s
}

// Company settings, cached for a few seconds.
type Company struct {
	ID          int64
	Name        string
	Timezone    string
	Country     string
	MaxChannels int
	Status      string
	Modules     map[string]bool
	Settings    struct {
		Lang       string `json:"lang"`
		RecordNote string `json:"record_note"`
	}
	at time.Time
}

func (e *Engine) company(id int64) (*Company, error) {
	if v, ok := e.cos.Load(id); ok && time.Since(v.(*Company).at) < 10*time.Second {
		return v.(*Company), nil
	}
	c := &Company{ID: id, at: time.Now(), Modules: map[string]bool{}}
	var mods []string
	var raw json.RawMessage
	if err := e.DB.Sys.QueryRow(e.ctx, "SELECT name,timezone,country_code,max_channels,status,modules,settings FROM companies WHERE id=$1", id).Scan(&c.Name, &c.Timezone, &c.Country, &c.MaxChannels, &c.Status, &mods, &raw); err != nil {
		return nil, err
	}
	for _, m := range mods {
		c.Modules[m] = true
	}
	json.Unmarshal(raw, &c.Settings)
	if c.Settings.Lang == "" {
		c.Settings.Lang = "en"
	}
	e.cos.Store(id, c)
	return c, nil
}

func (c *Company) Zone() *time.Location {
	if l, err := time.LoadLocation(c.Timezone); err == nil {
		return l
	}
	return time.UTC
}

// Changed drops cached settings after an edit in the panel.
func (e *Engine) Changed(resource string, company int64) {
	switch resource {
	case "companies":
		e.cos.Clear()
	case "hold_music", "audio_files":
		e.syncMusic(company)
		e.reloadQueues(company)
	case "queues", "queue_members", "users", "extensions":
		e.reloadQueues(company)
		e.reloadAgents(company)
		e.Kick()
	case "trunks", "shared_trunks":
		if e.Online() {
			go func() {
				defer safe.Catch()
				e.ReloadModule(e.ctx, "res_pjsip_outbound_registration.so")
				e.ReloadModule(e.ctx, "res_pjsip.so") // it watches only the carriers it knew when it was loaded
				time.Sleep(time.Second)
				e.RunHealth(e.ctx) // asks each carrier
			}()
		}
	}
	e.touch(company)
}

// syncMusic writes the hold music of a company where Asterisk reads its playlists.
func (e *Engine) syncMusic(company int64) {
	if _, err := e.DB.Sys.Exec(e.ctx, "SELECT hold_music_sync(id,$2) FROM hold_music WHERE company_id=$1", company, e.Cfg.SoundsDir); err != nil {
		slog.Warn("hold music", "company", company, "err", err)
	}
}

// holdMusic is what people hear who wait or are on hold outside a queue.
func (e *Engine) holdMusic(company int64) string {
	s := "default"
	e.DB.Sys.QueryRow(e.ctx, "SELECT hold_class($1,NULL)", company).Scan(&s)
	return s
}

func (e *Engine) Kick() {
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

func (e *Engine) touch(company int64) { e.mu.Lock(); e.dirty[company] = true; e.mu.Unlock() }

func (e *Engine) liveCalls(company int64) (n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.calls {
		if c.Company == company {
			n++
		}
	}
	return
}

// EndCalls ends every call of a company that is about to be deleted.
func (e *Engine) EndCalls(company int64) {
	e.mu.Lock()
	list := []*Call{}
	for _, c := range e.calls {
		if c.Company == company {
			list = append(list, c)
		}
	}
	e.mu.Unlock()
	for _, c := range list {
		e.finish(c, "system")
	}
	faxes := []*Leg{}
	e.mu.Lock()
	for _, l := range e.legs {
		if l.bill != nil && l.bill.company == company && l.bill.fax != 0 {
			faxes = append(faxes, l)
		}
	}
	e.mu.Unlock()
	for _, l := range faxes {
		e.hangup(l)
	}
}

func atoi(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }

var ErrOffline = errors.New("the phone system is not connected right now")
