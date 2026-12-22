package release

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"go.pact.im/x/jsonunion"

	"go.pact.im/x/goship/internal/modgraph"
)

// SkipType identifies why a module was excluded from inspection or release.
type SkipType string

const (
	// SkipConsumerOnly reports a module in a repository configured with tag=false.
	SkipConsumerOnly SkipType = "consumerOnly"
	// SkipExcludedVersion reports a module requiring an excluded dependency version.
	SkipExcludedVersion SkipType = "excludedVersion"
	// SkipNotIncluded reports a module that did not match any include pattern.
	SkipNotIncluded SkipType = "notIncluded"
	// SkipExcluded reports a module matching an exclude pattern.
	SkipExcluded SkipType = "excluded"
	// SkipNotTargeted reports a module omitted by explicit CLI targets.
	SkipNotTargeted SkipType = "notTargeted"
	// SkipUnchanged reports a module with no changes since its latest tag.
	SkipUnchanged SkipType = "unchanged"
	// SkipTagExists reports a module skipped under SkipExisting because its
	// target tag already exists.
	SkipTagExists SkipType = "tagExists"
)

// ExcludedVersionSkip identifies the excluded dependency version that caused
// a module to be skipped.
type ExcludedVersionSkip struct {
	Version    string `json:"version"`
	Dependency string `json:"dependency"`
}

// UnchangedSkip identifies the tag relative to which a module had no changes.
type UnchangedSkip struct {
	SinceTag string `json:"sinceTag"`
}

// TagExistsSkip identifies the existing tag that caused a module to be skipped.
type TagExistsSkip struct {
	Tag string `json:"tag"`
}

// SkipReason is an externally tagged explanation for why a module was skipped.
type SkipReason struct {
	Type            SkipType
	ConsumerOnly    struct{}
	ExcludedVersion ExcludedVersionSkip
	NotIncluded     struct{}
	Excluded        struct{}
	NotTargeted     struct{}
	Unchanged       UnchangedSkip
	TagExists       TagExistsSkip
}

// String returns a human-readable description of the skip reason.
func (r SkipReason) String() string {
	switch r.Type {
	case SkipConsumerOnly:
		return "consumer-only repository"
	case SkipExcludedVersion:
		return fmt.Sprintf("requires excluded version %s (%s)", r.ExcludedVersion.Version, r.ExcludedVersion.Dependency)
	case SkipNotIncluded:
		return "not matched by include"
	case SkipExcluded:
		return "matched by exclude"
	case SkipNotTargeted:
		return "not in target list"
	case SkipUnchanged:
		return "unchanged since " + r.Unchanged.SinceTag
	case SkipTagExists:
		return fmt.Sprintf("tag %s already exists", r.TagExists.Tag)
	default:
		return string(r.Type)
	}
}

// MarshalJSONTo implements [json.MarshalerTo].
func (r *SkipReason) MarshalJSONTo(enc *jsontext.Encoder) error {
	switch r.Type {
	case SkipConsumerOnly:
		return jsonunion.MarshalExternalTag(enc, string(SkipConsumerOnly), &r.ConsumerOnly)
	case SkipExcludedVersion:
		return jsonunion.MarshalExternalTag(enc, string(SkipExcludedVersion), &r.ExcludedVersion)
	case SkipNotIncluded:
		return jsonunion.MarshalExternalTag(enc, string(SkipNotIncluded), &r.NotIncluded)
	case SkipExcluded:
		return jsonunion.MarshalExternalTag(enc, string(SkipExcluded), &r.Excluded)
	case SkipNotTargeted:
		return jsonunion.MarshalExternalTag(enc, string(SkipNotTargeted), &r.NotTargeted)
	case SkipUnchanged:
		return jsonunion.MarshalExternalTag(enc, string(SkipUnchanged), &r.Unchanged)
	case SkipTagExists:
		return jsonunion.MarshalExternalTag(enc, string(SkipTagExists), &r.TagExists)
	default:
		return fmt.Errorf("skip reason: unknown type %q", r.Type)
	}
}

// UnmarshalJSONFrom implements [json.UnmarshalerFrom].
func (r *SkipReason) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	*r = SkipReason{}
	if err := jsonunion.ReadExternalTag(dec, func(tok jsontext.Token, dec *jsontext.Decoder) error {
		switch name := tok.String(); SkipType(name) {
		case SkipConsumerOnly:
			r.Type = SkipConsumerOnly
			return json.UnmarshalDecode(dec, &r.ConsumerOnly, json.RejectUnknownMembers(true))
		case SkipExcludedVersion:
			r.Type = SkipExcludedVersion
			return json.UnmarshalDecode(dec, &r.ExcludedVersion, json.RejectUnknownMembers(true))
		case SkipNotIncluded:
			r.Type = SkipNotIncluded
			return json.UnmarshalDecode(dec, &r.NotIncluded, json.RejectUnknownMembers(true))
		case SkipExcluded:
			r.Type = SkipExcluded
			return json.UnmarshalDecode(dec, &r.Excluded, json.RejectUnknownMembers(true))
		case SkipNotTargeted:
			r.Type = SkipNotTargeted
			return json.UnmarshalDecode(dec, &r.NotTargeted, json.RejectUnknownMembers(true))
		case SkipUnchanged:
			r.Type = SkipUnchanged
			return json.UnmarshalDecode(dec, &r.Unchanged, json.RejectUnknownMembers(true))
		case SkipTagExists:
			r.Type = SkipTagExists
			return json.UnmarshalDecode(dec, &r.TagExists, json.RejectUnknownMembers(true))
		default:
			return fmt.Errorf("unknown skip reason %q", strings.Clone(name))
		}
	}); err != nil {
		return fmt.Errorf("skip reason: %w", err)
	}
	if r.Type == "" {
		return errors.New("skip reason: missing type tag")
	}
	return nil
}

// SkippedInfo records a module excluded from inspection or release.
type SkippedInfo struct {
	Repo   string     `json:"repo,omitzero"`
	Path   string     `json:"path"`
	Dir    string     `json:"dir"`
	Reason SkipReason `json:"reason"`
}

func skipReasonFromModgraph(r modgraph.SkipReason) SkipReason {
	switch r.Kind {
	case modgraph.SkipExcludedVersion:
		return SkipReason{
			Type: SkipExcludedVersion,
			ExcludedVersion: ExcludedVersionSkip{
				Version:    r.Version,
				Dependency: r.Dependency,
			},
		}
	case modgraph.SkipNotIncluded:
		return SkipReason{Type: SkipNotIncluded}
	case modgraph.SkipExcluded:
		return SkipReason{Type: SkipExcluded}
	case modgraph.SkipNotTargeted:
		return SkipReason{Type: SkipNotTargeted}
	default:
		return SkipReason{Type: SkipType(r.Kind)}
	}
}
