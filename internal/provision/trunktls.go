package provision

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/config"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Encrypted lines to carriers. They share the encrypted line of the platform. A carrier with its own authority gets a line of its own,
// so that no other company trusts that authority.

const tlsMain, tlsOut = "transport-tls", "transport-tls-out"

func trunkTLS(id int64) string { return fmt.Sprintf("transport-tls-t%d", id) }

// ReadCA checks what somebody pasted as the authority of a provider.
func ReadCA(text string) error {
	n, rest := 0, []byte(strings.TrimSpace(text))
	for len(rest) > 0 {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil {
			break
		}
		if b.Type != "CERTIFICATE" {
			return errors.New("Paste only the certificate, never a private key.")
		}
		x, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return errors.New("This certificate cannot be read.")
		}
		if time.Now().After(x.NotAfter) {
			return errors.New("This certificate has expired.")
		}
		n++
	}
	if n == 0 || len(strings.TrimSpace(string(rest))) > 0 {
		return errors.New("Paste the whole text, from BEGIN CERTIFICATE to END CERTIFICATE.")
	}
	if n > 20 {
		return errors.New("At most 20 certificates.")
	}
	return nil
}

// TrunkLine prepares the encrypted line that a trunk needs. It says whether Asterisk has to load it.
func TrunkLine(ctx context.Context, sys *pgxpool.Pool, c *config.Config, id int64) (changed bool, err error) {
	var transport, ca string
	if e := sys.QueryRow(ctx, "SELECT transport,ca FROM trunks WHERE id=$1 AND kind='sip'", id).Scan(&transport, &ca); e != nil || transport != tlsMain || ca == "" {
		if _, err = sys.Exec(ctx, "DELETE FROM ps_transports WHERE id=$1", trunkTLS(id)); err != nil || transport != tlsMain {
			return false, err
		}
		var have bool
		if err = sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM ps_transports WHERE id=ANY($1))", []string{tlsMain, tlsOut}).Scan(&have); err != nil || have {
			return false, err
		}
		return true, addLine(ctx, sys, c, tlsOut, c.SIPCAFile)
	}
	if err = os.MkdirAll(c.SIPCertDir, 0o700); err != nil {
		return false, err
	}
	h := sha256.Sum256([]byte(ca))
	file := filepath.Join(c.SIPCertDir, fmt.Sprintf("ca-t%d-%s.pem", id, hex.EncodeToString(h[:6])))
	if _, e := os.Stat(file); e != nil {
		if err = os.WriteFile(file, []byte(strings.TrimSpace(ca)+"\n"), 0o600); err != nil {
			return false, err
		}
		changed = true
	}
	old, _ := filepath.Glob(filepath.Join(c.SIPCertDir, fmt.Sprintf("ca-t%d-*.pem", id)))
	var now string
	sys.QueryRow(ctx, "SELECT coalesce(ca_list_file,'') FROM ps_transports WHERE id=$1", trunkTLS(id)).Scan(&now)
	if now != file {
		changed, err = true, addLine(ctx, sys, c, trunkTLS(id), file)
	}
	for _, f := range old {
		if f != file && f != now && err == nil {
			os.Remove(f)
		}
	}
	return
}

// addLine adds a line for calls to a carrier. It uses the certificate of the platform when there is one, for carriers that want to see it.
func addLine(ctx context.Context, sys *pgxpool.Pool, c *config.Config, name, ca string) error {
	host, _, err := net.SplitHostPort(c.SIPTLSBind)
	if err != nil {
		host = "0.0.0.0"
	}
	port, _ := strconv.Atoi(SIPPort(c))
	// Each line listens on a port of its own (Asterisk reads 0 as 5061). Nobody has to reach it: answers use the connection that we opened.
	listen := 15061
	if err = sys.QueryRow(ctx, `SELECT coalesce((SELECT substring(bind FROM ':([0-9]+)$')::int FROM ps_transports WHERE id=$1 AND bind ~ ':[1-9][0-9]*$'),
		(SELECT min(p) FROM generate_series(15061,25060) p WHERE NOT EXISTS (SELECT 1 FROM ps_transports WHERE bind LIKE '%:'||p)))`, name).Scan(&listen); err != nil {
		return err
	}
	_, err = sys.Exec(ctx, `INSERT INTO ps_transports(id,protocol,bind,cert_file,priv_key_file,ca_list_file,method,verify_server,verify_client,allow_wildcard_certs,external_media_address,external_signaling_address,external_signaling_port,local_net,allow_reload)
		SELECT $1,'tls',$2,(SELECT cert_file FROM ps_transports WHERE id='transport-tls'),(SELECT priv_key_file FROM ps_transports WHERE id='transport-tls'),$3,'tlsv1_2','yes','no','yes',nullif($4,''),nullif($4,''),CASE WHEN $4<>'' THEN $6::int END,nullif($5,''),'yes'
		ON CONFLICT (id) DO UPDATE SET bind=excluded.bind,ca_list_file=excluded.ca_list_file,cert_file=excluded.cert_file,priv_key_file=excluded.priv_key_file`, name, net.JoinHostPort(host, strconv.Itoa(listen)), ca, c.ExternalIP, c.LocalNet, port)
	return err
}

// CarrierCert is what a carrier showed when we knocked.
type CarrierCert struct {
	Issuer  string    `json:"issuer"`
	Until   time.Time `json:"until"`
	Version string    `json:"version"`
	Names   []string  `json:"names"`
}

// TryCarrier connects to the encrypted port of a carrier and checks its certificate, the way Asterisk does. The error is written for people.
func TryCarrier(ctx context.Context, c *config.Config, dial func(context.Context, string, string) (net.Conn, error), host string, port int, ca string) (*CarrierCert, error) {
	pool := x509.NewCertPool()
	if ca != "" {
		pool.AppendCertsFromPEM([]byte(ca))
	} else {
		if p, err := x509.SystemCertPool(); err == nil {
			pool = p
		}
		if b, e := os.ReadFile(c.SIPCAFile); e == nil {
			pool.AppendCertsFromPEM(b)
		}
	}
	ctx, stop := context.WithTimeout(ctx, 6*time.Second)
	defer stop()
	raw, err := dial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	var con *tls.Conn
	if err == nil {
		defer raw.Close()
		con = tls.Client(raw, &tls.Config{ServerName: host, RootCAs: pool, MinVersion: tls.VersionTLS12})
		if err = con.HandshakeContext(ctx); errors.Is(err, context.DeadlineExceeded) {
			return nil, noTLS(port)
		}
	}
	if err != nil {
		var unknown x509.UnknownAuthorityError
		var name x509.HostnameError
		var bad x509.CertificateInvalidError
		var plain tls.RecordHeaderError
		var dns *net.DNSError
		var alert tls.AlertError
		switch {
		case errors.As(err, &unknown) && ca != "":
			return nil, errors.New("The certificate of the provider was not made by the authority that you entered.")
		case errors.As(err, &unknown):
			return nil, errors.New("The certificate of the provider is not from a known authority. Ask the provider for the certificate of its authority and enter it in the trunk.")
		case errors.As(err, &name):
			return nil, fmt.Errorf("The certificate is not for %s. Use the host name that the provider gives for encrypted calls, not an IP address.", host)
		case errors.As(err, &bad) && bad.Reason == x509.Expired:
			return nil, errors.New("The certificate of the provider has expired.")
		case errors.As(err, &bad):
			return nil, errors.New("The certificate of the provider is not valid.")
		case errors.As(err, &plain), errors.Is(err, io.EOF):
			return nil, noTLS(port)
		case errors.As(err, &alert):
			return nil, errors.New("The provider ended the encrypted connection. It may support only old and unsafe versions of TLS.")
		case errors.As(err, &dns):
			return nil, fmt.Errorf("There is no server with the name %s.", host)
		}
		return nil, fmt.Errorf("Nothing answers at %s on port %d. Check both with the provider.", host, port)
	}
	st := con.ConnectionState()
	x := st.PeerCertificates[0]
	return &CarrierCert{Issuer: first(x.Issuer.CommonName, strings.Join(x.Issuer.Organization, ", ")), Until: x.NotAfter, Version: tls.VersionName(st.Version), Names: x.DNSNames}, nil
}

func noTLS(port int) error {
	return fmt.Errorf("Port %d does not speak TLS. Most providers use 5061 for encrypted calls.", port)
}

func first(l ...string) string {
	for _, s := range l {
		if s != "" {
			return s
		}
	}
	return ""
}
