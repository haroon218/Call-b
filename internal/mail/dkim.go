package mail

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Signature is the key that proves that an email comes from a domain (DKIM).
type Signature struct {
	Domain, Selector string
	Key              *rsa.PrivateKey
}

// NewKey makes a key. The first text is secret, the second one belongs into the DNS.
func NewKey() (secret, public string, err error) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", "", err
	}
	pub, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(x509.MarshalPKCS1PrivateKey(k)), base64.StdEncoding.EncodeToString(pub), nil
}

func ReadKey(secret string) (*rsa.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(secret)
	if err != nil {
		return nil, err
	}
	return x509.ParsePKCS1PrivateKey(b)
}

var signed = []string{"from", "to", "cc", "reply-to", "subject", "date", "message-id", "in-reply-to", "references", "mime-version", "content-type", "auto-submitted", "list-unsubscribe", "list-unsubscribe-post"}

func squeeze(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' || r == '\n' }), " ")
}

func relaxedBody(b []byte) []byte {
	var out bytes.Buffer
	empty := 0
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\r\n"), "\r\n") {
		lead := ""
		if len(l) > 0 && (l[0] == ' ' || l[0] == '\t') {
			lead = " "
		}
		if l = strings.Join(strings.FieldsFunc(l, func(r rune) bool { return r == ' ' || r == '\t' }), " "); l == "" {
			empty++
			continue
		}
		out.WriteString(strings.Repeat("\r\n", empty) + lead + l + "\r\n")
		empty = 0
	}
	return out.Bytes()
}

// Sign puts the signature in front of a ready email (RFC 6376, rsa-sha256, relaxed).
func (s *Signature) Sign(raw []byte, at time.Time) ([]byte, error) {
	head, body, ok := bytes.Cut(raw, []byte("\r\n\r\n"))
	if !ok {
		return nil, errors.New("this is not an email")
	}
	have := map[string]string{}
	name := ""
	for _, l := range strings.Split(string(head), "\r\n") {
		if l != "" && (l[0] == ' ' || l[0] == '\t') {
			have[name] += l
			continue
		}
		k, v, _ := strings.Cut(l, ":")
		name = strings.ToLower(strings.TrimSpace(k))
		have[name] = v
	}
	var names []string
	var over strings.Builder
	for _, k := range signed {
		if v, ok := have[k]; ok {
			names = append(names, k)
			over.WriteString(k + ":" + squeeze(v) + "\r\n")
		}
	}
	bh := sha256.Sum256(relaxedBody(body))
	line := fmt.Sprintf("v=1; a=rsa-sha256; c=relaxed/relaxed; d=%s; s=%s; t=%d; h=%s; bh=%s; b=", s.Domain, s.Selector, at.Unix(), strings.Join(names, ":"), base64.StdEncoding.EncodeToString(bh[:]))
	over.WriteString("dkim-signature:" + line)
	sum := sha256.Sum256([]byte(over.String()))
	sig, err := rsa.SignPKCS1v15(nil, s.Key, crypto.SHA256, sum[:])
	if err != nil {
		return nil, err
	}
	b := base64.StdEncoding.EncodeToString(sig)
	var out bytes.Buffer
	out.WriteString("DKIM-Signature: " + strings.Replace(line, "; h=", ";\r\n h=", 1))
	for len(b) > 70 {
		out.WriteString(b[:70] + "\r\n ")
		b = b[70:]
	}
	out.WriteString(b + "\r\n")
	out.Write(raw)
	return out.Bytes(), nil
}
