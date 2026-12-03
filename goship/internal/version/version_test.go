package version

import (
	"testing"
)

func TestParseSpec(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		pre     string
		want    Spec
		wantErr bool
	}{
		{
			name: "explicit",
			raw:  "v0.2.0",
			want: Spec{Explicit: "v0.2.0"},
		},
		{
			name: "patch bump",
			raw:  "patch",
			want: Spec{Bump: BumpPatch},
		},
		{
			name: "minor bump with pre",
			raw:  "minor",
			pre:  "rc.1",
			want: Spec{Bump: BumpMinor, Prerelease: "rc.1"},
		},
		{
			name:    "explicit with pre fails",
			raw:     "v0.2.0",
			pre:     "rc.1",
			wantErr: true,
		},
		{
			name:    "non-canonical fails",
			raw:     "v0.2",
			wantErr: true,
		},
		{
			name:    "invalid fails",
			raw:     "not-a-version",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSpec(tc.raw, tc.pre)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseSpec(%q, %q) = %+v, want error", tc.raw, tc.pre, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSpec(%q, %q) unexpected error: %v", tc.raw, tc.pre, err)
			}
			if got != tc.want {
				t.Fatalf("ParseSpec(%q, %q) = %+v, want %+v", tc.raw, tc.pre, got, tc.want)
			}
		})
	}
}

func TestBump(t *testing.T) {
	tests := []struct {
		name   string
		latest string
		kind   BumpKind
		pre    string
		want   string
	}{
		{
			name:   "initial patch",
			latest: "",
			kind:   BumpPatch,
			want:   "v0.0.1",
		},
		{
			name:   "initial minor",
			latest: "",
			kind:   BumpMinor,
			want:   "v0.1.0",
		},
		{
			name:   "patch increment",
			latest: "v0.2.4",
			kind:   BumpPatch,
			want:   "v0.2.5",
		},
		{
			name:   "minor resets patch",
			latest: "v0.2.4",
			kind:   BumpMinor,
			want:   "v0.3.0",
		},
		{
			name:   "major resets minor and patch",
			latest: "v1.2.4",
			kind:   BumpMajor,
			want:   "v2.0.0",
		},
		{
			name:   "prerelease graduation on patch",
			latest: "v1.2.3-rc.1",
			kind:   BumpPatch,
			want:   "v1.2.3",
		},
		{
			name:   "minor with prerelease",
			latest: "v1.2.3",
			kind:   BumpMinor,
			pre:    "beta.1",
			want:   "v1.3.0-beta.1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Bump(tc.latest, tc.kind, tc.pre)
			if err != nil {
				t.Fatalf("Bump unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Bump(%q, %q, %q) = %q, want %q", tc.latest, tc.kind, tc.pre, got, tc.want)
			}
		})
	}
}

func TestLatestTagAndTagFor(t *testing.T) {
	tags := []string{
		"v0.1.0",
		"v0.2.0",
		"clock/v0.0.9",
		"clock/v0.0.24",
		"clock/sub/v0.1.0",
		"not-a-semver",
	}

	tests := []struct {
		name      string
		modDir    string
		wantTag   string
		wantVer   string
		tagForVer string
		wantFor   string
	}{
		{
			name:      "root module",
			modDir:    ".",
			wantTag:   "v0.2.0",
			wantVer:   "v0.2.0",
			tagForVer: "v1.0.0",
			wantFor:   "v1.0.0",
		},
		{
			name:      "submodule",
			modDir:    "clock",
			wantTag:   "clock/v0.0.24",
			wantVer:   "v0.0.24",
			tagForVer: "v1.0.0",
			wantFor:   "clock/v1.0.0",
		},
		{
			name:      "unreleased submodule",
			modDir:    "traces",
			wantTag:   "",
			wantVer:   "",
			tagForVer: "v0.1.0",
			wantFor:   "traces/v0.1.0",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotTag, gotVer := LatestTag(tags, tc.modDir)
			if gotTag != tc.wantTag || gotVer != tc.wantVer {
				t.Fatalf("LatestTag(%q) = (%q, %q), want (%q, %q)", tc.modDir, gotTag, gotVer, tc.wantTag, tc.wantVer)
			}
			if got := TagFor(tc.modDir, tc.tagForVer); got != tc.wantFor {
				t.Fatalf("TagFor(%q, %q) = %q, want %q", tc.modDir, tc.tagForVer, got, tc.wantFor)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	tests := []struct {
		name      string
		modPath   string
		modDir    string
		latest    string
		spec      Spec
		overrides map[string]string
		want      string
		wantErr   bool
	}{
		{
			name:    "v2 without suffix fails",
			modPath: "example.com/foo",
			modDir:  "foo",
			latest:  "v1.0.0",
			spec:    Spec{Bump: BumpMajor},
			wantErr: true,
		},
		{
			name:    "v2 with suffix succeeds",
			modPath: "example.com/foo/v2",
			modDir:  "foo",
			latest:  "v2.0.0",
			spec:    Spec{Bump: BumpMinor},
			want:    "v2.1.0",
		},
		{
			name:      "override takes precedence",
			modPath:   "example.com/foo",
			modDir:    "foo",
			latest:    "v0.1.0",
			spec:      Spec{Explicit: "v0.2.0"},
			overrides: map[string]string{"foo": "v0.3.0"},
			want:      "v0.3.0",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Resolve(tc.modPath, tc.modDir, tc.latest, tc.spec, tc.overrides)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Resolve() = %q, want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("Resolve() unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Resolve() = %q, want %q", got, tc.want)
			}
		})
	}
}
