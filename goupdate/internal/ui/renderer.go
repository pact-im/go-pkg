package ui

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"slices"

	"charm.land/lipgloss/v2"

	"github.com/charmbracelet/colorprofile"

	"go.pact.im/x/goupdate/internal/planner"
	"go.pact.im/x/goupdate/internal/testrun"
	"go.pact.im/x/goupdate/internal/workspace"
)

// ColorMode controls ANSI color output.
type ColorMode string

// Supported color modes.
const (
	ColorAuto   ColorMode = "auto"
	ColorAlways ColorMode = "always"
	ColorNever  ColorMode = "never"
)

// ParseColorMode validates a -color flag value.
func ParseColorMode(raw string) (ColorMode, error) {
	switch m := ColorMode(raw); m {
	case "", ColorAuto:
		return ColorAuto, nil
	case ColorAlways, ColorNever:
		return m, nil
	default:
		return "", &InvalidColorModeError{Value: raw}
	}
}

// Format identifies an output format supported by Renderer.
type Format string

// Supported output formats.
const (
	FormatText Format = "text"
	FormatJSON Format = "json"
	FormatHTML Format = "html"
)

// ParseFormat validates a -format flag value against allowed formats.
func ParseFormat(raw string, allowed ...Format) (Format, error) {
	f := Format(raw)
	if f == "" {
		if slices.Contains(allowed, FormatText) || len(allowed) == 0 {
			return FormatText, nil
		}
		return allowed[0], nil
	}
	if slices.Contains(allowed, f) {
		return f, nil
	}
	return "", &InvalidFormatError{Value: raw, Allowed: slices.Clone(allowed)}
}

// Command identifies the CLI subcommand that produced a Report.
type Command string

// Supported report commands.
const (
	CommandPlan Command = "plan"
	CommandRun  Command = "run"
)

// Report is the top-level report rendered for plan and run commands.
type Report struct {
	Command Command         `json:"command"`
	Applied bool            `json:"applied"`
	Plan    *planner.Plan   `json:"plan"`
	Tests   *testrun.Report `json:"tests,omitzero"`
}

// SyncReport is the structured result rendered for the sync command.
type SyncReport struct {
	Workspace     workspace.Info `json:"workspace"`
	Check         bool           `json:"check"`
	Clean         bool           `json:"clean"`
	Rounds        int            `json:"rounds"`
	TidiedModules int            `json:"tidiedModules"`
	Files         []string       `json:"files,omitzero"`
}

// Renderer writes formatted goupdate output to an io.Writer.
type Renderer struct {
	raw    io.Writer
	out    *colorprofile.Writer
	styles palette
}

type palette struct {
	title   lipgloss.Style
	subtle  lipgloss.Style
	module  lipgloss.Style
	version lipgloss.Style
	ok      lipgloss.Style
	warn    lipgloss.Style
	err     lipgloss.Style
	added   lipgloss.Style
	removed lipgloss.Style
	held    lipgloss.Style
}

// New creates a Renderer targeting w with the requested color mode and env.
func New(w io.Writer, mode ColorMode, env []string) *Renderer {
	cpw := colorprofile.NewWriter(w, env)
	switch mode {
	case ColorNever:
		cpw.Profile = colorprofile.NoTTY
	case ColorAlways:
		if cpw.Profile == colorprofile.Ascii || cpw.Profile == colorprofile.NoTTY {
			cpw.Profile = colorprofile.TrueColor
		}
	}
	return &Renderer{
		raw: w,
		out: cpw,
		styles: palette{
			title:   boldFg("12"),
			subtle:  fg("8"),
			module:  lipgloss.NewStyle().Bold(true),
			version: fg("10"),
			ok:      boldFg("10"),
			warn:    fg("11"),
			err:     boldFg("9"),
			added:   fg("10"),
			removed: fg("9"),
			held:    fg("11"),
		},
	}
}

func fg(color string) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color))
}

func boldFg(color string) lipgloss.Style {
	return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(color))
}

func writeJSON(w io.Writer, v any) error {
	if err := json.MarshalWrite(w, v, jsontext.WithIndent("  ")); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}
