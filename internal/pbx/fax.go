package pbx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/ari"
	"github.com/haroon218/call-b/internal/fax"
)

// Faxes. Asterisk speaks with the other machine in its dialplan (SendFAX and ReceiveFAX). We make the call, hand over the pages,
// and read from the variables of the channel how it went.

const longestFax = 90 * time.Minute
const longestSilence = 75 * time.Second

// faxFolder is where pages lie that go out (our program writes, Asterisk reads) or come in (the other way round).
func (e *Engine) faxFolder(in bool) (string, error) {
	d := filepath.Join(e.Cfg.SoundsDir, "fax")
	if in {
		d = filepath.Join(e.Cfg.RecordingsDir, "fax")
	}
	err := os.MkdirAll(d, 0o770)
	return d, err
}

type faxLine struct {
	id, company int64
	on, ecm     bool
	head, ours  string
}

func (e *Engine) faxLine(company, id int64) *faxLine {
	l := &faxLine{}
	if e.DB.Sys.QueryRow(e.ctx, `SELECT l.id,l.company_id,l.enabled,l.ecm,coalesce(nullif(l.head,''),c.name),coalesce(n.number,'') FROM fax_lines l JOIN companies c ON c.id=l.company_id LEFT JOIN numbers n ON n.id=l.number_id
		WHERE l.id=$1 AND l.company_id=$2`, id, company).Scan(&l.id, &l.company, &l.on, &l.ecm, &l.head, &l.ours) != nil {
		return nil
	}
	return l
}

// vars tell the dialplan what to do. What machines print at the top of a page is plain text without the signs of a dialplan.
func (l *faxLine) vars(file, ours string) map[string]string {
	head := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || r > 126 || strings.ContainsRune(`"$[]{}()\,;&|`, r) {
			return -1
		}
		return r
	}, l.head))
	id := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r == '+' {
			return r
		}
		return -1
	}, ours)
	return map[string]string{"SY_FAX_FILE": file, "SY_FAX_HEAD": head[:min(50, len(head))], "SY_FAX_ID": id[:min(20, len(id))], "SY_FAX_ECM": map[bool]string{true: "yes", false: "no"}[l.ecm]}
}

// fax is what the channel told about the fax.
func (l *Leg) fax(name string) string { v, _ := l.said.Load(name); s, _ := v.(string); return s }

// faxing hands the channel to the dialplan and waits until the call is over.
func (e *Engine) faxing(l *Leg, what string, vars map[string]string) error {
	for k, v := range vars {
		if err := e.ARI.Post(e.ctx, "/channels/"+l.ID+"/variable", Q{"variable": k, "value": v}); err != nil {
			return err
		}
	}
	start := func() error {
		return e.ARI.Post(e.ctx, "/channels/"+l.ID+"/continue", Q{"context": "sy-fax", "extension": what, "priority": "1"})
	}
	l.said.Store("go", start)
	if err := start(); err != nil { // Asterisk may have heard the tone in this moment, and brings the line back itself
		select {
		case <-l.Done():
			return nil
		case <-time.After(time.Second):
		}
		if l.fax("FAXSTATUS") == "" && start() != nil && l.fax("heard") == "" {
			return err
		}
	}
	t := time.NewTimer(longestFax)
	defer t.Stop()
	select {
	case <-l.Done():
	case <-t.C:
		e.hangup(l)
	}
	return nil
}

// faxAnswered tells whether the machine on the other side agreed on a page. When Asterisk does not tell, we go on.
func (e *Engine) faxAnswered(file string) bool {
	if e.AMI == nil {
		return true
	}
	list, err := e.AMI.Ask(e.ctx, "FAXSessions", nil)
	if err != nil { // after an update Asterisk may still have the old rights of our sign-in
		e.AMI.Ask(e.ctx, "Reload", map[string]string{"Module": "manager"})
		time.Sleep(time.Second)
		if list, err = e.AMI.Ask(e.ctx, "FAXSessions", nil); err != nil {
			slog.Warn("fax sessions", "err", err)
			return true
		}
	}
	for _, x := range list {
		if strings.Contains(x["Files"], file) {
			s, err := e.AMI.Ask(e.ctx, "FAXSession", map[string]string{"SessionNumber": x["SessionNumber"]})
			if err != nil {
				return true
			}
			for _, y := range s {
				if r := y["ImageResolution"]; r != "" {
					return r != "0x0" || atoi(y["PagesTransmitted"]) > 0
				}
			}
		}
	}
	return true
}

// faxProblem puts what Asterisk says into words.
func faxProblem(l *Leg, in bool) string {
	s := strings.ToLower(l.fax("FAXERROR") + " " + l.fax("FAXSTATUSSTRING"))
	has := func(w ...string) bool {
		for _, x := range w {
			if strings.Contains(s, x) {
				return true
			}
		}
		return false
	}
	// Nothing was ever heard from a machine: no name, no page.
	silent := l.fax("silent") != "" || l.fax("REMOTESTATIONID") == "" && atoi(l.fax("FAXPAGES")) == 0 && has("hangup", "dropped", "disconnected")
	switch {
	case silent, has("t1_expired", "timer t1", "t1 expired", "no_fax", "no fax", "nofax", "init_error") || l.fax("FAXSTATUS") == "":
		if in {
			return "No fax machine was on the line. Somebody may have called with a normal phone."
		}
		return "No fax machine answered. A person or a voicemail may have picked up."
	case has("incompatible", "cannot_train", "failed to train", "train"):
		return "The two machines did not agree on a speed. The line may be too bad."
	case has("hangup", "call dropped", "calldropped", "dropped", "disconnected"):
		return "The call ended before all pages were through."
	case has("timeout", "timer", "timed out"):
		return "The other machine stopped answering."
	case has("file", "tiff", "memory"):
		return "The pages could not be read."
	}
	return "The other machine reported a problem."
}

func (e *Engine) faxRunning(company int64) (n int) {
	e.DB.Sys.QueryRow(e.ctx, "SELECT count(*) FROM faxes WHERE company_id=$1 AND status IN ('sending','receiving') AND call_id IS NULL", company).Scan(&n)
	return
}

// KickFax looks for faxes to send right now.
func (e *Engine) KickFax() {
	select {
	case e.faxKick <- struct{}{}:
	default:
	}
}

func (e *Engine) faxLoop() {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-t.C:
		case <-e.faxKick:
		}
		if !e.Online() {
			continue
		}
		for e.nextFax() {
		}
	}
}

type outFax struct {
	id, company, line      int64
	number, ours, picture  string
	pages, done, tries, of int
	pause                  int
}

func (e *Engine) nextFax() bool {
	f := &outFax{}
	err := e.DB.Sys.QueryRow(e.ctx, `UPDATE faxes f SET status='sending',tries=f.tries+1,started_at=now(),problem='' FROM fax_lines l WHERE l.id=f.line_id AND f.id=(
		SELECT x.id FROM faxes x JOIN fax_lines y ON y.id=x.line_id JOIN companies c ON c.id=x.company_id WHERE x.status='waiting' AND x.next_at<=now() AND y.enabled AND c.status<>'suspended'
		AND (SELECT count(*) FROM faxes z WHERE z.line_id=x.line_id AND z.status='sending')<y.at_once ORDER BY x.next_at,x.id LIMIT 1 FOR UPDATE OF x SKIP LOCKED)
		RETURNING f.id,f.company_id,f.line_id,f.number,f.ours,coalesce((SELECT token FROM media_files m WHERE m.id=f.picture_id),''),f.pages,f.pages_done,f.tries,f.max_tries,l.pause_minutes`).
		Scan(&f.id, &f.company, &f.line, &f.number, &f.ours, &f.picture, &f.pages, &f.done, &f.tries, &f.of, &f.pause)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) && e.ctx.Err() == nil {
			slog.Error("next fax", "err", err)
		}
		return false
	}
	go e.guard(func() {
		defer e.KickFax()
		defer func() { // whatever happens, it does not stay "being sent"
			if p := recover(); p != nil {
				slog.Error("fax", "id", f.id, "err", p, "stack", stack())
				e.faxOver(f, nil, "Something went wrong here. Please tell your provider.", true, false)
			}
		}()
		e.sendFax(f)
	})
	return true
}

// lines that are all in use are no try
var errFaxWait = errors.New("All lines are busy.")

func (e *Engine) sendFax(f *outFax) {
	e.faxChanged(f.company, f.id)
	line := e.faxLine(f.company, f.line)
	dir, err := e.faxFolder(false)
	if line == nil || err != nil || f.picture == "" {
		e.faxOver(f, nil, "The pages of this fax are gone.", true, false)
		return
	}
	b, err := os.ReadFile(filepath.Join(e.Cfg.MediaDir, f.picture))
	if err != nil {
		e.faxOver(f, nil, "The pages of this fax are gone.", true, false)
		return
	}
	file := filepath.Join(dir, fmt.Sprintf("out-%d.tif", f.id))
	if err = os.WriteFile(file, fax.Rest(b, f.done), 0o660); err != nil {
		e.faxOver(f, nil, "The disk of the server is full.", false, false)
		return
	}
	defer os.Remove(file)
	l, final, err := e.dialFax(f)
	if errors.Is(err, errFaxWait) {
		e.DB.Sys.Exec(e.ctx, "UPDATE faxes SET status='waiting',tries=greatest(0,tries-1),next_at=now()+interval '30 seconds' WHERE id=$1 AND status='sending'", f.id)
		e.faxChanged(f.company, f.id)
		return
	}
	if err != nil {
		e.faxOver(f, l, err.Error(), final, false)
		return
	}
	over := make(chan struct{})
	go e.guard(func() { // a person who talks on sounds like a machine that is about to answer
		select {
		case <-over:
		case <-e.ctx.Done():
		case <-time.After(longestSilence):
			if !e.faxAnswered(file) {
				l.said.Store("silent", "yes")
				e.hangup(l)
			}
		}
	})
	err = e.faxing(l, "send", line.vars(file, f.ours))
	close(over)
	if err != nil {
		e.hangup(l)
		e.faxOver(f, l, "The phone system did not start the fax.", false, false)
		return
	}
	if l.fax("FAXSTATUS") == "SUCCESS" {
		e.faxOver(f, l, "", true, true)
		return
	}
	e.faxOver(f, l, faxProblem(l, false), false, false)
}

// dialFax calls the other machine, and tries the next line when one does not work. final means that another try makes no sense.
func (e *Engine) dialFax(f *outFax) (_ *Leg, final bool, _ error) {
	co, err := e.company(f.company)
	if err != nil {
		return nil, true, err
	}
	if e.liveCalls(co.ID)+e.faxRunning(co.ID) > co.MaxChannels {
		return nil, false, errFaxWait
	}
	ls := e.lines(f.company, f.number, f.ours)
	if len(ls) == 0 {
		return nil, true, errors.New("There is no trunk or route for this number.")
	}
	last, final, free := error(errFaxWait), false, false
	var l *Leg
	for _, ln := range ls {
		if e.trunkLoad(ln.trunk) >= ln.max {
			continue
		}
		free = true
		b, err := e.quote(f.company, 0, ln.trunk, "fax", "out", f.number)
		if err != nil {
			last, final = err, true
			continue
		}
		b.fax = f.id
		l = e.originate(origin{endpoint: fmt.Sprintf("PJSIP/%s@t%d", ln.number, ln.trunk), callerID: ln.caller, account: f.company, timeout: 60, trunk: ln.trunk, bill: b})
		e.DB.Sys.Exec(e.ctx, "UPDATE faxes SET trunk_id=$2 WHERE id=$1", f.id, ln.trunk)
		select {
		case <-l.up:
			return l, false, nil
		case <-l.Done():
		}
		cause := int(l.cause.Load())
		reason, retry := causeText(cause)
		last, final = errors.New(reason), cause == 1 || cause == 28
		if !retry || l.ringing.Load() {
			break
		}
	}
	if !free {
		return nil, false, errFaxWait
	}
	return l, final, last
}

// faxOver writes down how a try ended, and plans the next one.
func (e *Engine) faxOver(f *outFax, l *Leg, problem string, final, ok bool) {
	pages, secs, rate, station, way := f.done, 0, int64(0), "", ""
	if l != nil {
		pages += int(atoi(l.fax("FAXPAGES")))
		if t := l.upNano.Load(); t != 0 {
			secs = int(time.Since(time.Unix(0, t)).Seconds())
		}
		rate, station, way = atoi(l.fax("FAXBITRATE")), l.fax("REMOTESTATIONID"), faxWay(l)
	}
	if ok {
		pages = f.pages
	}
	pages = min(pages, f.pages)
	status := "waiting"
	switch {
	case ok:
		status = "done"
	case final || f.tries >= f.of:
		status = "failed"
	}
	if pages >= f.pages && f.pages > 0 && !ok { // every page was confirmed, only the goodbye was lost
		status, ok, problem = "done", true, ""
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(e.ctx), 10*time.Second)
	defer stop()
	if _, err := e.DB.Sys.Exec(ctx, `UPDATE faxes SET status=CASE WHEN status='cancelled' THEN 'cancelled' ELSE $2 END,problem=$3,pages_done=$4,seconds=seconds+$5,rate=CASE WHEN $6::int>0 THEN $6::int ELSE rate END,station=CASE WHEN $7<>'' THEN $7 ELSE station END,way=CASE WHEN $8<>'' THEN $8 ELSE way END,
		next_at=now()+make_interval(mins=>$9),done_at=CASE WHEN $2<>'waiting' THEN now() END WHERE id=$1`, f.id, status, problem, pages, secs, rate, station, way, f.pause); err != nil {
		slog.Error("end of fax", "id", f.id, "err", err)
	}
	e.faxChanged(f.company, f.id)
	if status != "waiting" && e.FaxSent != nil {
		e.FaxSent(f.id)
	}
}

func faxWay(l *Leg) string {
	switch s := strings.ToLower(l.fax("FAXMODE")); {
	case s == "":
		return ""
	case strings.Contains(s, "38"):
		return "t38"
	}
	return "audio"
}

func (e *Engine) faxChanged(company, id int64) {
	e.Hub.ToPerm(company, "fax.view", "fax", map[string]any{"id": id})
}

// StopFax ends a fax that is on its way.
func (e *Engine) StopFax(id int64) {
	e.mu.Lock()
	var l *Leg
	for _, x := range e.legs {
		if x.bill != nil && x.bill.fax == id {
			l = x
		}
	}
	e.mu.Unlock()
	if l != nil {
		e.hangup(l)
	}
}

// takeFax receives a fax on a line that is connected to us. call is set when it began as a normal call.
func (e *Engine) takeFax(l *Leg, line *faxLine, from, ours string, call int64) {
	dir, err := e.faxFolder(true)
	if err != nil {
		slog.Error("folder for faxes", "err", err)
		e.hangup(l)
		return
	}
	var id int64
	if err = e.DB.Sys.QueryRow(e.ctx, "INSERT INTO faxes(company_id,line_id,direction,number,ours,status,started_at,source,call_id,trunk_id,max_tries,tries) VALUES($1,$2,'in',$3,$4,'receiving',now(),'line',nullif($5::bigint,0),nullif($6::bigint,0),1,1) RETURNING id",
		line.company, line.id, map[bool]string{true: "", false: from}[from == "anonymous"], ours, call, l.Trunk).Scan(&id); err != nil {
		slog.Error("fax from outside", "err", err)
		e.hangup(l)
		return
	}
	e.mu.Lock()
	b := l.bill
	e.mu.Unlock()
	if b != nil {
		b.mu.Lock()
		b.fax = id
		if b.id != 0 { // the line was open before, as a normal call
			e.DB.Sys.Exec(e.ctx, "UPDATE call_charges SET fax_id=$2 WHERE id=$1", b.id, id)
		}
		b.mu.Unlock()
	}
	e.faxChanged(line.company, id)
	file := filepath.Join(dir, fmt.Sprintf("in-%d.tif", id))
	began := time.Now()
	if !l.answered.Load() { // the charge starts when we pick up
		if e.ARI.Post(e.ctx, "/channels/"+l.ID+"/answer", nil) == nil {
			l.markUp()
		}
	}
	over := make(chan struct{})
	go e.guard(func() { // the file begins with the first page. Who sends none is a person, and Asterisk would listen for as long as they stay.
		select {
		case <-over:
		case <-e.ctx.Done():
		case <-time.After(longestSilence):
			if x, err := os.Stat(file); err != nil || x.Size() == 0 {
				l.said.Store("silent", "yes")
				e.hangup(l)
			}
		}
	})
	err = e.faxing(l, "take", line.vars(file, ours))
	close(over)
	if err != nil {
		e.hangup(l)
	}
	got := FaxIn{ID: id, File: file, OK: l.fax("FAXSTATUS") == "SUCCESS", Seconds: int(time.Since(began).Seconds()), Station: l.fax("REMOTESTATIONID"), Rate: atoi(l.fax("FAXBITRATE")), Way: faxWay(l)}
	if !got.OK {
		got.Problem = faxProblem(l, true)
	}
	if e.FaxCame != nil {
		e.FaxCame(got)
	}
	os.Remove(file)
	e.faxChanged(line.company, id)
}

// FaxIn is a fax that came to an end, with the file of its pages.
type FaxIn struct {
	ID      int64
	File    string
	OK      bool
	Problem string
	Seconds int
	Station string
	Rate    int64
	Way     string
}

// toFax is the step of a call flow, and the destination of a number, that waits for pages.
func (e *Engine) toFax(c *Call, id int64) error {
	line := e.faxLine(c.Company, id)
	if line == nil || !line.on {
		return errors.New("the fax line does not exist or is switched off")
	}
	c.log(e, "fax", map[string]any{"line": id})
	c.mu.Lock()
	c.result = "fax"
	c.mu.Unlock()
	e.answer(c, c.cust)
	e.takeFax(c.cust, line, c.From, c.To, c.ID)
	return errHangup
}

// faxHeard runs when Asterisk heard a fax machine on a line for calls. The call is over for everybody who had it, and the pages come in.
func (e *Engine) faxHeard(ch *ari.Channel) {
	old := e.leg(ch.ID)
	if old == nil {
		e.ARI.Delete(e.ctx, "/channels/"+ch.ID, nil)
		return
	}
	if v, ok := old.said.Load("go"); ok { // it takes pages already
		old.said.Store("heard", "yes")
		if err := v.(func() error)(); err != nil {
			e.hangup(old)
		}
		return
	}
	e.mu.Lock()
	var c *Call
	for _, x := range e.calls {
		if x.cust == old {
			c = x
		}
	}
	e.mu.Unlock()
	var id int64
	if c != nil {
		e.DB.Sys.QueryRow(e.ctx, "SELECT coalesce(fax_line_id,0) FROM numbers WHERE company_id=$1 AND number=$2", c.Company, strings.TrimPrefix(c.To, "+")).Scan(&id)
	}
	line := (*faxLine)(nil)
	if id != 0 {
		line = e.faxLine(c.Company, id)
	}
	if line == nil || !line.on {
		if c != nil {
			c.log(e, "fax_refused", nil)
		}
		e.hangup(old)
		return
	}
	c.log(e, "fax", map[string]any{"line": id, "heard": true})
	c.mu.Lock()
	c.result = "fax"
	c.mu.Unlock()
	// The line gets a new owner. For the old one it ends here.
	l := &Leg{ID: old.ID, Endpoint: old.Endpoint, Trunk: old.Trunk, digits: make(chan string, 128), amd: make(chan string, 1), up: make(chan struct{}), made: old.made}
	l.ctx, l.cancel = context.WithCancel(e.ctx)
	l.upOnce.Do(func() { close(l.up) })
	l.answered.Store(true)
	l.upNano.Store(old.upNano.Load())
	e.mu.Lock()
	l.bill, old.bill = old.bill, nil
	e.legs[l.ID] = l
	e.mu.Unlock()
	old.cause.Store(16)
	old.cancel()
	e.takeFax(l, line, c.From, c.To, c.ID)
}

// cutFaxes were on their way when the last process stopped.
func (e *Engine) cutFaxes() {
	e.DB.Sys.Exec(e.ctx, "UPDATE faxes SET status='waiting',next_at=now()+interval '1 minute',tries=greatest(0,tries-1) WHERE status='sending'")
	e.DB.Sys.Exec(e.ctx, "UPDATE faxes SET status='failed',problem='The system was restarted while this fax came in. The other side sends it again.',done_at=now() WHERE status='receiving'")
	for _, in := range []bool{true, false} {
		if d, err := e.faxFolder(in); err == nil {
			l, _ := filepath.Glob(filepath.Join(d, "*.tif"))
			for _, x := range l {
				os.Remove(x)
			}
		}
	}
}

// faxWord finds the events with the result of a fax. Asterisk sends them for every variable of every channel.
func faxWord(name string) bool {
	return strings.HasPrefix(name, "FAX") || name == "REMOTESTATIONID"
}
