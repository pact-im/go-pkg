package httptraces

import (
	"net/url"
	"strings"
	"testing"
)

func FuzzRedactURL(f *testing.F) {
	f.Add("https://example.com/path?a=1&b=2")
	f.Add("https://alice:secret@example.com/dl?a=1&sig=s1&%73ig=s2&X-Amz-Signature=s3")
	f.Add("http://example.com/?%ZZ=1&flag&sig=tok&")
	f.Add("https://user@example.com/p")

	f.Fuzz(func(t *testing.T, raw string) {
		u, err := url.Parse(raw)
		if err != nil {
			return
		}
		got := redactURL(u)
		if u.User != nil {
			if pw, ok := u.User.Password(); ok && pw != "" && pw != "REDACTED" {
				if strings.Contains(got, ":"+pw+"@") {
					t.Fatalf("password leaked in redactURL(%q) = %q", raw, got)
				}
			}
		}
		q1 := redactQuery(u.RawQuery)
		q2 := redactQuery(q1)
		if q1 != q2 {
			t.Fatalf("redactQuery not idempotent: %q -> %q -> %q", u.RawQuery, q1, q2)
		}
	})
}

func FuzzRouteFromPattern(f *testing.F) {
	f.Add("")
	f.Add("/")
	f.Add("GET /users/{id}")
	f.Add("GET example.com/users/{id}")
	f.Add("example.com")

	f.Fuzz(func(t *testing.T, pattern string) {
		got := routeFromPattern(pattern)
		if got == "" {
			if strings.IndexByte(pattern, '/') >= 0 {
				t.Fatalf("routeFromPattern(%q) = empty despite slash", pattern)
			}
			return
		}
		if got[0] != '/' || !strings.HasSuffix(pattern, got) {
			t.Fatalf("routeFromPattern(%q) = %q, invalid route", pattern, got)
		}
	})
}
