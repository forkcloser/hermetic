package fetch

import (
	"net/http"
	"slices"
	"strings"
)

// following is the target of the first link of a response whose relation is
// "next", or nothing. A response lists its links in one header or in several,
// each link its target between angle brackets, then its parameters.
func following(header http.Header) string {
	for _, links := range header.Values("Link") {
		for {
			before, rest, opened := strings.Cut(links, "<")
			target, rest, closed := strings.Cut(rest, ">")

			if !opened || !closed || strings.Trim(before, " \t,") != "" {
				break
			}

			var parameters string

			parameters, links, _ = unquoted(rest, ',')

			if related(parameters, "next") {
				return target
			}
		}
	}

	return ""
}

// unquoted cuts text at the first separator that no quoted string holds.
func unquoted(text string, separator byte) (before, after string, found bool) {
	quoted := false

	for index := 0; index < len(text); index++ {
		switch {
		case quoted && text[index] == '\\':
			index++
		case text[index] == '"':
			quoted = !quoted
		case text[index] == separator && !quoted:
			return text[:index], text[index+1:], true
		}
	}

	return text, "", false
}

// related reports whether a link's parameters give it a relation: rel, whose
// value is one relation or several between quotes, in any case.
func related(parameters, relation string) bool {
	for more := true; more; {
		var parameter string

		parameter, parameters, more = unquoted(parameters, ';')

		name, value, _ := strings.Cut(parameter, "=")
		if !strings.EqualFold(strings.TrimSpace(name), "rel") {
			continue
		}

		// The first rel is the link's: one that follows it is ignored.
		return slices.ContainsFunc(strings.Fields(strings.Trim(strings.TrimSpace(value), `"`)), func(one string) bool {
			return strings.EqualFold(one, relation)
		})
	}

	return false
}
