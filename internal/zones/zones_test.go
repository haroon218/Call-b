package zones

import (
	"testing"
	"time"
)

func TestOf(t *testing.T) {
	for phone, want := range map[string]string{"923005551000": "Asia/Karachi", "12125550100": "America/New_York", "13105550100": "America/Los_Angeles", "+442079460000": "Europe/London", "971501234567": "Asia/Dubai", "919812345678": "Asia/Calcutta", "18005550100": "", "": "", "101": ""} {
		if got := Of(phone); got != want {
			t.Errorf("%s is in %q, want %q", phone, got, want)
		}
	}
	for _, z := range All() {
		for _, x := range Split(z, "UTC") {
			if _, err := time.LoadLocation(x); err != nil {
				t.Errorf("zone %q: %v", x, err)
			}
		}
	}
}

func TestMain_(t *testing.T) {
	for phone, want := range map[string]string{"447700900123": "Europe/London", "923001234567": "Asia/Karachi", "": "UTC"} {
		if got := Main(Of(phone), "UTC"); got != want {
			t.Errorf("%s: %s, want %s", phone, got, want)
		}
	}
}
