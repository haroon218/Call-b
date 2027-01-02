// Package config reads settings from the environment.
package config

import (
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	Addr, PublicURL                            string
	OwnerDB, AppDB, SysDB, AstDB               string
	SecretKey                                  []byte
	ARIURL, ARIUser, ARIPass                   string
	AsteriskHTTPBind                           string
	AsteriskHTTPPort                           string
	SIPBind, ExternalIP, LocalNet              string
	RTPStart, RTPEnd                           string
	SoundsDir, RecordingsDir, MediaDir         string
	TelegramURL                                string
	GraphURL, GraphVersion                     string
	AIURL, AIKey                               string
	DNSServer                                  string // host:port, empty: the servers of the machine
	AllowPrivateHTTP                           bool
	CORSOrigins                                []string
	CookieSecure                               bool
	TTSCommand                                 string
	StaticDir                                  string
	StunServer, TurnServer, TurnUser, TurnPass string
	TurnSecret                                 string // coturn with use-auth-secret: every browser gets a sign-in of its own
	TrustProxy                                 bool
	CRMTestHost                                string // a stand-in for HubSpot and Zoho in development
	ChatTestHost                               string // for LINE, Viber and RCS
	NetTestHost                                string // and for Google, LinkedIn and TikTok
	// The encrypted phone line for WhatsApp calls.
	SIPDomain, SIPTLSBind, SIPCertDir, SIPCertFrom, SIPCAFile, WASIPHost, WASIPVia string
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func Load() (*Config, error) {
	c := &Config{
		Addr: env("ADDR", ":8080"), PublicURL: strings.TrimRight(env("PUBLIC_URL", "http://localhost:8080"), "/"),
		OwnerDB: os.Getenv("DB_OWNER_URL"), AppDB: os.Getenv("DB_APP_URL"), SysDB: os.Getenv("DB_SYS_URL"), AstDB: os.Getenv("DB_ASTERISK_URL"),
		ARIURL: strings.TrimRight(env("ARI_URL", "http://127.0.0.1:8088"), "/"), ARIUser: env("ARI_USER", "switchyard"), ARIPass: os.Getenv("ARI_PASSWORD"),
		AsteriskHTTPBind: env("ASTERISK_HTTP_BIND", "127.0.0.1"), AsteriskHTTPPort: env("ASTERISK_HTTP_PORT", "8088"),
		SIPBind: env("SIP_BIND", "0.0.0.0:5060"), ExternalIP: os.Getenv("EXTERNAL_IP"), LocalNet: os.Getenv("LOCAL_NET"),
		RTPStart: env("RTP_START", "10000"), RTPEnd: env("RTP_END", "20000"),
		SoundsDir: env("SOUNDS_DIR", "/var/lib/switchyard/sounds"), MediaDir: env("MEDIA_DIR", filepath.Join(filepath.Dir(env("SOUNDS_DIR", "/var/lib/switchyard/sounds")), "media")), RecordingsDir: env("RECORDINGS_DIR", "/var/spool/asterisk/recording"),
		ChatTestHost: strings.TrimRight(os.Getenv("CHAT_TEST_HOST"), "/"),
		TelegramURL:  strings.TrimRight(env("TELEGRAM_API_URL", "https://api.telegram.org"), "/"),
		GraphURL:     strings.TrimRight(env("META_GRAPH_URL", "https://graph.facebook.com"), "/"), GraphVersion: env("META_GRAPH_VERSION", "v27.0"),
		AIURL: os.Getenv("AI_BASE_URL"), AIKey: os.Getenv("ANTHROPIC_API_KEY"),
		DNSServer:        os.Getenv("DNS_SERVER"),
		AllowPrivateHTTP: os.Getenv("ALLOW_PRIVATE_HTTP") == "1", CookieSecure: os.Getenv("COOKIE_INSECURE") != "1",
		TTSCommand: env("TTS_COMMAND", "espeak-ng -v {lang} -s 150 -w {out} --stdin"), StaticDir: os.Getenv("STATIC_DIR"),
		StunServer: os.Getenv("STUN_SERVER"), TurnServer: os.Getenv("TURN_SERVER"), TurnUser: os.Getenv("TURN_USER"), TurnPass: os.Getenv("TURN_PASSWORD"), TurnSecret: os.Getenv("TURN_SECRET"),
		TrustProxy: os.Getenv("TRUST_PROXY") == "1", CRMTestHost: strings.TrimRight(os.Getenv("CRM_TEST_HOST"), "/"), NetTestHost: strings.TrimRight(os.Getenv("NET_TEST_HOST"), "/"),
		SIPDomain: os.Getenv("SIP_DOMAIN"), SIPTLSBind: env("SIP_TLS_BIND", "0.0.0.0:5061"), SIPCertDir: env("SIP_CERT_DIR", filepath.Join(filepath.Dir(env("SOUNDS_DIR", "/var/lib/switchyard/sounds")), "tls")),
		SIPCertFrom: os.Getenv("SIP_CERT_FROM"), SIPCAFile: env("SIP_CA_FILE", "/etc/ssl/certs/ca-certificates.crt"), WASIPHost: env("WHATSAPP_SIP_HOST", "wa.meta.vc"),
		WASIPVia: os.Getenv("WHATSAPP_SIP_VIA"), // another address to reach Meta, such as a SIP proxy
	}
	for _, o := range strings.Split(os.Getenv("CORS_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			c.CORSOrigins = append(c.CORSOrigins, o)
		}
	}
	if c.SIPDomain == "" { // the address of the panel, unless the phone line has its own
		if u, err := url.Parse(c.PublicURL); err == nil {
			c.SIPDomain = u.Hostname()
		}
	}
	key, err := base64.StdEncoding.DecodeString(os.Getenv("SECRET_KEY"))
	if err != nil || len(key) < 32 {
		return nil, errors.New("SECRET_KEY must be at least 32 random bytes in base64 (openssl rand -base64 32)")
	}
	c.SecretKey = key
	for k, v := range map[string]string{"DB_OWNER_URL": c.OwnerDB, "DB_APP_URL": c.AppDB, "DB_SYS_URL": c.SysDB, "DB_ASTERISK_URL": c.AstDB, "ARI_PASSWORD": c.ARIPass} {
		if v == "" {
			return nil, errors.New(k + " is required")
		}
	}
	return c, nil
}
