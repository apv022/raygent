package jobs

import (
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"time"
)

var cronNames = strings.NewReplacer("jan", "1", "feb", "2", "mar", "3", "apr", "4", "may", "5", "jun", "6", "jul", "7", "aug", "8", "sep", "9", "oct", "10", "nov", "11", "dec", "12")
var cronDays = strings.NewReplacer("sun", "0", "mon", "1", "tue", "2", "wed", "3", "thu", "4", "fri", "5", "sat", "6")
var cronShort = map[string]string{"@hourly": "0 * * * *", "@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@weekly": "0 0 * * 0", "@monthly": "0 0 1 * *", "@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *"}

// cronFields parses five-field cron: lists, ranges, steps, month and day names, 7 as Sunday.
func cronFields(expr string) (match [5]uint64, anyDay, anyWeekday, anyHour, ok bool) {
	expr = strings.ToLower(strings.TrimSpace(expr))
	if s := cronShort[expr]; s != "" {
		expr = s
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return
	}
	fields[3], fields[4] = cronNames.Replace(fields[3]), cronDays.Replace(fields[4])
	for i, hi := range []int{59, 23, 31, 12, 7} {
		lo := 0
		if i == 2 || i == 3 {
			lo = 1
		}
		for _, part := range strings.Split(fields[i], ",") {
			base, stepText, stepped := strings.Cut(part, "/")
			step := 1
			if stepped {
				n, e := strconv.Atoi(stepText)
				if e != nil || n < 1 || n > hi+1 {
					return
				}
				step = n
			}
			first, last := lo, hi
			if i == 4 {
				last = 6
			}
			if base != "*" {
				a, b, span := strings.Cut(base, "-")
				var err error
				if first, err = strconv.Atoi(a); err != nil {
					return
				}
				last = hi
				if span {
					if last, err = strconv.Atoi(b); err != nil {
						return
					}
				} else if !stepped {
					last = first
				}
			}
			if first < lo || last > hi || first > last {
				return
			}
			for n := first; n <= last; n += step {
				match[i] |= 1 << n
			}
		}
	}
	if match[4]&(1<<7) != 0 {
		match[4] = match[4]&^(1<<7) | 1
	}
	return match, strings.HasPrefix(fields[2], "*"), strings.HasPrefix(fields[4], "*"), strings.HasPrefix(fields[1], "*"), true
}

// cronNext is the first occurrence after `after`, in its location, or zero when there is none.
//
// A line with a fixed hour names a clock time: it happens once on every matching day, so a time
// skipped by daylight saving runs right after the gap and a repeated one runs the first time.
// A line with a wildcard hour names a rhythm and follows real elapsed time, as in cron.
func cronNext(expr string, after time.Time) time.Time {
	match, anyDay, anyWeekday, anyHour, ok := cronFields(expr)
	if !ok {
		return time.Time{}
	}
	hit := func(i, n int) bool { return match[i]&(1<<n) != 0 }
	loc := after.Location()
	y, mo, d := after.Date()
	// Start a day early: a shifted time can belong to the day before.
	for i := -1; i < 366*8+3; i++ {
		noon := time.Date(y, mo, d+i, 12, 0, 0, 0, time.UTC)
		if !hit(3, int(noon.Month())) {
			continue
		}
		day, weekday := hit(2, noon.Day()), hit(4, int(noon.Weekday()))
		if valid := day && weekday || !anyDay && !anyWeekday && (day || weekday); !valid {
			continue
		}
		var at []time.Time
		if anyHour {
			// Every real minute of the local day, repeated hours included.
			start, end := wallTime(noon.Year(), noon.Month(), noon.Day(), 0, 0, 0, loc), wallTime(noon.Year(), noon.Month(), noon.Day()+1, 0, 0, 0, loc)
			t := start
			if after.After(start) {
				t = after.Truncate(time.Minute)
			}
			for ; t.Before(end); t = t.Add(time.Minute) {
				l := t.In(loc)
				if t.After(after) && hit(1, l.Hour()) && hit(0, l.Minute()) {
					return l
				}
			}
			continue
		}
		for h := range 24 {
			for mi := match[0]; hit(1, h) && mi != 0; mi &= mi - 1 {
				at = append(at, wallTime(noon.Year(), noon.Month(), noon.Day(), h, bits.TrailingZeros64(mi), 0, loc))
			}
		}
		slices.SortFunc(at, time.Time.Compare)
		for _, t := range at {
			if t.After(after) {
				return t
			}
		}
	}
	return time.Time{}
}
