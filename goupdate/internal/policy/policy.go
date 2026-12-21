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
	// BumpMinor allows minor and patch bumps within the same major version
	// (rejecting pseudo-version upgrades when the current version is tagged).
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
		return "", fmt.Errorf("invalid bump level %q (expected all, minor, or patch)", raw)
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
		return "", fmt.Errorf("invalid breaking policy %q (expected allow, skip, or fail)", raw)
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
		return "", fmt.Errorf("invalid break criterion %q (expected compile or apidiff)", raw)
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

// Candidate holds metadata for one proposed module upgrade.
type Candidate struct {
	Path             string
	CurrentVersion   string
	TargetVersion    string
	GoVersion        string
	CeilingGoVersion string
	Time             *time.Time
	Deprecated       string
	QueryError       string
}

// Decision is the result of evaluating a single Candidate against Config.
type Decision struct {
	Allowed bool
	Reason  string
}

// Evaluate applies all cheap in-memory pre-filters in cfg to cand.
func Evaluate(cfg Config, cand Candidate) Decision {
	if cand.QueryError != "" {
		return Decision{Reason: "query error: " + cand.QueryError}
	}
	if !semver.IsValid(cand.TargetVersion) {
		return Decision{Reason: fmt.Sprintf("invalid target version %q", cand.TargetVersion)}
	}
	if cand.CurrentVersion != "" && semver.Compare(cand.TargetVersion, cand.CurrentVersion) <= 0 {
		return Decision{Reason: "already up to date"}
	}

	if matchesAny(cfg.Exclude, cand.Path) {
		return Decision{Reason: "excluded by pattern"}
	}
	if len(cfg.Include) > 0 && !matchesAny(cfg.Include, cand.Path) {
		return Decision{Reason: "not matched by include pattern"}
	}

	if !cfg.AllowGoUpgrade && cand.GoVersion != "" && cand.CeilingGoVersion != "" {
		candGo := "go" + cand.GoVersion
		ceilGo := "go" + cand.CeilingGoVersion
		if version.IsValid(candGo) && version.IsValid(ceilGo) && version.Compare(candGo, ceilGo) > 0 {
			return Decision{
				Reason: fmt.Sprintf("requires go %s (workspace ceiling %s)", cand.GoVersion, cand.CeilingGoVersion),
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
				Reason: fmt.Sprintf("released %s ago (cooldown %s)", formatAge(age), cfg.Cooldown),
			}
		}
	}

	if reason := checkBump(cfg.Bump, cand.CurrentVersion, cand.TargetVersion); reason != "" {
		return Decision{Reason: reason}
	}

	return Decision{Allowed: true}
}

func checkBump(level BumpLevel, current, target string) string {
	switch level {
	case "", BumpAll:
		return ""
	case BumpPatch:
		if current == "" {
			return ""
		}
		if module.IsPseudoVersion(target) {
			return "pseudo-version skipped by bump=patch"
		}
		if semver.MajorMinor(current) != semver.MajorMinor(target) {
			return fmt.Sprintf("exceeds bump=patch (%s -> %s)", current, target)
		}
		return ""
	case BumpMinor:
		if current == "" {
			return ""
		}
		if !module.IsPseudoVersion(current) && module.IsPseudoVersion(target) {
			return "pseudo-version skipped by bump=minor"
		}
		if semver.Major(current) != semver.Major(target) {
			return fmt.Sprintf("exceeds bump=minor (%s -> %s)", current, target)
		}
		if semver.Major(current) == "v0" && semver.MajorMinor(current) != semver.MajorMinor(target) {
			return fmt.Sprintf("v0 minor bump skipped by bump=minor (%s -> %s)", current, target)
		}
		return ""
	default:
		return fmt.Sprintf("unsupported bump level %q", level)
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
			for i := 0; i <= len(nameSegs); i++ {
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
