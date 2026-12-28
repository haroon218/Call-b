package provision

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ── the line of a WhatsApp number ──

// WALine is what Asterisk needs to know about one WhatsApp number. The name of its endpoint is the number,
// because Meta signs in with it and all its calls come from the same addresses.
type WALine struct {
	Trunk, Company int64
	Number         string // digits
	Password       string // made by Meta
	Host           string // wa.meta.vc
	Via            string // where to send calls, when not to the host itself
	Domain         string // our name, as registered with Meta
}

// SetWALine writes the PJSIP rows of a WhatsApp line. The password is stored as digests only.
func SetWALine(ctx context.Context, tx pgx.Tx, w WALine) error {
	if err := DropWALine(ctx, tx, w.Number); err != nil {
		return err
	}
	hash := func(realm string) string {
		h := md5.Sum([]byte(w.Number + ":" + realm + ":" + w.Password))
		return hex.EncodeToString(h[:])
	}
	if _, err := tx.Exec(ctx, "INSERT INTO ps_auths(id,auth_type,username,md5_cred,realm) VALUES($1,'md5',$1,$2,$3),($4,'md5',$1,$5,$6)", w.Number, hash(Realm), Realm, w.Number+"-out", hash(w.Host), w.Host); err != nil {
		return err
	}
	// Asterisk splits realtime values at a semicolon; ^3B is how it is written there.
	if _, err := tx.Exec(ctx, "INSERT INTO ps_aors(id,contact) VALUES($1,$2)", w.Number, "sip:"+w.Host+"^3Btransport=tls"); err != nil {
		return err
	}
	proxy := ""
	if w.Via != "" {
		proxy = "sip:" + w.Via + "^3Btransport=tls^3Blr"
	}
	// Meta refuses re-INVITEs and wants its Contact and Record-Route headers back unchanged. Keys travel inside the encrypted signalling (SDES).
	_, err := tx.Exec(ctx, `INSERT INTO ps_endpoints(id,transport,aors,auth,outbound_auth,context,disallow,allow,direct_media,rtp_symmetric,force_rport,rewrite_contact,media_use_received_transport,media_encryption,rtcp_mux,ice_support,timers,
			dtmf_mode,accountcode,allow_transfer,identify_by,from_user,from_domain,send_pai,send_rpid,send_connected_line,rtp_timeout,outbound_proxy)
		VALUES($1,'transport-tls',$1,$1,$2,'from-trunk','all','opus,alaw,ulaw','no','yes','yes','no','yes','sdes','yes','no','no','rfc4733',$3,'no','auth_username',$4,$5,'no','no','no',120,nullif($6,''))`,
		w.Number, w.Number+"-out", fmt.Sprint(w.Company), "+"+w.Number, w.Domain, proxy)
	if err == nil {
		_, err = tx.Exec(ctx, "UPDATE trunks SET endpoint_id=$2 WHERE id=$1", w.Trunk, w.Number)
	}
	return err
}

func DropWALine(ctx context.Context, tx pgx.Tx, number string) error {
	if number == "" {
		return nil
	}
	if err := drop(ctx, tx, number); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "DELETE FROM ps_auths WHERE id=$1", number+"-out")
	return err
}

// ── the encrypted phone line ──

// Cert is a certificate with its key, checked.
type Cert struct {
	Chain, Key []byte
	Names      []string
	Issuer     string
	NotAfter   time.Time
	Print      string
}

// ReadCert checks that a certificate, its key and the name belong together.
func ReadCert(chain, key []byte, domain string) (*Cert, error) {
	p, err := tls.X509KeyPair(chain, key)
	if err != nil {
		return nil, errors.New("The certificate and the key do not belong together, or one of them is damaged.")
	}
	x, err := x509.ParseCertificate(p.Certificate[0])
	if err != nil {
		return nil, errors.New("The certificate cannot be read.")
	}
	h := sha256.Sum256(append(append([]byte{}, chain...), key...))
	c := &Cert{Chain: chain, Key: key, Names: x.DNSNames, Issuer: x.Issuer.CommonName, NotAfter: x.NotAfter, Print: hex.EncodeToString(h[:6])}
	if domain != "" && x.VerifyHostname(domain) != nil {
		return c, fmt.Errorf("The certificate is for %s, not for %s.", strings.Join(x.DNSNames, ", "), domain)
	}
	if time.Now().After(x.NotAfter) {
		return c, errors.New("The certificate has expired.")
	}
	return c, nil
}

// FindCert looks for the certificate of a name below a folder, in the way Caddy and Certbot store them. The newest one wins.
func FindCert(dir, domain string) (chain, key []byte, err error) {
	type pair struct{ crt, key string }
	best, at := pair{}, time.Time{}
	try := func(p pair) {
		if st, e := os.Stat(p.crt); e == nil && st.ModTime().After(at) {
			if _, e = os.Stat(p.key); e == nil {
				best, at = p, st.ModTime()
			}
		}
	}
	filepath.WalkDir(dir, func(path string, d os.DirEntry, e error) error {
		if e == nil && !d.IsDir() && d.Name() == domain+".crt" {
			try(pair{path, strings.TrimSuffix(path, ".crt") + ".key"})
		}
		return nil
	})
	try(pair{filepath.Join(dir, "live", domain, "fullchain.pem"), filepath.Join(dir, "live", domain, "privkey.pem")})
	try(pair{filepath.Join(dir, "fullchain.pem"), filepath.Join(dir, "privkey.pem")})
	if best.crt == "" {
		return nil, nil, fmt.Errorf("There is no certificate for %s in the folder of the web server.", domain)
	}
	if chain, err = os.ReadFile(best.crt); err == nil {
		key, err = os.ReadFile(best.key)
	}
	return
}

// UseCert stores the files where Asterisk reads them and points the transport to them. It says whether Asterisk has to load them.
func UseCert(ctx context.Context, sys *pgxpool.Pool, c *config.Config, x *Cert) (changed bool, err error) {
	if err = os.MkdirAll(c.SIPCertDir, 0o700); err != nil {
		return false, err
	}
	crt, key := filepath.Join(c.SIPCertDir, "sip-"+x.Print+".crt"), filepath.Join(c.SIPCertDir, "sip-"+x.Print+".key")
	for f, b := range map[string][]byte{crt: x.Chain, key: x.Key} {
		if _, e := os.Stat(f); e != nil {
			if err = os.WriteFile(f, b, 0o600); err != nil {
				return false, err
			}
		}
	}
	tag, err := sys.Exec(ctx, `INSERT INTO ps_transports(id,protocol,bind,cert_file,priv_key_file,ca_list_file,method,verify_server,verify_client,external_media_address,external_signaling_address,local_net,allow_reload,allow_wildcard_certs)
		VALUES('transport-tls','tls',$1,$2,$3,$4,'tlsv1_2','yes','no',nullif($5,''),nullif($5,''),nullif($6,''),'yes','yes')
		ON CONFLICT (id) DO UPDATE SET bind=excluded.bind,cert_file=excluded.cert_file,priv_key_file=excluded.priv_key_file,ca_list_file=excluded.ca_list_file,external_media_address=excluded.external_media_address,external_signaling_address=excluded.external_signaling_address,local_net=excluded.local_net
		WHERE (ps_transports.bind,ps_transports.cert_file,ps_transports.ca_list_file,coalesce(ps_transports.external_media_address,''),coalesce(ps_transports.local_net,'')) IS DISTINCT FROM (excluded.bind,excluded.cert_file,excluded.ca_list_file,coalesce(excluded.external_media_address,''),coalesce(excluded.local_net,''))`,
		c.SIPTLSBind, crt, key, c.SIPCAFile, c.ExternalIP, c.LocalNet)
	if err != nil {
		return false, err
	}
	if _, err = sys.Exec(ctx, "UPDATE ps_transports SET cert_file=$1,priv_key_file=$2 WHERE id LIKE 'transport-tls-%'", crt, key); err != nil { // the lines to carriers show the same one
		return false, err
	}
	// Files of older certificates are not needed any more.
	old, _ := filepath.Glob(filepath.Join(c.SIPCertDir, "sip-*"))
	for _, f := range old {
		if st, e := os.Stat(f); f != crt && f != key && e == nil && time.Since(st.ModTime()) > 24*time.Hour {
			os.Remove(f)
		}
	}
	return tag.RowsAffected() > 0, nil
}

// SIPPort is the port of the encrypted line.
func SIPPort(c *config.Config) string {
	if _, p, err := net.SplitHostPort(c.SIPTLSBind); err == nil {
		return p
	}
	return "5061"
}

// TryTLS connects to our own encrypted line the way Meta does and checks the certificate against the public authorities.
func TryTLS(ctx context.Context, c *config.Config, domain, host string) error {
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if b, e := os.ReadFile(c.SIPCAFile); e == nil {
		pool.AppendCertsFromPEM(b)
	}
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: &tls.Config{ServerName: domain, RootCAs: pool, MinVersion: tls.VersionTLS12}}
	con, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, SIPPort(c)))
	if err != nil {
		return err
	}
	return con.Close()
}
