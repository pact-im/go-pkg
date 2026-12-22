package release_test

import (
	"encoding/json/v2"
	"slices"
	"strings"
	"testing"

	"go.pact.im/x/goship/internal/apidiff"
	"go.pact.im/x/goship/internal/release"
	"go.pact.im/x/goship/internal/version"
)

func TestDiagnosticJSONRoundTrip(t *testing.T) {
	tests := []struct {
		name     string
		diag     release.Diagnostic
		wantJSON string
	}{
		{
			name: "apiCompatibility",
			diag: release.Diagnostic{
				Type: release.DiagnosticAPICompatibility,
				APICompatibility: release.APICompatibilityDiagnostic{
					Repo:         "x",
					Module:       "go.pact.im/x/foo",
					Dir:          "foo",
					Kind:         apidiff.IssueIncompatibleRequiresMajor,
					From:         "v1.2.0",
					To:           "v1.2.1",
					RequiredBump: version.BumpMajor,
				},
			},
			wantJSON: `{"apiCompatibility":{"repo":"x","module":"go.pact.im/x/foo","dir":"foo","kind":"incompatibleRequiresMajor","from":"v1.2.0","to":"v1.2.1","requiredBump":"major"}}`,
		},
		{
			name: "modTidy",
			diag: release.Diagnostic{
				Type: release.DiagnosticModTidy,
				ModTidy: release.ModTidyDiagnostic{
					Module:      "go.pact.im/x/httprange",
					Dir:         "httprange",
					ChangedDeps: []string{"go.pact.im/x/httpclient"},
				},
			},
			wantJSON: `{"modTidy":{"module":"go.pact.im/x/httprange","dir":"httprange","changedDeps":["go.pact.im/x/httpclient"]}}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(&tc.diag)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			if string(data) != tc.wantJSON {
				t.Fatalf("json = %s, want %s", data, tc.wantJSON)
			}
			var got release.Diagnostic
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if got.Type != tc.diag.Type || got.String() != tc.diag.String() {
				t.Fatalf("round-trip mismatch: got %+v, want %+v", got, tc.diag)
			}
		})
	}

	for _, bad := range []string{`{}`, `null`, `{"unknown":{}}`, `{"modTidy":{},"apiCompatibility":{}}`, `{"modTidy":{"extra":1}}`} {
		t.Run("reject "+bad, func(t *testing.T) {
			var got release.Diagnostic
			if err := json.Unmarshal([]byte(bad), &got); err == nil {
				t.Fatalf("Unmarshal(%s) = %+v, want error", bad, got)
			}
		})
	}
}

func TestSkipReasonJSONRoundTrip(t *testing.T) {
	tests := []struct {
		name     string
		reason   release.SkipReason
		wantJSON string
		wantText string
	}{
		{
			name:     "consumerOnly",
			reason:   release.SkipReason{Type: release.SkipConsumerOnly},
			wantJSON: `{"consumerOnly":{}}`,
			wantText: "consumer-only repository",
		},
		{
			name: "excludedVersion",
			reason: release.SkipReason{
				Type: release.SkipExcludedVersion,
				ExcludedVersion: release.ExcludedVersionSkip{
					Version:    "v0.0.0-00010101000000-000000000000",
					Dependency: "example.com/a",
				},
			},
			wantJSON: `{"excludedVersion":{"version":"v0.0.0-00010101000000-000000000000","dependency":"example.com/a"}}`,
			wantText: "requires excluded version v0.0.0-00010101000000-000000000000 (example.com/a)",
		},
		{
			name:     "notIncluded",
			reason:   release.SkipReason{Type: release.SkipNotIncluded},
			wantJSON: `{"notIncluded":{}}`,
			wantText: "not matched by include",
		},
		{
			name:     "excluded",
			reason:   release.SkipReason{Type: release.SkipExcluded},
			wantJSON: `{"excluded":{}}`,
			wantText: "matched by exclude",
		},
		{
			name:     "notTargeted",
			reason:   release.SkipReason{Type: release.SkipNotTargeted},
			wantJSON: `{"notTargeted":{}}`,
			wantText: "not in target list",
		},
		{
			name: "unchanged",
			reason: release.SkipReason{
				Type:      release.SkipUnchanged,
				Unchanged: release.UnchangedSkip{SinceTag: "a/v0.1.0"},
			},
			wantJSON: `{"unchanged":{"sinceTag":"a/v0.1.0"}}`,
			wantText: "unchanged since a/v0.1.0",
		},
		{
			name: "tagExists",
			reason: release.SkipReason{
				Type:      release.SkipTagExists,
				TagExists: release.TagExistsSkip{Tag: "a/v0.1.0"},
			},
			wantJSON: `{"tagExists":{"tag":"a/v0.1.0"}}`,
			wantText: "tag a/v0.1.0 already exists",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.reason.String(); got != tc.wantText {
				t.Fatalf("String() = %q, want %q", got, tc.wantText)
			}
			data, err := json.Marshal(&tc.reason)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			if string(data) != tc.wantJSON {
				t.Fatalf("json = %s, want %s", data, tc.wantJSON)
			}
			var got release.SkipReason
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if got != tc.reason {
				t.Fatalf("round-trip = %+v, want %+v", got, tc.reason)
			}
		})
	}

	for _, bad := range []string{`{}`, `null`, `{"bogus":{}}`, `{"excluded":{},"notIncluded":{}}`} {
		t.Run("reject "+bad, func(t *testing.T) {
			var got release.SkipReason
			if err := json.Unmarshal([]byte(bad), &got); err == nil {
				t.Fatalf("Unmarshal(%s) = %+v, want error", bad, got)
			}
		})
	}
}

func TestOpJSONRoundTrip(t *testing.T) {
	ops := []release.Op{
		{
			Type: release.OpCommit,
			Commit: release.CommitOp{
				Layer:   1,
				Repo:    "x",
				Message: "chore: bump deps",
				Updates: []release.DepUpdate{{
					Path:           "example.com/ex",
					Dir:            "ex",
					Deps:           []string{"example.com/b"},
					TransitiveDeps: []string{"example.com/a"},
				}},
			},
		},
		{
			Type: release.OpTag,
			Tag: release.TagOp{
				Layer: 0,
				Repo:  "x",
				Module: release.ModulePlan{
					Repo:          "x",
					Path:          "example.com/a",
					Dir:           "a",
					TargetVersion: "v0.1.0",
					Tag:           "a/v0.1.0",
					Changed:       true,
				},
				NeedChecksum: true,
			},
		},
	}

	data, err := json.Marshal(ops)
	if err != nil {
		t.Fatalf("Marshal(ops): %v", err)
	}
	if !strings.Contains(string(data), `{"commit":`) || !strings.Contains(string(data), `{"tag":`) {
		t.Fatalf("unexpected externally tagged ops JSON: %s", data)
	}
	var got []release.Op
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("Unmarshal(ops): %v", err)
	}
	if len(got) != 2 || got[0].Type != release.OpCommit || got[1].Type != release.OpTag {
		t.Fatalf("got ops = %+v", got)
	}
	if got[0].Layer() != 1 || got[0].Repo() != "x" || !slices.Equal(got[0].Commit.Updates[0].TransitiveDeps, []string{"example.com/a"}) {
		t.Fatalf("commit op mismatch: %+v", got[0])
	}
	if got[1].Layer() != 0 || got[1].Repo() != "x" || !got[1].Tag.NeedChecksum || got[1].Tag.Module.Tag != "a/v0.1.0" {
		t.Fatalf("tag op mismatch: %+v", got[1])
	}

	for _, bad := range []string{`{}`, `null`, `{"unknown":{}}`} {
		var badOp release.Op
		if err := json.Unmarshal([]byte(bad), &badOp); err == nil {
			t.Fatalf("Unmarshal(%s) = %+v, want error", bad, badOp)
		}
	}
}
