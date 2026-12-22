package tools

import (
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/apv022/raygent/internal/learn"
)

func (c WebConfig) sensitive(s string) bool {
	decoded, _ := url.QueryUnescape(s)
	for _, v := range []string{s, decoded} {
		if learn.Sensitive(v) || c.Redactor != nil && c.Redactor.String(v) != v {
			return true
		}
	}
	return false
}

// Match locally after extraction. Never transmit the focus phrase.
func excerpt(page, focus string) string {
	match := regexp.MustCompile("(?i)" + regexp.QuoteMeta(focus)).FindStringIndex(page)
	if match == nil {
		return "[no literal match in retrieved text]"
	}
	start, end := max(0, match[0]-400), min(len(page), match[1]+1000)
	for start > 0 && !utf8.RuneStart(page[start]) {
		start--
	}
	return strings.ToValidUTF8(page[start:end], "�")
}
