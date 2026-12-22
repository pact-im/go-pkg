package release

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"go.pact.im/x/jsonunion"

	"go.pact.im/x/goship/internal/apidiff"
)

// OpType identifies an atomic operation inside a release [Plan].
type OpType string

const (
	// OpCommit updates go.mod/go.sum files in a repository and creates a commit.
	OpCommit OpType = "commit"
	// OpTag creates a VCS tag for a released module (and computes checksums if needed).
	OpTag OpType = "tag"
)

// DepUpdate describes a module whose go.mod/go.sum will be updated with newly
// released workspace dependencies.
type DepUpdate struct {
	Path           string   `json:"path"`
	Dir            string   `json:"dir"`
	Deps           []string `json:"deps,omitzero"`
	TransitiveDeps []string `json:"transitiveDeps,omitzero"`
}

// ModulePlan describes the planned release of a single module.
type ModulePlan struct {
	Repo            string              `json:"repo,omitzero"`
	Path            string              `json:"path"`
	Dir             string              `json:"dir"`
	PreviousTag     string              `json:"previousTag,omitzero"`
	PreviousVersion string              `json:"previousVersion,omitzero"`
	TargetVersion   string              `json:"targetVersion"`
	Tag             string              `json:"tag"`
	TagMessage      string              `json:"tagMessage,omitzero"`
	Deps            []string            `json:"deps,omitzero"`
	Changed         bool                `json:"changed"`
	ChangedFiles    int                 `json:"changedFiles,omitzero"`
	APIDiff         *apidiff.ModuleDiff `json:"apiDiff,omitzero"`
}

// CommitOp updates go.mod and go.sum files in a repository and creates a commit.
type CommitOp struct {
	Layer   int         `json:"layer"`
	Repo    string      `json:"repo,omitzero"`
	Message string      `json:"message"`
	Updates []DepUpdate `json:"updates"`
}

// TagOp creates a VCS tag for a released module and optionally computes its
// checksums for downstream layers.
type TagOp struct {
	Layer        int        `json:"layer"`
	Repo         string     `json:"repo,omitzero"`
	Module       ModulePlan `json:"module"`
	NeedChecksum bool       `json:"needChecksum,omitzero"`
}

// Op is an externally tagged operation in a release [Plan]'s execution log.
type Op struct {
	Type   OpType
	Commit CommitOp
	Tag    TagOp
}

// Layer returns the release layer index of the operation.
func (op Op) Layer() int {
	switch op.Type {
	case OpCommit:
		return op.Commit.Layer
	case OpTag:
		return op.Tag.Layer
	default:
		return 0
	}
}

// Repo returns the repository name targeted by the operation.
func (op Op) Repo() string {
	switch op.Type {
	case OpCommit:
		return op.Commit.Repo
	case OpTag:
		return op.Tag.Repo
	default:
		return ""
	}
}

// MarshalJSONTo implements [json.MarshalerTo].
func (op *Op) MarshalJSONTo(enc *jsontext.Encoder) error {
	switch op.Type {
	case OpCommit:
		return jsonunion.MarshalExternalTag(enc, string(OpCommit), &op.Commit)
	case OpTag:
		return jsonunion.MarshalExternalTag(enc, string(OpTag), &op.Tag)
	default:
		return fmt.Errorf("op: unknown type %q", op.Type)
	}
}

// UnmarshalJSONFrom implements [json.UnmarshalerFrom].
func (op *Op) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	*op = Op{}
	if err := jsonunion.ReadExternalTag(dec, func(tok jsontext.Token, dec *jsontext.Decoder) error {
		switch name := tok.String(); OpType(name) {
		case OpCommit:
			op.Type = OpCommit
			return json.UnmarshalDecode(dec, &op.Commit, json.RejectUnknownMembers(true))
		case OpTag:
			op.Type = OpTag
			return json.UnmarshalDecode(dec, &op.Tag, json.RejectUnknownMembers(true))
		default:
			return fmt.Errorf("unknown op type %q", strings.Clone(name))
		}
	}); err != nil {
		return fmt.Errorf("op: %w", err)
	}
	if op.Type == "" {
		return errors.New("op: missing type tag")
	}
	return nil
}
