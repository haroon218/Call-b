package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestMetaHours(t *testing.T) {
	now := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC) // already the 25th in Karachi
	h, note := metaHours("Asia/Karachi", map[string][][2]string{
		"1": {{"09:00", "24:00"}},
		"2": {{"08:00", "10:00"}, {"10:00", "12:00"}, {"13:00", "15:00"}, {"16:00", "18:00"}},
		"7": {{"22:00", "02:00"}},
		"9": {{"01:00", "02:00"}},
	}, []string{"12-25", "12-24", "2026-12-20", "2027-02-01", "02-30"}, now)
	b, _ := json.Marshal(h)
	for _, want := range []string{
		`{"close_time":"0200","day_of_week":"MONDAY","open_time":"0000"}`, `{"close_time":"2359","day_of_week":"MONDAY","open_time":"0900"}`,
		`{"close_time":"1200","day_of_week":"TUESDAY","open_time":"0800"}`, `{"close_time":"1800","day_of_week":"TUESDAY","open_time":"1300"}`,
		`{"close_time":"2359","day_of_week":"SUNDAY","open_time":"2200"}`, "2026-12-25", "2027-12-24", "2027-02-01",
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %s in %s", want, b)
		}
	}
	for _, not := range []string{"2026-12-24", "2026-12-20", "02-30", "WEDNESDAY"} {
		if strings.Contains(string(b), not) {
			t.Errorf("%s in %s", not, b)
		}
	}
	if note == "" {
		t.Error("three times a day need a note")
	}
}
