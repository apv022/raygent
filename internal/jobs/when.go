package jobs

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Times as people say them, resolved in the owner's zone. A clock time that the zone skips
// (spring forward) moves to the same distance after the gap. One that happens twice (fall
// back) means its first occurrence.

// wallTime is the instant when clocks in loc show this date and time. It normalises
// overflowing fields the way time.Date does.
func wallTime(y int, mo time.Month, d, h, mi, s int, loc *time.Location) time.Time {
	want := time.Date(y, mo, d, h, mi, s, 0, time.UTC)
	_, before := want.Add(-26 * time.Hour).In(loc).Zone()
	_, after := want.Add(26 * time.Hour).In(loc).Zone()
	var best time.Time
	for _, off := range []int{before, after} {
		t := want.Add(-time.Duration(off) * time.Second).In(loc)
		if sameWall(t, want) && (best.IsZero() || t.Before(best)) {
			best = t
		}
	}
	if best.IsZero() { // in the gap
		best = want.Add(-time.Duration(before) * time.Second).In(loc)
	}
	return best
}

func sameWall(a, b time.Time) bool {
	return a.Year() == b.Year() && a.YearDay() == b.YearDay() && a.Hour() == b.Hour() && a.Minute() == b.Minute() && a.Second() == b.Second()
}

var errWhen = errors.New(`say when, for example "tomorrow at 9", "friday 17:30", "in 20 minutes" or an RFC3339 time`)

var weekdays = map[string]time.Weekday{"sun": 0, "sunday": 0, "mon": 1, "monday": 1, "tue": 2, "tues": 2, "tuesday": 2, "wed": 3, "wednesday": 3,
	"thu": 4, "thur": 4, "thurs": 4, "thursday": 4, "fri": 5, "friday": 5, "sat": 6, "saturday": 6}
var months = map[string]time.Month{"jan": 1, "january": 1, "feb": 2, "february": 2, "mar": 3, "march": 3, "apr": 4, "april": 4, "may": 5, "jun": 6, "june": 6,
	"jul": 7, "july": 7, "aug": 8, "august": 8, "sep": 9, "sept": 9, "september": 9, "oct": 10, "october": 10, "nov": 11, "november": 11, "dec": 12, "december": 12}

var clockWord = regexp.MustCompile(`^(\d{1,2})(?::(\d{2}))?(?::(\d{2}))?(am|pm|a\.m\.|p\.m\.)?$`)
var dayNumber = regexp.MustCompile(`^(\d{1,2})(st|nd|rd|th)?$`)

func location(zone string) (*time.Location, error) {
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "" || zone == "Local" {
		return nil, errors.New("use an IANA time zone such as America/Vancouver")
	}
	return loc, nil
}

// ParseAt resolves one moment after now, in zone.
func ParseAt(text, zone string, now time.Time) (time.Time, error) {
	loc, err := location(zone)
	if err != nil {
		return time.Time{}, err
	}
	now = now.In(loc)
	text = strings.TrimSpace(text)
	future := func(t time.Time) (time.Time, error) {
		if !t.After(now) {
			return time.Time{}, fmt.Errorf("%s is already past (it is %s)", t.Format("Mon 2006-01-02 15:04 MST"), now.Format("Mon 2006-01-02 15:04 MST"))
		}
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return future(t.In(loc))
	}
	for _, f := range []string{"2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(f, text); err == nil {
			return future(wallTime(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), loc))
		}
	}
	low := strings.ToLower(strings.NewReplacer(",", " ", " o'clock", "").Replace(text))
	if rest, ok := strings.CutPrefix(low, "in "); ok || regexp.MustCompile(`^\d+\s*(s|m|h|d|w|min|sec|hour|day|week)`).MatchString(low) && !strings.Contains(low, ":") {
		if t, err := addSpan(now, rest); err == nil {
			return future(t)
		}
		if ok {
			return time.Time{}, errWhen
		}
	}
	words := strings.Fields(low)
	if len(words) == 0 || len(words) > 9 {
		return time.Time{}, errWhen
	}

	y, mo, d := now.Date()
	dayGiven, timeGiven := false, false
	h, mi, sec := 9, 0, 0
	pmGuess, endOfDay := false, false
	weekday, next := time.Weekday(-1), false
	monthGiven, yearGiven := false, false
	for i := 0; i < len(words); i++ {
		w := words[i]
		if t, err := time.Parse(time.DateOnly, w); err == nil {
			y, mo, d = t.Date()
			dayGiven, yearGiven = true, true
			continue
		}
		if wd, ok := weekdays[w]; ok {
			weekday, dayGiven = wd, true
			continue
		}
		if m, ok := months[w]; ok {
			mo, monthGiven, dayGiven = m, true, true
			// The day of the month stands before or after the month.
			if i+1 < len(words) {
				if n := dayNumber.FindStringSubmatch(words[i+1]); n != nil {
					d, _ = strconv.Atoi(n[1])
					i++
					if i+1 < len(words) && len(words[i+1]) == 4 {
						if yy, err := strconv.Atoi(words[i+1]); err == nil {
							y, yearGiven = yy, true
							i++
						}
					}
					continue
				}
			}
			if i > 0 {
				if n := dayNumber.FindStringSubmatch(words[i-1]); n != nil {
					d, _ = strconv.Atoi(n[1])
					continue
				}
			}
			return time.Time{}, errWhen
		}
		switch w {
		case "at", "on", "this", "the", "of", "sharp", "coming":
			continue
		case "next":
			next = true
			continue
		case "week":
			if !next {
				return time.Time{}, errWhen
			}
			d, dayGiven = d+7, true
			continue
		case "today":
			dayGiven = true
			continue
		case "tomorrow":
			d, dayGiven = d+1, true
			continue
		case "day": // the day after tomorrow
			if strings.Join(words[i:min(i+3, len(words))], " ") == "day after tomorrow" {
				d, dayGiven = d+2, true
				i += 2
				continue
			}
			return time.Time{}, errWhen
		case "tonight":
			dayGiven = true
			if !timeGiven {
				h, mi, timeGiven = 20, 0, true
			}
			pmGuess = true
			continue
		case "morning":
			if !timeGiven {
				h, mi, timeGiven = 9, 0, true
			}
			continue
		case "afternoon", "evening", "night":
			if !timeGiven {
				h, mi, timeGiven = map[string]int{"afternoon": 15, "evening": 18, "night": 20}[w], 0, true
			} else if h < 12 {
				h += 12
			}
			pmGuess = true
			continue
		case "noon", "midday":
			h, mi, timeGiven, endOfDay = 12, 0, true, false
			continue
		case "midnight":
			h, mi, timeGiven, endOfDay = 0, 0, true, true
			continue
		}
		if m := clockWord.FindStringSubmatch(w); m != nil {
			// "27 december": a number that a month follows is a date.
			if i+1 < len(words) && months[words[i+1]] != 0 && m[2] == "" && m[4] == "" {
				continue
			}
			ap := strings.ReplaceAll(m[4], ".", "")
			if ap == "" && i+1 < len(words) && (words[i+1] == "am" || words[i+1] == "pm" || words[i+1] == "a.m." || words[i+1] == "p.m.") {
				ap = strings.ReplaceAll(words[i+1], ".", "")
				i++
			}
			hh, _ := strconv.Atoi(m[1])
			mm, _ := strconv.Atoi(m[2])
			ss, _ := strconv.Atoi(m[3])
			if hh > 23 || mm > 59 || ss > 59 || ap != "" && (hh < 1 || hh > 12) {
				return time.Time{}, errWhen
			}
			switch {
			case ap == "pm" && hh < 12, ap == "" && pmGuess && hh < 12, ap == "" && m[2] == "" && hh >= 1 && hh <= 6:
				hh += 12 // "at 5" is the afternoon; write 05:00 for the morning
			case ap == "am" && hh == 12:
				hh = 0
			}
			h, mi, sec, timeGiven, endOfDay = hh, mm, ss, true, false
			continue
		}
		if dayNumber.MatchString(w) && i+1 < len(words) && (months[words[i+1]] != 0 || words[i+1] == "of") {
			continue
		}
		return time.Time{}, errWhen
	}
	if !dayGiven && !timeGiven {
		return time.Time{}, errWhen
	}
	at := func(y int, mo time.Month, d int) time.Time {
		if endOfDay {
			d++
		}
		return wallTime(y, mo, d, h, mi, sec, loc)
	}
	if monthGiven && (d < 1 || d > time.Date(y, mo+1, 0, 0, 0, 0, 0, time.UTC).Day()) {
		return time.Time{}, errors.New("that month has no such day")
	}
	switch {
	case weekday >= 0:
		d += (int(weekday) - int(now.Weekday()) + 7) % 7
		if t := at(y, mo, d); t.After(now) && !(next && weekday == now.Weekday()) {
			return t, nil
		}
		return at(y, mo, d+7), nil
	case monthGiven && !yearGiven:
		if t := at(y, mo, d); t.After(now) {
			return t, nil
		}
		return at(y+1, mo, d), nil
	case !dayGiven:
		if t := at(y, mo, d); t.After(now) {
			return t, nil
		}
		return at(y, mo, d+1), nil
	}
	return future(at(y, mo, d))
}

var spanPart = regexp.MustCompile(`^(\d+(?:\.\d+)?|an?|one|two|three|four|five|six|seven|eight|nine|ten|half an?)\s*(seconds?|secs?|s|minutes?|mins?|m|hours?|hrs?|h|days?|d|weeks?|w)\b\s*(?:and\s+)?`)
var numberWords = map[string]float64{"a": 1, "an": 1, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10, "half a": 0.5, "half an": 0.5}

// span reads "2 hours and 30 minutes", "1h30m" or "3 days" as calendar days plus a duration.
func span(text string) (days int, d time.Duration, err error) {
	text = strings.ToLower(strings.TrimSpace(text))
	if v, e := time.ParseDuration(text); e == nil {
		return 0, v, nil
	}
	if text == "" {
		return 0, 0, errWhen
	}
	for text != "" {
		m := spanPart.FindStringSubmatch(text)
		if m == nil {
			return 0, 0, errWhen
		}
		n, ok := numberWords[m[1]]
		if !ok {
			n, _ = strconv.ParseFloat(m[1], 64)
		}
		if n > 100000 {
			return 0, 0, errWhen
		}
		switch m[2][0] {
		case 's':
			d += time.Duration(n * float64(time.Second))
		case 'm':
			d += time.Duration(n * float64(time.Minute))
		case 'h':
			d += time.Duration(n * float64(time.Hour))
		case 'd', 'w':
			if m[2][0] == 'w' {
				n *= 7
			}
			days += int(n)
			d += time.Duration((n - float64(int(n))) * float64(24*time.Hour))
		}
		text = strings.TrimSpace(text[len(m[0]):])
	}
	return days, d, nil
}

// addSpan adds days on the calendar, keeping the clock time, and the rest as elapsed time.
func addSpan(now time.Time, text string) (time.Time, error) {
	days, d, err := span(text)
	if err != nil {
		return time.Time{}, err
	}
	if days > 0 {
		y, mo, day := now.Date()
		now = wallTime(y, mo, day+days, now.Hour(), now.Minute(), now.Second(), now.Location())
	}
	return now.Add(d), nil
}

const minInterval = time.Minute

// ParseEvery turns a repetition in words into an interval ("15m0s") or a five-field cron line.
// "every day at 7" is a clock time and follows daylight saving, so it becomes cron.
func ParseEvery(text string) (string, error) {
	bad := errors.New(`say how often, for example "15 minutes", "day at 7:00", "weekday at 9", "monday at 10" or "month on the 1st at 9"`)
	low := strings.ToLower(strings.TrimSpace(text))
	low = strings.TrimSpace(strings.TrimPrefix(low, "every "))
	low = map[string]string{"hour": "1h", "hourly": "1h", "minute": "1m", "daily": "day", "weekly": "monday"}[low] + map[bool]string{true: low}[!in(low, "hour", "hourly", "minute", "daily", "weekly")]
	low = strings.Replace(low, "daily ", "day ", 1)
	if days, d, err := span(low); err == nil {
		d += time.Duration(days) * 24 * time.Hour
		if days == 1 && d == 24*time.Hour {
			return "0 9 * * *", nil
		}
		if d < minInterval || d > 366*24*time.Hour {
			return "", errors.New("repeat at most once a minute and at least once a year")
		}
		return d.Truncate(time.Second).String(), nil
	}
	dayPart, clock, has := strings.Cut(low, " at ")
	if !has {
		if f := strings.Fields(low); len(f) > 1 && clockWord.MatchString(f[len(f)-1]) {
			clock = f[len(f)-1]
			dayPart = strings.Join(f[:len(f)-1], " ")
		} else {
			clock = "9:00"
		}
	}
	t, err := ParseAt("tomorrow at "+clock, "UTC", time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	if err != nil {
		return "", bad
	}
	hm := fmt.Sprintf("%d %d", t.Minute(), t.Hour())
	dayPart = strings.TrimSpace(strings.NewReplacer(",", " ", " and ", " ", "/", " ").Replace(dayPart))
	switch dayPart {
	case "day", "morning", "evening", "night", "afternoon":
		if !has && dayPart != "day" {
			hm = map[string]string{"morning": "0 9", "evening": "0 18", "night": "0 20", "afternoon": "0 15"}[dayPart]
		} else if (dayPart == "evening" || dayPart == "night" || dayPart == "afternoon") && t.Hour() < 12 {
			hm = fmt.Sprintf("%d %d", t.Minute(), t.Hour()+12)
		}
		return hm + " * * *", nil
	case "weekday", "weekdays", "workday", "work day":
		return hm + " * * 1-5", nil
	case "weekend", "weekends", "weekend day":
		return hm + " * * 0,6", nil
	}
	if rest, ok := strings.CutPrefix(dayPart, "month"); ok {
		day := 1
		rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "on the"))
		if rest != "" {
			m := dayNumber.FindStringSubmatch(rest)
			if m == nil {
				return "", bad
			}
			day, _ = strconv.Atoi(m[1])
		}
		if day < 1 || day > 31 {
			return "", bad
		}
		return fmt.Sprintf("%s %d * *", hm, day), nil
	}
	var days []string
	for _, w := range strings.Fields(dayPart) {
		wd, ok := weekdays[strings.TrimSuffix(w, "s")]
		if !ok {
			if wd, ok = weekdays[w]; !ok {
				return "", bad
			}
		}
		days = append(days, strconv.Itoa(int(wd)))
	}
	if len(days) == 0 {
		return "", bad
	}
	return hm + " * * " + strings.Join(days, ","), nil
}

func in(s string, list ...string) bool {
	for _, x := range list {
		if s == x {
			return true
		}
	}
	return false
}
