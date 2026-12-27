package webpush

import (
	"crypto/ecdh"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// The example of RFC 8291, section 5.
func TestSeal(t *testing.T) {
	d, _ := Decode("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw")
	key, err := ecdh.P256().NewPrivateKey(d)
	if err != nil {
		t.Fatal(err)
	}
	salt, _ := Decode("DGv6ra1nlYgDCS1FRnbzlw")
	got, err := seal([]byte("When I grow up, I want to be a watermelon"), "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4", "BTBZMqHH6r4Tts7J_aSIgg", key, salt)
	if err != nil {
		t.Fatal(err)
	}
	const want = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if g := b64.EncodeToString(got); g != want {
		t.Errorf("got  %s\nwant %s", g, want)
	}
}

func TestSign(t *testing.T) {
	pub, priv, err := NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	h, err := Sign("https://push.example.net", "https://crm.example.com", pub, priv, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	tok, ok := strings.CutPrefix(h, "vapid t=")
	tok, k, _ := strings.Cut(tok, ", k=")
	if !ok || k != pub {
		t.Fatal(h)
	}
	c := jwt.MapClaims{}
	raw, _ := Decode(pub)
	key, err := publicKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = jwt.ParseWithClaims(tok, c, func(*jwt.Token) (any, error) { return key, nil }); err != nil || c["aud"] != "https://push.example.net" {
		t.Fatal(err, c)
	}
}

func TestBadKeys(t *testing.T) {
	for _, k := range [][2]string{{"", ""}, {"abc", "BTBZMqHH6r4Tts7J_aSIgg"}, {"BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4", "AAAA"}, {"BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoXAiw4", "BTBZMqHH6r4Tts7J_aSIgg"}} {
		if _, err := Seal([]byte("x"), k[0], k[1]); err == nil {
			t.Error("took", k)
		}
	}
	if _, err := Seal(make([]byte, Most+1), "", ""); err == nil {
		t.Error("too long")
	}
}
