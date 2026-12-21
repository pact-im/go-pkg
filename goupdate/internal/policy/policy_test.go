package policy

import (
	"strings"
	"testing"
	"time"
)

func TestParsers(t *testing.T) {
	if got, err := ParseBumpLevel(""); err != nil || got != BumpAll {
		t.Fatalf("ParseBumpLevel('') = (%q, %v)", got, err)
	}
	if got, err := ParseBumpLevel("patch"); err != nil || got != BumpPatch {
		t.Fatalf("ParseBumpLevel(patch) = (%q, %v)", got, err)
	}
	if _, err := ParseBumpLevel("major"); err == nil {
		t.Fatal("expected error for invalid bump level")
	}

	if got, err := ParseBreakingAction("skip"); err != nil || got != BreakingSkip {
		t.Fatalf("ParseBreakingAction(skip) = (%q, %v)", got, err)
	}
	if _, err := ParseBreakingAction("boom"); err == nil {
		t.Fatal("expected error for invalid breaking action")
	}

	if got, err := ParseBreakCriterion("apidiff"); err != nil || got != BreakAPIDiff {
		t.Fatalf("ParseBreakCriterion(apidiff) = (%q, %v)", got, err)
	}
	if _, err := ParseBreakCriterion("other"); err == nil {
		t.Fatal("expected error for invalid break criterion")
	}
}

func TestMatchGlob(t *testing.T) {
	tests := []struct {
		pattern string
		name    string
		want    bool
	}{
		{"golang.org/x/*", "golang.org/x/mod", true},
		{"golang.org/x/*", "golang.org/x/exp/apidiff", false},
		{"golang.org/x/**", "golang.org/x/mod", true},
		{"golang.org/x/**", "golang.org/x/exp/apidiff", true},
		{"**/grpc", "google.golang.org/grpc", true},
		{"google.golang.org/grpc", "google.golang.org/grpc", true},
		{"google.golang.org/grpc", "google.golang.org/protobuf", false},
		{"", "anything", false},
	}
	for _, tc := range tests {
		if got := MatchGlob(tc.pattern, tc.name); got != tc.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

func TestEvaluateFilters(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-12 * time.Hour)
	old := now.Add(-120 * time.Hour)

	base := Candidate{
		Path:             "golang.org/x/tools",
		CurrentVersion:   "v0.52.0",
		TargetVersion:    "v0.54.0",
		GoVersion:        "1.26.0",
		CeilingGoVersion: "1.27.0",
		Time:             &old,
	}

	if dec := Evaluate(Config{Now: func() time.Time { return now }}, base); !dec.Allowed {
		t.Fatalf("base candidate rejected: %+v", dec)
	}

	// Exclude beats include.
	if dec := Evaluate(Config{
		Include: []string{"golang.org/x/**"},
		Exclude: []string{"golang.org/x/tools"},
	}, base); dec.Allowed {
		t.Fatalf("expected exclude to reject candidate")
	}

	// GoVersion ceiling holds candidates requiring newer Go.
	futureGo := base
	futureGo.GoVersion = "1.28.0"
	if dec := Evaluate(Config{}, futureGo); dec.Allowed || !strings.Contains(dec.Reason, "requires go 1.28.0") {
		t.Fatalf("expected GoVersion ceiling rejection, got %+v", dec)
	}
	if dec := Evaluate(Config{AllowGoUpgrade: true}, futureGo); !dec.Allowed {
		t.Fatalf("expected AllowGoUpgrade=true to permit future Go, got %+v", dec)
	}

	// Cooldown holds fresh releases.
	fresh := base
	fresh.Time = &recent
	if dec := Evaluate(Config{Cooldown: 72 * time.Hour, Now: func() time.Time { return now }}, fresh); dec.Allowed || !strings.Contains(dec.Reason, "cooldown") {
		t.Fatalf("expected cooldown rejection, got %+v", dec)
	}

	// BumpPatch rejects minor bumps and allows patch bumps.
	v1Minor := Candidate{Path: "example.com/lib", CurrentVersion: "v1.2.0", TargetVersion: "v1.3.0"}
	if dec := Evaluate(Config{Bump: BumpPatch}, v1Minor); dec.Allowed {
		t.Fatalf("BumpPatch should reject minor bump: %+v", dec)
	}
	v1Patch := Candidate{Path: "example.com/lib", CurrentVersion: "v1.2.0", TargetVersion: "v1.2.5"}
	if dec := Evaluate(Config{Bump: BumpPatch}, v1Patch); !dec.Allowed {
		t.Fatalf("BumpPatch should allow patch bump: %+v", dec)
	}

	// BumpMinor rejects v0 minor bumps (breaking in semver) and pseudo-versions from tagged.
	if dec := Evaluate(Config{Bump: BumpMinor}, base); dec.Allowed {
		t.Fatalf("BumpMinor should reject v0.52 -> v0.54: %+v", dec)
	}
	if dec := Evaluate(Config{Bump: BumpMinor}, v1Minor); !dec.Allowed {
		t.Fatalf("BumpMinor should allow v1.2 -> v1.3: %+v", dec)
	}

	// Query error rejected.
	errCand := base
	errCand.QueryError = "404 not found"
	if dec := Evaluate(Config{}, errCand); dec.Allowed {
		t.Fatalf("expected QueryError rejection")
	}
}

func TestReverseCloseMVS(t *testing.T) {
	g := NewGraph()
	// A@v1.2.0 requires B@v1.1.0; B@v1.1.0 requires C@v1.1.0.
	// D@v1.2.0 requires C@v1.0.0 (does NOT exceed C's held current v1.0.0!).
	if err := g.AddGoModBytes("example.com/a", "a.mod", []byte("module example.com/a\n\nrequire example.com/b v1.1.0\n")); err != nil {
		t.Fatal(err)
	}
	if err := g.AddGoModBytes("example.com/b", "b.mod", []byte("module example.com/b\n\nrequire example.com/c v1.1.0\n")); err != nil {
		t.Fatal(err)
	}
	if err := g.AddGoModBytes("example.com/d", "d.mod", []byte("module example.com/d\n\nrequire example.com/c v1.0.0\n")); err != nil {
		t.Fatal(err)
	}

	current := map[string]string{
		"example.com/a": "v1.0.0",
		"example.com/b": "v1.0.0",
		"example.com/c": "v1.0.0",
		"example.com/d": "v1.0.0",
	}
	candidates := map[string]string{
		"example.com/a": "v1.2.0",
		"example.com/b": "v1.1.0",
		"example.com/c": "v1.1.0",
		"example.com/d": "v1.2.0",
	}
	initialHolds := map[string]HoldRecord{
		"example.com/c": {
			Path:           "example.com/c",
			CurrentVersion: "v1.0.0",
			TargetVersion:  "v1.1.0",
			Reason:         "breaks workspace compilation",
		},
	}

	closed := ReverseClose(g, current, candidates, initialHolds)
	if _, ok := closed["example.com/b"]; !ok {
		t.Fatalf("expected B to be held via MVS closure: %+v", closed)
	}
	if _, ok := closed["example.com/a"]; !ok {
		t.Fatalf("expected A to be transitively held via MVS closure: %+v", closed)
	}
	if _, ok := closed["example.com/d"]; ok {
		t.Fatalf("D only requires C@v1.0.0 (current), should NOT be held: %+v", closed["example.com/d"])
	}
	if closed["example.com/b"].CausedBy != "example.com/c" || closed["example.com/a"].CausedBy != "example.com/b" {
		t.Fatalf("unexpected causal chain: B=%+v A=%+v", closed["example.com/b"], closed["example.com/a"])
	}

	sorted := SortedHolds(closed)
	if len(sorted) != 3 || sorted[0].Path != "example.com/a" || sorted[2].Path != "example.com/c" {
		t.Fatalf("SortedHolds = %+v", sorted)
	}
}
