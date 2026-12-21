package pgxtraces

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxQuerySummaryLen = 128

const (
	sqlIdentChar uint8 = 1 << iota
	sqlSimpleDelim
	sqlWordByte
)

var sqlCharTable = func() [256]uint8 {
	var t [256]uint8
	for c := byte('a'); c <= 'z'; c++ {
		t[c] |= sqlIdentChar | sqlWordByte
	}
	for c := byte('A'); c <= 'Z'; c++ {
		t[c] |= sqlIdentChar | sqlWordByte
	}
	for c := byte('0'); c <= '9'; c++ {
		t[c] |= sqlIdentChar | sqlWordByte
	}
	t['_'] |= sqlIdentChar | sqlWordByte
	t['$'] |= sqlWordByte
	t['.'] |= sqlIdentChar
	t['-'] |= sqlIdentChar

	for _, c := range []byte{
		' ', '\t', '\n', '\r', '\f', '\v',
		'(', ')', '[', ']', ',', ';', '\'', '"', '|',
		'+', '-', '*', '/', '=', '<', '>', '!', '~', '@', '#', '%', '^', '&', '?', ':',
	} {
		t[c] |= sqlSimpleDelim
	}
	return t
}()

// equalFoldASCII reports whether s equals upper (an ASCII uppercase constant)
// under ASCII case folding, avoiding Unicode decoding in strings.EqualFold.
func equalFoldASCII(s, upper string) bool {
	if len(s) != len(upper) {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if c != upper[i] {
			return false
		}
	}
	return true
}

// SQLCQueryName extracts a sqlc-style query name from leading SQL line comments
// of the form "-- name: <Ident> ...".
//
// Leading non-matching "--" comments are skipped until the first non-comment
// token. Valid names contain only [A-Za-z0-9_.-] and are at most 128 bytes.
// It returns "" if no valid name comment is present. Pass it to
// [Tracer.WithQuerySummary] to populate db.query.summary.
func SQLCQueryName(_ context.Context, sql string) string {
	s := sql
	for {
		s = trimLeftSpace(s)
		if !strings.HasPrefix(s, "--") {
			return ""
		}
		line, rest, hasNL := strings.Cut(s[2:], "\n")
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), "name:"); ok {
			after = strings.TrimSpace(after)
			if i := strings.IndexAny(after, " \t\r"); i >= 0 {
				after = after[:i]
			}
			if isQueryIdent(after) {
				return after
			}
		}
		if !hasNL {
			return ""
		}
		s = rest
	}
}

func isQueryIdent(s string) bool {
	if len(s) == 0 || len(s) > maxQuerySummaryLen {
		return false
	}
	for i := range len(s) {
		if sqlCharTable[s[i]]&sqlIdentChar == 0 {
			return false
		}
	}
	return true
}

// parseSQL extracts the uppercased SQL operation verb and, for common
// single-target statements (SELECT/DELETE ... FROM <table>, INSERT/MERGE INTO
// <table>, UPDATE <table>, TRUNCATE [TABLE] <table>), the target table name. It
// skips leading comments and PostgreSQL WITH [RECURSIVE] CTE prefixes in a
// single O(N) pass with zero allocations.
func parseSQL(sql string) (op, col string) {
	s := skipSQLComments(sql)
	for {
		for strings.HasPrefix(s, "(") {
			s = skipSQLComments(s[1:])
		}
		if s == "" {
			return "", ""
		}
		if s[0] != 'W' && s[0] != 'w' {
			break
		}
		afterCTE := skipCTEPrefix(s)
		if len(afterCTE) == len(s) {
			break
		}
		s = afterCTE
	}

	if s[0] == '"' {
		return "", ""
	}
	verb, afterVerb := nextSQLWordRaw(s)
	op = upperSQLVerb(verb)

	var rest string
	switch op {
	case "SELECT", "DELETE":
		rest = afterSQLKeyword(afterVerb, "FROM")
	case "INSERT", "MERGE":
		rest = afterSQLKeyword(afterVerb, "INTO")
	case "UPDATE":
		rest = afterVerb
	case "TRUNCATE":
		rest = afterVerb
		if tok, after := nextSQLWord(rest); equalFoldASCII(tok, "TABLE") {
			rest = after
		}
	default:
		return op, ""
	}
	if rest == "" {
		return op, ""
	}

	tok, after := nextTableIdent(rest)
	if equalFoldASCII(tok, "ONLY") {
		after = skipSQLComments(after)
		if strings.HasPrefix(after, "(") {
			after = after[1:]
		}
		tok, _ = nextTableIdent(after)
	}
	return op, tok
}

// skipCTEPrefix skips a leading PostgreSQL "WITH [RECURSIVE] cte AS (...), ..."
// prefix in O(N) time with zero allocations, returning the remaining SQL
// starting at the main statement. If the CTE syntax is incomplete or
// unrecognized, it returns s unchanged so callers fall back to "WITH".
func skipCTEPrefix(s string) string {
	tok, rest := nextSQLWordRaw(s)
	if !equalFoldASCII(tok, "WITH") {
		return s
	}
	if next, after := nextSQLWord(rest); equalFoldASCII(next, "RECURSIVE") {
		rest = after
	}

	for {
		afterCTE, ok := skipOneCTE(rest)
		if !ok {
			return s
		}
		rest = skipSQLComments(afterCTE)
		if strings.HasPrefix(rest, ",") {
			rest = rest[1:]
			continue
		}
		if rest == "" {
			return s
		}
		return rest
	}
}

func skipOneCTE(s string) (string, bool) {
	name, rest := nextSQLWord(s)
	if name == "" {
		return "", false
	}
	rest = skipSQLComments(rest)

	// Optional column list: (col1, col2, ...).
	if strings.HasPrefix(rest, "(") {
		afterCols, ok := skipBalancedParens(rest)
		if !ok {
			return "", false
		}
		rest = afterCols
	}

	// Required AS keyword.
	asTok, rest := nextSQLWord(rest)
	if !equalFoldASCII(asTok, "AS") {
		return "", false
	}
	rest = skipSQLComments(rest)

	// Optional [NOT] MATERIALIZED.
	if tok, after := nextSQLWord(rest); equalFoldASCII(tok, "NOT") {
		matTok, afterMat := nextSQLWord(after)
		if !equalFoldASCII(matTok, "MATERIALIZED") {
			return "", false
		}
		rest = skipSQLComments(afterMat)
	} else if equalFoldASCII(tok, "MATERIALIZED") {
		rest = skipSQLComments(after)
	}

	// Required parenthesized CTE body: (...).
	if !strings.HasPrefix(rest, "(") {
		return "", false
	}
	rest, ok := skipBalancedParens(rest)
	if !ok {
		return "", false
	}

	// Optional PostgreSQL 14+ SEARCH ... / CYCLE ... clauses after ')' until
	// ',' or the main statement verb.
	rest = skipSQLComments(rest)
	if tok, _ := nextSQLWord(rest); equalFoldASCII(tok, "SEARCH") || equalFoldASCII(tok, "CYCLE") {
		return skipCTEPostClauses(rest)
	}
	return rest, true
}

func skipCTEPostClauses(s string) (string, bool) {
	// In PG14+, SEARCH {BREADTH|DEPTH} FIRST BY c1, c2 SET <order_col> ends
	// after SET <order_col>, and CYCLE c1, c2 SET <mark_col> [TO ... DEFAULT ...]
	// USING <path_col> ends after USING <path_col>. Only once a clause has
	// consumed its output column (canEnd == true) can ',', '(', or a main
	// statement verb terminate the post-clauses (avoiding false matches on
	// unreserved column names such as "merge", "values", "search", "cycle", or
	// "set" and preserving parenthesized main queries like "(SELECT ...) UNION ...").
	inClause := ""
	expectCol := false
	afterByOrComma := false
	canEnd := false
	for {
		s = skipSQLComments(s)
		if s == "" {
			return "", false
		}
		if expectCol {
			tok, rest := nextSQLWordRaw(s)
			if tok == "" {
				return "", false
			}
			expectCol = false
			afterByOrComma = false
			canEnd = true
			s = rest
			continue
		}
		if canEnd && (s[0] == ',' || s[0] == '(') {
			return s, true
		}
		if s[0] == ',' {
			afterByOrComma = true
			s = s[1:]
			continue
		}
		if after, skipped, ok := skipSQLAtom(s); skipped {
			if !ok {
				return "", false
			}
			afterByOrComma = false
			s = after
			continue
		}
		tok, rest := nextSQLWordRaw(s)
		if tok == "" {
			if s[0] == ';' {
				return "", false
			}
			// Skip single punctuation/operator byte (e.g. negative literal
			// "TO -1" or type cast "::text") inside SEARCH/CYCLE clauses.
			s = s[1:]
			continue
		}
		if canEnd && isMainStatementVerb(tok) {
			return s, true
		}
		switch {
		case (inClause == "" || canEnd) && equalFoldASCII(tok, "SEARCH"):
			inClause = "SEARCH"
			afterByOrComma = false
			canEnd = false
		case (inClause == "" || canEnd) && equalFoldASCII(tok, "CYCLE"):
			inClause = "CYCLE"
			afterByOrComma = false
			canEnd = false
		case inClause == "SEARCH" && !afterByOrComma && equalFoldASCII(tok, "BY"):
			afterByOrComma = true
		case inClause == "SEARCH" && !afterByOrComma && equalFoldASCII(tok, "SET"):
			expectCol = true
		case inClause == "CYCLE" && equalFoldASCII(tok, "USING"):
			expectCol = true
		default:
			afterByOrComma = false
		}
		s = rest
	}
}

func isMainStatementVerb(tok string) bool {
	return equalFoldASCII(tok, "SELECT") ||
		equalFoldASCII(tok, "INSERT") ||
		equalFoldASCII(tok, "UPDATE") ||
		equalFoldASCII(tok, "DELETE") ||
		equalFoldASCII(tok, "MERGE") ||
		equalFoldASCII(tok, "VALUES") ||
		equalFoldASCII(tok, "TABLE")
}

// afterSQLKeyword scans top-level tokens (skipping comments, parenthesized
// expressions such as EXTRACT(... FROM ...), and quoted strings) until kw is
// matched case-insensitively, returning the remaining slice after kw.
func afterSQLKeyword(s, kw string) string {
	prevDistinct := false
	for {
		s = skipSQLComments(s)
		if s == "" {
			return ""
		}
		if after, skipped, ok := skipSQLAtom(s); skipped {
			if !ok {
				return ""
			}
			prevDistinct = false
			s = after
			continue
		}
		tok, rest := nextSQLWordRaw(s)
		if tok == "" {
			if s[0] == ';' {
				return ""
			}
			// Skip single punctuation/operator byte and continue.
			prevDistinct = false
			s = s[1:]
			continue
		}
		if equalFoldASCII(tok, kw) && !(prevDistinct && kw == "FROM") {
			return rest
		}
		prevDistinct = equalFoldASCII(tok, "DISTINCT")
		s = rest
	}
}

// skipSQLAtom skips a leading parenthesized group, single-quoted string,
// double-quoted identifier, or PostgreSQL dollar-quoted string. It reports
// skipped=true when s begins with one of those constructs, and ok=false if the
// construct is malformed/unclosed.
func skipSQLAtom(s string) (rest string, skipped, ok bool) {
	switch s[0] {
	case '(':
		rest, ok = skipBalancedParens(s)
		return rest, true, ok
	case '\'':
		rest, ok = skipSingleQuoted(s)
		return rest, true, ok
	case '"':
		rest, ok = skipDoubleQuoted(s)
		return rest, true, ok
	case 'e', 'E':
		if len(s) >= 2 && s[1] == '\'' {
			rest, ok = skipEscapeQuoted(s[1:])
			return rest, true, ok
		}
		return s, false, true
	case '$':
		return skipDollarQuoted(s)
	default:
		return s, false, true
	}
}

// skipBalancedParens advances past a balanced "(...)" group while respecting
// single-quoted strings, PostgreSQL E'...' escape strings, double-quoted
// identifiers, dollar-quoted strings, and SQL line/nested-block comments.
// Callers must ensure s starts with '('.
func skipBalancedParens(s string) (string, bool) {
	depth := 1
	i := 1
	for i < len(s) && depth > 0 {
		switch s[i] {
		case '(':
			depth++
			i++
		case ')':
			depth--
			i++
		case '\'':
			after, ok := skipSingleQuoted(s[i:])
			if !ok {
				return "", false
			}
			i = len(s) - len(after)
		case 'e', 'E':
			// Only treat E'...' as an escape string literal when not immediately
			// preceded by an identifier character (e.g. LIKE'foo\' is a normal string).
			if i+1 < len(s) && s[i+1] == '\'' && !isSQLWordByte(s[i-1]) {
				after, ok := skipEscapeQuoted(s[i+1:])
				if !ok {
					return "", false
				}
				i = len(s) - len(after)
			} else {
				i++
			}
		case '"':
			after, ok := skipDoubleQuoted(s[i:])
			if !ok {
				return "", false
			}
			i = len(s) - len(after)
		case '$':
			// Only treat $tag$ as a dollar-quoted string when not immediately
			// preceded by an identifier character (PostgreSQL permits '$' inside
			// identifiers such as a$b$c).
			if !isSQLWordByte(s[i-1]) {
				after, isTag, ok := skipDollarQuoted(s[i:])
				if isTag {
					if !ok {
						return "", false
					}
					i = len(s) - len(after)
					break
				}
			}
			i++
		case '-':
			if i+1 < len(s) && s[i+1] == '-' {
				nl := strings.IndexByte(s[i+2:], '\n')
				if nl < 0 {
					return "", false
				}
				i += 2 + nl + 1
			} else {
				i++
			}
		case '/':
			if i+1 < len(s) && s[i+1] == '*' {
				after, ok := skipBlockComment(s[i:])
				if !ok {
					return "", false
				}
				i = len(s) - len(after)
			} else {
				i++
			}
		default:
			i++
		}
	}
	if depth != 0 {
		return "", false
	}
	return s[i:], true
}

func skipSingleQuoted(s string) (string, bool) {
	return skipQuoted(s, '\'')
}

// skipEscapeQuoted skips a PostgreSQL E'...' escape string literal (s begins at
// the opening single quote), respecting both backslash and doubled-quote escapes.
func skipEscapeQuoted(s string) (string, bool) {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++ // skip escaped byte
		case '\'':
			if i+1 < len(s) && s[i+1] == '\'' {
				i++
				continue
			}
			return s[i+1:], true
		}
	}
	return "", false
}

func skipDoubleQuoted(s string) (string, bool) {
	return skipQuoted(s, '"')
}

func skipQuoted(s string, quote byte) (string, bool) {
	for i := 1; i < len(s); i++ {
		if s[i] == quote {
			if i+1 < len(s) && s[i+1] == quote {
				i++
				continue
			}
			return s[i+1:], true
		}
	}
	return "", false
}

// skipDollarQuoted skips a PostgreSQL dollar-quoted string ($tag$...$tag$ or
// $$...$$). Callers must ensure s starts with '$'. It returns isTag=false when
// s does not start with a valid opening dollar-quote delimiter (for example
// positional parameters like $1), and isTag=true, ok=false when the opening
// delimiter has no matching closing tag.
func skipDollarQuoted(s string) (rest string, isTag, ok bool) {
	if len(s) < 2 {
		return s, false, true
	}
	endTag := 1
	for endTag < len(s) && s[endTag] != '$' {
		c := s[endTag]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9' && endTag > 1) || c == '_') {
			return s, false, true
		}
		endTag++
	}
	if endTag >= len(s) {
		return s, false, true
	}
	tag := s[:endTag+1]
	afterTag := s[len(tag):]
	idx := strings.Index(afterTag, tag)
	if idx < 0 {
		return "", true, false
	}
	return afterTag[idx+len(tag):], true, true
}

func skipBlockComment(s string) (string, bool) {
	depth := 1
	i := 2
	for i+1 < len(s) && depth > 0 {
		if s[i] == '/' && s[i+1] == '*' {
			depth++
			i += 2
		} else if s[i] == '*' && s[i+1] == '/' {
			depth--
			i += 2
		} else {
			i++
		}
	}
	if depth != 0 {
		return "", false
	}
	return s[i:], true
}

// nextSQLWord reads a single SQL keyword or identifier token (including
// double-quoted identifiers), stopping at whitespace, quotes, comments, or
// punctuation delimiters.
func nextSQLWord(s string) (tok, rest string) {
	s = skipSQLComments(s)
	if s == "" {
		return "", ""
	}
	return nextSQLWordRaw(s)
}

// nextSQLWordRaw reads a single SQL keyword or identifier from non-empty s that
// has already been stripped of leading whitespace and comments.
func nextSQLWordRaw(s string) (tok, rest string) {
	if s[0] == '"' {
		after, ok := skipDoubleQuoted(s)
		if !ok {
			return "", ""
		}
		return s[:len(s)-len(after)], after
	}
	i := 0
	for i < len(s) && !isSQLDelim(s[i]) {
		i++
	}
	return s[:i], s[i:]
}

// nextTableIdent reads a possibly schema-qualified table identifier (such as
// public.orders or "public"."users"), stopping at whitespace, comments, or
// "(", ",", ";".
func nextTableIdent(s string) (tok, rest string) {
	s = skipSQLComments(s)
	if s == "" || s[0] == '(' {
		return "", ""
	}
	i := 0
	for i < len(s) {
		if s[i] == '"' {
			after, ok := skipDoubleQuoted(s[i:])
			if !ok {
				return "", ""
			}
			i = len(s) - len(after)
			if i < len(s) && s[i] != '.' {
				break
			}
			continue
		}
		if isSQLDelim(s[i]) {
			break
		}
		i++
	}
	return s[:i], s[i:]
}

func isSQLDelim(c byte) bool {
	return sqlCharTable[c]&sqlSimpleDelim != 0
}

func isSQLWordByte(c byte) bool {
	return c >= utf8.RuneSelf || sqlCharTable[c]&sqlWordByte != 0
}

func skipSQLComments(s string) string {
	for {
		s = trimLeftSpace(s)
		switch {
		case strings.HasPrefix(s, "--"):
			_, rest, ok := strings.Cut(s, "\n")
			if !ok {
				return ""
			}
			s = rest
		case strings.HasPrefix(s, "/*"):
			after, ok := skipBlockComment(s)
			if !ok {
				return ""
			}
			s = after
		default:
			return s
		}
	}
}

// trimLeftSpace strips leading whitespace with an ASCII fast path; unlike
// strings.TrimSpace it never scans the tail of the SQL string.
func trimLeftSpace(s string) string {
	i := 0
	for i < len(s) {
		switch s[i] {
		case ' ', '\t', '\n', '\r', '\f', '\v':
			i++
		default:
			if s[i] >= utf8.RuneSelf {
				return strings.TrimLeftFunc(s[i:], unicode.IsSpace)
			}
			return s[i:]
		}
	}
	return ""
}

// upperSQLVerb returns the interned uppercase keyword for common SQL verbs
// without allocating when the input SQL uses lowercase keywords.
func upperSQLVerb(verb string) string {
	switch len(verb) {
	case 4:
		if equalFoldASCII(verb, "WITH") {
			return "WITH"
		}
	case 5:
		switch {
		case equalFoldASCII(verb, "BEGIN"):
			return "BEGIN"
		case equalFoldASCII(verb, "MERGE"):
			return "MERGE"
		}
	case 6:
		switch {
		case equalFoldASCII(verb, "SELECT"):
			return "SELECT"
		case equalFoldASCII(verb, "INSERT"):
			return "INSERT"
		case equalFoldASCII(verb, "UPDATE"):
			return "UPDATE"
		case equalFoldASCII(verb, "DELETE"):
			return "DELETE"
		case equalFoldASCII(verb, "COMMIT"):
			return "COMMIT"
		case equalFoldASCII(verb, "VALUES"):
			return "VALUES"
		}
	case 8:
		switch {
		case equalFoldASCII(verb, "TRUNCATE"):
			return "TRUNCATE"
		case equalFoldASCII(verb, "ROLLBACK"):
			return "ROLLBACK"
		}
	}
	return strings.ToUpper(verb)
}
