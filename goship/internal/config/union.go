package config

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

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
	opt, err := readExternalTag(dec)
	if err != nil {
		return fmt.Errorf("vcs: %w", err)
	}
	tok, ok := opt.Unwrap()
	if !ok {
		return nil
	}

	switch name := tok.String(); name {
	case vcs.BackendAuto:
		c.Type = vcs.BackendAuto
		var empty struct{}
		if err := json.UnmarshalDecode(dec, &empty, json.RejectUnknownMembers(true)); err != nil {
			return err
		}
	case gitvcs.Name:
		c.Type = gitvcs.Name
		if err := json.UnmarshalDecode(dec, &c.Git, json.RejectUnknownMembers(true)); err != nil {
			return err
		}
	case hgvcs.Name:
		c.Type = hgvcs.Name
		if err := json.UnmarshalDecode(dec, &c.Hg, json.RejectUnknownMembers(true)); err != nil {
			return err
		}
	case fossilvcs.Name:
		c.Type = fossilvcs.Name
		if err := json.UnmarshalDecode(dec, &c.Fossil, json.RejectUnknownMembers(true)); err != nil {
			return err
		}
	case jjvcs.Name:
		c.Type = jjvcs.Name
		if err := json.UnmarshalDecode(dec, &c.JJ, json.RejectUnknownMembers(true)); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown vcs %q", strings.Clone(name))
	}

	if err := readExternalTagEnd(dec); err != nil {
		return fmt.Errorf("vcs: %w", err)
	}
	return nil
}

// MarshalJSONTo implements [json.MarshalerTo].
func (c VCSConfig) MarshalJSONTo(enc *jsontext.Encoder) error {
	switch c.Type {
	case gitvcs.Name:
		return marshalExternalTag(enc, gitvcs.Name, c.Git)
	case hgvcs.Name:
		return marshalExternalTag(enc, hgvcs.Name, c.Hg)
	case fossilvcs.Name:
		return marshalExternalTag(enc, fossilvcs.Name, c.Fossil)
	case jjvcs.Name:
		return marshalExternalTag(enc, jjvcs.Name, c.JJ)
	default:
		return marshalExternalTag(enc, vcs.BackendAuto, struct{}{})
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
	opt, err := readExternalTag(dec)
	if err != nil {
		return fmt.Errorf("workspace: %w", err)
	}
	tok, ok := opt.Unwrap()
	if !ok {
		return nil
	}

	switch name := tok.String(); workspace.Mode(name) {
	case workspace.ModeAuto:
		c.Type = workspace.ModeAuto
		if err := json.UnmarshalDecode(dec, &c.Auto, json.RejectUnknownMembers(true)); err != nil {
			return err
		}
	case workspace.ModeWork:
		c.Type = workspace.ModeWork
		if err := json.UnmarshalDecode(dec, &c.Work, json.RejectUnknownMembers(true)); err != nil {
			return err
		}
	case workspace.ModeWalk:
		c.Type = workspace.ModeWalk
		if err := json.UnmarshalDecode(dec, &c.Walk, json.RejectUnknownMembers(true)); err != nil {
			return err
		}
	case workspace.ModeModules:
		c.Type = workspace.ModeModules
		if err := json.UnmarshalDecode(dec, &c.Modules, json.RejectUnknownMembers(true)); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown workspace mode %q", strings.Clone(name))
	}

	if err := readExternalTagEnd(dec); err != nil {
		return fmt.Errorf("workspace: %w", err)
	}
	return nil
}

// MarshalJSONTo implements [json.MarshalerTo].
func (c WorkspaceConfig) MarshalJSONTo(enc *jsontext.Encoder) error {
	switch c.Type {
	case workspace.ModeWork:
		return marshalExternalTag(enc, string(workspace.ModeWork), c.Work)
	case workspace.ModeWalk:
		return marshalExternalTag(enc, string(workspace.ModeWalk), c.Walk)
	case workspace.ModeModules:
		return marshalExternalTag(enc, string(workspace.ModeModules), c.Modules)
	default:
		return marshalExternalTag(enc, string(workspace.ModeAuto), c.Auto)
	}
}

func marshalExternalTag(enc *jsontext.Encoder, tag string, val any) error {
	if err := enc.WriteToken(jsontext.BeginObject); err != nil {
		return err
	}
	if err := enc.WriteToken(jsontext.String(tag)); err != nil {
		return err
	}
	if err := json.MarshalEncode(enc, val); err != nil {
		return err
	}
	return enc.WriteToken(jsontext.EndObject)
}
