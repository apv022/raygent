package jobs

import (
	"testing"
	"time"
)

func TestParseAt(t *testing.T) {
	const zone = "America/New_York"
	loc, _ := time.LoadLocation(zone)
	now := time.Date(2026, 12, 23, 14, 10, 0, 0, loc) // a Wednesday
	for in, want := range map[string]string{
		"tomorrow at 9":                 "2026-12-24 09:00",
		"tomorrow":                      "2026-12-24 09:00",
		"tomorrow at 5":                 "2026-12-24 17:00",
		"tomorrow at 05:00":             "2026-12-24 05:00",
		"9:30 pm":                       "2026-12-23 21:30",
		"at 9am":                        "2026-12-24 09:00",
		"3pm":                           "2026-12-23 15:00",
		"1:00":                          "2026-12-24 01:00",
		"today at 17:30":                "2026-12-23 17:30",
		"tonight":                       "2026-12-23 20:00",
		"tonight at 9":                  "2026-12-23 21:00",
		"tomorrow evening":              "2026-12-24 18:00",
		"tomorrow morning at 8":         "2026-12-24 08:00",
		"friday":                        "2026-12-25 09:00",
		"friday 17:30":                  "2026-12-25 17:30",
		"wednesday at 4pm":              "2026-12-23 16:00",
		"wednesday at 1pm":              "2026-12-30 13:00",
		"next wednesday at 4pm":         "2026-12-30 16:00",
		"next week at 10":               "2026-12-30 10:00",
		"the day after tomorrow at 7am": "2026-12-25 07:00",
		"dec 27 9am":                    "2026-12-27 09:00",
		"27 december at 18:00":          "2026-12-27 18:00",
		"january 3rd at 2pm":            "2027-01-03 14:00",
		"Jan 3, 2028 14:00":             "2028-01-03 14:00",
		"noon":                          "2026-12-24 12:00",
		"midnight":                      "2026-12-24 00:00",
		"tonight at midnight":           "2026-12-24 00:00",
		"in 20 minutes":                 "2026-12-23 14:30",
		"20m":                           "2026-12-23 14:30",
		"in 2 hours and 30 minutes":     "2026-12-23 16:40",
		"in half an hour":               "2026-12-23 14:40",
		"in 3 days":                     "2026-12-26 14:10",
		"2026-12-31":                    "2026-12-31 09:00",
		"2026-12-31 08:15":              "2026-12-31 08:15",
		"2026-12-24T17:00:00Z":          "2026-12-24 12:00",
	} {
		got, err := ParseAt(in, zone, now)
		if err != nil || got.Format("2006-01-02 15:04") != want {
			t.Errorf("%q: %v %v, want %s", in, got, err, want)
		}
	}
	for _, in := range []string{"", "soon", "yesterday", "today at 9am", "2026-12-23T09:00:00-05:00", "in a while", "25:00", "13pm", "feb 30", "next", "whenever at 9"} {
		if got, err := ParseAt(in, zone, now); err == nil {
			t.Errorf("%q accepted: %v", in, got)
		}
	}
	if _, err := ParseAt("tomorrow", "Local", now); err == nil {
		t.Error("accepted the machine's own zone")
	}
}

func TestDaylightSaving(t *testing.T) {
	const zone = "America/New_York"
	loc, _ := time.LoadLocation(zone)
	at := func(s string) time.Time { v, _ := time.ParseInLocation("2006-01-02 15:04", s, loc); return v }
	for _, c := range []struct{ now, text, want string }{
		{"2027-03-13 12:00", "tomorrow at 2:30am", "2027-03-14T03:30:00-04:00"}, // skipped
		{"2027-03-13 12:00", "tomorrow at 1:59am", "2027-03-14T01:59:00-05:00"},
		{"2027-03-13 12:00", "in 1 day", "2027-03-14T12:00:00-04:00"},           // the same clock time
		{"2027-03-13 12:00", "in 24 hours", "2027-03-14T13:00:00-04:00"},        // elapsed time
		{"2026-10-31 12:00", "tomorrow at 1:30am", "2026-11-01T01:30:00-04:00"}, // the first of two
	} {
		if got, err := ParseAt(c.text, zone, at(c.now)); err != nil || got.Format(time.RFC3339) != c.want {
			t.Errorf("%s at %s: %v %v, want %s", c.text, c.now, got, err, c.want)
		}
	}
	for _, c := range []struct {
		expr, from string
		want       []string
	}{
		{"30 2 * * *", "2027-03-13 12:00", []string{"2027-03-14T03:30:00-04:00", "2027-03-15T02:30:00-04:00"}},
		{"30 1 * * *", "2026-10-31 12:00", []string{"2026-11-01T01:30:00-04:00", "2026-11-02T01:30:00-05:00"}},
		{"0 7 * * *", "2027-03-13 12:00", []string{"2027-03-14T07:00:00-04:00", "2027-03-15T07:00:00-04:00"}},
		{"30 * * * *", "2026-11-01 00:45", []string{"2026-11-01T01:30:00-04:00", "2026-11-01T01:30:00-05:00", "2026-11-01T02:30:00-05:00"}},
		{"30 * * * *", "2027-03-14 01:00", []string{"2027-03-14T01:30:00-05:00", "2027-03-14T03:30:00-04:00"}},
		{"0 0 * * *", "2026-12-31 23:59", []string{"2027-01-01T00:00:00-05:00"}},
		{"0 9 29 feb *", "2026-01-01 00:00", []string{"2028-02-29T09:00:00-05:00"}},
		{"0 9 * * mon-fri", "2026-12-25 10:00", []string{"2026-12-28T09:00:00-05:00"}},
		{"0 9 * * 7", "2026-12-25 10:00", []string{"2026-12-27T09:00:00-05:00"}},
		{"0 9 1 * mon", "2026-12-25 10:00", []string{"2026-12-28T09:00:00-05:00", "2027-01-01T09:00:00-05:00"}},
		{"*/20 9-10 * * *", "2026-12-25 09:15", []string{"2026-12-25T09:20:00-05:00", "2026-12-25T09:40:00-05:00", "2026-12-25T10:00:00-05:00"}},
		{"@daily", "2026-12-25 09:15", []string{"2026-12-26T00:00:00-05:00"}},
	} {
		n := at(c.from)
		for _, want := range c.want {
			n = cronNext(c.expr, n)
			if n.Format(time.RFC3339) != want {
				t.Errorf("%s from %s: %v, want %s", c.expr, c.from, n, want)
				break
			}
		}
	}
	for _, bad := range []string{"0 9 31 2 *", "60 * * * *", "* * *", "0 24 * * *", "a b c d e", "0 9 * * 8", "0 9 5-1 * *", "*/0 * * * *", ""} {
		if n := cronNext(bad, at("2026-12-25 09:15")); !n.IsZero() {
			t.Errorf("%q gave %v", bad, n)
		}
	}
}

func TestParseEvery(t *testing.T) {
	for in, want := range map[string]string{
		"15 minutes": "15m0s", "every 15m": "15m0s", "2h": "2h0m0s", "hour": "1h0m0s", "hourly": "1h0m0s", "2 days": "48h0m0s",
		"day at 7": "0 7 * * *", "every day at 7:30": "30 7 * * *", "daily": "0 9 * * *", "daily at 18:15": "15 18 * * *", "day": "0 9 * * *", "1 day": "0 9 * * *",
		"morning": "0 9 * * *", "evening at 8": "0 20 * * *", "weekday at 9": "0 9 * * 1-5", "weekdays at 7am": "0 7 * * 1-5", "monday at 10": "0 10 * * 1",
		"monday and thursday at 10": "0 10 * * 1,4", "mondays": "0 9 * * 1", "month on the 1st at 9": "0 9 1 * *", "month": "0 9 1 * *", "weekend at 11": "0 11 * * 0,6",
	} {
		if got, err := ParseEvery(in); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "10s", "sometimes", "blue moon", "month on the 40th", "day at 25:00"} {
		if got, err := ParseEvery(in); err == nil {
			t.Errorf("%q gave %q", in, got)
		}
	}
}
