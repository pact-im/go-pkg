package version

import (
	"testing"
)

func TestParseSpec(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    Spec
		wantErr bool
	}{
		{
			name: "explicit",
			raw:  "v0.2.0",
			want: Spec{Explicit: "v0.2.0"},
		},
		{
			name: "explicit prerelease",
			raw:  "v0.2.0-rc.1",
			want: Spec{Explicit: "v0.2.0-rc.1"},
		},
		{
			name: "patch bump",
			raw:  "patch",
			want: Spec{Bump: BumpPatch},
		},
		{
			name: "minor bump with pre label",
			raw:  "minor-rc",
			want: Spec{Bump: BumpMinor, Prerelease: "rc"},
		},
		{
			name: "minor bump with numbered pre",
			raw:  "minor-rc.1",
			want: Spec{Bump: BumpMinor, Prerelease: "rc.1"},
		},
		{
			name: "pre bump bare",
			raw:  "pre",
			want: Spec{Bump: BumpPre},
		},
		{
			name: "pre bump channel",
			raw:  "pre-beta",
			want: Spec{Bump: BumpPre, Prerelease: "beta"},
		},
		{
			name: "release bump",
			raw:  "release",
			want: Spec{Bump: BumpRelease},
		},
		{
			name:    "release with pre fails",
			raw:     "release-rc",
			wantErr: true,
		},
		{
			name:    "empty pre suffix fails",
			raw:     "minor-",
			wantErr: true,
		},
		{
			name:    "incompatible suffix fails",
			raw:     "v2.0.0+incompatible",
			wantErr: true,
		},
		{
			name:    "build metadata fails",
			raw:     "v1.0.0+meta",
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
			got, err := ParseSpec(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseSpec(%q) = %+v, want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSpec(%q) unexpected error: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("ParseSpec(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParseOverrides(t *testing.T) {
	overrides, targets, err := ParseOverrides([]string{"a", "b=minor-rc", "c=v0.3.0", "d=release"})
	if err != nil {
		t.Fatalf("ParseOverrides unexpected error: %v", err)
	}
	if len(targets) != 1 || targets[0] != "a" {
		t.Fatalf("targets = %v, want [a]", targets)
	}
	want := map[string]Spec{
		"b": {Bump: BumpMinor, Prerelease: "rc"},
		"c": {Explicit: "v0.3.0"},
		"d": {Bump: BumpRelease},
	}
	for k, w := range want {
		if overrides[k] != w {
			t.Fatalf("overrides[%q] = %+v, want %+v", k, overrides[k], w)
		}
	}
}

func TestBump(t *testing.T) {
	tests := []struct {
		name    string
		latest  string
		kind    BumpKind
		pre     string
		want    string
		wantErr bool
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
			name:   "prerelease graduation on release",
			latest: "v1.2.3-rc.2",
			kind:   BumpRelease,
			want:   "v1.2.3",
		},
		{
			name:    "release on stable fails",
			latest:  "v1.2.3",
			kind:    BumpRelease,
			wantErr: true,
		},
		{
			name:   "minor with prerelease label auto appends .1",
			latest: "v1.2.3",
			kind:   BumpMinor,
			pre:    "rc",
			want:   "v1.3.0-rc.1",
		},
		{
			name:   "minor with numbered prerelease kept verbatim",
			latest: "v1.2.3",
			kind:   BumpMinor,
			pre:    "beta.0",
			want:   "v1.3.0-beta.0",
		},
		{
			name:   "pre increments trailing counter",
			latest: "v1.3.0-rc.1",
			kind:   BumpPre,
			want:   "v1.3.0-rc.2",
		},
		{
			name:   "pre with matching label increments counter",
			latest: "v1.3.0-rc.1",
			kind:   BumpPre,
			pre:    "rc",
			want:   "v1.3.0-rc.2",
		},
		{
			name:   "pre switches channel on same core version",
			latest: "v1.3.0-alpha.2",
			kind:   BumpPre,
			pre:    "beta",
			want:   "v1.3.0-beta.1",
		},
		{
			name:   "pre jumps to explicit higher counter",
			latest: "v1.3.0-rc.1",
			kind:   BumpPre,
			pre:    "rc.5",
			want:   "v1.3.0-rc.5",
		},
		{
			name:    "pre rejects channel downgrade",
			latest:  "v1.3.0-rc.1",
			kind:    BumpPre,
			pre:     "alpha",
			wantErr: true,
		},
		{
			name:    "pre on stable fails",
			latest:  "v1.2.3",
			kind:    BumpPre,
			pre:     "rc",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Bump(tc.latest, tc.kind, tc.pre)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Bump(%q, %q, %q) = %q, want error", tc.latest, tc.kind, tc.pre, got)
				}
				return
			}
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
		"v1.2.0",
		"v1.3.0+incompatible",
		"v2.0.0",
		"v2.1.0",
		"v3.0.0",
		"clock/v0.0.9",
		"clock/v0.0.24",
		"clock/v2.0.0",
		"clock/v2.1.0",
		"clock/sub/v0.1.0",
		"not-a-semver",
	}

	tests := []struct {
		name      string
		modPath   string
		modDir    string
		wantTag   string
		wantVer   string
		tagForVer string
		wantFor   string
	}{
		{
			name:      "root v1 ignores v2+ and +incompatible",
			modPath:   "example.com/foo",
			modDir:    ".",
			wantTag:   "v1.2.0",
			wantVer:   "v1.2.0",
			tagForVer: "v1.3.0",
			wantFor:   "v1.3.0",
		},
		{
			name:      "root v2 subdir uses root tag prefix",
			modPath:   "example.com/foo/v2",
			modDir:    "v2",
			wantTag:   "v2.1.0",
			wantVer:   "v2.1.0",
			tagForVer: "v2.2.0",
			wantFor:   "v2.2.0",
		},
		{
			name:      "root v2 major branch uses root tag prefix",
			modPath:   "example.com/foo/v2",
			modDir:    ".",
			wantTag:   "v2.1.0",
			wantVer:   "v2.1.0",
			tagForVer: "v2.2.0",
			wantFor:   "v2.2.0",
		},
		{
			name:      "root v3 subdir matches only v3",
			modPath:   "example.com/foo/v3",
			modDir:    "v3",
			wantTag:   "v3.0.0",
			wantVer:   "v3.0.0",
			tagForVer: "v3.1.0",
			wantFor:   "v3.1.0",
		},
		{
			name:      "submodule v0 ignores v2 tags",
			modPath:   "example.com/foo/clock",
			modDir:    "clock",
			wantTag:   "clock/v0.0.24",
			wantVer:   "v0.0.24",
			tagForVer: "v1.0.0",
			wantFor:   "clock/v1.0.0",
		},
		{
			name:      "submodule v2 subdir strips trailing v2",
			modPath:   "example.com/foo/clock/v2",
			modDir:    "clock/v2",
			wantTag:   "clock/v2.1.0",
			wantVer:   "v2.1.0",
			tagForVer: "v2.2.0",
			wantFor:   "clock/v2.2.0",
		},
		{
			name:      "unreleased submodule",
			modPath:   "example.com/foo/traces",
			modDir:    "traces",
			wantTag:   "",
			wantVer:   "",
			tagForVer: "v0.1.0",
			wantFor:   "traces/v0.1.0",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotTag, gotVer := LatestTag(tags, tc.modPath, tc.modDir)
			if gotTag != tc.wantTag || gotVer != tc.wantVer {
				t.Fatalf("LatestTag(%q, %q) = (%q, %q), want (%q, %q)", tc.modPath, tc.modDir, gotTag, gotVer, tc.wantTag, tc.wantVer)
			}
			if got := TagFor(tc.modPath, tc.modDir, tc.tagForVer); got != tc.wantFor {
				t.Fatalf("TagFor(%q, %q, %q) = %q, want %q", tc.modPath, tc.modDir, tc.tagForVer, got, tc.wantFor)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	tests := []struct {
		name      string
		modPath   string
		repo      string
		modDir    string
		latest    string
		spec      Spec
		overrides map[string]Spec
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
			name:    "unreleased v2 starts at v2.0.0",
			modPath: "example.com/foo/v2",
			modDir:  "v2",
			latest:  "",
			spec:    Spec{Bump: BumpPatch},
			want:    "v2.0.0",
		},
		{
			name:    "unreleased v3 with prerelease starts at v3.0.0-rc.1",
			modPath: "example.com/foo/v3",
			modDir:  "v3",
			latest:  "",
			spec:    Spec{Bump: BumpPatch, Prerelease: "rc"},
			want:    "v3.0.0-rc.1",
		},
		{
			name:    "incompatible explicit version rejected",
			modPath: "example.com/foo",
			modDir:  ".",
			latest:  "v1.0.0",
			spec:    Spec{Explicit: "v2.0.0+incompatible"},
			wantErr: true,
		},
		{
			name:      "explicit override takes precedence",
			modPath:   "example.com/foo",
			modDir:    "foo",
			latest:    "v0.1.0",
			spec:      Spec{Explicit: "v0.2.0"},
			overrides: map[string]Spec{"foo": {Explicit: "v0.3.0"}},
			want:      "v0.3.0",
		},
		{
			name:      "relative bump override takes precedence",
			modPath:   "example.com/foo",
			modDir:    "foo",
			latest:    "v0.1.0",
			spec:      Spec{Bump: BumpPatch},
			overrides: map[string]Spec{"foo": {Bump: BumpMinor, Prerelease: "rc"}},
			want:      "v0.2.0-rc.1",
		},
		{
			name:    "repo:dir override beats repo override",
			modPath: "example.com/foo",
			repo:    "lib",
			modDir:  ".",
			latest:  "v0.1.0",
			spec:    Spec{Bump: BumpPatch},
			overrides: map[string]Spec{
				"lib":   {Bump: BumpMinor},
				"lib:.": {Explicit: "v0.5.0"},
			},
			want: "v0.5.0",
		},
		{
			name:      "repo-level override applies to all modules in repo",
			modPath:   "example.com/foo",
			repo:      "lib",
			modDir:    "sub",
			latest:    "v0.1.0",
			spec:      Spec{Bump: BumpPatch},
			overrides: map[string]Spec{"lib": {Bump: BumpMinor}},
			want:      "v0.2.0",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Resolve(tc.modPath, tc.repo, tc.modDir, tc.latest, tc.spec, tc.overrides)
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
