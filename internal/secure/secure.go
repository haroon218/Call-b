// Package secure holds password hashing, encryption, tokens and TOTP.
package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

// Box encrypts secrets at rest and derives independent keys from one master key.
type Box struct {
	aead   cipher.AEAD
	master []byte
}

func NewBox(master []byte) (*Box, error) {
	b := &Box{master: master}
	blk, err := aes.NewCipher(b.Derive("secrets-at-rest"))
	if err != nil {
		return nil, err
	}
	b.aead, err = cipher.NewGCM(blk)
	return b, err
}

func (b *Box) Derive(purpose string) []byte {
	k, err := hkdf.Key(sha256.New, b.master, nil, "switchyard/"+purpose, 32)
	if err != nil {
		panic(err)
	}
	return k
}

func (b *Box) Seal(plain string) string {
	if plain == "" {
		return ""
	}
	nonce := make([]byte, b.aead.NonceSize())
	rand.Read(nonce)
	return base64.StdEncoding.EncodeToString(b.aead.Seal(nonce, nonce, []byte(plain), nil))
}

func (b *Box) Open(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", errors.New("bad ciphertext")
	}
	n := b.aead.NonceSize()
	p, err := b.aead.Open(nil, raw[:n], raw[n:], nil)
	return string(p), err
}

const (
	argonTime, argonMem, argonThreads = 2, 64 * 1024, 2
)

var argonSlots = make(chan struct{}, 4) // caps memory used by parallel logins

func HashPassword(pw string) string {
	argonSlots <- struct{}{}
	defer func() { <-argonSlots }()
	salt := make([]byte, 16)
	rand.Read(salt)
	h := argon2.IDKey([]byte(pw), salt, argonTime, argonMem, argonThreads, 32)
	e := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMem, argonTime, argonThreads, e.EncodeToString(salt), e.EncodeToString(h))
}

func CheckPassword(hash, pw string) bool {
	argonSlots <- struct{}{}
	defer func() { <-argonSlots }()
	p := strings.Split(hash, "$")
	if len(p) != 6 {
		return false
	}
	var m, t uint32
	var th uint8
	if _, err := fmt.Sscanf(p[3], "m=%d,t=%d,p=%d", &m, &t, &th); err != nil {
		return false
	}
	salt, e1 := base64.RawStdEncoding.DecodeString(p[4])
	want, e2 := base64.RawStdEncoding.DecodeString(p[5])
	if e1 != nil || e2 != nil {
		return false
	}
	return subtle.ConstantTimeCompare(want, argon2.IDKey([]byte(pw), salt, t, m, th, uint32(len(want)))) == 1
}

// PasswordProblem returns a sentence that says what is wrong, or "".
func PasswordProblem(pw string) string {
	if len(pw) < 10 {
		return "Use at least 10 characters."
	}
	if len(pw) > 200 {
		return "Use at most 200 characters."
	}
	seen := map[rune]bool{}
	for _, r := range pw {
		seen[r] = true
	}
	if len(seen) < 5 {
		return "Use more varied characters."
	}
	return ""
}

func Token(bytes int) string {
	b := make([]byte, bytes)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Hex is random too, with only 0-9 and a-f.
func Hex(bytes int) string {
	b := make([]byte, bytes)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func SHA(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

func HMACHex(key string, body []byte) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func HMACBase64(key string, body []byte) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write(body)
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

func Equal(a, b string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func NewTOTPSecret() string {
	b := make([]byte, 20)
	rand.Read(b)
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}

func TOTPAt(secret string, step int64) string {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if err != nil {
		return ""
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	s := m.Sum(nil)
	o := s[len(s)-1] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(s[o:o+4])&0x7fffffff)%1000000)
}

// CheckTOTP returns the matched time step (0 = no match). Callers store it so that a code works only once.
func CheckTOTP(secret, code string, now time.Time, lastStep int64) int64 {
	step := now.Unix() / 30
	for _, s := range []int64{step - 1, step, step + 1} {
		if s > lastStep && Equal(TOTPAt(secret, s), code) {
			return s
		}
	}
	return 0
}
