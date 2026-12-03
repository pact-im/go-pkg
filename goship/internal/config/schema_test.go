package config

import (
	"encoding/json/v2"
	"slices"
	"testing"

	"go.pact.im/x/goship/internal/workspace"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name           string
		input          string
		wantVCS        string
		wantGitProgram string
		wantGitSign    *bool
		wantWSMode     workspace.Mode
		wantWorkFile   string
		wantModDirs    []string
		wantErr        bool
	}{
		{
			name:       "empty object gets defaults",
			input:      `{}`,
			wantVCS:    "auto",
			wantWSMode: workspace.ModeAuto,
		},
		{
			name:       "null and empty tagged objects get defaults",
			input:      `{"vcs":null,"workspace":{}}`,
			wantVCS:    "auto",
			wantWSMode: workspace.ModeAuto,
		},
		{
			name:       "externally tagged empty variants",
			input:      `{"vcs":{"hg":{}},"workspace":{"walk":{}},"exclude":["_tools"]}`,
			wantVCS:    "hg",
			wantWSMode: workspace.ModeWalk,
		},
		{
			name: "externally tagged typed structs decode directly",
			input: `{
				"vcs": {"git": {"program": "/usr/local/bin/git", "annotated": false, "sign": true}},
				"workspace": {"work": {"file": "go.work.example"}}
			}`,
			wantVCS:        "git",
			wantGitProgram: "/usr/local/bin/git",
			wantGitSign:    new(true),
			wantWSMode:     workspace.ModeWork,
			wantWorkFile:   "go.work.example",
		},
		{
			name:        "explicit modules workspace",
			input:       `{"workspace": {"modules": {"dirs": ["./a", "sub/b"]}}}`,
			wantVCS:     "auto",
			wantWSMode:  workspace.ModeModules,
			wantModDirs: []string{"./a", "sub/b"},
		},
		{
			name:    "auto workspace rejects file option",
			input:   `{"workspace": {"auto": {"file": "go.work"}}}`,
			wantErr: true,
		},
		{
			name:    "modules workspace rejects empty dirs",
			input:   `{"workspace": {"modules": {}}}`,
			wantErr: true,
		},
		{
			name:    "unknown nested backend field is rejected at parse time",
			input:   `{"vcs": {"git": {"anotated": false}}}`,
			wantErr: true,
		},
		{
			name:    "multiple vcs variants fails",
			input:   `{"vcs": {"git": {}, "hg": {}}}`,
			wantErr: true,
		},
		{
			name:    "unknown vcs tag fails",
			input:   `{"vcs": {"cvs": {}}}`,
			wantErr: true,
		},
		{
			name:    "string instead of externally tagged object fails",
			input:   `{"vcs": "git"}`,
			wantErr: true,
		},
		{
			name:    "unknown top-level field is rejected",
			input:   `{"unknownField":true}`,
			wantErr: true,
		},
		{
			name:       "consumer-only repo config with tag false",
			input:      `{"tag": false}`,
			wantVCS:    "auto",
			wantWSMode: workspace.ModeAuto,
		},
		{
			name:    "use field is rejected in per-repo goship.json",
			input:   `{"use": {"lib": "../lib"}}`,
			wantErr: true,
		},
		{
			name:    "malformed json fails",
			input:   `{`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Parse() = %+v, want error", cfg)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse() unexpected error: %v", err)
			}
			if cfg.VCS.Name() != tc.wantVCS {
				t.Fatalf("VCS.Name() = %q, want %q", cfg.VCS.Name(), tc.wantVCS)
			}
			if tc.wantGitProgram != "" && cfg.VCS.Git.Program != tc.wantGitProgram {
				t.Fatalf("VCS.Git.Program = %q, want %q", cfg.VCS.Git.Program, tc.wantGitProgram)
			}
			if tc.wantGitSign != nil {
				if cfg.VCS.Git.Sign == nil || *cfg.VCS.Git.Sign != *tc.wantGitSign {
					t.Fatalf("VCS.Git = %+v, want Sign=%v", cfg.VCS.Git, *tc.wantGitSign)
				}
			}
			if cfg.Workspace.Mode() != tc.wantWSMode {
				t.Fatalf("Workspace.Mode() = %q, want %q", cfg.Workspace.Mode(), tc.wantWSMode)
			}
			if cfg.Workspace.Work.File != tc.wantWorkFile {
				t.Fatalf("Workspace.Work.File = %q, want %q", cfg.Workspace.Work.File, tc.wantWorkFile)
			}
			if !slices.Equal(cfg.Workspace.Modules.Dirs, tc.wantModDirs) {
				t.Fatalf("Workspace.Modules.Dirs = %v, want %v", cfg.Workspace.Modules.Dirs, tc.wantModDirs)
			}
			if _, err := cfg.Workspace.Loader(); err != nil {
				t.Fatalf("Workspace.Loader() unexpected error: %v", err)
			}

			encoded, err := json.Marshal(cfg)
			if err != nil {
				t.Fatalf("json.Marshal(cfg) failed: %v", err)
			}
			roundTripped, err := Parse(encoded)
			if err != nil {
				t.Fatalf("Parse(roundTrip) failed: %v\njson: %s", err, encoded)
			}
			if roundTripped.VCS.Name() != cfg.VCS.Name() || roundTripped.Workspace.Mode() != cfg.Workspace.Mode() {
				t.Fatalf("round-trip mismatch: got %+v, want %+v", roundTripped, cfg)
			}
		})
	}
}

func TestParseWorkFile(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{
			name:  "valid work file",
			input: `{"use": {"go-pkg": "./go-pkg", "pact-go": "./pact-go"}, "check": "warn"}`,
		},
		{
			name:    "empty use map fails",
			input:   `{}`,
			wantErr: true,
		},
		{
			name:    "empty dir in use fails",
			input:   `{"use": {"lib": ""}}`,
			wantErr: true,
		},
		{
			name:    "unknown field rejected",
			input:   `{"use": {"lib": "./lib"}, "exclude": ["_tools"]}`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			wf, err := ParseWorkFile([]byte(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseWorkFile() = %+v, want error", wf)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseWorkFile() unexpected error: %v", err)
			}
		})
	}
}
