package pgxtraces

import (
	"strings"
	"testing"
)

func TestParseSQL(t *testing.T) {
	tests := []struct {
		name    string
		sql     string
		wantOp  string
		wantCol string
	}{
		{
			name:    "simple select",
			sql:     "SELECT id FROM public.orders WHERE id = $1",
			wantOp:  "SELECT",
			wantCol: "public.orders",
		},
		{
			name:    "quoted insert",
			sql:     `INSERT INTO "public"."users" (id) VALUES ($1)`,
			wantOp:  "INSERT",
			wantCol: `"public"."users"`,
		},
		{
			name:    "insert without space before column list",
			sql:     "INSERT INTO public.users(id,name) VALUES ($1,$2)",
			wantOp:  "INSERT",
			wantCol: "public.users",
		},
		{
			name:    "update only",
			sql:     "UPDATE ONLY accounts SET balance = $1",
			wantOp:  "UPDATE",
			wantCol: "accounts",
		},
		{
			name:    "delete",
			sql:     "DELETE FROM sessions WHERE expired < now()",
			wantOp:  "DELETE",
			wantCol: "sessions",
		},
		{
			name:    "truncate table",
			sql:     "TRUNCATE TABLE audit_log;",
			wantOp:  "TRUNCATE",
			wantCol: "audit_log",
		},
		{
			name:    "truncate only without TABLE",
			sql:     "TRUNCATE ONLY audit_log",
			wantOp:  "TRUNCATE",
			wantCol: "audit_log",
		},
		{
			name:    "select without from",
			sql:     "SELECT 1",
			wantOp:  "SELECT",
			wantCol: "",
		},
		{
			name:    "select from subquery",
			sql:     "SELECT * FROM (SELECT 1) t",
			wantOp:  "SELECT",
			wantCol: "",
		},
		{
			name:    "select with EXTRACT(... FROM ...) before real FROM",
			sql:     "SELECT EXTRACT(YEAR FROM created_at), TRIM(BOTH ' ' FROM name) FROM orders WHERE id = $1",
			wantOp:  "SELECT",
			wantCol: "orders",
		},
		{
			name:    "select with FROM inside string literal and dollar quote",
			sql:     "SELECT 'from fake', $$FROM fake2$$ FROM real_table",
			wantOp:  "SELECT",
			wantCol: "real_table",
		},
		{
			name:    "select with scalar subquery in projection",
			sql:     "SELECT (SELECT count(*) FROM inner_tbl) AS c FROM outer_tbl",
			wantOp:  "SELECT",
			wantCol: "outer_tbl",
		},
		{
			name:    "line comment before select",
			sql:     "-- fetch user\nSELECT * FROM users",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "nested block comment before delete",
			sql:     "/* outer /* inner */ */ DELETE FROM users",
			wantOp:  "DELETE",
			wantCol: "users",
		},
		{
			name: "CTE with UPDATE",
			sql: `WITH pending AS (
				SELECT id FROM jobs WHERE status = 'new' FOR UPDATE SKIP LOCKED
			)
			UPDATE jobs SET status = 'running' FROM pending WHERE jobs.id = pending.id`,
			wantOp:  "UPDATE",
			wantCol: "jobs",
		},
		{
			name: "WITH RECURSIVE and column list",
			sql: `WITH RECURSIVE tree(id, parent_id) AS (
				SELECT id, parent_id FROM nodes WHERE parent_id IS NULL
				UNION ALL
				SELECT n.id, n.parent_id FROM nodes n JOIN tree t ON n.parent_id = t.id
			)
			SELECT * FROM tree`,
			wantOp:  "SELECT",
			wantCol: "tree",
		},
		{
			name: "multiple CTEs with MATERIALIZED and NOT MATERIALIZED",
			sql: `WITH a AS MATERIALIZED (SELECT 1),
			     b (x) AS NOT MATERIALIZED (SELECT 2)
			DELETE FROM items WHERE id IN (SELECT x FROM b)`,
			wantOp:  "DELETE",
			wantCol: "items",
		},
		{
			name: "modifying CTE with INSERT",
			sql: `WITH del AS (
				DELETE FROM staging RETURNING *
			)
			INSERT INTO archive SELECT * FROM del`,
			wantOp:  "INSERT",
			wantCol: "archive",
		},
		{
			name: "CTE with MERGE statement",
			sql: `WITH src AS (SELECT 1 AS id)
			MERGE INTO target USING src ON target.id = src.id WHEN MATCHED THEN DO NOTHING`,
			wantOp:  "MERGE",
			wantCol: "target",
		},
		{
			name:    "direct MERGE INTO schema-qualified table",
			sql:     "MERGE INTO public.accounts USING incoming ON accounts.id = incoming.id WHEN MATCHED THEN DO NOTHING",
			wantOp:  "MERGE",
			wantCol: "public.accounts",
		},
		{
			name:    "CTE with VALUES statement",
			sql:     "WITH a AS (SELECT 1) VALUES (1), (2)",
			wantOp:  "VALUES",
			wantCol: "",
		},
		{
			name:    "quoted CTE name",
			sql:     `WITH "my""cte" AS (SELECT 1) SELECT * FROM users`,
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name: "CTE containing single quotes, escaped quotes, double quotes, dollar quotes, and comments with parens",
			sql: `WITH tricky AS (
				SELECT ')''))', "col)name", $$ ) $$, $tag_1$ ) $tag_1$, $1
				-- ) comment
				/* nested /* ) */ ) */
				FROM inner_tbl
			)
			UPDATE outer_tbl SET x = 1`,
			wantOp:  "UPDATE",
			wantCol: "outer_tbl",
		},
		{
			name: "CTE with PG14 SEARCH and CYCLE clauses",
			sql: `WITH RECURSIVE search_graph(id, link) AS (
				SELECT g.id, g.link FROM graph g
			) SEARCH DEPTH FIRST BY id SET ordercol
			  CYCLE id SET is_cycle USING path
			SELECT * FROM search_graph`,
			wantOp:  "SELECT",
			wantCol: "search_graph",
		},
		{
			name: "multiple CTEs where first has CYCLE clause with string and parens",
			sql: `WITH RECURSIVE g(id) AS (
				SELECT id FROM graph
			) CYCLE id SET is_cycle TO 'Y' DEFAULT 'N' USING path,
			other AS (
				SELECT id FROM g WHERE NOT is_cycle
			)
			DELETE FROM targets WHERE id IN (SELECT id FROM other)`,
			wantOp:  "DELETE",
			wantCol: "targets",
		},
		{
			name:    "concat operator adjacent to string with FROM",
			sql:     "SELECT a||'foo FROM fake' FROM users",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "block comment adjacent to FROM without whitespace",
			sql:     "SELECT 1/*comment*/FROM users",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "line comment adjacent to table name",
			sql:     "SELECT * FROM users--comment",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "block comment adjacent to table name",
			sql:     "SELECT * FROM users/*comment*/",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "PostgreSQL E-string with escaped quote and FROM",
			sql:     `SELECT E'it\'s FROM fake' FROM real_table`,
			wantOp:  "SELECT",
			wantCol: "real_table",
		},
		{
			name:    "CTE with PostgreSQL E-string containing escaped quote and paren",
			sql:     `WITH a AS (SELECT E'x\')') SELECT * FROM users`,
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name: "CTE with multi-column PG14 SEARCH BY id, link",
			sql: `WITH RECURSIVE g(id, link) AS (
				SELECT 1, 2
			) SEARCH DEPTH FIRST BY id, link SET seq
			SELECT * FROM g`,
			wantOp:  "SELECT",
			wantCol: "g",
		},
		{
			name: "CTE with multi-column PG14 CYCLE id, link followed by second CTE",
			sql: `WITH RECURSIVE g(id, link) AS (
				SELECT 1, 2
			) CYCLE id, link SET is_cycle USING path,
			h AS (SELECT * FROM g)
			UPDATE targets SET x = 1`,
			wantOp:  "UPDATE",
			wantCol: "targets",
		},
		{
			name:    "column name starting with from (New Relic fromage test)",
			sql:     "SELECT fromage FROM fromagier",
			wantOp:  "SELECT",
			wantCol: "fromagier",
		},
		{
			name:    "parenthesized FROM in SELECT list",
			sql:     "SELECT (x FROM FROMAGE) FROM fromagier",
			wantOp:  "SELECT",
			wantCol: "fromagier",
		},
		{
			name:    "SUBSTRING(... FROM ... FOR ...) before real FROM",
			sql:     "SELECT substring('spam' FROM 2 FOR 3) AS x FROM fromagier",
			wantOp:  "SELECT",
			wantCol: "fromagier",
		},
		{
			name:    "line comment with fake FROM between SELECT and FROM",
			sql:     "SELECT -- * FROM tricky\n * FROM foo",
			wantOp:  "SELECT",
			wantCol: "foo",
		},
		{
			name:    "line comment between FROM and table name",
			sql:     "SELECT * FROM -- tricky\n foo",
			wantOp:  "SELECT",
			wantCol: "foo",
		},
		{
			name:    "CTE with malformed column list falls back to WITH",
			sql:     "WITH broken (a, b AS (SELECT 1) SELECT * FROM users",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "CTE with unclosed quoted name falls back to WITH",
			sql:     `WITH "broken AS (SELECT 1) SELECT * FROM users`,
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "CTE with empty body after AS falls back to WITH",
			sql:     "WITH broken AS SELECT * FROM users",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "CTE with malformed SEARCH clause ending in EOF",
			sql:     "WITH broken AS (SELECT 1) SEARCH DEPTH FIRST BY id",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "SELECT with unclosed quote in projection",
			sql:     "SELECT 'unclosed FROM users",
			wantOp:  "SELECT",
			wantCol: "",
		},
		{
			name:    "SELECT with unclosed table quote",
			sql:     `SELECT * FROM "unclosed`,
			wantOp:  "SELECT",
			wantCol: "",
		},
		{
			name:    "malformed CTE unclosed paren falls back to WITH",
			sql:     "WITH broken AS (SELECT 1",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "malformed CTE unclosed single quote falls back to WITH",
			sql:     "WITH broken AS (SELECT 'unclosed) SELECT * FROM users",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "malformed CTE unclosed double quote falls back to WITH",
			sql:     `WITH broken AS (SELECT "unclosed) SELECT * FROM users`,
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "malformed CTE unclosed dollar quote falls back to WITH",
			sql:     "WITH broken AS (SELECT $$ ) ) SELECT * FROM users",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "malformed CTE unclosed block comment falls back to WITH",
			sql:     "WITH broken AS (/* unclosed) SELECT * FROM users",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "malformed CTE trailing line comment without newline falls back to WITH",
			sql:     "WITH broken AS (SELECT 1 -- no newline)",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "malformed CTE missing AS falls back to WITH",
			sql:     "WITH broken (SELECT 1) SELECT * FROM users",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "malformed CTE NOT without MATERIALIZED falls back to WITH",
			sql:     "WITH broken AS NOT (SELECT 1) SELECT * FROM users",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "malformed CTE nothing after closing paren falls back to WITH",
			sql:     "WITH broken AS (SELECT 1)",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "malformed CTE unclosed CYCLE clause falls back to WITH",
			sql:     "WITH broken AS (SELECT 1) CYCLE id SET 'unclosed",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "empty SQL",
			sql:     "",
			wantOp:  "",
			wantCol: "",
		},
		{
			name:    "comment only SQL",
			sql:     "-- only a comment",
			wantOp:  "",
			wantCol: "",
		},
		{
			name:    "unclosed block comment only SQL",
			sql:     "/* unclosed",
			wantOp:  "",
			wantCol: "",
		},
		{
			name:    "non-ASCII leading whitespace",
			sql:     "\u00a0select * from users",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "IS DISTINCT FROM does not match FROM",
			sql:     "SELECT a IS DISTINCT FROM b FROM users",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "IS NOT DISTINCT FROM does not match FROM",
			sql:     "SELECT a IS NOT DISTINCT FROM b FROM users",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "operator directly before dollar-quoted string with FROM",
			sql:     "SELECT a+$$x FROM fake$$ FROM users",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "operator directly before E-string with escaped quote and FROM",
			sql:     `SELECT x=E'a\' FROM fake' FROM users`,
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "LIKE directly followed by standard string ending in backslash inside CTE",
			sql:     `WITH a AS (SELECT 1 WHERE x LIKE'foo\') SELECT * FROM users`,
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "parenthesized top-level SELECT",
			sql:     "(SELECT * FROM users) UNION (SELECT * FROM admins)",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "ONLY with parenthesized table name",
			sql:     "SELECT * FROM ONLY (users)",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name: "CTE with PG14 CYCLE negative literal and type cast",
			sql: `WITH RECURSIVE g(id) AS (
				SELECT id FROM graph
			) CYCLE id SET is_cycle TO -1::int DEFAULT 0::int USING path
			SELECT * FROM g`,
			wantOp:  "SELECT",
			wantCol: "g",
		},
		{
			name:    "parenthesized CTE unwrapped",
			sql:     "(WITH cte AS (SELECT 1) SELECT * FROM users) UNION SELECT * FROM admins",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "dollar inside PG identifier in parens not treated as dollar-quote",
			sql:     "WITH cte AS (SELECT (a$b$c) FROM t) SELECT * FROM users",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "CTE SEARCH followed by parenthesized main query",
			sql:     "WITH RECURSIVE t(id) AS (SELECT id FROM nodes) SEARCH DEPTH FIRST BY id SET seq (SELECT * FROM t) UNION SELECT * FROM other",
			wantOp:  "SELECT",
			wantCol: "t",
		},
		{
			name:    "CTE SEARCH with unreserved column name merge",
			sql:     "WITH RECURSIVE t(merge) AS (SELECT 1) SEARCH DEPTH FIRST BY merge SET seq SELECT * FROM t",
			wantOp:  "SELECT",
			wantCol: "t",
		},
		{
			name:    "malformed CTE SEARCH missing SET output column falls back to WITH",
			sql:     "WITH RECURSIVE t(id) AS (SELECT 1) SEARCH DEPTH FIRST BY id SET ) SELECT * FROM t",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "multi-statement semicolon stops FROM scan",
			sql:     "SELECT 1; DELETE FROM users",
			wantOp:  "SELECT",
			wantCol: "",
		},
		{
			name:    "malformed CTE post-clause stops at semicolon",
			sql:     "WITH a AS (SELECT 1) SEARCH DEPTH FIRST BY id; SELECT * FROM users",
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "CTE SEARCH with unreserved cycle and set column names",
			sql:     "WITH RECURSIVE t(set, cycle) AS (SELECT 1, 0) SEARCH DEPTH FIRST BY set, cycle SET seq SELECT * FROM t",
			wantOp:  "SELECT",
			wantCol: "t",
		},
		{
			name:    "CTE SEARCH with unreserved by column name as first and trailing column",
			sql:     "WITH RECURSIVE t(by) AS (SELECT 1) SEARCH DEPTH FIRST BY by SET ord SELECT * FROM t",
			wantOp:  "SELECT",
			wantCol: "t",
		},
		{
			name:    "CTE SEARCH with unreserved by column name after comma",
			sql:     "WITH RECURSIVE t(id, by) AS (SELECT 1, 2) SEARCH DEPTH FIRST BY id, by SET ord SELECT * FROM t",
			wantOp:  "SELECT",
			wantCol: "t",
		},
		{
			name:    "CTE CYCLE with unreserved search column name and chained SEARCH+CYCLE+TABLE",
			sql:     "WITH RECURSIVE t(id) AS (SELECT 1) SEARCH DEPTH FIRST BY id SET seq CYCLE id SET search USING path TABLE t",
			wantOp:  "TABLE",
			wantCol: "",
		},
		{
			name:    "double-quoted keyword column before real FROM",
			sql:     `SELECT "from", (a - b / c) FROM users`,
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "E-string with doubled quote escape and FROM",
			sql:     `SELECT E'it''s FROM fake' FROM users`,
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "unclosed E-string inside CTE parens falls back to WITH",
			sql:     `WITH a AS (SELECT E'unclosed) SELECT * FROM users`,
			wantOp:  "WITH",
			wantCol: "",
		},
		{
			name:    "unclosed E-string in projection omits table",
			sql:     `SELECT E'unclosed FROM users`,
			wantOp:  "SELECT",
			wantCol: "",
		},
		{
			name:    "trailing dollar and unterminated dollar tag",
			sql:     "SELECT $",
			wantOp:  "SELECT",
			wantCol: "",
		},
		{
			name:    "unterminated dollar tag before EOF",
			sql:     "SELECT $foo",
			wantOp:  "SELECT",
			wantCol: "",
		},
		{
			name:    "open parens only",
			sql:     "(( ",
			wantOp:  "",
			wantCol: "",
		},
		{
			name:    "W-prefixed non-WITH verb",
			sql:     "WATCH users",
			wantOp:  "WATCH",
			wantCol: "",
		},
		{
			name:    "leading double-quoted identifier with space is not a SQL verb",
			sql:     `"a b"`,
			wantOp:  "",
			wantCol: "",
		},
		{
			name:    "CTE followed by double-quoted identifier is not a SQL verb",
			sql:     `WITH a AS (SELECT 1) "a b"`,
			wantOp:  "",
			wantCol: "",
		},
		{
			name:    "quoted table name directly followed by keyword without space",
			sql:     `SELECT * FROM "users"WHERE id = 1`,
			wantOp:  "SELECT",
			wantCol: `"users"`,
		},
		{
			name:    "form-feed and vertical-tab whitespace before verb",
			sql:     "\f\vSELECT * FROM users",
			wantOp:  "SELECT",
			wantCol: "users",
		},
		{
			name:    "lowercase commit",
			sql:     "commit",
			wantOp:  "COMMIT",
			wantCol: "",
		},
		{
			name:    "lowercase rollback",
			sql:     "rollback",
			wantOp:  "ROLLBACK",
			wantCol: "",
		},
		{
			name:    "lowercase explain falls back to strings.ToUpper",
			sql:     "explain select 1",
			wantOp:  "EXPLAIN",
			wantCol: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotOp, gotCol := parseSQL(tt.sql)
			if gotOp != tt.wantOp {
				t.Errorf("op = %q, want %q", gotOp, tt.wantOp)
			}
			if gotCol != tt.wantCol {
				t.Errorf("col = %q, want %q", gotCol, tt.wantCol)
			}
		})
	}
}

func TestSQLCQueryName(t *testing.T) {
	tests := []struct {
		name string
		sql  string
		want string
	}{
		{
			name: "standard sqlc header",
			sql:  "-- name: ActiveAuths :many\nSELECT * FROM vk_auths",
			want: "ActiveAuths",
		},
		{
			name: "second comment line",
			sql:  "-- generated by sqlc\n-- name: GetUser_1.v2 :one\nSELECT 1",
			want: "GetUser_1.v2",
		},
		{
			name: "no name comment",
			sql:  "-- regular comment\nSELECT 1",
			want: "",
		},
		{
			name: "comment only without newline",
			sql:  "-- name: OnlyComment :exec",
			want: "OnlyComment",
		},
		{
			name: "invalid ident char rejected",
			sql:  "-- name: user's :one\nSELECT 1",
			want: "",
		},
		{
			name: "overlong ident rejected",
			sql:  "-- name: " + strings.Repeat("a", maxQuerySummaryLen+1) + " :one\nSELECT 1",
			want: "",
		},
		{
			name: "no space after --",
			sql:  "--name: CreateFoo :one\nSELECT 1",
			want: "CreateFoo",
		},
		{
			name: "no space after name:",
			sql:  "-- name:CreateFoo\nSELECT 1",
			want: "CreateFoo",
		},
		{
			name: "empty after name:",
			sql:  "-- name: \nSELECT 1",
			want: "",
		},
		{
			name: "trailing comma in name rejected",
			sql:  "-- name: CreateFoo, :one\nSELECT 1",
			want: "",
		},
		{
			name: "no leading comment",
			sql:  "SELECT 1",
			want: "",
		},
		{
			name: "non-name comment without newline",
			sql:  "-- just a comment",
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SQLCQueryName(t.Context(), tt.sql); got != tt.want {
				t.Fatalf("SQLCQueryName = %q, want %q", got, tt.want)
			}
		})
	}
}

func FuzzParseSQL(f *testing.F) {
	seeds := []string{
		"",
		"SELECT * FROM users",
		"SELECT EXTRACT(YEAR FROM created_at) FROM orders",
		"WITH a AS (SELECT $$)$$) UPDATE jobs SET x = 1",
		"WITH RECURSIVE t(x) AS (SELECT 1) SEARCH DEPTH FIRST BY x SET o SELECT * FROM t",
		"/* nested /* comment */ */ INSERT INTO public.tbl(a) VALUES ($1)",
		"WITH broken AS (SELECT 'unclosed",
		"WITH broken AS (SELECT $$unclosed",
		`"a b"`,
		`WITH a AS (SELECT 1) "a b"`,
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, sql string) {
		op, col := parseSQL(sql)
		if op != strings.ToUpper(op) {
			t.Fatalf("op %q is not uppercased", op)
		}
		if strings.ContainsAny(op, " \t\n\r") {
			t.Fatalf("op %q contains whitespace", op)
		}
		if len(col) > len(sql) {
			t.Fatalf("col %q longer than input %q", col, sql)
		}
		_ = SQLCQueryName(t.Context(), sql)
	})
}
