package pbx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/haroon218/call-b/internal/ari"
	"github.com/jackc/pgx/v5"
)

// Check is one thing that was looked at, what was found, and what to do about it.
type Check struct {
	Key     string `json:"key"`
	Area    string `json:"area"`
	Title   string `json:"title"`
	Level   string `json:"level"` // ok info warn bad
	Text    string `json:"text"`
	Fix     string `json:"fix"`
	Link    string `json:"link"`  // page of the company
	Admin   string `json:"admin"` // page of the platform owner
	Company int64  `json:"company_id"`
	Name    string `json:"company"`
}

type TrunkHealth struct {
	ID       int64      `json:"id"`
	Company  int64      `json:"company_id"`
	Name     string     `json:"name"`
	Owner    string     `json:"company"`
	Host     string     `json:"host"`
	Mode     string     `json:"mode"`
	Enabled  bool       `json:"enabled"`
	State    string     `json:"state"` // online offline registered rejected waiting off
	RTT      float64    `json:"rtt_ms"`
	Used     int        `json:"used"`
	Max      int        `json:"max"`
	Tried    int        `json:"tried"` // outgoing calls in the last hour
	Failed   int        `json:"failed"`
	LastGood *time.Time `json:"last_good"`
	MOS      *float64   `json:"mos"`
	Numbers  int        `json:"numbers"`

	Secure     string     `json:"secure"` // line, srtp_maybe, srtp_only, or nothing
	TLSProblem string     `json:"tls_problem"`
	TLSUntil   *time.Time `json:"tls_until"`
}

type Health struct {
	At      time.Time      `json:"at"`
	Took    int            `json:"took_ms"`
	Level   string         `json:"level"`
	Checks  []Check        `json:"checks"`
	Trunks  []TrunkHealth  `json:"trunks"`
	Figures map[string]any `json:"figures"`
}

// report collects the findings of one run.
type report struct {
	e *Engine
	c []Check
}

func (r *report) add(area, key, level, title, text, fix, admin string) {
	r.c = append(r.c, Check{Key: key, Area: area, Level: level, Title: title, Text: text, Fix: fix, Admin: admin})
}

// co adds a finding that belongs to one company.
func (r *report) co(company int64, name, area, key, level, title, text, fix, link, admin string) {
	r.c = append(r.c, Check{Key: key, Area: area, Level: level, Title: title, Text: text, Fix: fix, Link: link, Admin: admin, Company: company, Name: name})
}

// healthLoop looks at everything once a minute and remembers when problems start and end.
func (e *Engine) healthLoop() {
	t := time.NewTimer(8 * time.Second)
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-t.C:
		}
		e.guard(func() { e.RunHealth(e.ctx) })
		t.Reset(time.Minute)
	}
}

// LastHealth is the newest result, or nil before the first run.
func (e *Engine) LastHealth() *Health { return e.health.Load() }

// ForCompany leaves only what concerns one company.
func (h *Health) ForCompany(id int64) *Health {
	out := &Health{At: h.At, Took: h.Took, Level: "ok", Checks: []Check{}, Trunks: []TrunkHealth{}, Figures: map[string]any{}}
	for _, c := range h.Checks {
		if c.Company == id || c.Key == "ari" {
			c.Admin = ""
			out.Checks = append(out.Checks, c)
		}
	}
	for _, t := range h.Trunks {
		if t.Company == id {
			out.Trunks = append(out.Trunks, t)
		}
	}
	out.Level = worst(out.Checks)
	return out
}

func worst(cs []Check) string {
	l := "ok"
	for _, c := range cs {
		if c.Level == "bad" {
			return "bad"
		}
		if c.Level == "warn" {
			l = "warn"
		}
	}
	return l
}

func (e *Engine) RunHealth(ctx context.Context) *Health {
	e.healthMu.Lock()
	defer e.healthMu.Unlock()
	if h := e.health.Load(); h != nil && time.Since(h.At) < 2*time.Second {
		return h // someone else has just asked
	}
	start := time.Now()
	r := &report{e: e}
	h := &Health{Figures: map[string]any{}, Trunks: []TrunkHealth{}}
	up := r.server(ctx, h)
	r.database(ctx, h)
	r.storage(ctx, h)
	r.network()
	r.trunks(ctx, h, up)
	r.phones(ctx, h)
	r.numbers(ctx)
	r.whatsapp(ctx)
	r.queues(ctx)
	r.native(ctx)
	r.calls(ctx, h)
	r.money(ctx)
	r.connections(ctx)
	h.At, h.Took, h.Checks = time.Now(), int(time.Since(start).Milliseconds()), r.c
	order := map[string]int{"bad": 0, "warn": 1, "info": 2, "ok": 3}
	sort.SliceStable(h.Checks, func(i, j int) bool { return order[h.Checks[i].Level] < order[h.Checks[j].Level] })
	h.Level = worst(h.Checks)
	e.health.Store(h)
	e.remember(ctx, h)
	return h
}

// remember opens and closes entries in the history.
func (e *Engine) remember(ctx context.Context, h *Health) {
	keys := []string{}
	for _, c := range h.Checks {
		if c.Level != "bad" && c.Level != "warn" || slices.Contains(keys, c.Key) {
			continue
		}
		keys = append(keys, c.Key)
		if _, err := e.DB.Sys.Exec(ctx, `INSERT INTO health_events(company_id,key,area,level,title,detail) VALUES(nullif($1::bigint,0),$2,$3,$4,$5,$6)
			ON CONFLICT (key) WHERE ended_at IS NULL DO UPDATE SET level=excluded.level, title=excluded.title, detail=excluded.detail`, c.Company, c.Key, c.Area, c.Level, c.Title, c.Text); err != nil {
			slog.Error("health history", "err", err)
		}
	}
	e.DB.Sys.Exec(ctx, "UPDATE health_events SET ended_at=now() WHERE ended_at IS NULL AND NOT key=ANY($1)", keys)
	e.DB.Sys.Exec(ctx, "DELETE FROM health_events WHERE ended_at<now()-interval '90 days'")
	e.DB.Sys.Exec(ctx, "DELETE FROM call_quality WHERE at<now()-interval '180 days'")
}

const needModules = "res_ari.so res_ari_channels.so res_ari_bridges.so res_ari_playbacks.so res_ari_recordings.so res_ari_events.so res_stasis.so res_stasis_playback.so res_stasis_recording.so res_stasis_snoop.so app_stasis.so " +
	"chan_pjsip.so res_pjsip.so res_pjsip_session.so res_pjsip_sdp_rtp.so res_pjsip_registrar.so res_pjsip_outbound_registration.so res_pjsip_endpoint_identifier_ip.so res_pjsip_transport_websocket.so res_http_websocket.so " +
	"res_rtp_asterisk.so res_srtp.so res_odbc.so res_config_odbc.so cel_odbc.so cdr_adaptive_odbc.so app_amd.so res_musiconhold.so format_wav.so codec_ulaw.so codec_alaw.so codec_g722.so bridge_softmix.so bridge_simple.so func_channel.so func_callerid.so " +
	"res_pjsip_notify.so res_pjsip_refer.so res_pjsip_exten_state.so res_pjsip_dialog_info_body_generator.so res_stasis_device_state.so res_ari_device_states.so func_devstate.so pbx_config.so"

func (r *report) server(ctx context.Context, h *Health) bool {
	e, area, page := r.e, "Phone server", "/platform/asterisk"
	t := time.Now()
	var info struct {
		System struct{ Version string }
		Status struct {
			Startup string `json:"startup_time"`
			Reload  string `json:"last_reload_time"`
		}
	}
	c2, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := e.ARI.Do(c2, "GET", "/asterisk/info", nil, nil, &info)
	took := time.Since(t)
	if err != nil {
		var ae *ari.Error
		fix := "Start Asterisk again. If it runs, look at its log and check that ARI_URL points to it."
		if errors.As(err, &ae) && ae.Status == 401 {
			fix = "Asterisk refuses the password. Run the migration again, so ari.conf in the database has the same password as ARI_PASSWORD, and restart Asterisk."
		}
		r.add(area, "ari", "bad", "Asterisk does not answer", "No calls can be made or received. "+short(err.Error()), fix, page)
		return false
	}
	if !e.Online() {
		r.add(area, "ari", "bad", "Events from Asterisk are missing", "Asterisk answers, but the live connection for events is down. New calls are not handled.", "It connects again by itself within seconds. If not, check that only one Switchyard server uses this Asterisk, and restart the server.", page)
	} else {
		r.add(area, "ari", "ok", "Asterisk is connected", "Version "+info.System.Version+", answers in "+ms(took), "", page)
	}
	h.Figures["version"], h.Figures["ari_ms"] = info.System.Version, took.Milliseconds()
	if took > 800*time.Millisecond {
		r.add(area, "ari_slow", "warn", "Asterisk answers slowly", "One request took "+ms(took)+".", "The machine may be overloaded. Look at its processor use and at the number of calls.", page)
	}
	if up, err := time.Parse("2006-01-02T15:04:05.000-0700", info.Status.Startup); err == nil {
		h.Figures["started"] = up
		if time.Since(up) < time.Hour {
			r.add(area, "restart", "warn", "Asterisk was restarted "+ago(up), "Calls at that moment were cut off. If nobody did this on purpose, it may have crashed.", "Look for a core file and the last lines of the Asterisk log before "+up.UTC().Format("15:04")+" UTC.", page)
		} else {
			r.add(area, "restart", "ok", "Running without a restart", "Since "+up.UTC().Format("2 Jan 2006 15:04")+" UTC", "", page)
		}
	}
	var mods []struct{ Name, Status string }
	if e.ARI.Do(ctx, "GET", "/asterisk/modules", nil, nil, &mods) == nil {
		run := map[string]bool{}
		for _, m := range mods {
			run[m.Name] = m.Status == "Running"
		}
		gone := []string{}
		for _, m := range strings.Fields(needModules) {
			if !run[m] {
				gone = append(gone, strings.TrimSuffix(m, ".so"))
			}
		}
		if len(gone) > 0 {
			r.add(area, "modules", "bad", fmt.Sprintf("%d Asterisk modules are not running", len(gone)), strings.Join(gone, ", "), "Install the missing Asterisk packages, or remove a noload line for them in modules.conf, and restart Asterisk.", page)
		} else {
			r.add(area, "modules", "ok", "All needed modules run", fmt.Sprintf("%d of %d loaded modules checked", len(strings.Fields(needModules)), len(mods)), "", page)
		}
	}
	// Does Asterisk read its phones and trunks from the database?
	var eps []struct{ Resource, State string }
	var want int
	if e.ARI.Do(ctx, "GET", "/endpoints/PJSIP", nil, nil, &eps) == nil && e.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM ps_endpoints").Scan(&want) == nil {
		if len(eps) < want {
			r.add(area, "realtime", "bad", "Asterisk does not see all phones in the database", fmt.Sprintf("The database has %d phones and trunks, Asterisk sees %d.", want, len(eps)), "Check the ODBC connection of Asterisk: address, password of sy_asterisk in res_odbc.conf, and the driver in odbc.ini.", page)
		} else {
			r.add(area, "realtime", "ok", "Asterisk reads phones and trunks from the database", fmt.Sprintf("%d of %d", want, want), "", page)
		}
	}
	if _, err := e.AMI.Ask(ctx, "CoreStatus", nil); err != nil {
		r.add(area, "manager", "warn", "Status interface is off", "Registrations and answer times of carriers cannot be read. "+short(err.Error()), "Run the migration, add manager.conf to extconfig.conf (see deploy/asterisk) and restart Asterisk.", page)
	} else {
		r.add(area, "manager", "ok", "Status interface answers", "Used for registrations and answer times", "", page)
	}
	// Channels nobody controls block lines and may cost money.
	var chans []ari.Channel
	if e.ARI.Do(ctx, "GET", "/channels", nil, nil, &chans) == nil {
		h.Figures["channels"] = len(chans)
		lost := []string{}
		for _, c := range chans {
			if e.leg(c.ID) == nil && ours.MatchString(c.Name) && !strings.HasPrefix(c.Name, "Snoop/") && !half(c.Name) {
				lost = append(lost, c.ID)
			}
		}
		if e.stray != nil { // only those that were already lost a minute ago
			both := []string{}
			for _, c := range lost {
				if e.stray[c] {
					both = append(both, c)
				}
			}
			if len(both) > 0 {
				r.add(area, "stray", "warn", fmt.Sprintf("%d lines are open without a call", len(both)), "Asterisk holds them, but no call in the panel belongs to them.", "Use “End lost lines” on this page.", "")
			} else {
				r.add(area, "stray", "ok", "No lost lines", fmt.Sprintf("%d open lines, all belong to a call", len(chans)), "", "")
			}
		}
		e.stray = map[string]bool{}
		for _, c := range lost {
			e.stray[c] = true
		}
	}
	return true
}

func (r *report) database(ctx context.Context, h *Health) {
	e, area := r.e, "Database"
	t := time.Now()
	var now time.Time
	if err := e.DB.Sys.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		r.add(area, "db", "bad", "The database does not answer", short(err.Error()), "Check that PostgreSQL runs and that DB_SYS_URL is right.", "")
		return
	}
	took := time.Since(t)
	h.Figures["db_ms"] = float64(took.Microseconds()) / 1000
	if took > 200*time.Millisecond {
		r.add(area, "db", "warn", "The database is slow", "A simple question took "+ms(took)+".", "Look for long queries, and give PostgreSQL more memory or a faster disk.", "")
	} else {
		r.add(area, "db", "ok", "The database answers", "In "+ms(took), "", "")
	}
	if d := time.Until(now).Abs(); d > 3*time.Second {
		r.add(area, "clock", "warn", "Clocks differ", fmt.Sprintf("The clocks of this server and the database differ by %.0f seconds. Waiting times and charges get wrong.", d.Seconds()), "Turn on time synchronisation (NTP) on every machine.", "")
	}
	var used, maxc int
	var slow int
	var size int64
	e.DB.Sys.QueryRow(ctx, "SELECT (SELECT count(*) FROM pg_stat_activity), current_setting('max_connections')::int, (SELECT count(*) FROM pg_stat_activity WHERE state='active' AND now()-query_start>interval '30 seconds' AND backend_type='client backend'), pg_database_size(current_database())").Scan(&used, &maxc, &slow, &size)
	h.Figures["db_connections"], h.Figures["db_max"], h.Figures["db_size"] = used, maxc, size
	if maxc > 0 && used*100/maxc >= 80 {
		r.add(area, "db_conn", "bad", "The database is almost out of connections", fmt.Sprintf("%d of %d are used.", used, maxc), "Raise max_connections in PostgreSQL or lower pool_max_conns and max_connections in res_odbc.conf.", "")
	} else {
		r.add(area, "db_conn", "ok", "Enough database connections", fmt.Sprintf("%d of %d used", used, maxc), "", "")
	}
	if slow > 0 {
		r.add(area, "db_slow", "warn", fmt.Sprintf("%d queries run for more than 30 seconds", slow), "They can make the panel and calls slow.", "Look at pg_stat_activity.", "")
	}
	// Asterisk must write its event log, or call records have gaps.
	var calls, cel, cdr int
	e.DB.Sys.QueryRow(ctx, `SELECT (SELECT count(*) FROM calls WHERE ended_at BETWEEN now()-interval '1 hour' AND now()-interval '1 minute' AND linkedid<>''),
		(SELECT count(*) FROM calls c WHERE ended_at BETWEEN now()-interval '1 hour' AND now()-interval '1 minute' AND linkedid<>'' AND EXISTS (SELECT 1 FROM cel WHERE cel.linkedid=c.linkedid)),
		(SELECT count(*) FROM calls c WHERE ended_at BETWEEN now()-interval '1 hour' AND now()-interval '1 minute' AND linkedid<>'' AND EXISTS (SELECT 1 FROM cdr WHERE cdr.linkedid=c.linkedid))`).Scan(&calls, &cel, &cdr)
	switch {
	case calls == 0:
		r.add(area, "cel", "ok", "Event log", "No calls in the last hour to compare with", "", "/platform/asterisk")
	case cel*10 < calls*8 || calls >= 5 && cdr == 0: // Asterisk writes one record for people who talk in one bridge, so a part of the calls has none
		r.add(area, "cel", "bad", "Asterisk does not write its event log", fmt.Sprintf("Of %d calls in the last hour, %d have events (CEL) and %d a call record (CDR).", calls, cel, cdr), "Check cel_odbc and cdr_adaptive_odbc, and that sy_asterisk may write to the tables cel and cdr.", "/platform/asterisk")
	default:
		r.add(area, "cel", "ok", "Asterisk writes events and call records", fmt.Sprintf("%d of %d calls in the last hour", cel, calls), "", "/platform/asterisk")
	}
}

func (r *report) storage(ctx context.Context, h *Health) {
	e, area := r.e, "Storage and voice"
	for _, d := range []struct{ key, name, path string }{{"recordings", "Recordings", e.Cfg.RecordingsDir}, {"sounds", "Announcements", e.Cfg.SoundsDir}} {
		var st syscall.Statfs_t
		if err := syscall.Statfs(d.path, &st); err != nil {
			r.add(area, d.key, "bad", d.name+" cannot be stored", "The folder "+d.path+" is missing or not readable.", "Create the folder, and mount the same folder for Asterisk and for this server.", "")
			continue
		}
		free, all := int64(st.Bavail)*int64(st.Bsize), int64(st.Blocks)*int64(st.Bsize)
		h.Figures[d.key+"_free"], h.Figures[d.key+"_total"] = free, all
		f, err := os.CreateTemp(d.path, ".check")
		if err == nil {
			f.Close()
			os.Remove(f.Name())
		}
		pct := int64(100)
		if all > 0 {
			pct = free * 100 / all
		}
		switch {
		case err != nil && d.key == "sounds":
			r.add(area, d.key, "bad", d.name+" cannot be written", short(err.Error()), "Give this server write access to "+d.path+".", "")
		case free < 1<<30 || pct < 5:
			r.add(area, d.key, "bad", "The disk for "+strings.ToLower(d.name)+" is almost full", gb(free)+" free", "Delete old recordings or add space. When the disk is full, calls are no longer recorded.", "")
		case free < 5<<30 || pct < 12:
			r.add(area, d.key, "warn", "The disk for "+strings.ToLower(d.name)+" is filling up", gb(free)+" free ("+strconv.FormatInt(pct, 10)+"%)", "Delete old recordings or add space soon.", "")
		default:
			r.add(area, d.key, "ok", d.name+" can be stored", gb(free)+" free", "", "")
		}
	}
	rows, err := e.DB.Sys.Query(ctx, "SELECT path FROM recordings WHERE created_at BETWEEN now()-interval '2 days' AND now()-interval '2 minutes' ORDER BY id DESC LIMIT 40")
	if err == nil {
		ps, _ := pgx.CollectRows(rows, pgx.RowTo[string])
		gone := 0
		for _, p := range ps {
			m, _ := filepath.Glob(filepath.Join(e.Cfg.RecordingsDir, filepath.Clean("/"+p)) + "*")
			if len(m) == 0 {
				gone++
			}
		}
		if gone > 0 {
			r.add(area, "rec_files", "warn", fmt.Sprintf("%d of the last %d recordings have no file", gone, len(ps)), "The calls are in the list, but cannot be played.", "Check that Asterisk and this server use the same folder for recordings, and that nobody deletes files there.", "")
		} else if len(ps) > 0 {
			r.add(area, "rec_files", "ok", "Recordings have their files", fmt.Sprintf("The last %d were checked", len(ps)), "", "")
		}
	}
	if w := strings.Fields(e.Cfg.TTSCommand); len(w) > 0 {
		if _, err := exec.LookPath(w[0]); err != nil {
			r.add(area, "tts", "bad", "The voice does not work", w[0]+" is not installed, so texts in menus and order calls stay silent.", "Install "+w[0]+" or set TTS_COMMAND to another program.", "")
		} else if _, err := e.TTS.Say(ctx, 0, "en", "Phone health check."); err != nil {
			r.add(area, "tts", "bad", "The voice does not work", short(err.Error()), "Try the command in TTS_COMMAND by hand.", "")
		} else {
			r.add(area, "tts", "ok", "The voice speaks", w[0], "", "")
		}
	}
}

func (r *report) network() {
	c, area := r.e.Cfg, "Network"
	u, _ := url.Parse(c.PublicURL)
	local := u != nil && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
	if u != nil && u.Scheme != "https" && !local {
		r.add(area, "https", "bad", "The panel does not use HTTPS", "Browsers allow the microphone only over HTTPS, so nobody can phone in the browser.", "Set PUBLIC_URL to an https address and use the Caddy in deploy/docker, which gets a certificate by itself.", "")
	} else if local {
		r.add(area, "https", "info", "This is a local installation", "The panel runs on "+c.PublicURL+". Browser phones work on this machine only.", "Set PUBLIC_URL to your own https address before others use it.", "")
	} else {
		r.add(area, "https", "ok", "The panel uses HTTPS", c.PublicURL, "", "")
	}
	if c.ExternalIP == "" && !local {
		r.add(area, "extip", "warn", "The public address of Asterisk is not set", "Behind a router, phones and carriers outside send the sound to the wrong address, and calls stay silent.", "Set EXTERNAL_IP to the public address of the server, and LOCAL_NET to the inner network.", "")
	}
	if c.StunServer == "" && c.TurnServer == "" {
		r.add(area, "turn", map[bool]string{true: "info", false: "warn"}[local], "No STUN or TURN server", "People in strict company networks can sign in, but may hear nothing.", "Set TURN_SERVER, TURN_USER and TURN_PASSWORD.", "")
	}
	a, _ := strconv.Atoi(c.RTPStart)
	b, _ := strconv.Atoi(c.RTPEnd)
	r.e.mu.Lock()
	legs := len(r.e.legs)
	r.e.mu.Unlock()
	if room := (b - a) / 2; room < legs*13/10+20 {
		r.add(area, "rtp", "bad", "Too few sound ports", fmt.Sprintf("Ports %s to %s are enough for %d lines, %d are open now.", c.RTPStart, c.RTPEnd, room, legs), "Widen RTP_START and RTP_END, open them in the firewall (UDP) and restart Asterisk.", "")
	} else {
		r.add(area, "rtp", "ok", "Enough sound ports", fmt.Sprintf("UDP %s to %s, room for %d lines", c.RTPStart, c.RTPEnd, room), "", "")
	}
}

// endpointState reads how a trunk or phone looks from Asterisk, with its answer time.
func (e *Engine) endpointState(ctx context.Context, ep string) (state string, rtt float64) {
	out, err := e.AMI.Ask(ctx, "PJSIPShowEndpoint", map[string]string{"Endpoint": ep})
	if err != nil {
		return "", 0
	}
	for _, v := range out {
		if v["Event"] == "ContactStatusDetail" {
			if us, err := strconv.ParseFloat(v["RoundtripUsec"], 64); err == nil {
				rtt = us / 1000
			}
			state = v["Status"]
		}
	}
	return
}

func (r *report) trunks(ctx context.Context, h *Health, up bool) {
	e, area := r.e, "Carriers"
	rows, err := e.DB.Sys.Query(ctx, `SELECT t.id,coalesce(t.company_id,0),coalesce(c.name,''),t.name,t.host||':'||t.port,t.mode,t.enabled,t.max_channels,t.cost_deck_id IS NOT NULL,t.match_ips,CASE WHEN t.transport='transport-tls' THEN CASE WHEN t.media='plain' THEN 'line' ELSE t.media END ELSE '' END,t.tls_problem,t.tls_until,
		(SELECT count(*) FROM numbers n WHERE n.trunk_id=t.id),
		(SELECT count(*) FROM calls k WHERE k.trunk_id=t.id AND k.direction='outbound' AND k.started_at>now()-interval '1 hour' AND k.ended_at IS NOT NULL),
		(SELECT count(*) FROM calls k WHERE k.trunk_id=t.id AND k.direction='outbound' AND k.started_at>now()-interval '1 hour' AND k.ended_at IS NOT NULL AND k.result='failed'),
		(SELECT max(answered_at) FROM calls k WHERE k.trunk_id=t.id AND k.started_at>now()-interval '30 days'),
		(SELECT avg(mos)::float8 FROM call_quality q WHERE q.trunk_id=t.id AND q.at>now()-interval '1 day'),
		(SELECT hangup_cause FROM calls k WHERE k.trunk_id=t.id AND k.result='failed' ORDER BY k.id DESC LIMIT 1)
		FROM trunks t LEFT JOIN companies c ON c.id=t.company_id WHERE t.kind='sip' ORDER BY t.company_id NULLS FIRST,t.name`)
	if err != nil {
		slog.Error("health trunks", "err", err)
		return
	}
	type more struct {
		cost  bool
		ips   string
		cause *int
	}
	extra := []more{}
	for rows.Next() {
		var t TrunkHealth
		var m more
		if err := rows.Scan(&t.ID, &t.Company, &t.Owner, &t.Name, &t.Host, &t.Mode, &t.Enabled, &t.Max, &m.cost, &m.ips, &t.Secure, &t.TLSProblem, &t.TLSUntil, &t.Numbers, &t.Tried, &t.Failed, &t.LastGood, &t.MOS, &m.cause); err != nil {
			slog.Error("health trunks", "err", err)
		}
		h.Trunks, extra = append(h.Trunks, t), append(extra, m)
	}
	rows.Close()
	reg := map[string]map[string]string{}
	if up {
		if out, err := e.AMI.Ask(ctx, "PJSIPShowRegistrationsOutbound", nil); err == nil {
			for _, v := range out {
				if v["Event"] == "OutboundRegistrationDetail" {
					reg[v["ObjectName"]] = v
				}
			}
		}
		n := 0
		for _, t := range h.Trunks { // a question to each carrier; the answers arrive within a moment
			if t.Enabled && n < 200 {
				e.AMI.Ask(ctx, "PJSIPQualify", map[string]string{"Endpoint": fmt.Sprintf("t%d", t.ID)})
				n++
			}
		}
		if n > 0 {
			time.Sleep(700 * time.Millisecond)
		}
	}
	for i := range h.Trunks {
		t, m := &h.Trunks[i], extra[i]
		ep, key := fmt.Sprintf("t%d", t.ID), fmt.Sprintf("trunk:%d", t.ID)
		page, link := "/platform/trunks", ""
		if t.Company != 0 {
			link = "/trunks"
			page = ""
		}
		say := func(k, level, title, text, fix string) {
			r.co(t.Company, t.Owner, area, key+k, level, title, text, fix, link, page)
		}
		if !t.Enabled {
			t.State = "off"
			say("", "info", t.Name+" is switched off", "Calls do not use it.", "")
			continue
		}
		if !up {
			t.State = "offline"
			continue
		}
		state, rtt := e.endpointState(ctx, ep)
		t.RTT, t.Used = rtt, e.trunkLoad(t.ID)
		t.State = map[bool]string{true: "online", false: "offline"}[state == "Reachable" || state == "Avail"]
		if state == "NonQualified" && t.Mode == "register" {
			t.State = "waiting"
		}
		rg := reg[ep]
		switch {
		case t.Mode == "register" && rg["Status"] == "Rejected":
			t.State = "rejected"
			say("", "bad", t.Name+" refuses the sign-in", "The carrier "+t.Host+" rejected the user name or password. Calls in and out do not work.", "Enter the user name and password again exactly as the carrier gave them. Some carriers also ask for the address of your server.")
		case t.Mode == "register" && rg["Status"] == "Registered":
			t.State = "registered"
			say("", "ok", t.Name+" is signed in", "At "+t.Host+rttText(rtt), "")
		case t.Mode == "register" && t.State != "online":
			t.State = "waiting"
			say("", "bad", t.Name+" is not signed in", "No answer from "+t.Host+" to the sign-in.", "Check the host name and port. A firewall must let SIP (UDP 5060) out.")
		case t.State == "offline":
			say("", "bad", t.Name+" cannot be reached", t.Host+" does not answer.", "Check the address and port, and that the carrier allows the address of your server. If the carrier never answers status questions (OPTIONS) but calls work, this message can be ignored.")
		default:
			say("", "ok", t.Name+" can be reached", t.Host+rttText(rtt), "")
		}
		if t.TLSProblem != "" {
			say(":tls", "bad", "The encrypted line to "+t.Name+" does not work", t.TLSProblem, "Correct the trunk and press “Check the encryption” there. Calls over it fail until then.")
		} else if t.TLSUntil != nil && time.Until(*t.TLSUntil) < 7*24*time.Hour {
			say(":tls", "warn", "The certificate of "+t.Name+" ends soon", "Valid until "+t.TLSUntil.Format("2 January 2006")+".", "The provider has to renew it. Ask them if this is planned.")
		}
		if rtt > 300 {
			say(":rtt", "warn", t.Name+" is far away", fmt.Sprintf("An answer takes %.0f ms. People will talk over each other.", rtt), "Ask the carrier for a server closer to you.")
		}
		if t.Used >= t.Max {
			say(":full", "bad", "All lines of "+t.Name+" are in use", fmt.Sprintf("%d of %d. More calls are refused.", t.Used, t.Max), "Raise the number of lines, if your contract with the carrier allows it, or add another carrier.")
		} else if t.Max > 1 && t.Used*100/t.Max >= 80 {
			say(":full", "warn", t.Name+" is almost full", fmt.Sprintf("%d of %d lines are in use.", t.Used, t.Max), "Raise the number of lines or add another carrier.")
		}
		if t.Tried >= 5 && t.Failed*100/t.Tried >= 20 {
			why := ""
			if m.cause != nil {
				why, _ = causeText(*m.cause)
			}
			lv := "warn"
			if t.Failed*2 >= t.Tried {
				lv = "bad"
			}
			say(":fail", lv, fmt.Sprintf("%d%% of the calls over %s fail", t.Failed*100/t.Tried, t.Name), fmt.Sprintf("%d of %d in the last hour. Last reason: %s", t.Failed, t.Tried, why), "Make a test call on this page. Often the carrier is out of credit, or refuses the caller ID or the number format. Change the format with a dialing rule.")
		}
		if t.MOS != nil && *t.MOS < 3.6 {
			say(":mos", "warn", "Bad sound over "+t.Name, fmt.Sprintf("Quality %.1f of 4.4 in the last day.", *t.MOS), "Packets get lost between you and the carrier. Check your internet line, and ask the carrier for a trace.")
		}
		if t.Company == 0 && !m.cost {
			say(":cost", "warn", t.Name+" has no cost list", "The profit report cannot say what its calls cost you.", "Choose what this provider charges on the page Carriers.")
		}
		if t.Mode == "ip" && m.ips == "" && t.Numbers > 0 && strings.IndexFunc(t.Host, func(c rune) bool { return c >= 'a' && c <= 'z' }) >= 0 {
			say(":ips", "info", t.Name+" is recognised by its host name only", "Incoming calls from other addresses of the carrier are refused.", "Enter all addresses of the carrier under “Their IP addresses”.")
		}
	}
}

func rttText(ms float64) string {
	if ms <= 0 {
		return ""
	}
	return fmt.Sprintf(", answers in %.0f ms", max(1, ms))
}

func (r *report) phones(ctx context.Context, h *Health) {
	e, area := r.e, "Phones"
	var all, on int
	e.DB.Sys.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE EXISTS (SELECT 1 FROM ps_contacts p WHERE p.endpoint=x.endpoint_id AND p.expiration_time>extract(epoch FROM now()))) FROM extensions x WHERE enabled`).Scan(&all, &on)
	h.Figures["phones"], h.Figures["phones_on"] = all, on
	r.add(area, "phones", "ok", "Phones", fmt.Sprintf("%d of %d are connected now", on, all), "", "")
	each(ctx, e, `SELECT c.id,c.name,string_agg(u.name,', ' ORDER BY u.name),count(*) FROM users u JOIN roles o ON o.id=u.role_id JOIN companies c ON c.id=u.company_id
		WHERE u.status='active' AND 'agent.use'=ANY(o.permissions) AND o.name='Agent' AND 'calls'=ANY(c.modules) AND c.status<>'suspended' AND NOT EXISTS (SELECT 1 FROM extensions x WHERE x.user_id=u.id AND x.enabled) GROUP BY 1,2`, func(id int64, co, s string, n int) {
		r.co(id, co, area, fmt.Sprintf("noext:%d", id), "warn", fmt.Sprintf("%d agents have no phone", n), cut(s), "Give each of them an extension under Extensions.", "/extensions", "")
	})
	each(ctx, e, `SELECT c.id,c.name,string_agg(d.name,', ' ORDER BY d.name),count(*) FROM desk_phones d JOIN companies c ON c.id=d.company_id WHERE d.enabled AND c.status<>'suspended' AND d.fetched_at IS NOT NULL AND NOT phone_online(d.endpoint_id) GROUP BY 1,2`, func(id int64, co, s string, n int) {
		r.co(id, co, area, fmt.Sprintf("desk:%d", id), "warn", plural(n, "desk phone is", "desk phones are")+" not connected", cut(s)+".", "Check power and network at the desk, then restart the phone.", "/desk-phones?f.is=offline", "")
	})
	each(ctx, e, `SELECT c.id,c.name,string_agg(d.name||' ('||d.refused_ip||')',', ' ORDER BY d.name),count(*) FROM desk_phones d JOIN companies c ON c.id=d.company_id WHERE d.enabled AND d.refused_at IS NOT NULL GROUP BY 1,2`, func(id int64, co, s string, n int) {
		r.co(id, co, area, fmt.Sprintf("refused:%d", id), "warn", plural(n, "desk phone was", "desk phones were")+" refused their settings", cut(s)+" asked from a new address.", "If you moved the phone or have a new internet line, press Allow on the page Desk phones. If not, somebody else asked.", "/desk-phones?f.is=refused", "")
	})
	// Agents who say they are there while their phone is not.
	e.mu.Lock()
	type gone struct{ names []string }
	by := map[int64]*gone{}
	for _, a := range e.agents {
		if a.State == "available" && !a.reach() && time.Since(a.Since) > 30*time.Second {
			if by[a.Company] == nil {
				by[a.Company] = &gone{}
			}
			by[a.Company].names = append(by[a.Company].names, a.Name)
		}
	}
	e.mu.Unlock()
	for id, g := range by {
		sort.Strings(g.names)
		r.co(id, e.coName(id), area, fmt.Sprintf("dead:%d", id), "warn", fmt.Sprintf("%d available agents have no working phone", len(g.names)), cut(strings.Join(g.names, ", "))+". They get no calls.", "They should reload the panel, or check the desk phone and its network.", "/floor", "")
	}
	each(ctx, e, `SELECT c.id,c.name,string_agg(DISTINCT u.name,', '),count(DISTINCT q.call_id) FROM call_quality q JOIN users u ON u.id=q.user_id JOIN companies c ON c.id=q.company_id WHERE q.at>now()-interval '1 day' AND (q.mos<3.2 OR q.silent) GROUP BY 1,2`, func(id int64, co, s string, n int) {
		r.co(id, co, area, fmt.Sprintf("sound:%d", id), "warn", fmt.Sprintf("Bad sound in %d calls today", n), "At the phones of "+cut(s)+".", "A wired connection and a headset help most. If one side heard nothing at all, the firewall blocks the sound ports, or a TURN server is needed.", "/calls", "")
	})
}

func (r *report) numbers(ctx context.Context) {
	e, area := r.e, "Numbers and routes"
	n := len(r.c)
	each(ctx, e, `SELECT c.id,c.name,string_agg(n.number,', ' ORDER BY n.number),count(*) FROM numbers n JOIN companies c ON c.id=n.company_id WHERE n.dest_type='' GROUP BY 1,2`, func(id int64, co, s string, k int) {
		r.co(id, co, area, fmt.Sprintf("nodest:%d", id), "bad", plural(k, "number goes", "numbers go")+" nowhere", cut(s)+". Callers are turned away.", "Choose where calls go on the page Numbers.", "/numbers", "/platform/numbers")
	})
	each(ctx, e, `SELECT c.id,c.name,string_agg(n.number,', ' ORDER BY n.number),count(*) FROM numbers n JOIN companies c ON c.id=n.company_id WHERE (n.dest_type='flow' AND NOT EXISTS (SELECT 1 FROM flows f WHERE f.id=n.dest_id AND f.published IS NOT NULL))
		OR (n.dest_type='queue' AND NOT EXISTS (SELECT 1 FROM queues q WHERE q.id=n.dest_id AND q.enabled)) OR (n.dest_type='extension' AND NOT EXISTS (SELECT 1 FROM extensions x WHERE x.id=n.dest_id AND x.enabled)) OR (n.dest_type='group' AND NOT EXISTS (SELECT 1 FROM ring_groups g WHERE g.id=n.dest_id AND g.enabled)) OR (n.dest_type='ai' AND NOT ('ai'=ANY(c.modules) AND EXISTS (SELECT 1 FROM ai_agents g WHERE g.id=n.dest_id AND g.kind='phone' AND g.enabled))) GROUP BY 1,2`, func(id int64, co, s string, k int) {
		r.co(id, co, area, fmt.Sprintf("baddest:%d", id), "bad", plural(k, "number leads", "numbers lead")+" to something that is off", cut(s)+". The call flow is not published, or the queue, group, AI agent or phone is switched off or deleted.", "Publish the call flow, or choose another destination.", "/numbers", "/platform/numbers")
	})
	each(ctx, e, `SELECT 0::bigint,'',string_agg(number,', ' ORDER BY number),count(*) FROM numbers WHERE company_id IS NULL HAVING count(*)>0`, func(_ int64, _, s string, k int) {
		r.add(area, "free", "info", plural(k, "number is", "numbers are")+" not given to a company", cut(s), "", "/platform/numbers")
	})
	each(ctx, e, `SELECT c.id,c.name,string_agg(n.number,', ' ORDER BY n.number),count(*) FROM numbers n JOIN companies c ON c.id=n.company_id WHERE n.trunk_id IS NULL GROUP BY 1,2`, func(id int64, co, s string, k int) {
		r.co(id, co, area, fmt.Sprintf("notrunk:%d", id), "warn", plural(k, "number belongs", "numbers belong")+" to no carrier", cut(s), "Choose the carrier that delivers this number.", "/numbers", "/platform/numbers")
	})
	each(ctx, e, `SELECT c.id,c.name,'',0 FROM companies c WHERE c.status<>'suspended' AND c.modules && ARRAY['calls','dialer','robocall','outreach'] AND NOT EXISTS (SELECT 1 FROM trunks t WHERE t.enabled AND t.kind='sip' AND (t.company_id=c.id OR t.company_id IS NULL AND (t.everyone OR EXISTS (SELECT 1 FROM trunk_companies tc WHERE tc.trunk_id=t.id AND tc.company_id=c.id))))`, func(id int64, co, _ string, _ int) {
		r.co(id, co, area, fmt.Sprintf("noout:%d", id), "bad", "No carrier for calls to the outside", "Only calls between colleagues work.", "Add a trunk, or ask your provider for a shared one.", "/trunks", "/platform/trunks")
	})
	each(ctx, e, `SELECT c.id,c.name,string_agg(r.name,', '),count(*) FROM outbound_routes r JOIN companies c ON c.id=r.company_id JOIN trunks t ON t.id=r.trunk_id WHERE r.enabled AND NOT t.enabled GROUP BY 1,2`, func(id int64, co, s string, k int) {
		r.co(id, co, area, fmt.Sprintf("offroute:%d", id), "warn", plural(k, "route uses", "routes use")+" a carrier that is off", cut(s), "Choose another trunk for the route.", "/outbound-routes", "")
	})
	if len(r.c) == n {
		r.add(area, "numbers", "ok", "Every number leads somewhere", "And every company has a way out", "", "/platform/numbers")
	}
}

func (r *report) queues(ctx context.Context) {
	e, area := r.e, "Queues"
	n := len(r.c)
	each(ctx, e, `SELECT c.id,c.name,string_agg(q.name,', ' ORDER BY q.name),count(*) FROM queues q JOIN companies c ON c.id=q.company_id WHERE q.enabled AND NOT EXISTS (SELECT 1 FROM queue_members m JOIN users u ON u.id=m.user_id AND u.status='active' WHERE m.queue_id=q.id) GROUP BY 1,2`, func(id int64, co, s string, k int) {
		r.co(id, co, area, fmt.Sprintf("emptyq:%d", id), "warn", plural(k, "queue has", "queues have")+" no agents", cut(s)+". Callers wait until the longest wait is over.", "Add agents on the page Queue agents.", "/queue-agents", "")
	})
	e.mu.Lock()
	type late struct {
		q    *Queue
		n    int
		long time.Duration
	}
	ls := []late{}
	for _, q := range e.queues {
		l := late{q: q, n: len(q.waiting)}
		for _, w := range q.waiting {
			l.long = max(l.long, time.Since(w.since))
		}
		if l.n > q.WarnWaiting || l.long > time.Duration(q.WarnSecs)*time.Second {
			ls = append(ls, l)
		}
	}
	e.mu.Unlock()
	for _, l := range ls {
		r.co(l.q.Company, e.coName(l.q.Company), area, fmt.Sprintf("late:%d", l.q.ID), "warn", "Callers wait too long in "+l.q.Name, fmt.Sprintf("%d wait, the longest for %s.", l.n, l.long.Round(time.Second)), "Sign more agents in, or move callers to another queue.", "/queue-control", "")
	}
	if len(r.c) == n {
		r.add(area, "queues", "ok", "Queues have agents, and nobody waits too long", "", "", "")
	}
}

func (r *report) calls(ctx context.Context, h *Health) {
	e, area := r.e, "Calls"
	e.mu.Lock()
	live := len(e.calls)
	stuck := map[int64]int{}
	silent := map[int64]int{}
	for _, c := range e.calls {
		c.mu.Lock()
		age := time.Since(c.Started)
		if age > 4*time.Hour || (c.status == "ringing" || c.status == "dialing") && age > 10*time.Minute {
			stuck[c.Company]++
		}
		for _, l := range []*Leg{c.cust, c.agent} {
			if l != nil {
				if q := l.sound.Load(); q != nil && q.Silent {
					silent[c.Company]++
				}
			}
		}
		c.mu.Unlock()
	}
	e.mu.Unlock()
	h.Figures["calls"] = live
	for id, n := range stuck {
		r.co(id, e.coName(id), area, fmt.Sprintf("stuck:%d", id), "warn", plural(n, "call is", "calls are")+" unusually long", "Open for more than four hours, or ringing for more than ten minutes.", "Look at the live floor and end it there if nobody is talking.", "/floor", "")
	}
	for id, n := range silent {
		r.co(id, e.coName(id), area, fmt.Sprintf("silent:%d", id), "bad", plural(n, "call has", "calls have")+" no sound from one side", "Not a single sound packet has arrived.", "Usually a firewall or router: open the sound ports (UDP), set the public address of the server, or add a TURN server.", "/floor", "")
	}
	each(ctx, e, `SELECT c.id,c.name,'',count(*) FROM calls k JOIN companies c ON c.id=k.company_id WHERE k.result='interrupted' AND k.ended_at>now()-interval '1 day' GROUP BY 1,2`, func(id int64, co, _ string, n int) {
		r.co(id, co, area, fmt.Sprintf("cut:%d", id), "warn", plural(n, "call was", "calls were")+" cut off by a restart", "In the last day.", "Restart the server only when nobody is on the phone.", "/calls", "")
	})
	each(ctx, e, `SELECT c.id,c.name,(100*count(*) FILTER (WHERE k.result='abandoned')/count(*))::text,count(*) FROM calls k JOIN companies c ON c.id=k.company_id WHERE k.direction='inbound' AND k.queued_at IS NOT NULL AND k.ended_at>now()-interval '1 hour' GROUP BY 1,2 HAVING count(*)>=10 AND count(*) FILTER (WHERE k.result='abandoned')*5>=count(*)`, func(id int64, co, s string, n int) {
		r.co(id, co, area, fmt.Sprintf("lost:%d", id), "warn", s+"% of callers hang up while waiting", fmt.Sprintf("Of %d callers in the last hour.", n), "Sign more agents in, or offer a call back in the queue settings.", "/reports/queues", "")
	})
	var today, bad int
	var q *float64
	e.DB.Sys.QueryRow(ctx, "SELECT count(*),count(*) FILTER (WHERE mos<3.6),avg(mos)::float8 FROM call_quality WHERE at>now()-interval '1 day'").Scan(&today, &bad, &q)
	h.Figures["mos"], h.Figures["measured"] = q, today
	if q == nil {
		r.add(area, "mos", "ok", "Sound quality", "No measured calls in the last day", "", "")
	} else if *q < 3.6 {
		r.add(area, "mos", "bad", "The sound is bad", fmt.Sprintf("Quality %.1f of 4.4 in %d measurements of the last day.", *q, today), "Look which carrier or which agents are affected, further up on this page.", "")
	} else {
		r.add(area, "mos", "ok", "The sound is good", fmt.Sprintf("Quality %.1f of 4.4 in the last day, %d of %d measurements were poor", *q, bad, today), "", "")
	}
}

func (r *report) money(ctx context.Context) {
	e, area := r.e, "Balance"
	n := len(r.c)
	rows, err := e.DB.Sys.Query(ctx, "SELECT id,name,balance::float8,coalesce(low_balance,0)::float8,coalesce(credit_limit,0)::float8,billing_currency FROM companies WHERE billing_on AND status<>'suspended'")
	if err != nil {
		slog.Error("health money", "err", err)
		return
	}
	for rows.Next() {
		var id int64
		var co, cur string
		var bal, low, credit float64
		rows.Scan(&id, &co, &bal, &low, &credit, &cur)
		if bal+credit <= 0 {
			r.co(id, co, area, fmt.Sprintf("broke:%d", id), "bad", "The balance of "+co+" is used up", fmt.Sprintf("%s %.2f. Outgoing calls, the auto dialer and order confirmation have stopped.", cur, bal), "Add money on the page Balances.", "/billing", "/platform/balances")
		} else if low > 0 && bal < low {
			r.co(id, co, area, fmt.Sprintf("low:%d", id), "warn", "The balance of "+co+" is low", fmt.Sprintf("%s %.2f left.", cur, bal), "Add money before calls stop.", "/billing", "/platform/balances")
		}
	}
	rows.Close()
	each(ctx, e, `SELECT c.id,c.name,'',0 FROM companies c WHERE c.billing_on AND c.status<>'suspended' AND c.price_deck_id IS NULL
		AND NOT EXISTS (SELECT 1 FROM resellers s JOIN companies r ON r.id=s.company_id WHERE s.company_id=c.reseller_id AND coalesce(s.deck_id,r.price_deck_id) IS NOT NULL)`, func(id int64, co, _ string, _ int) {
		r.co(id, co, area, fmt.Sprintf("noprice:%d", id), "bad", co+" has no price list", "The balance is used, but no price is known, so calls are refused or free.", "Choose a price list for the company.", "", "/platform/balances")
	})
	if len(r.c) == n {
		r.add(area, "money", "ok", "Every company can pay for its calls", "", "", "/platform/balances")
	}
}

func (r *report) connections(ctx context.Context) {
	e, area := r.e, "Dialer and connections"
	n := len(r.c)
	each(ctx, e, `SELECT c.id,c.name,string_agg(k.name,', '),count(*) FROM campaigns k JOIN companies c ON c.id=k.company_id WHERE k.status='running' AND k.mode NOT IN ('broadcast','ai') AND NOT EXISTS (SELECT 1 FROM queue_members m WHERE m.queue_id=k.queue_id AND m.signed_in) GROUP BY 1,2`, func(id int64, co, s string, k int) {
		r.co(id, co, area, fmt.Sprintf("campq:%d", id), "warn", plural(k, "campaign runs", "campaigns run")+" without agents", cut(s)+". Nobody is signed in to the queue, so nothing is dialed.", "Sign agents in to the queue of the campaign.", "/queue-agents", "")
	})
	each(ctx, e, `SELECT c.id,c.name,'',count(*) FROM orders o JOIN companies c ON c.id=o.company_id WHERE o.status='calling' AND o.created_at<now()-interval '1 hour' GROUP BY 1,2`, func(id int64, co, _ string, k int) {
		r.co(id, co, area, fmt.Sprintf("orders:%d", id), "warn", plural(k, "order has", "orders have")+" been in a call for over an hour", "", "Open the order and call again.", "/orders", "")
	})
	each(ctx, e, `SELECT c.id,c.name,string_agg(DISTINCT coalesce(nullif(split_part(d.url,'/',3),''),'?'),', '),count(*) FROM webhook_deliveries d JOIN companies c ON c.id=d.company_id WHERE d.status='failed' AND d.created_at>now()-interval '1 day' GROUP BY 1,2`, func(id int64, co, s string, k int) {
		r.co(id, co, area, fmt.Sprintf("hooks:%d", id), "warn", plural(k, "message to another system", "messages to other systems")+" failed", "To "+cut(s)+" in the last day.", "Check that the address works, and send them again on the page Webhooks.", "/webhooks", "")
	})
	if len(r.c) == n {
		r.add(area, "links", "ok", "Campaigns, orders and webhooks work", "", "", "")
	}
}

// each runs a query that returns company, name, a list and a count.
func each(ctx context.Context, e *Engine, sql string, f func(id int64, co, s string, n int)) {
	rows, err := e.DB.Sys.Query(ctx, sql)
	if err != nil {
		slog.Error("health query", "err", err, "sql", sql[:min(len(sql), 120)])
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var co, s string
		var n int
		if err := rows.Scan(&id, &co, &s, &n); err != nil {
			slog.Error("health query", "err", err)
			return
		}
		f(id, co, s, n)
	}
}

func (e *Engine) coName(id int64) string {
	if c, err := e.company(id); err == nil {
		return c.Name
	}
	return ""
}

// EndStray hangs up channels that belong to no call.
func (e *Engine) EndStray(ctx context.Context) int {
	e.healthMu.Lock()
	defer e.healthMu.Unlock()
	n := 0
	for id := range e.stray {
		if e.leg(id) == nil && e.ARI.Delete(ctx, "/channels/"+id, nil) == nil {
			n++
		}
	}
	e.stray = map[string]bool{}
	return n
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
func cut(s string) string {
	if r := []rune(s); len(r) > 160 {
		return string(r[:160]) + "…"
	}
	return s
}
func short(s string) string { return cut(strings.ReplaceAll(s, "\n", " ")) }
func ms(d time.Duration) string {
	if d < 10*time.Millisecond {
		return fmt.Sprintf("%.1f ms", float64(d.Microseconds())/1000)
	}
	return fmt.Sprintf("%d ms", d.Milliseconds())
}
func gb(n int64) string {
	if n < 1<<30 {
		return fmt.Sprintf("%d MB", n>>20)
	}
	return fmt.Sprintf("%.0f GB", float64(n)/(1<<30))
}
func ago(t time.Time) string {
	if m := int(time.Since(t).Minutes()); m > 1 {
		return fmt.Sprintf("%d minutes ago", m)
	}
	return "just now"
}

// ── trying things out ──

type RouteStep struct {
	Trunk  int64   `json:"trunk_id"`
	Name   string  `json:"trunk"`
	Send   string  `json:"send"`
	Caller string  `json:"caller_id"`
	State  string  `json:"state"`
	Used   int     `json:"used"`
	Max    int     `json:"max"`
	Price  *string `json:"price"`
	Reason string  `json:"reason"` // why this trunk would not be used
}

// TryRoute shows what would happen when a company calls a number, without calling.
func (e *Engine) TryRoute(ctx context.Context, company int64, number string) (map[string]any, error) {
	co, err := e.company(company)
	if err != nil {
		return nil, err
	}
	if !numberRe.MatchString(number) {
		return nil, errors.New("this is not a valid number")
	}
	if d, ok := e.inside(company, number); ok {
		return map[string]any{"inside": d.Type, "steps": []RouteStep{}}, nil
	}
	steps := []RouteStep{}
	states := map[int64]TrunkHealth{}
	if h := e.health.Load(); h != nil {
		for _, t := range h.Trunks {
			states[t.ID] = t
		}
	}
	for _, l := range e.lines(company, number, "") {
		s := RouteStep{Trunk: l.trunk, Send: l.number, Caller: l.caller, Max: l.max, Used: e.trunkLoad(l.trunk), State: states[l.trunk].State}
		e.DB.Sys.QueryRow(ctx, "SELECT name FROM trunks WHERE id=$1", l.trunk).Scan(&s.Name)
		b, err := e.quote(company, 0, l.trunk, "calls", "out", number)
		switch {
		case err != nil:
			s.Reason = err.Error()
		case s.Used >= s.Max:
			s.Reason = "All lines are in use."
		case s.State == "offline" || s.State == "rejected" || s.State == "waiting":
			s.Reason = "The carrier does not answer. The next one is tried."
		}
		if b != nil && b.hasPrice {
			p := fmt.Sprintf("%s %.4f a minute, %s", b.currency, b.price.PerMinute, b.dest)
			s.Price = &p
		}
		steps = append(steps, s)
	}
	return map[string]any{"steps": steps, "lines": e.liveCalls(co.ID), "max_lines": co.MaxChannels}, nil
}

type TestResult struct {
	OK     bool    `json:"ok"`
	Text   string  `json:"text"`
	Cause  int     `json:"cause"`
	Rang   int     `json:"ring_ms"`
	Answer int     `json:"answer_ms"`
	MOS    float64 `json:"mos"`
	Silent bool    `json:"silent"`
	Sent   string  `json:"sent"`
}

// TestCall calls a number over one trunk, says a sentence, measures the sound and hangs up.
func (e *Engine) TestCall(ctx context.Context, company, trunk int64, number, caller string) (*TestResult, error) {
	if !e.Online() {
		return nil, ErrOffline
	}
	if !numberRe.MatchString(number) {
		return nil, errors.New("this is not a valid number")
	}
	var on bool
	var cid string
	if err := e.DB.Sys.QueryRow(ctx, "SELECT enabled,caller_id FROM trunks WHERE id=$1", trunk).Scan(&on, &cid); err != nil || !on {
		return nil, errors.New("this trunk is switched off")
	}
	if caller == "" {
		if caller = cid; caller == "" {
			e.DB.Sys.QueryRow(ctx, "SELECT number FROM numbers WHERE trunk_id=$1 ORDER BY id LIMIT 1", trunk).Scan(&caller)
		}
	}
	var b *bill
	if company != 0 { // a company pays for its test like for any call
		var err error
		if b, err = e.quote(company, 0, trunk, "calls", "out", number); err != nil {
			return nil, err
		}
	}
	res := &TestResult{Sent: number}
	begin := time.Now()
	l := e.originate(origin{endpoint: fmt.Sprintf("PJSIP/%s@t%d", number, trunk), callerID: caller, timeout: 35, trunk: trunk, account: company, bill: b})
	defer e.hangup(l)
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
wait:
	for {
		select {
		case <-l.up:
			break wait
		case <-l.Done():
			res.Cause = int(l.cause.Load())
			res.Text, _ = causeText(res.Cause)
			if hint := causeHint(res.Cause); hint != "" {
				res.Text += " " + hint
			}
			return res, nil
		case <-ctx.Done():
			return nil, errors.New("the test was stopped")
		case <-t.C:
			if res.Rang == 0 && l.ringing.Load() {
				res.Rang = int(time.Since(begin).Milliseconds())
			}
		}
	}
	res.OK, res.Answer = true, int(time.Since(begin).Milliseconds())
	if m, err := e.speech(&Call{co: &Company{}}, "en", "This is a test call from your phone system. If you can hear this sentence, everything works. Goodbye."); err == nil {
		e.play(l.ctx, l, []string{m}, "")
	}
	var s rtpStats
	if l.Alive() && e.ARI.Do(ctx, "GET", "/channels/"+l.ID+"/rtp_statistics", nil, nil, &s) == nil {
		q := s.quality(time.Since(l.upAt()))
		res.MOS, res.Silent = q.MOS, s.RxCount == 0
	}
	res.Text = "The call was answered."
	if res.Silent {
		res.Text += " But no sound came back. Open the sound ports in the firewall and check the public address of the server."
	}
	return res, nil
}

// CauseWords explains a hangup code with a hint.
func CauseWords(cause int) string {
	t, _ := causeText(cause)
	return strings.TrimSpace(t + " " + causeHint(cause))
}

// causeHint says what usually helps, for people who are setting up a carrier.
func causeHint(cause int) string {
	switch cause {
	case 1, 28:
		return "The carrier does not know the number in this form. Try it with or without the country code or +, and add a dialing rule that changes it."
	case 3, 20, 38, 27:
		return "The carrier did not answer. Check host, port and firewall."
	case 21:
		return "The carrier or the person refused. Check that the carrier allows your address, the caller ID and this destination, and that you have credit there."
	case 34, 42, 44:
		return "The carrier has no free line."
	case 58, 88, 65:
		return "The two sides share no codec. Turn on ulaw and alaw."
	}
	return ""
}

// whatsapp looks at the encrypted line and the WhatsApp numbers that use it.
func (r *report) whatsapp(ctx context.Context) {
	e, area := r.e, "WhatsApp calls"
	var lines int
	var loaded bool
	var until *time.Time
	var problem string
	if e.DB.Sys.QueryRow(ctx, "SELECT (SELECT count(*) FROM wa_lines WHERE enabled),loaded_at IS NOT NULL,not_after,problem FROM sip_tls").Scan(&lines, &loaded, &until, &problem) != nil {
		return
	}
	level := map[bool]string{true: "bad", false: "info"}[lines > 0]
	switch {
	case !loaded || until == nil:
		r.add(area, "watls", level, "The encrypted phone line is not ready", problem, "Meta calls over an encrypted line only. Open the page Encrypted line and give it a certificate.", "/platform/phone-line")
	case time.Now().After(*until):
		r.add(area, "watls", level, "The certificate of the encrypted line has expired", "It was valid until "+until.Format("2 January 2006")+". Meta refuses to call.", "Renew the certificate. It is loaded by itself within a minute.", "/platform/phone-line")
	case time.Until(*until) < 14*24*time.Hour:
		r.add(area, "watls", map[bool]string{true: "warn", false: "info"}[lines > 0], "The certificate of the encrypted line ends soon", "Valid until "+until.Format("2 January 2006")+".", "The web server should have renewed it by now. Look at its log, or add a new certificate.", "/platform/phone-line")
	default:
		r.add(area, "watls", "ok", "The encrypted phone line works", "The certificate is valid until "+until.Format("2 January 2006")+".", "", "")
	}
	each(ctx, e, `SELECT c.id,c.name,string_agg('+'||w.number||': '||w.problem,', '),count(*) FROM wa_lines w JOIN companies c ON c.id=w.company_id WHERE w.enabled AND w.state='problem' GROUP BY 1,2`, func(id int64, co, s string, k int) {
		r.co(id, co, area, fmt.Sprintf("waline:%d", id), "bad", plural(k, "WhatsApp number takes", "WhatsApp numbers take")+" no calls", cut(s), "Open the number and press Check. The reason from Meta is shown there.", "/whatsapp-calls", "/platform/phone-line")
	})
	each(ctx, e, `SELECT c.id,c.name,'',count(*) FROM calls k JOIN companies c ON c.id=k.company_id WHERE k.via='whatsapp' AND k.result='not_reached' AND k.started_at>now()-interval '1 day' GROUP BY 1,2`, func(id int64, co, _ string, k int) {
		r.co(id, co, area, fmt.Sprintf("walost:%d", id), "bad", plural(k, "WhatsApp call", "WhatsApp calls")+" did not reach the phone system", "In the last day. Meta told us about them, but could not connect.", "Test the encrypted line. The port "+tlsPort(e.Cfg.SIPTLSBind)+" (TCP) must be open to the internet.", "/calls", "/platform/phone-line")
	})
}

func tlsPort(bind string) string {
	if i := strings.LastIndex(bind, ":"); i >= 0 {
		return bind[i+1:]
	}
	return "5061"
}

// half says that a channel belongs to Asterisk's queue and never to us: its other half does.
func half(name string) bool {
	return strings.HasPrefix(name, "Local/q") && strings.HasSuffix(name, ";2") || strings.HasPrefix(name, "Local/a") && strings.HasSuffix(name, ";1")
}
