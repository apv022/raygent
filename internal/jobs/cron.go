package jobs

import (
	"strconv"
	"strings"
	"time"
)

// Numeric five-field cron. Iterate actual instants, so nonexistent local
// minutes are skipped and a repeated clock hour has distinct occurrences.
func cronNext(expr string, after time.Time) time.Time {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return time.Time{}
	}
	var match [5]uint64
	for i, hi := range []int{59, 23, 31, 12, 6} {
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
					return time.Time{}
				}
				step = n
			}
			first, last := lo, hi
			if base != "*" {
				a, b, span := strings.Cut(base, "-")
				var err error
				first, err = strconv.Atoi(a)
				if err != nil {
					return time.Time{}
				}
				if span {
					last, err = strconv.Atoi(b)
					if err != nil {
						return time.Time{}
					}
				} else if !stepped {
					last = first
				}
			}
			if first < lo || last > hi || first > last {
				return time.Time{}
			}
			for n := first; n <= last; n += step {
				match[i] |= 1 << n
			}
		}
	}
	hit := func(i, n int) bool { return match[i]&(1<<n) != 0 }
	deadline := after.AddDate(8, 0, 0)
	for t := after.Truncate(time.Minute).Add(time.Minute); t.Before(deadline); {
		day, weekday := hit(2, t.Day()), hit(4, int(t.Weekday()))
		valid := day && weekday
		if fields[2] != "*" && fields[4] != "*" {
			valid = day || weekday
		}
		if !valid || !hit(3, int(t.Month())) {
			if t.Hour() < 20 {
				t = t.Add(time.Hour)
				continue
			}
		} else if hit(1, t.Hour()) && hit(0, t.Minute()) {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}
