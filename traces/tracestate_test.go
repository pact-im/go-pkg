package traces

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestParseTraceState(t *testing.T) {
	// Test vectors combining W3C Trace Context Level 1 conformance tests
	// and OpenTelemetry Go trace/tracestate_test.go edge cases.
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{
			name:  "empty",
			input: "",
			want:  "",
		},
		{
			name:  "whitespace and empty members only",
			input: " , \t , ",
			want:  "",
		},
		{
			name:  "single entry",
			input: "rojo=00f067aa0ba902b7",
			want:  "rojo=00f067aa0ba902b7",
		},
		{
			name:  "multiple entries with OWS and empty members",
			input: "  rojo=00f067aa0ba902b7 , , \tcongo=t61rcWkgMzE\t ",
			want:  "rojo=00f067aa0ba902b7,congo=t61rcWkgMzE",
		},
		{
			name:  "multi-tenant key with allowed punctuation",
			input: "190@nr=0-0-33202,tenant_1-*/a@sys_1-*/b=val ue",
			want:  "190@nr=0-0-33202,tenant_1-*/a@sys_1-*/b=val ue",
		},
		{
			name:  "value with leading space and printable ASCII bounds",
			input: "k= !~",
			want:  "k= !~",
		},
		{
			name:  "max simple key len 256 and max value len 256",
			input: strings.Repeat("a", 256) + "=" + strings.Repeat("v", 256),
			want:  strings.Repeat("a", 256) + "=" + strings.Repeat("v", 256),
		},
		{
			name:  "max multi-tenant key 241@14",
			input: "0" + strings.Repeat("a", 240) + "@b" + strings.Repeat("c", 13) + "=ok",
			want:  "0" + strings.Repeat("a", 240) + "@b" + strings.Repeat("c", 13) + "=ok",
		},
		{
			name:  "over 512 bytes accepted like OTel Go",
			input: "a=" + strings.Repeat("x", 256) + ",b=" + strings.Repeat("y", 256),
			want:  "a=" + strings.Repeat("x", 256) + ",b=" + strings.Repeat("y", 256),
		},
		{
			name:  "space-only input",
			input: "   ",
			want:  "",
		},
		{
			name:  "tab-only input",
			input: "\t\t",
			want:  "",
		},
		{
			name:  "single key with empty separator",
			input: "rojo=1,",
			want:  "rojo=1",
		},
		{
			name:  "leading empty separator",
			input: ",rojo=1",
			want:  "rojo=1",
		},
		{
			name:  "tabs between members",
			input: "rojo=1,\tcongo=2",
			want:  "rojo=1,congo=2",
		},
		{
			name:  "multiple tabs and spaces around members",
			input: "\t rojo=1 \t,\t\t, \tcongo=2\t ",
			want:  "rojo=1,congo=2",
		},
		{
			name:  "all allowed value punctuation except comma and equals",
			input: "k=!\"#$%&'()*+-./09:;<>?@AZ[\\]^_`az{|}~",
			want:  "k=!\"#$%&'()*+-./09:;<>?@AZ[\\]^_`az{|}~",
		},
		{
			name:    "only spaces after equals",
			input:   "rojo=   ",
			wantErr: true,
		},
		{
			name:    "vertical tab in value",
			input:   "rojo=a\vb",
			wantErr: true,
		},
		{
			name:    "duplicate key with same value",
			input:   "rojo=1,rojo=1",
			wantErr: true,
		},
		{
			name:    "multiple keys one invalid",
			input:   "rojo=1,INVALID=2",
			wantErr: true,
		},
		{
			name:  "trailing OWS trimmed around member",
			input: "rojo=abc \t",
			want:  "rojo=abc",
		},
		{
			name:    "missing equals",
			input:   "rojo",
			wantErr: true,
		},
		{
			name:    "empty key",
			input:   "=abc",
			wantErr: true,
		},
		{
			name:    "empty value",
			input:   "rojo=",
			wantErr: true,
		},
		{
			name:    "uppercase key",
			input:   "Rojo=abc",
			wantErr: true,
		},
		{
			name:    "simple key starts with digit",
			input:   "1rojo=abc",
			wantErr: true,
		},
		{
			name:    "simple key starts with underscore",
			input:   "_rojo=abc",
			wantErr: true,
		},
		{
			name:    "multi-tenant tenant starts with underscore",
			input:   "_t@sys=abc",
			wantErr: true,
		},
		{
			name:    "multi-tenant system starts with digit",
			input:   "1@2sys=abc",
			wantErr: true,
		},
		{
			name:    "double at sign",
			input:   "a@b@c=1",
			wantErr: true,
		},
		{
			name:    "empty tenant",
			input:   "@sys=1",
			wantErr: true,
		},
		{
			name:    "empty system",
			input:   "tenant@=1",
			wantErr: true,
		},
		{
			name:    "invalid char in tenant",
			input:   "te$nant@sys=1",
			wantErr: true,
		},
		{
			name:    "invalid char in system",
			input:   "tenant@sy$s=1",
			wantErr: true,
		},
		{
			name:    "invalid key char",
			input:   "ro$jo=1",
			wantErr: true,
		},
		{
			name:    "space in key",
			input:   "ro jo=1",
			wantErr: true,
		},
		{
			name:    "equals in value",
			input:   "rojo=a=b",
			wantErr: true,
		},
		{
			name:    "tab in value",
			input:   "rojo=a\tb",
			wantErr: true,
		},
		{
			name:    "0x1f control char in value",
			input:   "rojo=a\x1fb",
			wantErr: true,
		},
		{
			name:    "0x7f DEL char in value",
			input:   "rojo=a\x7fb",
			wantErr: true,
		},
		{
			name:    "0x7f DEL as last char in value",
			input:   "rojo=abc\x7f",
			wantErr: true,
		},
		{
			name:    "non-ASCII UTF-8 in value",
			input:   "rojo=привет",
			wantErr: true,
		},
		{
			name:    "duplicate key",
			input:   "rojo=1,congo=2,rojo=3",
			wantErr: true,
		},
		{
			name:    "simple key too long (257)",
			input:   strings.Repeat("a", 257) + "=1",
			wantErr: true,
		},
		{
			name:    "tenant too long (242)",
			input:   strings.Repeat("a", 242) + "@s=1",
			wantErr: true,
		},
		{
			name:    "system too long (15)",
			input:   "t@" + strings.Repeat("a", 15) + "=1",
			wantErr: true,
		},
		{
			name:    "value too long (257)",
			input:   "k=" + strings.Repeat("a", 257),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseTraceState(tt.input)
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidTraceState) {
					t.Fatalf("err = %v, want ErrInvalidTraceState", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got.String() != tt.want {
				t.Fatalf("got %q, want %q", got.String(), tt.want)
			}
		})
	}

	t.Run("max 32 entries limit and update at capacity", func(t *testing.T) {
		var parts []string
		for i := range 32 {
			parts = append(parts, fmt.Sprintf("k%d=v", i))
		}
		ts, err := ParseTraceState(strings.Join(parts, ","))
		if err != nil {
			t.Fatalf("32 entries should succeed: %v", err)
		}
		// Updating an existing key at 32 entries succeeds and moves it to front.
		updated, err := ts.With("k31", "new")
		if err != nil {
			t.Fatalf("updating existing key at capacity failed: %v", err)
		}
		if !strings.HasPrefix(updated.String(), "k31=new,") {
			t.Fatalf("updated = %q, want k31=new at front", updated.String())
		}
		// Adding a 33rd distinct key fails.
		parts = append(parts, "k32=v")
		if _, err := ParseTraceState(strings.Join(parts, ",")); !errors.Is(err, ErrInvalidTraceState) {
			t.Fatalf("33 entries err = %v, want ErrInvalidTraceState", err)
		}
		if _, err := ts.With("k32", "v"); !errors.Is(err, ErrInvalidTraceState) {
			t.Fatalf("With 33rd entry err = %v, want ErrInvalidTraceState", err)
		}
	})
}

func TestTraceState_Operations(t *testing.T) {
	var empty TraceState
	if !empty.IsEmpty() || empty.String() != "" {
		t.Fatal("zero TraceState should be empty")
	}
	if _, ok := empty.Get("a"); ok {
		t.Fatal("empty Get should return false")
	}
	if empty.Delete("a") != empty {
		t.Fatal("empty Delete should return empty")
	}

	ts, err := empty.With("rojo", "1")
	if err != nil {
		t.Fatal(err)
	}
	ts, err = ts.With("congo", "2")
	if err != nil {
		t.Fatal(err)
	}
	if ts.String() != "congo=2,rojo=1" {
		t.Fatalf("got %q, want %q", ts.String(), "congo=2,rojo=1")
	}

	// Updating existing key moves it to front.
	ts, err = ts.With("rojo", "3")
	if err != nil {
		t.Fatal(err)
	}
	if ts.String() != "rojo=3,congo=2" {
		t.Fatalf("got %q, want %q", ts.String(), "rojo=3,congo=2")
	}
	if v, ok := ts.Get("congo"); !ok || v != "2" {
		t.Fatalf("Get(congo) = (%q, %v)", v, ok)
	}
	if _, ok := ts.Get("missing"); ok {
		t.Fatal("Get(missing) should return false")
	}

	// Reject invalid key or value with trailing space via With.
	if _, err := ts.With("BAD", "1"); !errors.Is(err, ErrInvalidTraceState) {
		t.Fatalf("With invalid key err = %v", err)
	}
	if _, err := ts.With("k", "trailing "); !errors.Is(err, ErrInvalidTraceState) {
		t.Fatalf("With trailing space err = %v, want ErrInvalidTraceState", err)
	}

	// All iterates in order and supports early stop.
	var keys []string
	for k := range ts.All() {
		keys = append(keys, k)
	}
	if !slices.Equal(keys, []string{"rojo", "congo"}) {
		t.Fatalf("keys = %v", keys)
	}
	var first string
	for k := range ts.All() {
		first = k
		break
	}
	if first != "rojo" {
		t.Fatalf("first = %q, want rojo", first)
	}

	// Updating first key with same value is a no-op (returns unchanged).
	tsSame, err := ts.With("rojo", "3")
	if err != nil || tsSame != ts {
		t.Fatalf("With same first entry = (%q, %v), want unchanged", tsSame, err)
	}
	// Updating first key with new value keeps tail intact.
	tsHead, err := ts.With("rojo", "4")
	if err != nil || tsHead.String() != "rojo=4,congo=2" {
		t.Fatalf("With updated first entry = (%q, %v)", tsHead, err)
	}
	// Three entries: test middle update, middle delete, end delete, head delete.
	ts3, err := ts.With("a", "1")
	if err != nil {
		t.Fatal(err)
	}
	// ts3 is "a=1,rojo=3,congo=2"
	tsMidUpd, err := ts3.With("rojo", "9")
	if err != nil || tsMidUpd.String() != "rojo=9,a=1,congo=2" {
		t.Fatalf("With middle update = (%q, %v)", tsMidUpd, err)
	}
	if got := ts3.Delete("rojo"); got.String() != "a=1,congo=2" {
		t.Fatalf("Delete(middle) = %q, want a=1,congo=2", got)
	}
	if got := ts3.Delete("congo"); got.String() != "a=1,rojo=3" {
		t.Fatalf("Delete(tail) = %q, want a=1,rojo=3", got)
	}

	// Delete existing and missing keys.
	if ts.Delete("missing") != ts {
		t.Fatal("Delete missing should return unchanged")
	}
	ts2 := ts.Delete("rojo")
	if ts2.String() != "congo=2" {
		t.Fatalf("Delete(rojo) = %q, want congo=2", ts2.String())
	}
	if !ts2.Delete("congo").IsEmpty() {
		t.Fatal("Delete last entry should be empty")
	}
}

func FuzzParseTraceState(f *testing.F) {
	seeds := []string{
		"",
		"rojo=00f067aa0ba902b7",
		"rojo=00f067aa0ba902b7,congo=t61rcWkgMzE",
		"  a=1 , , b@c=2 ",
		"190@nr=0-0-33202",
		"INVALID=1",
		"a=1,a=2",
		"a=b=c",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		ts, err := ParseTraceState(input)
		if err != nil {
			return
		}
		// Canonical round-trip must succeed and be identical.
		ts2, err := ParseTraceState(ts.String())
		if err != nil {
			t.Fatalf("re-parse of canonical %q failed: %v", ts.String(), err)
		}
		if ts2 != ts {
			t.Fatalf("round-trip mismatch: %q != %q", ts2.String(), ts.String())
		}
		// Every entry yielded by All must be retrievable via Get.
		for k, v := range ts.All() {
			got, ok := ts.Get(k)
			if !ok || got != v {
				t.Fatalf("Get(%q) = (%q, %v), want (%q, true)", k, got, ok, v)
			}
		}
	})
}

func FuzzTraceStateOperations(f *testing.F) {
	f.Add("rojo=00f067aa0ba902b7", "congo", "t61rcWkgMzE")
	f.Add("rojo=1,congo=2", "rojo", "3")
	f.Add("", "a@b", "val")
	f.Fuzz(func(t *testing.T, raw, key, val string) {
		ts, err := ParseTraceState(raw)
		if err != nil {
			ts = TraceState{}
		}
		updated, err := ts.With(key, val)
		if err != nil {
			return
		}
		if got, ok := updated.Get(key); !ok || got != val {
			t.Fatalf("after With(%q, %q), Get = (%q, %v)", key, val, got, ok)
		}
		reparsed, err := ParseTraceState(updated.String())
		if err != nil || reparsed != updated {
			t.Fatalf("With produced non-canonical %q: err=%v", updated.String(), err)
		}
		deleted := updated.Delete(key)
		if _, ok := deleted.Get(key); ok {
			t.Fatalf("Delete(%q) left key present in %q", key, deleted.String())
		}
		if !deleted.IsEmpty() {
			if reparsedDel, err := ParseTraceState(deleted.String()); err != nil || reparsedDel != deleted {
				t.Fatalf("Delete produced non-canonical %q: err=%v", deleted.String(), err)
			}
		}
	})
}
