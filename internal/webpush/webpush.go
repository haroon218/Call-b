// Package webpush seals messages for browsers (RFC 8291) and signs who sends them (RFC 8292).
package webpush

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var b64 = base64.RawURLEncoding

// Most is how many bytes a message may have: push services take 4096 with everything around it.
const Most = 3900

// Decode reads what browsers send, with or without the signs at the end.
func Decode(s string) ([]byte, error) {
	return b64.DecodeString(strings.TrimRight(strings.NewReplacer("+", "-", "/", "_").Replace(strings.TrimSpace(s)), "="))
}

// Check says whether the two keys of a browser can be used.
func Check(p256dh, auth string) error {
	p, err := Decode(p256dh)
	if err == nil {
		_, err = ecdh.P256().NewPublicKey(p)
	}
	a, e := Decode(auth)
	if err != nil || e != nil || len(a) != 16 {
		return errors.New("the keys of the browser are not valid")
	}
	return nil
}

// Seal encrypts a message so that only this browser can read it.
func Seal(msg []byte, p256dh, auth string) ([]byte, error) {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	return seal(msg, p256dh, auth, key, salt)
}

func seal(msg []byte, p256dh, auth string, key *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(msg) > Most {
		return nil, errors.New("the message is too long")
	}
	if err := Check(p256dh, auth); err != nil {
		return nil, err
	}
	to, _ := Decode(p256dh)
	secret, _ := Decode(auth)
	pub, err := ecdh.P256().NewPublicKey(to)
	if err != nil {
		return nil, err
	}
	shared, err := key.ECDH(pub)
	if err != nil {
		return nil, err
	}
	mine := key.PublicKey().Bytes()
	ikm, err := hkdf.Key(sha256.New, shared, secret, "WebPush: info\x00"+string(to)+string(mine), 32)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	c, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(c)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Write(salt)
	binary.Write(&out, binary.BigEndian, uint32(4096))
	out.WriteByte(byte(len(mine)))
	out.Write(mine)
	return g.Seal(out.Bytes(), nonce, append(bytes.Clone(msg), 2), nil), nil
}

func publicKey(b []byte) (*ecdsa.PublicKey, error) {
	return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), b)
}

// NewKeys makes the pair of keys by which push services know a sender.
func NewKeys() (public, private string, err error) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return b64.EncodeToString(k.PublicKey().Bytes()), b64.EncodeToString(k.Bytes()), nil
}

// Sign is the Authorization header for one push service. Contact is an address of the sender, https: or mailto:.
func Sign(service, contact, public, private string, now time.Time) (string, error) {
	d, err := Decode(private)
	if err != nil {
		return "", err
	}
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), d)
	if err != nil {
		return "", err
	}
	t, err := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{"aud": service, "exp": now.Add(12 * time.Hour).Unix(), "sub": contact}).SignedString(key)
	if err != nil {
		return "", err
	}
	return "vapid t=" + t + ", k=" + public, nil
}
