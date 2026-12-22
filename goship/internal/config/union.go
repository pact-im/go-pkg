package config

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"go.pact.im/x/jsonunion"

	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/vcs/fossilvcs"
	"go.pact.im/x/goship/internal/vcs/gitvcs"
	"go.pact.im/x/goship/internal/vcs/hgvcs"
	"go.pact.im/x/goship/internal/vcs/jjvcs"
	"go.pact.im/x/goship/internal/workspace"
)

// AutoConfig configures automatic workspace loading (go.work if present, else walk).
type AutoConfig struct{}

// WorkConfig configures go.work-based workspace loading.
type WorkConfig struct {
	File string `json:"file,omitzero"`
}

// WalkConfig configures VCS tree-walk workspace loading.
type WalkConfig struct{}

// ModulesConfig configures explicit module-directory workspace loading.
type ModulesConfig struct {
	Dirs []string `json:"dirs,omitzero"`
}

// VCSConfig is an externally tagged VCS configuration.
type VCSConfig struct {
	Type   string
	Git    gitvcs.Config
	Hg     hgvcs.Config
	Fossil fossilvcs.Config
	JJ     jjvcs.Config
}

// IsZero reports whether no VCS variant is selected.
func (c VCSConfig) IsZero() bool { return c.Type == "" }

// Name returns the selected VCS backend name (vcs.BackendAuto when unset).
func (c VCSConfig) Name() string { return cmp.Or(c.Type, vcs.BackendAuto) }

// UnmarshalJSONFrom implements [json.UnmarshalerFrom].
func (c *VCSConfig) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	*c = VCSConfig{}
	if err := jsonunion.ReadExternalTag(dec, func(tok jsontext.Token, dec *jsontext.Decoder) error {
		switch name := tok.String(); name {
		case vcs.BackendAuto:
			c.Type = vcs.BackendAuto
			var empty struct{}
			return json.UnmarshalDecode(dec, &empty, json.RejectUnknownMembers(true))
		case gitvcs.Name:
			c.Type = gitvcs.Name
			return json.UnmarshalDecode(dec, &c.Git, json.RejectUnknownMembers(true))
		case hgvcs.Name:
			c.Type = hgvcs.Name
			return json.UnmarshalDecode(dec, &c.Hg, json.RejectUnknownMembers(true))
		case fossilvcs.Name:
			c.Type = fossilvcs.Name
			return json.UnmarshalDecode(dec, &c.Fossil, json.RejectUnknownMembers(true))
		case jjvcs.Name:
			c.Type = jjvcs.Name
			return json.UnmarshalDecode(dec, &c.JJ, json.RejectUnknownMembers(true))
		default:
			return fmt.Errorf("unknown vcs %q", strings.Clone(name))
		}
	}); err != nil {
		return fmt.Errorf("vcs: %w", err)
	}
	return nil
}

// MarshalJSONTo implements [json.MarshalerTo].
func (c *VCSConfig) MarshalJSONTo(enc *jsontext.Encoder) error {
	switch c.Type {
	case gitvcs.Name:
		return jsonunion.MarshalExternalTag(enc, gitvcs.Name, &c.Git)
	case hgvcs.Name:
		return jsonunion.MarshalExternalTag(enc, hgvcs.Name, &c.Hg)
	case fossilvcs.Name:
		return jsonunion.MarshalExternalTag(enc, fossilvcs.Name, &c.Fossil)
	case jjvcs.Name:
		return jsonunion.MarshalExternalTag(enc, jjvcs.Name, &c.JJ)
	default:
		return jsonunion.MarshalExternalTag(enc, vcs.BackendAuto, &struct{}{})
	}
}

// WorkspaceConfig is an externally tagged workspace configuration.
type WorkspaceConfig struct {
	Type    workspace.Mode
	Auto    AutoConfig
	Work    WorkConfig
	Walk    WalkConfig
	Modules ModulesConfig
}

// IsZero reports whether no workspace variant is selected.
func (c WorkspaceConfig) IsZero() bool { return c.Type == "" }

// Mode returns the selected workspace mode (workspace.ModeAuto when unset).
func (c WorkspaceConfig) Mode() workspace.Mode { return cmp.Or(c.Type, workspace.ModeAuto) }

// Loader constructs the workspace.Loader described by this configuration.
func (c WorkspaceConfig) Loader() (workspace.Loader, error) {
	switch c.Type {
	case "", workspace.ModeAuto:
		return &workspace.AutoLoader{}, nil
	case workspace.ModeWork:
		return &workspace.WorkLoader{File: c.Work.File}, nil
	case workspace.ModeWalk:
		return &workspace.WalkLoader{}, nil
	case workspace.ModeModules:
		if len(c.Modules.Dirs) == 0 {
			return nil, errors.New("workspace.modules.dirs must not be empty")
		}
		return &workspace.ModulesLoader{Dirs: c.Modules.Dirs}, nil
	default:
		return nil, fmt.Errorf("unknown workspace mode %q", c.Type)
	}
}

// UnmarshalJSONFrom implements [json.UnmarshalerFrom].
func (c *WorkspaceConfig) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	*c = WorkspaceConfig{}
	if err := jsonunion.ReadExternalTag(dec, func(tok jsontext.Token, dec *jsontext.Decoder) error {
		switch name := tok.String(); workspace.Mode(name) {
		case workspace.ModeAuto:
			c.Type = workspace.ModeAuto
			return json.UnmarshalDecode(dec, &c.Auto, json.RejectUnknownMembers(true))
		case workspace.ModeWork:
			c.Type = workspace.ModeWork
			return json.UnmarshalDecode(dec, &c.Work, json.RejectUnknownMembers(true))
		case workspace.ModeWalk:
			c.Type = workspace.ModeWalk
			return json.UnmarshalDecode(dec, &c.Walk, json.RejectUnknownMembers(true))
		case workspace.ModeModules:
			c.Type = workspace.ModeModules
			return json.UnmarshalDecode(dec, &c.Modules, json.RejectUnknownMembers(true))
		default:
			return fmt.Errorf("unknown workspace mode %q", strings.Clone(name))
		}
	}); err != nil {
		return fmt.Errorf("workspace: %w", err)
	}
	return nil
}

// MarshalJSONTo implements [json.MarshalerTo].
func (c *WorkspaceConfig) MarshalJSONTo(enc *jsontext.Encoder) error {
	switch c.Type {
	case workspace.ModeWork:
		return jsonunion.MarshalExternalTag(enc, string(workspace.ModeWork), &c.Work)
	case workspace.ModeWalk:
		return jsonunion.MarshalExternalTag(enc, string(workspace.ModeWalk), &c.Walk)
	case workspace.ModeModules:
		return jsonunion.MarshalExternalTag(enc, string(workspace.ModeModules), &c.Modules)
	default:
		return jsonunion.MarshalExternalTag(enc, string(workspace.ModeAuto), &c.Auto)
	}
}
