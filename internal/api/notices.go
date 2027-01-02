package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/haroon218/call-b/internal/webpush"
)

// What people are told: it is shown in the panel, stays on the page Notices, and reaches the devices where they put the app.

type noteKind struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	About string `json:"about"`
	Off   bool   `json:"off"` // off until somebody wants it
	Mod   string `json:"-"`
	Perm  string `json:"-"`
	App   bool   `json:"-"` // only on devices; there is nothing to read afterwards
}

var noteKinds = []noteKind{
	{Key: "calls", Label: "Calls on my number", About: "Your devices ring, also when the app is closed. Missed calls and voicemail too.", Mod: "calls|telephony"},
	{Key: "chats", Label: "Messages of my customers", About: "Conversations that are yours", Mod: chatMod, Perm: "inbox.view"},
	{Key: "open_chats", Label: "Messages nobody answers yet", About: "Conversations without a person", Mod: chatMod, Perm: "inbox.reply", Off: true},
	{Key: "talk", Label: "Team chat", About: "Direct messages, and where you are named", Perm: "talk.use"},
	{Key: "tickets", Label: "Tickets", About: "Given to you, answered or late", Mod: "crm", Perm: "tickets.view"},
	{Key: "tasks", Label: "Tasks and meetings", About: "What is due, and new bookings", Mod: "crm", Perm: "contacts.view"},
	{Key: "customers", Label: "Customers and leads", About: "New leads, and customers given to you", Mod: "crm|outreach", Perm: "contacts.view"},
	{Key: "mails", Label: "Emails in my mailbox", About: "When a contact writes to you or answers", Mod: "crm", Perm: "contacts.view"},
	{Key: "faxes", Label: "Faxes", About: "What arrives, and how your own faxes went", Mod: faxMod, Perm: "fax.view"},
	{Key: "video", Label: "Video meetings", About: "When a guest waits for you, and when the minutes are ready", Mod: videoMod, Perm: "video.view"},
	{Key: "sales", Label: "Quotes, invoices and payments", About: "Opened, signed, paid or refused", Mod: "crm", Perm: "deals.view|bills.view|payments.view"},
	{Key: "orders", Label: "Orders and parcels", About: "Decisions that wait, and what went wrong", Mod: parcelMod, Perm: "orders.view|parcels.view|returns.view"},
	{Key: "alerts", Label: "Alerts", About: "The rules of your company", Mod: "calls|dialer|" + chatMod, Perm: "floor.view|meta.edit"},
	{Key: "work", Label: "Shifts, leave and hours", About: "Changes of your plan and what you decide"},
	{Key: "other", Label: "Everything else", About: "Approvals, campaigns, files and the platform"},
}

// kindsOf are the kinds a person can get, by their modules, permissions and phone.
func (s *Server) kindsOf(ctx context.Context, id *Ident) (l []noteKind, phone bool) {
	s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM extensions WHERE user_id=$1 AND enabled)", id.User).Scan(&phone)
	for _, k := range noteKinds {
		if id.Company == 0 && k.Key == "other" || id.Company != 0 && (k.Mod == "" || id.anyMod(k.Mod)) && (k.Perm == "" || id.anyPerm(k.Perm)) && (k.Key != "calls" || phone) {
			l = append(l, k)
		}
	}
	return
}

func (id *Ident) anyMod(l string) bool {
	return slices.ContainsFunc(strings.Split(l, "|"), id.moduleOn)
}
func (id *Ident) anyPerm(l string) bool {
	return slices.ContainsFunc(strings.Split(l, "|"), id.Can)
}

// appWish is what a person wants on their devices.
type appWish struct {
	Tell  map[string]bool `json:"tell"`  // by kind; what is not there is as usual
	Stay  bool            `json:"stay"`  // calls of the queues come while the app is closed
	Plain bool            `json:"plain"` // no names and texts on the lock screen
	Quiet bool            `json:"quiet"`
	From  string          `json:"from"`
	To    string          `json:"to"`
}

func (w *appWish) wants(kind string) bool {
	if v, ok := w.Tell[kind]; ok {
		return v
	}
	i := slices.IndexFunc(noteKinds, func(k noteKind) bool { return k.Key == kind })
	return i >= 0 && !noteKinds[i].Off
}

// rests says whether these are the hours without notices. Calls come anyway: for them there is do not disturb.
func (w *appWish) rests(now time.Time) bool {
	if !w.Quiet || w.From == w.To {
		return false
	}
	t := now.Format("15:04")
	if w.From < w.To {
		return t >= w.From && t < w.To
	}
	return t >= w.From || t < w.To
}

type note struct {
	Company, User int64
	Kind, Text    string
	Path, Tag     string
	Bad           bool
}

var notePaths = []struct{ kind, starts string }{
	{"tickets", "/tickets"}, {"tasks", "/tasks /calendar"}, {"talk", "/team-chat"}, {"alerts", "/alerts"}, {"work", "/my-schedule /my-hours /shifts /leave /time- /my-commission /commissions"},
	{"mails", "/emails"}, {"faxes", "/faxes"}, {"video", "/video-"}, {"sales", "/quotes /documents /deals /customer-invoices /repeating-invoices /payments"}, {"orders", "/orders /parcels /delivery-problems /returns /shops"}, {"calls", "/calls /voicemail"}, {"chats", "/inbox"}, {"customers", "/contacts /companies"},
}

// noteOf reads what the panel is told: where it leads, and what kind it is.
func noteOf(m M) (n note) {
	n.Text, _ = m["text"].(string)
	n.Path, _ = m["path"].(string)
	if n.Path == "" {
		n.Path, _ = m["link"].(string)
	}
	n.Bad = m["kind"] == "error"
	row := func(k string) int64 { return rowOf(m[k]) }
	switch {
	case n.Path != "":
	case row("call_id") != 0:
		n.Path = "/calls/" + itoa(row("call_id"))
	case row("conversation_id") != 0:
		n.Path = "/inbox?open=" + itoa(row("conversation_id"))
	case row("ticket_id") != 0:
		n.Path = "/tickets/" + itoa(row("ticket_id"))
	case row("contact_id") != 0:
		n.Path = "/contacts/" + itoa(row("contact_id"))
	}
	n.Kind, _ = m["about"].(string)
	for _, x := range notePaths {
		if n.Kind == "" && slices.ContainsFunc(strings.Fields(x.starts), func(p string) bool { return strings.HasPrefix(n.Path, p) }) {
			n.Kind = x.kind
		}
	}
	if n.Kind == "" {
		n.Kind = "other"
	}
	switch {
	case row("talk") != 0:
		n.Tag = "talk:" + itoa(row("talk"))
	case row("conversation_id") != 0 && !n.Bad:
		n.Tag = "chat:" + itoa(row("conversation_id"))
	}
	return
}

// OnNotice keeps what the hub shows. It never makes the sender wait.
func (s *Server) OnNotice(company, user int64, perm string, data any) {
	m, ok := data.(M)
	if !ok {
		if x, is := data.(map[string]any); is {
			m = x
		} else {
			return
		}
	}
	n := noteOf(m)
	if n.Text == "" {
		return
	}
	go func() {
		defer safe.Catch()
		ctx, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		if user != 0 {
			n.User = user
			s.keep(ctx, n)
			return
		}
		var l []int64
		if perm == "" {
			l = s.everybody(ctx, company)
		} else {
			l = s.withPerm(ctx, company, perm)
		}
		for _, u := range l {
			id, err := s.loadIdent(ctx, u)
			if err != nil || id.Client != 0 || perm != "" && !id.Can(perm) {
				continue
			}
			if ok, _ := s.maySee(id, "notice", m, true); ok {
				n.User = u
				s.keep(ctx, n)
			}
		}
	}()
}

func (s *Server) everybody(ctx context.Context, company int64) (l []int64) {
	if rows, err := s.DB.Sys.Query(ctx, "SELECT id FROM users WHERE company_id=$1 AND status='active' AND client_id IS NULL", company); err == nil {
		l, _ = pgx.CollectRows(rows, pgx.RowTo[int64])
	}
	return
}

// keep writes a notice down for one person and brings it to their devices.
func (s *Server) keep(ctx context.Context, n note) {
	n.Text = cutRunes(strings.TrimSpace(clean(n.Text)), 400)
	// A second message of the same conversation makes the line newer, not the list longer.
	var times int
	err := s.DB.Sys.QueryRow(ctx, `INSERT INTO notices(company_id,user_id,kind,text,path,bad,tag) SELECT company_id,id,$2,$3,$4,$5,$6 FROM users WHERE id=$1 AND status='active'
		ON CONFLICT(user_id,tag) WHERE tag<>'' AND seen_at IS NULL DO UPDATE SET text=excluded.text,kind=excluded.kind,path=excluded.path,at=now(),times=notices.times+1 RETURNING times,coalesce(company_id,0)`, n.User, n.Kind, n.Text, n.Path, n.Bad, n.Tag).Scan(&times, &n.Company)
	if err != nil {
		if !db.NotFound(err) {
			slog.Error("notice", "err", err)
		}
		return
	}
	s.Hub.ToUser(n.User, "notices", M{})
	s.toDevices(ctx, n, times)
}

// wrote tells the person of a conversation that the customer wrote. Nobody has it: those who want to know.
func (s *Server) wrote(company, conv int64, text string) {
	go func() {
		defer safe.Catch()
		ctx, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		var who *int64
		var name, ai string
		if s.DB.Sys.QueryRow(ctx, "SELECT assignee_id,coalesce(nullif(peer_name,''),peer_id),ai_state FROM conversations WHERE id=$1 AND status<>'closed'", conv).Scan(&who, &name, &ai) != nil || ai == "on" { // the AI answers it
			return
		}
		n := note{Company: company, Kind: "chats", Text: name + ": " + cutRunes(text, 160), Path: "/inbox?open=" + itoa(conv), Tag: "chat:" + itoa(conv)}
		if who != nil {
			n.User = *who
			s.keep(ctx, n)
			return
		}
		n.Kind = "open_chats"
		for _, u := range s.withPerm(ctx, company, "inbox.reply") {
			id, err := s.loadIdent(ctx, u)
			if err != nil || !id.Can("inbox.reply") || !s.wish(ctx, u).wants("open_chats") {
				continue
			}
			if ok, _ := s.maySee(id, "inbox", M{"id": conv}, true); ok {
				n.User = u
				s.keep(ctx, n)
			}
		}
	}()
}

func (s *Server) wish(ctx context.Context, user int64) *appWish {
	w := &appWish{}
	var b []byte
	if s.DB.Sys.QueryRow(ctx, "SELECT coalesce(prefs->'app','{}') FROM users WHERE id=$1", user).Scan(&b) == nil {
		json.Unmarshal(b, w)
	}
	return w
}

// ── devices ──

// appKeys are the keys with which the platform signs. Browsers know a sender by them, so they stay.
func (s *Server) appKeys(ctx context.Context) (*pushSetup, error) {
	u := &pushSetup{}
	read := func() error {
		return s.DB.Sys.QueryRow(ctx, "SELECT public_key,private_enc FROM app_keys").Scan(&u.Public, &u.enc)
	}
	err := read()
	if db.NotFound(err) {
		pub, priv, e := webpush.NewKeys()
		if e != nil {
			return nil, e
		}
		if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO app_keys(public_key,private_enc) VALUES($1,$2) ON CONFLICT DO NOTHING", pub, s.Box.Seal(priv)); err == nil {
			err = read()
		}
	}
	if err == nil {
		u.enc, err = s.Box.Open(u.enc)
	}
	return u, err
}

// Only where the person is still signed in: after signing out nothing may appear on a device.
const deviceOn = `NOT d.removed AND d.fails<5 AND EXISTS (SELECT 1 FROM sessions x WHERE x.user_id=d.user_id AND x.family=d.family AND x.revoked_at IS NULL AND x.expires_at>now())
	AND EXISTS (SELECT 1 FROM users u LEFT JOIN companies c ON c.id=u.company_id WHERE u.id=d.user_id AND u.status='active' AND coalesce(c.status,'active')<>'suspended')`

type appDevice struct {
	ID                 int64
	Endpoint, Key, Sec string
}

func (s *Server) devices(ctx context.Context, user, one int64) []appDevice {
	rows, err := s.DB.Sys.Query(ctx, "SELECT d.id,d.endpoint,d.p256dh,d.auth FROM app_devices d WHERE d.user_id=$1 AND ($2=0 OR d.id=$2) AND "+deviceOn+" ORDER BY d.id DESC LIMIT 20", user, one)
	if err != nil {
		return nil
	}
	l, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[appDevice])
	return l
}

// Reach says how calls can come to somebody whose app is closed.
func (s *Server) Reach(user int64) (calls, stay bool) {
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	var b []byte
	if s.DB.Sys.QueryRow(ctx, "SELECT coalesce(prefs->'app','{}') FROM users w WHERE id=$1 AND EXISTS (SELECT 1 FROM app_devices d WHERE d.user_id=w.id AND "+deviceOn+")", user).Scan(&b) != nil {
		return
	}
	w := appWish{}
	json.Unmarshal(b, &w)
	calls = w.wants("calls")
	return calls, calls && w.Stay
}

func (s *Server) toDevices(ctx context.Context, n note, times int) {
	if s.Hub.Awake(n.User) {
		return
	}
	w := s.wish(ctx, n.User)
	if !w.wants(n.Kind) {
		return
	}
	if w.Quiet && w.rests(time.Now().In(hours.Zone(s.zoneOf(ctx, n.Company)))) {
		return
	}
	l := s.devices(ctx, n.User, 0)
	if len(l) == 0 {
		return
	}
	title, text := "", n.Text
	for _, k := range noteKinds {
		if k.Key == n.Kind {
			title = k.Label
		}
	}
	switch who, rest, ok := strings.Cut(n.Text, ": "); {
	case w.Plain:
		text = "Open the app to read it."
	case strings.HasPrefix(n.Tag, "call:"):
		title = "Missed call"
	case ok && (n.Kind == "chats" || n.Kind == "open_chats"):
		title, text = who, rest
	}
	if times > 1 && n.Tag != "" {
		title += fmt.Sprintf(" (%d)", times)
	}
	var unread int
	s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM notices WHERE user_id=$1 AND seen_at IS NULL", n.User).Scan(&unread)
	s.beam(ctx, n.User, l, M{"title": title, "body": text, "path": n.Path, "tag": first(n.Tag, "n:"+strconv.FormatInt(time.Now().UnixMilli(), 36)), "badge": unread}, "high", 12*time.Hour)
}

// beam brings one message to devices, each on its own.
func (s *Server) beam(ctx context.Context, user int64, l []appDevice, x M, urgency string, left time.Duration) (sent int) {
	u, err := s.appKeys(ctx)
	if err != nil {
		slog.Error("keys of the app", "err", err)
		return
	}
	raw, _ := json.Marshal(x)
	tag, _ := x["tag"].(string)
	res := make(chan bool, len(l))
	for _, d := range l {
		go func() {
			ok := false
			defer func() { res <- ok }()
			defer safe.Catch()
			ok = s.toDevice(ctx, user, d, u, raw, tag, urgency, left)
		}()
	}
	for range l {
		if <-res {
			sent++
		}
	}
	return
}

func (s *Server) toDevice(ctx context.Context, user int64, d appDevice, u *pushSetup, raw []byte, tag, urgency string, left time.Duration) bool {
	service, ok := s.pushService(d.Endpoint)
	why := ""
	for i := 0; ok; i++ {
		code, wait, err := s.pushOut(ctx, u, service, d.Endpoint, d.Key, d.Sec, tag, urgency, left, raw)
		switch {
		case err != nil:
			why, ok = asText(err), false
		case code >= 200 && code < 300:
			s.DB.Sys.Exec(ctx, "UPDATE app_devices SET last_at=now(),fails=0,error='' WHERE id=$1", d.ID)
			return true
		case code == 404 || code == 410: // removed, or the browser took the permission back
			s.DB.Sys.Exec(ctx, "DELETE FROM app_devices WHERE id=$1", d.ID)
			s.reachChanged(user)
			return false
		case i < 3 && (code == 0 || code == 429 || code >= 500):
			select {
			case <-ctx.Done():
				return false
			case <-time.After(time.Duration(max(wait, 1<<i)) * time.Second):
			}
		default:
			why, ok = fmt.Sprintf("The service of the browser refused it (%d).", code), false
		}
	}
	s.DB.Sys.Exec(context.WithoutCancel(ctx), "UPDATE app_devices SET fails=fails+1,error=$2 WHERE id=$1", d.ID, first(why, "The service of the browser did not answer."))
	return false
}

func (s *Server) reachChanged(user int64) {
	if s.PBX != nil {
		s.PBX.DeviceChanged(user)
	}
}

// ── calls ──

func (s *Server) refuseKey(user, call, until int64) string {
	return fmt.Sprintf("%d-%d-%d-%s", user, call, until, secure.HMACHex(string(s.Box.Derive("app-refuse")), []byte(fmt.Sprintf("%d-%d-%d", user, call, until)))[:32])
}

// Ring shows a call on the devices, with a button to take it and one to refuse it. Afterwards the same notice says how it ended.
func (s *Server) Ring(r pbx.Rings) {
	go func() {
		defer safe.Catch()
		ctx, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		from := first(r.Name, r.From, "an unknown number")
		if r.Keep {
			s.keep(ctx, note{Company: r.Company, User: r.User, Kind: "calls", Text: "You missed a call from " + from + ".", Path: "/calls/" + itoa(r.Call), Tag: "call:" + itoa(r.Call)})
			return
		}
		w := s.wish(ctx, r.User)
		l := s.devices(ctx, r.User, 0)
		if !w.wants("calls") {
			return
		}
		if len(l) == 0 {
			return
		}
		if w.Plain {
			from = "Somebody"
		}
		x := M{"tag": "call:" + itoa(r.Call), "path": "/calls/" + itoa(r.Call)}
		left := time.Duration(max(r.Secs, 10)) * time.Second
		switch r.End {
		case "":
			x["title"], x["body"], x["ring"], x["secs"] = from, first(map[bool]string{true: "Calls " + r.Where}[r.Where != ""], "Calls you"), r.Call, r.Secs
			x["no"] = s.refuseKey(r.User, r.Call, time.Now().Unix()+int64(r.Secs)+5)
		case "missed":
			x["title"], x["body"], left = "Missed call", from, 12*time.Hour
		case "taken":
			x["title"], x["body"], x["over"], left = from, first(r.By, "You")+" took the call.", true, time.Minute
		case "refused":
			x["title"], x["body"], x["over"], left = from, "You did not take this call.", true, time.Minute
		}
		s.beam(ctx, r.User, l, x, "high", left)
	}()
}

// ── pages ──

var clock24 = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

func (s *Server) noticeRoutes() {
	h := s.handle
	mine := func(id *Ident) error {
		if id.Client != 0 || id.Dialer {
			return forbidden()
		}
		return nil
	}
	h("GET /api/notices", "self", func(r *http.Request, id *Ident) (any, error) {
		if err := mine(id); err != nil {
			return nil, err
		}
		q := r.URL.Query()
		rows, err := db.List(r.Context(), s.DB.Sys, "SELECT id,kind,text,path,bad,times,at,seen_at FROM notices WHERE user_id=$1 AND ($2='' OR kind=$2) AND ($3='' OR seen_at IS NULL) AND ($4::bigint=0 OR (at,id)<(SELECT at,id FROM notices WHERE id=$4 AND user_id=$1)) ORDER BY at DESC,id DESC LIMIT 51",
			id.User, q.Get("kind"), q.Get("new"), atoi(q.Get("before")))
		if err != nil {
			return nil, err
		}
		var l []json.RawMessage
		json.Unmarshal(rows, &l)
		more := len(l) > 50
		if more {
			l = l[:50]
		}
		kinds, _ := s.kindsOf(r.Context(), id)
		var n int
		err = s.DB.Sys.QueryRow(r.Context(), "SELECT count(*) FROM notices WHERE user_id=$1 AND seen_at IS NULL", id.User).Scan(&n)
		return M{"rows": l, "more": more, "unread": n, "kinds": kinds}, err
	})
	h("GET /api/notices/count", "self", func(r *http.Request, id *Ident) (any, error) {
		var n int
		err := s.DB.Sys.QueryRow(r.Context(), "SELECT count(*) FROM notices WHERE user_id=$1 AND seen_at IS NULL", id.User).Scan(&n)
		return M{"unread": n}, err
	})
	// What somebody opened they have read: by line, by the page it leads to, or all.
	h("POST /api/notices/seen", "self", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			ID   int64
			Path string
			All  bool
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.ID == 0 && in.Path == "" && !in.All {
			return nil, bad("Say which notice was read.")
		}
		tag, err := s.DB.Sys.Exec(r.Context(), "UPDATE notices SET seen_at=now() WHERE user_id=$1 AND seen_at IS NULL AND ($4 OR id=$2 OR $3<>'' AND path=$3)", id.User, in.ID, in.Path, in.All)
		if err == nil && tag.RowsAffected() > 0 {
			s.Hub.ToUser(id.User, "notices", M{})
		}
		return M{"n": tag.RowsAffected()}, err
	})
	h("GET /api/app", "self", func(r *http.Request, id *Ident) (any, error) {
		if err := mine(id); err != nil {
			return nil, err
		}
		u, err := s.appKeys(r.Context())
		if err != nil {
			return nil, err
		}
		l, err := db.List(r.Context(), s.DB.Sys, "SELECT d.id,d.browser,d.device,d.installed,d.created_at,d.last_at,d.error,d.family::text=$2 AS here,md5(d.endpoint) AS mark FROM app_devices d WHERE d.user_id=$1 AND "+deviceOn+" ORDER BY d.id DESC", id.User, id.family)
		if err != nil {
			return nil, err
		}
		w := s.wish(r.Context(), id.User)
		kinds := []M{}
		able, phone := s.kindsOf(r.Context(), id)
		for _, k := range able {
			kinds = append(kinds, M{"key": k.Key, "label": k.Label, "about": k.About, "on": w.wants(k.Key)})
		}
		return M{"key": u.Public, "devices": l, "kinds": kinds, "stay": w.Stay, "plain": w.Plain, "quiet": w.Quiet, "from": first(w.From, "20:00"), "to": first(w.To, "08:00"), "queues": phone && id.Can("agent.use"), "phone": phone}, nil
	})
	h("PUT /api/app", "self", func(r *http.Request, id *Ident) (any, error) {
		if err := mine(id); err != nil {
			return nil, err
		}
		w := s.wish(r.Context(), id.User)
		if err := body(r, w); err != nil {
			return nil, err
		}
		for k := range w.Tell {
			if !slices.ContainsFunc(noteKinds, func(x noteKind) bool { return x.Key == k }) {
				return nil, badField("tell", "This kind of notice does not exist: "+k)
			}
		}
		if w.Quiet {
			if !clock24.MatchString(w.From) {
				return nil, badField("from", "Write the time as 20:00.")
			}
			if !clock24.MatchString(w.To) {
				return nil, badField("to", "Write the time as 08:00.")
			}
			if w.From == w.To {
				return nil, badField("to", "The quiet time needs an end that differs from its start.")
			}
		}
		b, _ := json.Marshal(M{"app": w})
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE users SET prefs=prefs||$2 WHERE id=$1", id.User, b)
		s.reachChanged(id.User)
		return M{"ok": true}, err
	})
	h("POST /api/app/devices", "self", s.deviceAdd)
	h("DELETE /api/app/devices/{id}", "self", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		tag, err := s.DB.Sys.Exec(r.Context(), "UPDATE app_devices SET removed=true WHERE id=$1 AND user_id=$2 AND NOT removed", n, id.User)
		if err == nil && tag.RowsAffected() == 0 {
			err = notFound()
		}
		s.reachChanged(id.User)
		return nil, err
	})
	h("POST /api/app/devices/{id}/test", "self", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if !s.limits.ok("app:"+itoa(id.User), 10, time.Minute) {
			return nil, &Err{429, "slow_down", "Too many tries. Wait a minute.", ""}
		}
		l := s.devices(r.Context(), id.User, n)
		if len(l) == 0 {
			return nil, notFound()
		}
		if s.beam(r.Context(), id.User, l, M{"title": "It works", "body": "Notices of " + s.brand(r.Context(), id.Company).Name + " come to this device.", "path": "/app-and-devices", "tag": "test"}, "high", time.Minute) == 0 {
			return nil, &Err{502, "not_sent", "The device could not be reached. Remove it, and turn the notices on there again.", ""}
		}
		return M{"ok": true}, nil
	})
	s.public("POST /api/app/refuse", func(w http.ResponseWriter, r *http.Request) error { // from the lock screen: the key is only good for this call
		var in struct{ Key string }
		if err := body(r, &in); err != nil {
			return err
		}
		p := strings.Split(in.Key, "-")
		if len(p) != 4 || in.Key != s.refuseKey(atoi(p[0]), atoi(p[1]), atoi(p[2])) || atoi(p[2]) < time.Now().Unix() {
			return forbidden()
		}
		ok := s.PBX != nil && s.PBX.Refuse(atoi(p[0]), atoi(p[1]))
		writeJSON(w, 200, M{"ok": ok})
		return nil
	})
	s.public("POST /api/app/moved", func(w http.ResponseWriter, r *http.Request) error { // the browser renewed its address; who knows the old one is that browser
		var in struct {
			Old string
			pushKeys
		}
		if err := body(r, &in); err != nil {
			return err
		}
		if !s.limits.ok("push:"+s.ip(r), 20, time.Minute) {
			return &Err{429, "slow_down", "Too many tries. Wait a minute.", ""}
		}
		if _, ok := s.pushService(in.Endpoint); !ok || webpush.Check(in.Keys.P256dh, in.Keys.Auth) != nil || in.Old == "" {
			return bad("This could not be read.")
		}
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE app_devices SET endpoint=$2,p256dh=$3,auth=$4,fails=0,error='' WHERE endpoint=$1 AND NOT EXISTS (SELECT 1 FROM app_devices x WHERE x.endpoint=$2)", in.Old, in.Endpoint, in.Keys.P256dh, in.Keys.Auth)
		writeJSON(w, 200, M{"ok": err == nil})
		return err
	})
	s.public("GET /app.webmanifest", s.manifest)
}

type pushKeys struct {
	Endpoint string
	Keys     struct{ P256dh, Auth string }
}

func (s *Server) deviceAdd(r *http.Request, id *Ident) (any, error) {
	if id.Client != 0 || id.Dialer || id.family == "" {
		return nil, forbidden()
	}
	var in struct {
		pushKeys
		Installed bool
		Again     bool // the browser was on before; nobody pressed a button
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if _, ok := s.pushService(in.Endpoint); !ok || webpush.Check(in.Keys.P256dh, in.Keys.Auth) != nil {
		return nil, bad("This browser gave no valid address for notices.")
	}
	device, browser := deviceOf(r.UserAgent(), 0)
	if in.Again {
		var off bool
		if s.DB.Sys.QueryRow(r.Context(), "SELECT removed FROM app_devices WHERE endpoint=$1 AND user_id=$2", in.Endpoint, id.User).Scan(&off); off {
			return M{"id": 0}, nil
		}
	}
	// One browser belongs to who signed in there last.
	var n int64
	err := s.DB.Sys.QueryRow(r.Context(), `INSERT INTO app_devices(company_id,user_id,family,endpoint,p256dh,auth,browser,device,installed) SELECT company_id,id,$2::text::uuid,$3,$4,$5,$6,$7,$8 FROM users WHERE id=$1
		ON CONFLICT(endpoint) DO UPDATE SET company_id=excluded.company_id,user_id=excluded.user_id,family=excluded.family,p256dh=excluded.p256dh,auth=excluded.auth,browser=excluded.browser,device=excluded.device,installed=excluded.installed,removed=false,fails=0,error='' RETURNING id`,
		id.User, id.family, in.Endpoint, in.Keys.P256dh, in.Keys.Auth, browser, device, in.Installed).Scan(&n)
	if err != nil {
		return nil, err
	}
	s.reachChanged(id.User)
	return M{"id": n}, nil
}

// manifest tells a phone or computer how the app is called and looks. At the address of a company it wears its brand.
func (s *Server) manifest(w http.ResponseWriter, r *http.Request) error {
	b := s.lookAtHost(r.Context(), hostOf(r))
	icons := []M{{"src": "/icons/app-192.png", "sizes": "192x192", "type": "image/png"}, {"src": "/icons/app-512.png", "sizes": "512x512", "type": "image/png"}, {"src": "/icons/app-mask.png", "sizes": "512x512", "type": "image/png", "purpose": "maskable"}}
	if b.Icon != "" {
		icons = []M{{"src": b.Icon, "sizes": "any", "purpose": "any"}}
	}
	short := func(name, path string) M { return M{"name": name, "url": path} }
	h := w.Header()
	h.Set("Content-Type", "application/manifest+json")
	h.Set("Cache-Control", "no-cache")
	return json.NewEncoder(w).Encode(M{
		"id": "/", "name": b.Name, "short_name": cutRunes(b.Name, 12), "description": first(b.Words, "Calls, customers and messages in one place"), "start_url": "/?app=1", "scope": "/", "display": "standalone",
		"background_color": "#f4f6fa", "theme_color": "#111a2e", "icons": icons, "launch_handler": M{"client_mode": "focus-existing"}, "categories": []string{"business"},
		"shortcuts":         []M{short("Notices", "/notices"), short("Inbox", "/inbox"), short("Contacts", "/contacts"), short("Tasks", "/tasks")},
		"protocol_handlers": []M{{"protocol": "tel", "url": "/home?dial=%s"}},
	})
}

// noticeTick tells people of a task at the time it is due, once.
func (s *Server) noticeTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT t.id,t.company_id,t.assignee_id,t.title||coalesce(', '||nullif(k.name,''),'') FROM tasks t JOIN users u ON u.id=t.assignee_id AND u.status='active' LEFT JOIN contacts k ON k.id=t.contact_id
		WHERE t.done_at IS NULL AND t.due_at BETWEEN now()-interval '10 minutes' AND now() AND NOT EXISTS (SELECT 1 FROM notices n WHERE n.user_id=t.assignee_id AND n.tag='task:'||t.id AND n.at>=t.due_at) LIMIT 500`)
	if err == nil {
		type due struct {
			ID, Company, User int64
			Title             string
		}
		l, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
		for _, t := range l {
			s.keep(ctx, note{Company: t.Company, User: t.User, Kind: "tasks", Text: "Due now: " + t.Title, Path: "/tasks?open=" + itoa(t.ID), Tag: "task:" + itoa(t.ID)})
			s.Hub.ToUser(t.User, "toast", M{"text": "Due now: " + t.Title, "path": "/tasks?open=" + url.QueryEscape(itoa(t.ID))})
		}
	}
	if s.PBX != nil { // somebody's last device may have been signed out
		s.PBX.CheckStays()
	}
	if time.Now().Minute() == 7 {
		s.DB.Sys.Exec(ctx, "DELETE FROM notices WHERE at<now()-interval '60 days'")
		s.DB.Sys.Exec(ctx, "DELETE FROM app_devices d WHERE NOT EXISTS (SELECT 1 FROM sessions x WHERE x.user_id=d.user_id AND x.family=d.family AND x.revoked_at IS NULL AND x.expires_at>now())")
	}
}
