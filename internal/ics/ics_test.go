package ics

import (
	"strings"
	"testing"
	"time"
)

func TestWriteRead(t *testing.T) {
	at := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	b := Write("REQUEST", "Mine; and, more", []Event{{UID: "a@x", Title: "Müller, Söhne; " + strings.Repeat("ü", 60) + "\nEND:VEVENT", From: at, To: at.Add(30 * time.Minute), Host: "A \"B\"\r\nX:1", HostMail: "a@x.test", GuestMail: "g@x.test"}}, at)
	for _, l := range strings.Split(string(b), "\r\n") {
		if len(l) > 75 {
			t.Errorf("line of %d bytes", len(l))
		}
	}
	if strings.Count(string(b), "\r\nEND:VEVENT\r\n") != 1 || strings.Contains(string(b), "\r\nX:1") {
		t.Error("a title or a name can write lines of its own")
	}
	l, err := Busy(b, time.UTC, at.Add(-time.Hour), at.Add(time.Hour))
	if err != nil || len(l) != 1 || !l[0].From.Equal(at) || !strings.HasPrefix(l[0].Title, "Müller, Söhne; ü") {
		t.Fatal(l, err)
	}
}

func TestRepeat(t *testing.T) {
	pk, _ := time.LoadLocation("Asia/Karachi")
	from, to := time.Date(2026, 12, 1, 0, 0, 0, 0, pk), time.Date(2027, 2, 1, 0, 0, 0, 0, pk)
	n := func(lines string) string {
		l, err := Busy([]byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:1\r\n"+strings.ReplaceAll(lines, "\n", "\r\n")+"\r\nBEGIN:VALARM\r\nDTSTART:20200101T000000Z\r\nEND:VALARM\r\nEND:VEVENT\r\nEND:VCALENDAR"), pk, from, to)
		if err != nil {
			t.Fatal(err)
		}
		s := []string{}
		for _, e := range l {
			s = append(s, e.From.In(pk).Format("0102-15"))
		}
		return strings.Join(s, " ")
	}
	for in, want := range map[string]string{
		"DTSTART;TZID=Asia/Karachi:20261221T100000\nDTEND;TZID=Asia/Karachi:20261221T110000\nRRULE:FREQ=WEEKLY;BYDAY=MO,WE;COUNT=4\nEXDATE;TZID=Asia/Karachi:20261223T100000":         "1221-10 1228-10 1230-10",
		"DTSTART:20260105T050000Z\nDURATION:PT1H\nRRULE:FREQ=WEEKLY;INTERVAL=2;UNTIL=20261222T235959Z":                                                                                "1207-10 1221-10",
		"DTSTART;TZID=\"Pakistan Standard Time\":20250131T090000\nDURATION:PT30M\nRRULE:FREQ=MONTHLY":                                                                                 "1231-09 0131-09",
		"DTSTART;TZID=Asia/Karachi:20250131T090000\nDURATION:PT30M\nRRULE:FREQ=MONTHLY;BYDAY=-1FR":                                                                                    "1225-09 0129-09",
		"DTSTART;TZID=Asia/Karachi:20250131T090000\nDURATION:PT30M\nRRULE:FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=1":                                                               "1201-09 0101-09",
		"DTSTART;VALUE=DATE:20201225\nDTEND;VALUE=DATE:20201226\nRRULE:FREQ=YEARLY":                                                                                                   "1225-00",
		"DTSTART;VALUE=DATE:20261220\nTRANSP:TRANSPARENT":                                                                                                                             "",
		"DTSTART:20261220T050000Z\nDURATION:PT1H\nSTATUS:CANCELLED":                                                                                                                   "",
		"DTSTART:20261230T050000Z\nDURATION:PT1H\nRRULE:FREQ=DAILY;COUNT=3\nEND:VEVENT\nBEGIN:VEVENT\nUID:1\nRECURRENCE-ID:20261231T050000Z\nDTSTART:20261231T080000Z\nDURATION:PT1H": "1230-10 1231-13 0101-10",
	} {
		if g := n(in); g != want {
			t.Errorf("%q\n got %s\nwant %s", in, g, want)
		}
	}
	if _, err := Busy([]byte("<html>"), pk, from, to); err == nil {
		t.Error("a web page is not a calendar")
	}
}
