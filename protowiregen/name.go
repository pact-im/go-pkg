package protowiregen

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// commonInitialisms matches Go's standard initialism set (copied from
// plumb/internal/emit/name.go, plus OK for proto enums such as STATUS_CODE_OK).
var commonInitialisms = map[string]bool{
	"ACL": true, "API": true, "ASCII": true, "CPU": true, "CSS": true,
	"DNS": true, "EOF": true, "GUID": true, "HTML": true, "HTTP": true,
	"HTTPS": true, "ID": true, "IP": true, "JSON": true, "LHS": true,
	"OK": true, "QPS": true, "RAM": true, "RHS": true, "RPC": true,
	"SLA": true, "SMTP": true, "SQL": true, "SSH": true, "TCP": true,
	"TLS": true, "TTL": true, "UDP": true, "UI": true, "UID": true,
	"UUID": true, "URI": true, "URL": true, "UTF8": true, "VM": true,
	"XML": true, "XMPP": true, "XSRF": true, "XSS": true,
}

const maxInitialismLen = 5

func formatIdent(pascal string, exported bool) string {
	if exported {
		return pascal
	}
	return lowerCamel(pascal)
}

// goIdent converts a proto identifier (snake_case, UPPER_SNAKE_CASE, or
// PascalCase) into idiomatic Go PascalCase.
func goIdent(s string) string {
	if !strings.ContainsRune(s, '_') {
		if s == "" {
			return ""
		}
		if upper := strings.ToUpper(s); commonInitialisms[upper] {
			return upper
		}
		if isAllUpperWord(s) {
			s = strings.ToLower(s)
		}
		r, size := utf8.DecodeRuneInString(s)
		return string(unicode.ToUpper(r)) + s[size:]
	}
	var b strings.Builder
	b.Grow(len(s))
	for p := range strings.SplitSeq(s, "_") {
		if p == "" {
			continue
		}
		if upper := strings.ToUpper(p); commonInitialisms[upper] {
			b.WriteString(upper)
			continue
		}
		lower := strings.ToLower(p)
		r, size := utf8.DecodeRuneInString(lower)
		b.WriteRune(unicode.ToUpper(r))
		b.WriteString(lower[size:])
	}
	return b.String()
}

// lowerCamel lowercases the first word of an identifier while preserving
// camelCase: User -> user, HTTPServer -> httpServer, XMLHTTPRequest -> xmlHTTPRequest.
func lowerCamel(s string) string {
	n := firstWordLen(s)
	return strings.ToLower(s[:n]) + s[n:]
}

func firstWordLen(s string) int {
	if a := leadingInitialism(s); a != "" {
		return len(a)
	}
	count, lastUpper := 0, 0
	for i, c := range s {
		if !unicode.IsUpper(c) {
			if count > 1 && unicode.IsLower(c) {
				return lastUpper
			}
			return i
		}
		count++
		lastUpper = i
	}
	return len(s)
}

func leadingInitialism(s string) string {
	if len(s) < 2 || !isASCIIUpper(s[0]) || !isASCIIUpper(s[1]) {
		return ""
	}
	for n := min(maxInitialismLen, len(s)); n >= 2; n-- {
		cand := s[:n]
		if !commonInitialisms[cand] {
			continue
		}
		if rest := s[n:]; rest == "" || startsUpper(rest) {
			return cand
		}
	}
	return ""
}

func isASCIIUpper(b byte) bool {
	return b >= 'A' && b <= 'Z'
}

func startsUpper(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsUpper(r)
}

func isAllUpperWord(s string) bool {
	hasUpper := false
	for _, r := range s {
		if unicode.IsLower(r) {
			return false
		}
		if unicode.IsUpper(r) {
			hasUpper = true
		}
	}
	return hasUpper
}
