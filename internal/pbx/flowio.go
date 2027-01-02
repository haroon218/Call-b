package pbx

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/hours"
)

// callIO lets a call flow act on a real call.
type callIO struct {
	e    *Engine
	c    *Call
	flow int64 // the flow that runs now
	gone bool  // the caller has left
}

// audio returns the playable name of an uploaded recording.
func (e *Engine) audio(company, id int64) string {
	var p string
	if e.DB.Sys.QueryRow(e.ctx, "SELECT path FROM audio_files WHERE id=$1 AND company_id=$2 AND path<>''", id, company).Scan(&p) != nil {
		return ""
	}
	return "sound:" + filepath.Join(e.Cfg.SoundsDir, p)
}

func (e *Engine) speech(c *Call, lang, text string) (string, error) {
	if lang == "" {
		lang = c.co.Settings.Lang
	}
	p, err := e.TTS.Say(e.ctx, c.Company, lang, text)
	return "sound:" + p, err
}

// say speaks one system sentence and ignores problems: the call goes on without it.
func (e *Engine) say(c *Call, lang, text string) {
	if !c.cust.Alive() || e.answer(c, c.cust) != nil {
		return
	}
	if lang == "" {
		lang = "en"
	}
	if m, err := e.speech(c, lang, text); err == nil {
		e.play(c.cust.ctx, c.cust, []string{m}, "")
	}
}

func (x *callIO) media(p flow.Prompt) ([]string, error) {
	out := []string{}
	if p.Audio != 0 {
		if m := x.e.audio(x.c.Company, p.Audio); m != "" {
			out = append(out, m)
		}
	}
	if strings.TrimSpace(p.Text) != "" {
		m, err := x.e.speech(x.c, p.Lang, p.Text)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func (x *callIO) Play(ctx context.Context, p flow.Prompt, keys string) (string, error) {
	m, err := x.media(p)
	if err != nil {
		x.c.log(x.e, "error", map[string]any{"message": err.Error()})
		return "", nil // a missing voice must not end the call
	}
	if len(m) == 0 {
		return "", nil
	}
	return x.e.play(ctx, x.c.cust, m, keys)
}

func (x *callIO) Digits(ctx context.Context, max int, timeout time.Duration) (string, error) {
	out := ""
	for len(out) < max {
		select {
		case d := <-x.c.cust.digits:
			if d == "#" {
				if out == "" && max == 1 {
					return "#", nil
				}
				return out, nil
			}
			out += d
		case <-time.After(timeout):
			return out, nil
		case <-ctx.Done():
			return "", errHangup
		}
	}
	return out, nil
}

func (x *callIO) Open(ctx context.Context, id int64) (bool, error) {
	h := x.e.hoursOf(ctx, x.c.Company, id)
	return h == nil || h.Open(time.Now()), nil // deleted hours must not lock callers out
}

// IsOpen checks opening hours. weekly maps "1" (Monday) to "7" to lists of [from, to].
func IsOpen(now time.Time, tz string, weekly map[string][][2]string, holidays []string) bool {
	return hours.New(tz, weekly, holidays).Open(now)
}

func (x *callIO) Queue(ctx context.Context, id int64, priority int) (string, error) {
	port, err := x.e.toQueue(x.c, id, priority)
	if err == nil {
		x.c.setStatus(x.e, "ivr")
	}
	return port, err
}

func (x *callIO) Extension(ctx context.Context, id int64) (string, error) {
	ext := x.e.destExt(x.c.Company, Dest{Type: "extension", ID: id})
	if ext == nil {
		return "no_answer", nil
	}
	return x.e.toExtension(x.c, ext)
}

func (x *callIO) Group(ctx context.Context, id int64) (string, error) {
	port, err := x.e.toGroup(x.c, id, false)
	if port == "no_answer" {
		err = nil // also when the group was removed
	}
	return port, err
}

func (x *callIO) Fax(ctx context.Context, line int64) error { return x.e.toFax(x.c, line) }

func (x *callIO) AI(ctx context.Context, id int64) (string, error) {
	port, err := x.e.toAI(x.c, id)
	if err == nil {
		x.c.setStatus(x.e, "ivr")
	}
	return port, err
}

func (x *callIO) Person(ctx context.Context, id int64) error { return x.e.toPerson(x.c, id) }

func (x *callIO) Dial(ctx context.Context, number, callerID string) (string, error) {
	return x.e.toNumber(x.c, number, callerID)
}

func (x *callIO) Voicemail(ctx context.Context, ext int64, p flow.Prompt) error {
	var e *Ext
	if ext != 0 {
		e = x.e.destExt(x.c.Company, Dest{Type: "extension", ID: ext})
	}
	return x.e.voicemail(x.c, e, p)
}

// The own greeting of a person, as long as it counts.
const greetingSQL = "CASE WHEN greeting_until IS NULL OR greeting_until>now() THEN greeting_text ELSE '' END,greeting_lang,CASE WHEN greeting_until IS NULL OR greeting_until>now() THEN coalesce(greeting_audio_id,0) ELSE 0 END"

func (e *Engine) voicemail(c *Call, x *Ext, p flow.Prompt) error {
	if err := e.answer(c, c.cust); err != nil {
		return err
	}
	c.setStatus(e, "voicemail")
	secs, own := 180, flow.Prompt{}
	if x != nil {
		e.DB.Sys.QueryRow(e.ctx, "SELECT message_seconds,"+greetingSQL+" FROM extensions WHERE id=$1", x.ID).Scan(&secs, &own.Text, &own.Lang, &own.Audio)
	}
	if p.Empty() {
		p = own
	}
	if secs == 0 { // only a greeting, no messages
		if !p.Empty() {
			(&callIO{e: e, c: c}).Play(c.cust.ctx, p, "#")
		}
		return nil
	}
	if p.Empty() {
		e.say(c, "", "Please leave a message after the tone. Press hash when you are done.")
	} else if _, err := (&callIO{e: e, c: c}).Play(c.cust.ctx, p, "#"); err != nil {
		return err
	}
	now := time.Now().UTC()
	name := fmt.Sprintf("c%d/%s/vm-%d", c.Company, now.Format("2006/01/02"), c.ID)
	ch := e.expect("rec:" + name)
	defer e.unexpect("rec:" + name)
	if err := e.ARI.Post(e.ctx, "/channels/"+c.cust.ID+"/record", Q{"name": name, "format": "wav", "maxDurationSeconds": fmt.Sprint(secs), "maxSilenceSeconds": "6", "beep": "true", "terminateOn": "#", "ifExists": "overwrite"}); err != nil {
		return errHangup
	}
	select {
	case ev := <-ch:
		if ev.Type == "RecordingFinished" && ev.Recording.Duration > 1 {
			var ext int64
			if x != nil {
				ext = x.ID
			}
			c.mu.Lock()
			q := c.queue
			if c.result == "" || c.connected.IsZero() {
				c.result = "voicemail"
			}
			c.mu.Unlock()
			e.DB.Sys.Exec(e.ctx, "INSERT INTO recordings(company_id,call_id,kind,path,seconds,extension_id,queue_id,text_state,text_next) SELECT $1,$2,'voicemail',$3,$4,nullif($5::bigint,0),nullif($6::bigint,0),CASE WHEN w THEN 'waiting' ELSE '' END,CASE WHEN w THEN now() END FROM (SELECT EXISTS (SELECT 1 FROM voicemail_setup WHERE company_id=$1 AND enabled) AS w) x", c.Company, c.ID, name+".wav", ev.Recording.Duration, ext, q)
			c.log(e, "voicemail", map[string]any{"seconds": ev.Recording.Duration})
			if x != nil && x.User != 0 {
				e.Hub.ToUser(x.User, "notice", map[string]any{"text": "New voicemail from " + c.Outside() + ".", "path": "/voicemail", "about": "calls"})
			}
		}
	case <-time.After(time.Duration(secs+60) * time.Second):
	}
	return nil
}

func (x *callIO) HTTP(ctx context.Context, method, url string, headers []flow.Header, body string) (int, []byte, error) {
	if x.e.HTTP == nil {
		return 0, nil, errors.New("web requests are not set up")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return x.e.HTTP(ctx, method, url, headers, body)
}

func (x *callIO) Contact(ctx context.Context, create bool, vars map[string]string) (bool, error) {
	x.c.mu.Lock()
	id := x.c.contact
	x.c.mu.Unlock()
	known := id != 0
	if !known && create && x.c.Caller() != "anonymous" && len(x.c.Outside()) >= 5 {
		phone := x.c.Outside()
		name := vars["name"]
		if name == "" {
			name = phone
		}
		if x.e.DB.Sys.QueryRow(ctx, "INSERT INTO contacts(company_id,name,phone,phone_norm,source) VALUES($1,$2,$3,$4,'call') RETURNING id", x.c.Company, name, phone, Norm(phone, x.c.co.Country)).Scan(&id) == nil {
			if x.gone { // the values of the call are already being stored
				x.c.mu.Lock()
				x.c.contact, x.c.name = id, name
				x.c.mu.Unlock()
				x.e.DB.Sys.Exec(ctx, "UPDATE calls SET contact_id=$2 WHERE id=$1", x.c.ID, id)
			} else {
				x.e.matchContact(x.c)
			}
			x.e.Emit(x.c.Company, "contact.created", map[string]any{"id": id, "name": name, "phone": phone, "source": "call"})
		}
	}
	if id != 0 {
		var email, org, city, status string
		var tags []string
		if x.e.DB.Sys.QueryRow(ctx, "SELECT email,organization,city,status,tags FROM contacts WHERE id=$1", id).Scan(&email, &org, &city, &status, &tags) == nil {
			vars["email"], vars["organization"], vars["city"], vars["stage"], vars["tags"] = email, org, city, status, strings.Join(tags, ",")
		}
		if x.e.Office != nil {
			maps.Copy(vars, x.e.Office.ContactVars(ctx, x.c.Company, id))
		}
	}
	return known, nil
}

func (x *callIO) Tag(ctx context.Context, tag string) error {
	x.c.mu.Lock()
	id := x.c.contact
	x.c.mu.Unlock()
	if tag != "" && id != 0 {
		x.e.DB.Sys.Exec(ctx, "UPDATE contacts SET tags=array_append(tags,$2) WHERE id=$1 AND NOT $2=ANY(tags)", id, tag)
	}
	return nil
}

func (x *callIO) Ticket(ctx context.Context, subject, body string, kind int64) error {
	x.c.mu.Lock()
	id := x.c.contact
	x.c.mu.Unlock()
	if subject == "" {
		subject = "Call from " + x.c.Outside()
	}
	x.e.DB.Sys.Exec(ctx, "INSERT INTO tickets(company_id,subject,body,contact_id,call_id,source,kind_id) VALUES($1,$2,$3,nullif($4,0),$5,'flow',(SELECT id FROM ticket_kinds WHERE id=$6 AND company_id=$1))", x.c.Company, subject, body, id, x.c.ID, kind)
	return nil
}

func (x *callIO) WhatsApp(ctx context.Context, template int64, vars []string) error {
	if x.e.SendTemplate == nil {
		return errors.New("WhatsApp is not set up")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return x.e.SendTemplate(ctx, x.c.Company, template, x.c.Caller(), vars)
}

func (x *callIO) Order(ctx context.Context, status string) error {
	if x.c.Order == 0 {
		return nil
	}
	return x.orderStep(ctx, status)
}

func (x *callIO) LoadFlow(ctx context.Context, id int64) (*flow.Graph, error) {
	g, err := x.e.loadFlow(x.c.Company, id)
	if err == nil {
		x.flow = id
	}
	return g, err
}

func (x *callIO) Wait(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return errHangup
	}
}

func (x *callIO) Hangup(ctx context.Context) error {
	if x.gone {
		return nil
	}
	x.c.by("system")
	x.e.hangup(x.c.cust)
	return errHangup
}

func (x *callIO) Trace(id, typ, port, note string) {
	d := map[string]any{"node": id, "type": typ, "port": port, "note": note, "flow": x.flow}
	if x.gone {
		d["after"] = true
	}
	x.c.log(x.e, "step", d)
}
