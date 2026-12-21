package policy

import (
	"errors"
	"testing"
	"time"
)

func TestParseBumpLevel(t *testing.T) {
	tests := []struct {
		raw     string
		want    BumpLevel
		wantErr bool
	}{
		{raw: "", want: BumpAll},
		{raw: "all", want: BumpAll},
		{raw: "minor", want: BumpMinor},
		{raw: "patch", want: BumpPatch},
		{raw: "major", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ParseBumpLevel(tc.raw)
			if tc.wantErr {
				iv, ok := errors.AsType[*InvalidValueError](err)
				if !ok || iv.Kind != ValueBumpLevel || iv.Value != tc.raw {
					t.Fatalf("ParseBumpLevel(%q) err = %v, want *InvalidValueError{Kind:%q, Value:%q}", tc.raw, err, ValueBumpLevel, tc.raw)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ParseBumpLevel(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
			}
		})
	}
}

func TestParseBreakingAction(t *testing.T) {
	tests := []struct {
		raw     string
		want    BreakingAction
		wantErr bool
	}{
		{raw: "", want: BreakingAllow},
		{raw: "allow", want: BreakingAllow},
		{raw: "skip", want: BreakingSkip},
		{raw: "fail", want: BreakingFail},
		{raw: "boom", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ParseBreakingAction(tc.raw)
			if tc.wantErr {
				iv, ok := errors.AsType[*InvalidValueError](err)
				if !ok || iv.Kind != ValueBreakingAction || iv.Value != tc.raw {
					t.Fatalf("ParseBreakingAction(%q) err = %v, want *InvalidValueError{Kind:%q, Value:%q}", tc.raw, err, ValueBreakingAction, tc.raw)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ParseBreakingAction(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
			}
		})
	}
}

func TestParseBreakCriterion(t *testing.T) {
	tests := []struct {
		raw     string
		want    BreakCriterion
		wantErr bool
	}{
		{raw: "", want: BreakCompile},
		{raw: "compile", want: BreakCompile},
		{raw: "apidiff", want: BreakAPIDiff},
		{raw: "other", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ParseBreakCriterion(tc.raw)
			if tc.wantErr {
				iv, ok := errors.AsType[*InvalidValueError](err)
				if !ok || iv.Kind != ValueBreakCriterion || iv.Value != tc.raw {
					t.Fatalf("ParseBreakCriterion(%q) err = %v, want *InvalidValueError{Kind:%q, Value:%q}", tc.raw, err, ValueBreakCriterion, tc.raw)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ParseBreakCriterion(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
			}
		})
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
		t.Run(tc.pattern+"="+tc.name, func(t *testing.T) {
			if got := MatchGlob(tc.pattern, tc.name); got != tc.want {
				t.Fatalf("MatchGlob(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
			}
		})
	}
}

func TestEvaluate(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }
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

	tests := []struct {
		name        string
		cfg         Config
		cand        Candidate
		wantAllowed bool
		wantReason  HoldReason
	}{
		{
			name:        "allowed default",
			cfg:         Config{Now: nowFn},
			cand:        base,
			wantAllowed: true,
		},
		{
			name:       "query error",
			cand:       Candidate{Path: base.Path, QueryError: "404 not found"},
			wantReason: HoldReason{Code: HoldQueryError, Detail: "404 not found"},
		},
		{
			name:       "invalid target version",
			cand:       Candidate{Path: base.Path, TargetVersion: "not-semver"},
			wantReason: HoldReason{Code: HoldInvalidVersion, Detail: "not-semver"},
		},
		{
			name:       "already up to date",
			cand:       Candidate{Path: base.Path, CurrentVersion: "v1.2.0", TargetVersion: "v1.2.0"},
			wantReason: HoldReason{Code: HoldUpToDate},
		},
		{
			name:       "exclude beats include",
			cfg:        Config{Include: []string{"golang.org/x/**"}, Exclude: []string{"golang.org/x/tools"}},
			cand:       base,
			wantReason: HoldReason{Code: HoldExcluded},
		},
		{
			name:       "not matched by include",
			cfg:        Config{Include: []string{"example.com/**"}},
			cand:       base,
			wantReason: HoldReason{Code: HoldNotIncluded},
		},
		{
			name: "go version ceiling blocks newer go",
			cand: Candidate{
				Path:             base.Path,
				CurrentVersion:   base.CurrentVersion,
				TargetVersion:    base.TargetVersion,
				GoVersion:        "1.28.0",
				CeilingGoVersion: "1.27.0",
			},
			wantReason: HoldReason{Code: HoldGoVersion, RequiredGo: "1.28.0", CeilingGo: "1.27.0"},
		},
		{
			name: "allow-go-upgrade permits newer go",
			cfg:  Config{AllowGoUpgrade: true},
			cand: Candidate{
				Path:             base.Path,
				CurrentVersion:   base.CurrentVersion,
				TargetVersion:    base.TargetVersion,
				GoVersion:        "1.28.0",
				CeilingGoVersion: "1.27.0",
			},
			wantAllowed: true,
		},
		{
			name: "cooldown holds recent release",
			cfg:  Config{Cooldown: 72 * time.Hour, Now: nowFn},
			cand: Candidate{
				Path:           base.Path,
				CurrentVersion: base.CurrentVersion,
				TargetVersion:  base.TargetVersion,
				Time:           &recent,
			},
			wantReason: HoldReason{Code: HoldCooldown, Age: 12 * time.Hour, Cooldown: 72 * time.Hour},
		},
		{
			name:       "bump=patch rejects minor bump",
			cfg:        Config{Bump: BumpPatch},
			cand:       Candidate{Path: "example.com/lib", CurrentVersion: "v1.2.0", TargetVersion: "v1.3.0"},
			wantReason: HoldReason{Code: HoldBump, Bump: BumpPatch, CurrentVersion: "v1.2.0", TargetVersion: "v1.3.0"},
		},
		{
			name:        "bump=patch allows patch bump",
			cfg:         Config{Bump: BumpPatch},
			cand:        Candidate{Path: "example.com/lib", CurrentVersion: "v1.2.0", TargetVersion: "v1.2.5"},
			wantAllowed: true,
		},
		{
			name: "bump=patch rejects pseudo-version",
			cfg:  Config{Bump: BumpPatch},
			cand: Candidate{Path: "example.com/lib", CurrentVersion: "v1.2.0", TargetVersion: "v1.2.1-0.20260101000000-abcdef123456"},
			wantReason: HoldReason{
				Code:           HoldBump,
				Bump:           BumpPatch,
				CurrentVersion: "v1.2.0",
				TargetVersion:  "v1.2.1-0.20260101000000-abcdef123456",
				PseudoVersion:  true,
			},
		},
		{
			name: "bump=minor rejects v0 minor bump",
			cfg:  Config{Bump: BumpMinor},
			cand: base,
			wantReason: HoldReason{
				Code:           HoldBump,
				Bump:           BumpMinor,
				CurrentVersion: "v0.52.0",
				TargetVersion:  "v0.54.0",
				V0Minor:        true,
			},
		},
		{
			name:        "bump=minor allows v1 minor bump",
			cfg:         Config{Bump: BumpMinor},
			cand:        Candidate{Path: "example.com/lib", CurrentVersion: "v1.2.0", TargetVersion: "v1.3.0"},
			wantAllowed: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dec := Evaluate(tc.cfg, tc.cand)
			if dec.Allowed != tc.wantAllowed {
				t.Fatalf("Evaluate().Allowed = %v, want %v (reason=%+v)", dec.Allowed, tc.wantAllowed, dec.Reason)
			}
			if !tc.wantAllowed {
				if dec.Reason.Code != tc.wantReason.Code ||
					dec.Reason.Detail != tc.wantReason.Detail ||
					dec.Reason.RequiredGo != tc.wantReason.RequiredGo ||
					dec.Reason.CeilingGo != tc.wantReason.CeilingGo ||
					dec.Reason.Age != tc.wantReason.Age ||
					dec.Reason.Cooldown != tc.wantReason.Cooldown ||
					dec.Reason.Bump != tc.wantReason.Bump ||
					dec.Reason.CurrentVersion != tc.wantReason.CurrentVersion ||
					dec.Reason.TargetVersion != tc.wantReason.TargetVersion ||
					dec.Reason.PseudoVersion != tc.wantReason.PseudoVersion ||
					dec.Reason.V0Minor != tc.wantReason.V0Minor {
					t.Fatalf("Reason = %+v, want %+v", dec.Reason, tc.wantReason)
				}
				if dec.Reason.String() == "" {
					t.Fatal("Reason.String() must not be empty")
				}
			}
		})
	}
}

func TestReverseClose(t *testing.T) {
	t.Run("transitive chain and unchanged floor", func(t *testing.T) {
		g := NewGraph()
		mustAddMod(t, g, "example.com/a", "module example.com/a\n\nrequire example.com/b v1.1.0\n")
		mustAddMod(t, g, "example.com/b", "module example.com/b\n\nrequire example.com/c v1.1.0\n")
		mustAddMod(t, g, "example.com/d", "module example.com/d\n\nrequire example.com/c v1.0.0\n")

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
				Reason:         HoldReason{Code: HoldCompileBreak, BrokenPackages: []string{"example.com/app"}},
			},
		}

		closed := ReverseClose(g, current, candidates, initialHolds)
		if rec, ok := closed["example.com/b"]; !ok || rec.CausedBy != "example.com/c" || rec.Reason.Code != HoldTransitive {
			t.Fatalf("B hold = %+v", rec)
		}
		if rec, ok := closed["example.com/a"]; !ok || rec.CausedBy != "example.com/b" || rec.Reason.Code != HoldTransitive {
			t.Fatalf("A hold = %+v", rec)
		}
		if _, ok := closed["example.com/d"]; ok {
			t.Fatalf("D only requires current C@v1.0.0, must not be held: %+v", closed["example.com/d"])
		}
		sorted := SortedHolds(closed)
		if len(sorted) != 3 || sorted[0].Path != "example.com/a" || sorted[2].Path != "example.com/c" {
			t.Fatalf("SortedHolds = %+v", sorted)
		}
	})

	t.Run("non-candidate intermediate hop and version-aware bump and cooldown", func(t *testing.T) {
		g := NewGraph()
		mustAddMod(t, g, "example.com/a", "module example.com/a\n\nrequire example.com/m v1.1.0\n")
		mustAddMod(t, g, "example.com/m", "module example.com/m\n\nrequire example.com/c v1.1.0\n")
		mustAddMod(t, g, "example.com/p1", "module example.com/p1\n\nrequire example.com/b v1.0.2\n")
		mustAddMod(t, g, "example.com/p2", "module example.com/p2\n\nrequire example.com/b v1.1.0\n")
		mustAddMod(t, g, "example.com/r1", "module example.com/r1\n\nrequire example.com/q v1.0.5\n")
		mustAddMod(t, g, "example.com/r2", "module example.com/r2\n\nrequire example.com/q v1.2.0\n")

		current := map[string]string{
			"example.com/a":  "v1.0.0",
			"example.com/m":  "v1.0.0",
			"example.com/c":  "v1.0.0",
			"example.com/b":  "v1.0.0",
			"example.com/p1": "v1.0.0",
			"example.com/p2": "v1.0.0",
			"example.com/q":  "v1.0.0",
			"example.com/r1": "v1.0.0",
			"example.com/r2": "v1.0.0",
		}
		// example.com/m is intentionally absent from candidates.
		candidates := map[string]string{
			"example.com/a":  "v1.2.0",
			"example.com/c":  "v1.1.0",
			"example.com/b":  "v1.2.0",
			"example.com/p1": "v1.0.1",
			"example.com/p2": "v1.0.1",
			"example.com/q":  "v1.2.0",
			"example.com/r1": "v1.0.1",
			"example.com/r2": "v1.0.1",
		}
		initialHolds := map[string]HoldRecord{
			"example.com/c": {
				Path:           "example.com/c",
				CurrentVersion: "v1.0.0",
				TargetVersion:  "v1.1.0",
				Reason:         HoldReason{Code: HoldCompileBreak},
			},
			"example.com/b": {
				Path:           "example.com/b",
				CurrentVersion: "v1.0.0",
				TargetVersion:  "v1.2.0",
				Reason:         HoldReason{Code: HoldBump, Bump: BumpPatch, CurrentVersion: "v1.0.0", TargetVersion: "v1.2.0"},
			},
			"example.com/q": {
				Path:           "example.com/q",
				CurrentVersion: "v1.0.0",
				TargetVersion:  "v1.2.0",
				Reason:         HoldReason{Code: HoldCooldown, Age: time.Hour, Cooldown: 72 * time.Hour},
			},
		}

		closed := ReverseClose(g, current, candidates, initialHolds)
		if rec, ok := closed["example.com/a"]; !ok || rec.CausedBy != "example.com/c" || rec.Reason.Code != HoldTransitive || rec.Reason.Cause == nil || rec.Reason.Cause.Code != HoldTransitive {
			t.Fatalf("A multi-hop hold = %+v", rec)
		}
		if _, ok := closed["example.com/m"]; ok {
			t.Fatalf("non-candidate intermediate M should not appear in held map: %+v", closed["example.com/m"])
		}
		if _, ok := closed["example.com/p1"]; ok {
			t.Fatalf("P1 requires allowed patch B@v1.0.2, must not be held")
		}
		if _, ok := closed["example.com/p2"]; !ok {
			t.Fatalf("P2 requires disallowed minor B@v1.1.0, must be held")
		}
		if _, ok := closed["example.com/r1"]; ok {
			t.Fatalf("R1 requires older Q@v1.0.5 < v1.2.0, must not be held")
		}
		if _, ok := closed["example.com/r2"]; !ok {
			t.Fatalf("R2 requires blocked Q@v1.2.0, must be held")
		}
	})
}

func mustAddMod(t *testing.T, g *Graph, modPath, content string) {
	t.Helper()
	if err := g.AddGoModBytes(modPath, modPath+".mod", []byte(content)); err != nil {
		t.Fatal(err)
	}
}
