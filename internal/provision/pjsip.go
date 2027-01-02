package provision

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net"
	"regexp"
	"strings"

	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const Realm = "asterisk"

var (
	hostRe  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	codecRe = regexp.MustCompile(`^(ulaw|alaw|g722|opus|gsm|g726|g729|ilbc|speex)(,(ulaw|alaw|g722|opus|gsm|g726|g729|ilbc|speex))*$`)
	userRe  = regexp.MustCompile(`^[A-Za-z0-9_.+@-]*$`)
	numRe   = regexp.MustCompile(`^\+?[0-9]*$`)
)

func ValidHost(h string) bool    { return hostRe.MatchString(h) || net.ParseIP(h) != nil }
func ValidCodecs(c string) bool  { return codecRe.MatchString(c) }
func ValidSIPUser(u string) bool { return userRe.MatchString(u) }
func ValidNumber(n string) bool  { return numRe.MatchString(n) }
func ValidIPs(list string) bool {
	for _, p := range strings.Split(list, ",") {
		p = strings.TrimSpace(p)
		if _, _, err := net.ParseCIDR(p); err != nil && net.ParseIP(p) == nil {
			return false
		}
	}
	return true
}

func ExtEndpoint(company int64, number string) string { return fmt.Sprintf("c%dx%s", company, number) }
func DeskEndpoint(company, id int64) string           { return fmt.Sprintf("c%dd%d", company, id) }
func LampContext(company int64) string                { return fmt.Sprintf("lamps-%d", company) }
func TrunkEndpoint(id int64) string                   { return fmt.Sprintf("t%d", id) }

func digest(user, pass string) string {
	h := md5.Sum([]byte(user + ":" + Realm + ":" + pass))
	return hex.EncodeToString(h[:])
}

func plain(s string) string { // safe inside a quoted caller ID
	return strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`"<>\;`, r) {
			return -1
		}
		return r
	}, s)
}

func drop(ctx context.Context, tx pgx.Tx, ep string) error {
	for _, t := range []string{"ps_endpoints", "ps_auths", "ps_aors", "ps_registrations", "ps_endpoint_id_ips"} {
		if _, err := tx.Exec(ctx, "DELETE FROM "+t+" WHERE id=$1", ep); err != nil {
			return err
		}
	}
	return nil
}

// Extension writes (or removes) the PJSIP rows of one extension.
func Extension(ctx context.Context, sys *pgxpool.Pool, box *secure.Box, id int64) error {
	return pgx.BeginFunc(ctx, sys, func(tx pgx.Tx) error {
		var company int64
		var number, name, kind, sec string
		var old *string
		var on bool
		err := tx.QueryRow(ctx, "SELECT company_id,number,name,kind,secret_enc,endpoint_id,enabled FROM extensions WHERE id=$1", id).Scan(&company, &number, &name, &kind, &sec, &old, &on)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		ep := ExtEndpoint(company, number)
		if old != nil {
			if err = drop(ctx, tx, *old); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(ctx, "UPDATE extensions SET endpoint_id=$2 WHERE id=$1", id, ep); err != nil || !on {
			return err
		}
		pass, err := box.Open(sec)
		if err != nil {
			return err
		}
		if pass == "" {
			pass = secure.Token(18) // unusable until the softphone asks for a login
		}
		if err = drop(ctx, tx, ep); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO ps_auths(id,auth_type,username,md5_cred,realm) VALUES($1,'md5',$1,$2,$3)", ep, digest(ep, pass), Realm); err != nil {
			return err
		}
		max, web, codecs := 3, "no", "ulaw,alaw,g722"
		if kind == "webrtc" {
			max, web, codecs = 1, "yes", "opus,ulaw,alaw"
		}
		if _, err = tx.Exec(ctx, "INSERT INTO ps_aors(id,max_contacts,remove_existing,qualify_frequency,qualify_timeout,default_expiration,maximum_expiration,minimum_expiration) VALUES($1,$2,'yes',30,5,120,600,60)", ep, max); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO ps_endpoints(id,aors,auth,context,disallow,allow,webrtc,direct_media,rtp_symmetric,force_rport,rewrite_contact,dtmf_mode,accountcode,callerid,allow_transfer,identify_by,rtp_timeout,rtp_timeout_hold,rtcp_mux,ice_support,device_state_busy_at)
			VALUES($1,$1,$1,'from-extension','all',$2,$3,'no','yes','yes','yes','rfc4733',$4,$5,'no','username',60,600,$3,$3,1)`,
			ep, codecs, web, fmt.Sprint(company), fmt.Sprintf(`"%s" <%s>`, plain(name), number))
		if err == nil && kind == "sip" {
			err = deskRights(ctx, tx, company, ep)
		}
		return err
	})
}

// deskRights lets a real phone use its transfer button and its lamps.
func deskRights(ctx context.Context, tx pgx.Tx, company int64, ep string) error {
	if _, err := tx.Exec(ctx, "UPDATE ps_endpoints SET allow_transfer='yes',allow_subscribe='yes',subscribe_context=$2,set_var='TRANSFER_CONTEXT=desk-transfer' WHERE id=$1", ep, LampContext(company)); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "INSERT INTO ast_config_static(cat_metric,var_metric,filename,category,var_name,var_val) SELECT 100000+$1::int,0,'extensions.conf',$2::text,'exten',$3::text WHERE NOT EXISTS (SELECT 1 FROM ast_config_static WHERE filename='extensions.conf' AND category=$2::text)",
		company, LampContext(company), "_[*0-9].,hint,Stasis:"+LampContext(company)+"-${EXTEN}")
	return err
}

// Desk writes (or removes) the PJSIP rows of one desk phone. Every phone signs in as itself, so people can change places without a change on the phone.
func Desk(ctx context.Context, sys *pgxpool.Pool, box *secure.Box, id int64) error {
	return pgx.BeginFunc(ctx, sys, func(tx pgx.Tx) error {
		var company int64
		var name, sec string
		var on bool
		err := tx.QueryRow(ctx, "SELECT company_id,name,secret_enc,enabled FROM desk_phones WHERE id=$1", id).Scan(&company, &name, &sec, &on)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		ep := DeskEndpoint(company, id)
		if err = drop(ctx, tx, ep); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE desk_phones SET endpoint_id=$2 WHERE id=$1", id, ep); err != nil || !on {
			return err
		}
		pass, err := box.Open(sec)
		if err != nil {
			return err
		}
		if pass == "" {
			pass = secure.Token(18)
		}
		if _, err = tx.Exec(ctx, "INSERT INTO ps_auths(id,auth_type,username,md5_cred,realm) VALUES($1,'md5',$1,$2,$3)", ep, digest(ep, pass), Realm); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO ps_aors(id,max_contacts,remove_existing,qualify_frequency,qualify_timeout,default_expiration,maximum_expiration,minimum_expiration) VALUES($1,1,'yes',30,5,120,600,60)", ep); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO ps_endpoints(id,aors,auth,context,disallow,allow,direct_media,rtp_symmetric,force_rport,rewrite_contact,dtmf_mode,accountcode,callerid,identify_by,rtp_timeout,rtp_timeout_hold,device_state_busy_at)
			VALUES($1,$1,$1,'from-extension','all','g722,ulaw,alaw','no','yes','yes','yes','rfc4733',$2,$3,'username',60,600,1)`, ep, fmt.Sprint(company), fmt.Sprintf(`"%s" <0>`, plain(name))); err != nil {
			return err
		}
		return deskRights(ctx, tx, company, ep)
	})
}

// Web lets the browser of one visitor make calls. It can only reach the server, which knows where the call belongs.
func Web(ctx context.Context, sys *pgxpool.Pool, company int64, ep, name, number, pass string) error {
	return pgx.BeginFunc(ctx, sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO ps_auths(id,auth_type,username,md5_cred,realm) VALUES($1,'md5',$1,$2,$3)", ep, digest(ep, pass), Realm); err != nil {
			return err
		}
		if number == "" {
			number = "anonymous"
		}
		_, err := tx.Exec(ctx, `INSERT INTO ps_endpoints(id,auth,context,disallow,allow,webrtc,direct_media,rtp_symmetric,force_rport,rewrite_contact,dtmf_mode,accountcode,callerid,allow_transfer,identify_by,rtp_timeout,rtp_timeout_hold,rtcp_mux,ice_support)
			VALUES($1,$1,'from-web','all','opus,ulaw,alaw','yes','no','yes','yes','yes','rfc4733',$2,$3,'no','username',30,600,'yes','yes')`, ep, fmt.Sprint(company), fmt.Sprintf(`"%s" <%s>`, plain(name), number))
		return err
	})
}

// Video lets one person into one video room, with the pictures of up to max others.
func Video(ctx context.Context, sys *pgxpool.Pool, company int64, ep, name, pass string, max int) error {
	return pgx.BeginFunc(ctx, sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO ps_auths(id,auth_type,username,md5_cred,realm) VALUES($1,'md5',$1,$2,$3)", ep, digest(ep, pass), Realm); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO ps_endpoints(id,auth,context,disallow,allow,webrtc,direct_media,rtp_symmetric,force_rport,rewrite_contact,dtmf_mode,accountcode,callerid,allow_transfer,identify_by,rtp_timeout,rtp_timeout_hold,rtcp_mux,ice_support,max_audio_streams,max_video_streams)
			VALUES($1,$1,'from-video','all','opus,vp8,h264','yes','no','yes','yes','yes','rfc4733',$2,$3,'no','username',60,600,'yes','yes',1,$4)`, ep, fmt.Sprint(company), fmt.Sprintf(`"%s" <video>`, plain(name)), max)
		return err
	})
}

// SetPassword gives an extension a new SIP password. Asterisk uses it for the next registration.
func SetPassword(ctx context.Context, sys *pgxpool.Pool, box *secure.Box, ext int64, ep, pass string) error {
	if _, err := sys.Exec(ctx, "UPDATE extensions SET secret_enc=$2 WHERE id=$1", ext, box.Seal(pass)); err != nil {
		return err
	}
	_, err := sys.Exec(ctx, "UPDATE ps_auths SET md5_cred=$2 WHERE id=$1", ep, digest(ep, pass))
	return err
}

// Remove deletes the PJSIP rows of an endpoint.
func Remove(ctx context.Context, sys *pgxpool.Pool, ep string) error {
	return pgx.BeginFunc(ctx, sys, func(tx pgx.Tx) error { return drop(ctx, tx, ep) })
}

// Trunk writes (or removes) the PJSIP rows of one trunk.
// HearsFax is true for a trunk t that has a number for calls on which faxes may come too. Asterisk then listens for the tone of a fax machine.
const HearsFax = `EXISTS (SELECT 1 FROM numbers n JOIN trunks o ON o.id=n.trunk_id WHERE n.fax_line_id IS NOT NULL AND (o.id=t.id OR o.host=t.host))`

func Trunk(ctx context.Context, sys *pgxpool.Pool, box *secure.Box, id int64) error {
	ep := TrunkEndpoint(id)
	return pgx.BeginFunc(ctx, sys, func(tx pgx.Tx) error {
		if err := drop(ctx, tx, ep); err != nil {
			return err
		}
		var company *int64
		var host, mode, user, sec, transport, codecs, ips, cid, media string
		var port int
		var on, t38 bool
		err := tx.QueryRow(ctx, `SELECT company_id,host,port,mode,username,secret_enc,transport,codecs,match_ips,caller_id,enabled,media,
			CASE WHEN transport<>'transport-tls' THEN transport WHEN ca<>'' THEN 'transport-tls-t'||id WHEN EXISTS (SELECT 1 FROM ps_transports p WHERE p.id='transport-tls') THEN transport ELSE 'transport-tls-out' END,t38
			FROM trunks WHERE id=$1`, id).Scan(&company, &host, &port, &mode, &user, &sec, &transport, &codecs, &ips, &cid, &on, &media, &transport, &t38)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE trunks SET endpoint_id=$2 WHERE id=$1", id, ep); err != nil || !on {
			return err
		}
		pass, err := box.Open(sec)
		if err != nil {
			return err
		}
		uri := fmt.Sprintf("sip:%s:%d", host, port)
		if transport == "transport-tcp" { // a plain semicolon would start a new value for Asterisk
			uri += "^3Btransport=tcp"
		} else if strings.HasPrefix(transport, tlsMain) {
			uri += "^3Btransport=tls"
		}
		secret, maybe := "no", "no" // keys for the sound travel in the signalling, so they are only worth something when that is encrypted
		if strings.HasPrefix(transport, tlsMain) && media != "plain" {
			secret, maybe = "sdes", map[bool]string{true: "yes", false: "no"}[media == "srtp_maybe"]
		}
		acct, auth := "", ""
		if company != nil {
			acct = fmt.Sprint(*company)
		}
		if user != "" {
			auth = ep
			if _, err = tx.Exec(ctx, "INSERT INTO ps_auths(id,auth_type,username,password) VALUES($1,'userpass',$2,$3)", ep, user, pass); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(ctx, "INSERT INTO ps_aors(id,contact,qualify_frequency,qualify_timeout) VALUES($1,$2,60,5)", ep, uri); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO ps_endpoints(id,transport,aors,outbound_auth,context,disallow,allow,direct_media,rtp_symmetric,force_rport,rewrite_contact,dtmf_mode,accountcode,allow_transfer,identify_by,from_user,from_domain,trust_id_inbound,rtp_timeout,send_pai,media_encryption,media_encryption_optimistic,t38_udptl,t38_udptl_ec,t38_udptl_nat,fax_detect,fax_detect_timeout)
			VALUES($1,$2,$1,nullif($3,''),'from-trunk','all',$4,'no','yes','yes','no','rfc4733',nullif($5,''),'no','ip',nullif($6,''),$7,'yes',120,'yes',$8,$9,$10,'redundancy','yes',(SELECT CASE WHEN `+HearsFax+` THEN 'yes' ELSE 'no' END FROM trunks t WHERE t.id=$11),60)`,
			ep, transport, auth, codecs, acct, user, host, secret, maybe, map[bool]string{true: "yes", false: "no"}[t38], id); err != nil {
			return err
		}
		if ips == "" {
			ips = host
		}
		if _, err = tx.Exec(ctx, "INSERT INTO ps_endpoint_id_ips(id,endpoint,match,srv_lookups) VALUES($1,$1,$2,'no')", ep, ips); err != nil {
			return err
		}
		if mode == "register" {
			_, err = tx.Exec(ctx, `INSERT INTO ps_registrations(id,transport,outbound_auth,server_uri,client_uri,contact_user,retry_interval,forbidden_retry_interval,expiration,max_retries,line,endpoint)
				VALUES($1,$2,$1,$3,$4,$5,30,300,600,100000,'yes',$1)`, ep, transport, uri, fmt.Sprintf("sip:%s@%s:%d", user, host, port), user)
		}
		return err
	})
}
