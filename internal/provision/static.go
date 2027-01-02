// Package provision writes Asterisk's configuration into the database.
package provision

import (
	"context"

	"github.com/haroon218/call-b/internal/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const App = "switchyard"

type kv struct{ k, v string }
type section struct {
	file, name string
	vars       []kv
}

func staticSections(c *config.Config) []section {
	stasis := func(kind string) []kv {
		run := "1,Stasis(" + App + "," + kind + ",${EXTEN})"
		v := []kv{}
		for _, pat := range []string{"_[+*#0-9]", "_[+*#0-9a-zA-Z]."} {
			v = append(v, kv{"exten", pat + "," + run}, kv{"exten", pat + ",n,Hangup()"})
		}
		return append(v, kv{"exten", "s," + run}, kv{"exten", "s,n,Hangup()"})
	}
	s := []section{
		{"http.conf", "general", []kv{{"enabled", "yes"}, {"bindaddr", c.AsteriskHTTPBind}, {"bindport", c.AsteriskHTTPPort}, {"enable_static", "no"}}},
		{"ari.conf", "general", []kv{{"enabled", "yes"}, {"pretty", "no"}}},
		{"ari.conf", c.ARIUser, []kv{{"type", "user"}, {"read_only", "no"}, {"password", c.ARIPass}, {"password_format", "plain"}}},
		// The manager interface over the same local HTTP port: registrations, answer times and queues, which ARI does not know.
		// It has no "originate", "command", "call" or "config": in 20.6 a login with "originate" could run programs (CVE-2024-42365).
		{"manager.conf", "general", []kv{{"enabled", "yes"}, {"webenabled", "yes"}, {"bindaddr", "127.0.0.1"}, {"port", "5038"}, {"httptimeout", "300"}, {"displayconnects", "no"}}},
		{"manager.conf", c.ARIUser, []kv{{"secret", c.ARIPass}, {"read", "system,reporting,agent"}, {"write", "system,reporting,agent,call"}, {"displayconnects", "no"}}},
		{"rtp.conf", "general", []kv{{"rtpstart", c.RTPStart}, {"rtpend", c.RTPEnd}, {"strictrtp", "yes"}, {"icesupport", "yes"}}},
		{"udptl.conf", "general", []kv{{"udptlstart", c.RTPStart}, {"udptlend", c.RTPEnd}, {"use_even_ports", "yes"}}}, // faxes over the internet use the same ports
		{"cel.conf", "general", []kv{{"enable", "yes"}, {"apps", "all"}, {"events", "CHAN_START,CHAN_END,ANSWER,HANGUP,BRIDGE_ENTER,BRIDGE_EXIT,BLINDTRANSFER,ATTENDEDTRANSFER,PICKUP,LINKEDID_END,USER_DEFINED,APP_START,APP_END,LOCAL_OPTIMIZE"}, {"dateformat", "%F %T"}}},
		{"cel_odbc.conf", "switchyard", []kv{{"connection", "asterisk"}, {"table", "cel"}, {"usegmtime", "yes"}, {"allowleapsecond", "no"}}},
		{"cdr.conf", "general", []kv{{"enable", "yes"}, {"unanswered", "yes"}, {"congestion", "yes"}}},
		{"cdr_adaptive_odbc.conf", "switchyard", []kv{{"connection", "asterisk"}, {"table", "cdr"}, {"usegmtime", "yes"}, {"alias end", "ended"}}},
		{"amd.conf", "general", []kv{{"total_analysis_time", "5000"}, {"silence_threshold", "256"}, {"initial_silence", "2500"}, {"greeting", "1500"}, {"after_greeting_silence", "800"}, {"min_word_length", "100"}, {"between_words_silence", "50"}, {"maximum_number_of_words", "3"}}},
		{"musiconhold.conf", "general", []kv{{"cachertclasses", "no"}}},
		{"musiconhold.conf", "default", []kv{{"mode", "files"}, {"directory", "moh"}, {"sort", "random"}}},
		{"extensions.conf", "from-trunk", append(stasis("trunk"), kv{"exten", "fax,1,Stasis(" + App + ",fax)"}, kv{"exten", "fax,n,Hangup()"})}, // Asterisk heard a fax machine
		{"extensions.conf", "from-extension", stasis("extension")},
		{"extensions.conf", "from-web", stasis("web")},
		{"extensions.conf", "amd", []kv{{"exten", "s,1,AMD()"}, {"exten", "s,n,Stasis(" + App + ",amd,${AMDSTATUS})"}, {"exten", "s,n,Hangup()"}}},
		{"extensions.conf", "sy-fax", []kv{{"exten", "send,1,Set(FAXOPT(localstationid)=${SY_FAX_ID})"}, {"exten", "send,n,Set(FAXOPT(headerinfo)=${SY_FAX_HEAD})"}, {"exten", "send,n,Set(FAXOPT(ecm)=${SY_FAX_ECM})"}, {"exten", "send,n,SendFAX(${SY_FAX_FILE},fz)"}, {"exten", "send,n,Hangup()"},
			{"exten", "take,1,Set(FAXOPT(localstationid)=${SY_FAX_ID})"}, {"exten", "take,n,Set(FAXOPT(ecm)=${SY_FAX_ECM})"}, {"exten", "take,n,ReceiveFAX(${SY_FAX_FILE},f)"}, {"exten", "take,n,Hangup()"}}},
		{"extensions.conf", "desk-transfer", stasis("transfer")}, // a phone used its transfer button: the other side of the call arrives here
		// A caller who waits is held by the server; this stand-in takes the place in Asterisk's queue, and what it hears goes to the caller.
		{"extensions.conf", "sy-queue", []kv{{"exten", "_q.,1,Set(CDR_PROP(disable)=1)"}, {"exten", "_q.,n,Answer()"}, {"exten", "_q.,n,Queue(${EXTEN},${SY_OPT},,,${SY_WAIT},,,,,${SY_POS})"}, {"exten", "_q.,n,Stasis(" + App + ",left,${QUEUESTATUS})"}, {"exten", "_q.,n,Hangup()"}}},
		// The queue chose an agent: the server rings the phones of this person.
		{"extensions.conf", "sy-agent", []kv{{"exten", "_a.,1,Set(CDR_PROP(disable)=1)"}, {"exten", "_a.,n,Stasis(" + App + ",agent,${EXTEN},${SY_CALL})"}, {"exten", "_a.,n,Hangup()"}}},
		{"queues.conf", "general", []kv{{"persistentmembers", "no"}, {"autofill", "yes"}, {"shared_lastcall", "yes"}, {"force_longest_waiting_caller", "yes"}, {"log_membername_as_agent", "no"}}},
		{"queuerules.conf", "general", []kv{{"realtime_rules", "yes"}}},
		{"features.conf", "general", []kv{{"pickupexten", "sy-pickup"}}}, // *8 comes to us, Asterisk would keep it for itself
		{"pjsip_notify.conf", "check-sync", []kv{{"Event", "check-sync"}}},
		{"pjsip.conf", "global", []kv{{"type", "global"}, {"user_agent", "Switchyard"}, {"endpoint_identifier_order", "ip,username,auth_username"}, {"unidentified_request_count", "5"}, {"unidentified_request_period", "5"}, {"unidentified_request_prune_interval", "30"}}},
		{"pjsip.conf", "system", []kv{{"type", "system"}, {"timer_t1", "500"}, {"timer_b", "32000"}, {"threadpool_initial_size", "5"}}},
		{"extensions.conf", "from-video", stasis("video")},
	}
	if c.StunServer != "" {
		for i := range s {
			if s[i].file == "rtp.conf" {
				s[i].vars = append(s[i].vars, kv{"stunaddr", c.StunServer})
			}
		}
	}
	return s
}

// Static fills in Asterisk's settings on first run. Sections edited in the panel are left alone;
// only the ARI login and the HTTP address always follow the environment, because the API depends on them.
func Static(ctx context.Context, owner string, c *config.Config) error {
	pool, err := pgxpool.New(ctx, owner)
	if err != nil {
		return err
	}
	defer pool.Close()
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM ast_config_static WHERE filename IN ('ari.conf','http.conf','manager.conf')"); err != nil {
			return err
		}
		for i, s := range staticSections(c) {
			var have bool
			if err := tx.QueryRow(ctx, "SELECT exists(SELECT 1 FROM ast_config_static WHERE filename=$1 AND category=$2)", s.file, s.name).Scan(&have); err != nil {
				return err
			}
			if have {
				continue
			}
			for j, v := range s.vars {
				// Asterisk reads categories in descending cat_metric order.
				if _, err := tx.Exec(ctx, "INSERT INTO ast_config_static(cat_metric,var_metric,filename,category,var_name,var_val) VALUES($1,$2,$3,$4,$5,$6)", 500-i, j, s.file, s.name, v.k, v.v); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO ps_transports(id,protocol,bind,external_media_address,external_signaling_address,local_net,allow_reload)
			VALUES ('transport-udp','udp',$1,nullif($2,''),nullif($2,''),nullif($3,''),'no'),
			       ('transport-tcp','tcp',$1,nullif($2,''),nullif($2,''),nullif($3,''),'no'),
			       ('transport-ws','ws',$1,nullif($2,''),nullif($2,''),nullif($3,''),'no') ON CONFLICT DO NOTHING`, c.SIPBind, c.ExternalIP, c.LocalNet)
		return err
	})
}
