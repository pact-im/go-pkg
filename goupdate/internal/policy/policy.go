package policy

import (
	"fmt"
	"go/version"
	"path"
	"strings"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// BumpLevel restricts the maximum semantic version bump allowed for upgrades.
type BumpLevel string

const (
	// BumpAll allows any semver or pseudo-version upgrade.
	BumpAll BumpLevel = "all"
	// BumpMinor allows minor and patch bumps within the same major version for
	// v1+ modules (rejecting v0 minor bumps and pseudo-version upgrades when
	// the current version is tagged).
	BumpMinor BumpLevel = "minor"
	// BumpPatch allows only patch bumps within the same major.minor version.
	BumpPatch BumpLevel = "patch"
)

// ParseBumpLevel parses a -bump flag value.
func ParseBumpLevel(raw string) (BumpLevel, error) {
	switch b := BumpLevel(raw); b {
	case "", BumpAll:
		return BumpAll, nil
	case BumpMinor, BumpPatch:
		return b, nil
	default:
		return "", &InvalidValueError{
			Kind:    ValueBumpLevel,
			Value:   raw,
			Allowed: []string{string(BumpAll), string(BumpMinor), string(BumpPatch)},
		}
	}
}

// BreakingAction selects how the planner handles breaking upgrades.
type BreakingAction string

const (
	// BreakingAllow applies upgrades and reports breaking changes.
	BreakingAllow BreakingAction = "allow"
	// BreakingSkip holds back breaking modules (and their MVS dependents) and re-plans.
	BreakingSkip BreakingAction = "skip"
	// BreakingFail aborts without applying any changes when a breaking upgrade is found.
	BreakingFail BreakingAction = "fail"
)

// ParseBreakingAction parses a -breaking flag value.
func ParseBreakingAction(raw string) (BreakingAction, error) {
	switch a := BreakingAction(raw); a {
	case "", BreakingAllow:
		return BreakingAllow, nil
	case BreakingSkip, BreakingFail:
		return a, nil
	default:
		return "", &InvalidValueError{
			Kind:    ValueBreakingAction,
			Value:   raw,
			Allowed: []string{string(BreakingAllow), string(BreakingSkip), string(BreakingFail)},
		}
	}
}

// BreakCriterion selects what counts as a breaking upgrade for BreakingSkip/BreakingFail.
type BreakCriterion string

const (
	// BreakCompile treats workspace type-check / compilation errors as breaking.
	BreakCompile BreakCriterion = "compile"
	// BreakAPIDiff treats any incompatible apidiff change or compile error as breaking.
	BreakAPIDiff BreakCriterion = "apidiff"
)

// ParseBreakCriterion parses a -break-on flag value.
func ParseBreakCriterion(raw string) (BreakCriterion, error) {
	switch c := BreakCriterion(raw); c {
	case "", BreakCompile:
		return BreakCompile, nil
	case BreakAPIDiff:
		return BreakAPIDiff, nil
	default:
		return "", &InvalidValueError{
			Kind:    ValueBreakCriterion,
			Value:   raw,
			Allowed: []string{string(BreakCompile), string(BreakAPIDiff)},
		}
	}
}

// Config configures pre-upgrade filtering and post-upgrade breaking gates.
type Config struct {
	Include        []string       `json:"include,omitzero"`
	Exclude        []string       `json:"exclude,omitzero"`
	Bump           BumpLevel      `json:"bump,omitzero"`
	Cooldown       time.Duration  `json:"cooldown,omitzero"`
	AllowGoUpgrade bool           `json:"allowGoUpgrade,omitzero"`
	Breaking       BreakingAction `json:"breaking,omitzero"`
	BreakOn        BreakCriterion `json:"breakOn,omitzero"`

	// Now provides the current time for Cooldown checks (defaults to time.Now).
	Now func() time.Time `json:"-"`
}

// HoldCode classifies why a candidate upgrade was held back.
type HoldCode string

const (
	// HoldQueryError indicates the Go toolchain failed to resolve @upgrade metadata.
	HoldQueryError HoldCode = "query_error"
	// HoldInvalidVersion indicates @upgrade returned a non-semver version string.
	HoldInvalidVersion HoldCode = "invalid_version"
	// HoldUpToDate indicates the current version is already at or above target.
	HoldUpToDate HoldCode = "up_to_date"
	// HoldExcluded indicates the module path matched an -exclude pattern.
	HoldExcluded HoldCode = "excluded"
	// HoldNotIncluded indicates the module path did not match any -include pattern.
	HoldNotIncluded HoldCode = "not_included"
	// HoldGoVersion indicates the candidate requires a newer Go directive than allowed.
	HoldGoVersion HoldCode = "go_version"
	// HoldCooldown indicates the candidate release is newer than the configured cooldown.
	HoldCooldown HoldCode = "cooldown"
	// HoldBump indicates the candidate exceeds the configured -bump level.
	HoldBump HoldCode = "bump"
	// HoldCompileBreak indicates the candidate breaks workspace compilation.
	HoldCompileBreak HoldCode = "compile_break"
	// HoldAPIBreak indicates the candidate introduces incompatible exported API changes.
	HoldAPIBreak HoldCode = "api_break"
	// HoldBreaking indicates a generic breaking upgrade hold.
	HoldBreaking HoldCode = "breaking"
	// HoldTransitive indicates the candidate was held because it requires a held module via MVS.
	HoldTransitive HoldCode = "transitive"
)

// HoldReason is a structured, JSON-serializable explanation for holding an upgrade.
type HoldReason struct {
	Code            HoldCode      `json:"code"`
	Detail          string        `json:"detail,omitzero"`
	RequiredGo      string        `json:"requiredGo,omitzero"`
	CeilingGo       string        `json:"ceilingGo,omitzero"`
	Age             time.Duration `json:"age,omitzero"`
	Cooldown        time.Duration `json:"cooldown,omitzero"`
	Bump            BumpLevel     `json:"bump,omitzero"`
	CurrentVersion  string        `json:"currentVersion,omitzero"`
	TargetVersion   string        `json:"targetVersion,omitzero"`
	PseudoVersion   bool          `json:"pseudoVersion,omitzero"`
	V0Minor         bool          `json:"v0Minor,omitzero"`
	BrokenPackages  []string      `json:"brokenPackages,omitzero"`
	RequiredModule  string        `json:"requiredModule,omitzero"`
	RequiredVersion string        `json:"requiredVersion,omitzero"`
	Cause           *HoldReason   `json:"cause,omitzero"`
}

// String renders a concise human-readable description of HoldReason.
func (r HoldReason) String() string {
	switch r.Code {
	case HoldQueryError:
		return "query error: " + r.Detail
	case HoldInvalidVersion:
		return fmt.Sprintf("invalid target version %q", r.Detail)
	case HoldUpToDate:
		return "already up to date"
	case HoldExcluded:
		return "excluded by pattern"
	case HoldNotIncluded:
		return "not matched by include pattern"
	case HoldGoVersion:
		return fmt.Sprintf("requires go %s (workspace ceiling %s)", r.RequiredGo, r.CeilingGo)
	case HoldCooldown:
		return fmt.Sprintf("released %s ago (cooldown %s)", formatAge(r.Age), r.Cooldown)
	case HoldBump:
		switch {
		case r.Detail != "":
			return r.Detail
		case r.PseudoVersion:
			return fmt.Sprintf("pseudo-version skipped by bump=%s", r.Bump)
		case r.V0Minor:
			return fmt.Sprintf("v0 minor bump skipped by bump=%s (%s -> %s)", r.Bump, r.CurrentVersion, r.TargetVersion)
		default:
			return fmt.Sprintf("exceeds bump=%s (%s -> %s)", r.Bump, r.CurrentVersion, r.TargetVersion)
		}
	case HoldCompileBreak:
		if len(r.BrokenPackages) > 0 {
			return "breaks workspace compilation (" + strings.Join(r.BrokenPackages, ", ") + ")"
		}
		return "breaks workspace compilation"
	case HoldAPIBreak:
		return "incompatible API changes"
	case HoldBreaking:
		return "breaking upgrade"
	case HoldTransitive:
		if r.Cause != nil {
			return fmt.Sprintf("requires %s@%s (%s)", r.RequiredModule, r.RequiredVersion, r.Cause.String())
		}
		return fmt.Sprintf("requires %s@%s", r.RequiredModule, r.RequiredVersion)
	default:
		if r.Detail != "" {
			return r.Detail
		}
		return string(r.Code)
	}
}

// Candidate holds metadata for one proposed module upgrade.
type Candidate struct {
	Path             string
	CurrentVersion   string
	TargetVersion    string
	GoVersion        string
	CeilingGoVersion string
	Time             *time.Time
	QueryError       string
}

// Decision is the result of evaluating a single Candidate against Config.
type Decision struct {
	Allowed bool
	Reason  HoldReason
}

// MatchesInclude reports whether modPath matches cfg.Include (always true when
// cfg.Include is empty).
func MatchesInclude(cfg Config, modPath string) bool {
	return len(cfg.Include) == 0 || matchesAny(cfg.Include, modPath)
}

// IsExcluded reports whether modPath matches any pattern in cfg.Exclude.
func IsExcluded(cfg Config, modPath string) bool {
	return matchesAny(cfg.Exclude, modPath)
}

// Evaluate checks cand against the pre-upgrade filters in cfg.
func Evaluate(cfg Config, cand Candidate) Decision {
	if cand.QueryError != "" {
		return Decision{Reason: HoldReason{Code: HoldQueryError, Detail: cand.QueryError}}
	}
	if !semver.IsValid(cand.TargetVersion) {
		return Decision{Reason: HoldReason{Code: HoldInvalidVersion, Detail: cand.TargetVersion}}
	}
	if cand.CurrentVersion != "" && semver.Compare(cand.TargetVersion, cand.CurrentVersion) <= 0 {
		return Decision{Reason: HoldReason{Code: HoldUpToDate}}
	}

	if IsExcluded(cfg, cand.Path) {
		return Decision{Reason: HoldReason{Code: HoldExcluded}}
	}
	if !MatchesInclude(cfg, cand.Path) {
		return Decision{Reason: HoldReason{Code: HoldNotIncluded}}
	}

	if !cfg.AllowGoUpgrade && cand.GoVersion != "" && cand.CeilingGoVersion != "" {
		candGo := "go" + cand.GoVersion
		ceilGo := "go" + cand.CeilingGoVersion
		if version.IsValid(candGo) && version.IsValid(ceilGo) && version.Compare(candGo, ceilGo) > 0 {
			return Decision{
				Reason: HoldReason{
					Code:       HoldGoVersion,
					RequiredGo: cand.GoVersion,
					CeilingGo:  cand.CeilingGoVersion,
				},
			}
		}
	}

	if cfg.Cooldown > 0 && cand.Time != nil {
		nowFn := cfg.Now
		if nowFn == nil {
			nowFn = time.Now
		}
		age := nowFn().Sub(*cand.Time)
		if age < cfg.Cooldown {
			return Decision{
				Reason: HoldReason{
					Code:     HoldCooldown,
					Age:      max(age, 0),
					Cooldown: cfg.Cooldown,
				},
			}
		}
	}

	if reason := CheckBump(cfg.Bump, cand.CurrentVersion, cand.TargetVersion); reason != nil {
		return Decision{Reason: *reason}
	}

	return Decision{Allowed: true}
}

// CheckBump validates transitioning from current to target under level,
// returning a structured HoldReason if disallowed or nil if allowed.
func CheckBump(level BumpLevel, current, target string) *HoldReason {
	switch level {
	case "", BumpAll:
		return nil
	case BumpPatch:
		if current == "" {
			return nil
		}
		if module.IsPseudoVersion(target) {
			return &HoldReason{
				Code:           HoldBump,
				Bump:           BumpPatch,
				CurrentVersion: current,
				TargetVersion:  target,
				PseudoVersion:  true,
			}
		}
		if semver.MajorMinor(current) != semver.MajorMinor(target) {
			return &HoldReason{
				Code:           HoldBump,
				Bump:           BumpPatch,
				CurrentVersion: current,
				TargetVersion:  target,
			}
		}
		return nil
	case BumpMinor:
		if current == "" {
			return nil
		}
		if !module.IsPseudoVersion(current) && module.IsPseudoVersion(target) {
			return &HoldReason{
				Code:           HoldBump,
				Bump:           BumpMinor,
				CurrentVersion: current,
				TargetVersion:  target,
				PseudoVersion:  true,
			}
		}
		if semver.Major(current) != semver.Major(target) {
			return &HoldReason{
				Code:           HoldBump,
				Bump:           BumpMinor,
				CurrentVersion: current,
				TargetVersion:  target,
			}
		}
		if semver.Major(current) == "v0" && semver.MajorMinor(current) != semver.MajorMinor(target) {
			return &HoldReason{
				Code:           HoldBump,
				Bump:           BumpMinor,
				CurrentVersion: current,
				TargetVersion:  target,
				V0Minor:        true,
			}
		}
		return nil
	default:
		return &HoldReason{
			Code:   HoldBump,
			Bump:   level,
			Detail: fmt.Sprintf("unsupported bump level %q", level),
		}
	}
}

func formatAge(d time.Duration) string {
	if d < 0 {
		return "0s"
	}
	if d >= time.Hour {
		return d.Round(time.Minute).String()
	}
	return d.Round(time.Second).String()
}

func matchesAny(patterns []string, modPath string) bool {
	for _, pat := range patterns {
		if MatchGlob(pat, modPath) {
			return true
		}
	}
	return false
}

// MatchGlob matches a slash-separated module path against a glob pattern that
// supports '*', '?', character classes, and '**' across path segments.
func MatchGlob(pattern, name string) bool {
	if pattern == "" {
		return false
	}
	if !strings.Contains(pattern, "**") {
		ok, err := path.Match(pattern, name)
		return err == nil && ok
	}
	return matchDoublestar(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchDoublestar(patSegs, nameSegs []string) bool {
	for len(patSegs) > 0 {
		if patSegs[0] == "**" {
			patSegs = patSegs[1:]
			if len(patSegs) == 0 {
				return true
			}
			for i := range len(nameSegs) + 1 {
				if matchDoublestar(patSegs, nameSegs[i:]) {
					return true
				}
			}
			return false
		}
		if len(nameSegs) == 0 {
			return false
		}
		ok, err := path.Match(patSegs[0], nameSegs[0])
		if err != nil || !ok {
			return false
		}
		patSegs = patSegs[1:]
		nameSegs = nameSegs[1:]
	}
	return len(nameSegs) == 0
}
