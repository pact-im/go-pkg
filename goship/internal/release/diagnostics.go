package release

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"go.pact.im/x/jsonunion"

	"go.pact.im/x/goship/internal/apidiff"
	"go.pact.im/x/goship/internal/version"
)

// DiagnosticType identifies a non-fatal release planning diagnostic variant.
type DiagnosticType string

const (
	// DiagnosticAPICompatibility reports an exported API compatibility
	// violation detected under CheckWarn mode.
	DiagnosticAPICompatibility DiagnosticType = "apiCompatibility"

	// DiagnosticModTidy reports a module that bumped at least one dependency
	// whose go.mod changed since its previous release.
	DiagnosticModTidy DiagnosticType = "modTidy"
)

// APICompatibilityDiagnostic reports an exported API semver violation for a
// single module.
type APICompatibilityDiagnostic struct {
	Repo         string            `json:"repo,omitzero"`
	Module       string            `json:"module"`
	Dir          string            `json:"dir"`
	Kind         apidiff.IssueKind `json:"kind"`
	From         string            `json:"from"`
	To           string            `json:"to"`
	RequiredBump version.BumpKind  `json:"requiredBump"`
}

// Issue converts the diagnostic fields back into an [apidiff.CompatibilityIssue].
func (d APICompatibilityDiagnostic) Issue() apidiff.CompatibilityIssue {
	return apidiff.CompatibilityIssue{
		Kind:         d.Kind,
		From:         d.From,
		To:           d.To,
		RequiredBump: d.RequiredBump,
	}
}

// ModTidyDiagnostic reports a module whose bumped upstream dependencies had
// go.mod changes since their previous tag and may require running go mod tidy.
type ModTidyDiagnostic struct {
	Repo        string   `json:"repo,omitzero"`
	Module      string   `json:"module"`
	Dir         string   `json:"dir"`
	ChangedDeps []string `json:"changedDeps"`
}

// Diagnostic is an externally tagged non-fatal planning diagnostic.
type Diagnostic struct {
	Type             DiagnosticType
	APICompatibility APICompatibilityDiagnostic
	ModTidy          ModTidyDiagnostic
}

// String returns a concise human-readable description of the diagnostic.
func (d Diagnostic) String() string {
	switch d.Type {
	case DiagnosticAPICompatibility:
		return fmt.Sprintf("%s: %s", d.APICompatibility.Module, d.APICompatibility.Issue())
	case DiagnosticModTidy:
		return fmt.Sprintf(
			"%s: bumped dependencies had go.mod changes (%s); run go mod tidy",
			d.ModTidy.Module,
			strings.Join(d.ModTidy.ChangedDeps, ", "),
		)
	default:
		return string(d.Type)
	}
}

// MarshalJSONTo implements [json.MarshalerTo].
func (d *Diagnostic) MarshalJSONTo(enc *jsontext.Encoder) error {
	switch d.Type {
	case DiagnosticAPICompatibility:
		return jsonunion.MarshalExternalTag(enc, string(DiagnosticAPICompatibility), &d.APICompatibility)
	case DiagnosticModTidy:
		return jsonunion.MarshalExternalTag(enc, string(DiagnosticModTidy), &d.ModTidy)
	default:
		return fmt.Errorf("diagnostic: unknown type %q", d.Type)
	}
}

// UnmarshalJSONFrom implements [json.UnmarshalerFrom].
func (d *Diagnostic) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	*d = Diagnostic{}
	if err := jsonunion.ReadExternalTag(dec, func(tok jsontext.Token, dec *jsontext.Decoder) error {
		switch name := tok.String(); DiagnosticType(name) {
		case DiagnosticAPICompatibility:
			d.Type = DiagnosticAPICompatibility
			return json.UnmarshalDecode(dec, &d.APICompatibility, json.RejectUnknownMembers(true))
		case DiagnosticModTidy:
			d.Type = DiagnosticModTidy
			return json.UnmarshalDecode(dec, &d.ModTidy, json.RejectUnknownMembers(true))
		default:
			return fmt.Errorf("unknown diagnostic type %q", strings.Clone(name))
		}
	}); err != nil {
		return fmt.Errorf("diagnostic: %w", err)
	}
	if d.Type == "" {
		return errors.New("diagnostic: missing type tag")
	}
	return nil
}
