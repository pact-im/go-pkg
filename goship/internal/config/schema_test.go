package config

import (
	"encoding/json/v2"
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
			if cfg.Workspace.WorkFile() != tc.wantWorkFile {
				t.Fatalf("Workspace.WorkFile() = %q, want %q", cfg.Workspace.WorkFile(), tc.wantWorkFile)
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
