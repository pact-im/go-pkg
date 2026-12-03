package ui

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"

	"charm.land/lipgloss/v2"

	"github.com/charmbracelet/colorprofile"
)

// ColorMode controls ANSI color output.
type ColorMode string

// Supported color modes.
const (
	ColorAuto   ColorMode = "auto"
	ColorAlways ColorMode = "always"
	ColorNever  ColorMode = "never"
)

// ParseColorMode validates a color mode flag value.
func ParseColorMode(raw string) (ColorMode, error) {
	switch m := ColorMode(raw); m {
	case "", ColorAuto:
		return ColorAuto, nil
	case ColorAlways, ColorNever:
		return m, nil
	default:
		return "", fmt.Errorf("invalid color mode %q (expected auto, always, or never)", raw)
	}
}

// Format identifies an output format supported by Renderer.
type Format string

// Supported output formats.
const (
	FormatText    Format = "text"
	FormatJSON    Format = "json"
	FormatDOT     Format = "dot"
	FormatMermaid Format = "mermaid"
)

// Renderer writes formatted goship output to an io.Writer.
type Renderer struct {
	out    *colorprofile.Writer
	styles palette
}

type palette struct {
	title   lipgloss.Style
	subtle  lipgloss.Style
	layer   lipgloss.Style
	module  lipgloss.Style
	version lipgloss.Style
	tag     lipgloss.Style
	commit  lipgloss.Style
	ok      lipgloss.Style
	warn    lipgloss.Style
	border  lipgloss.Style
	header  lipgloss.Style
}

// New creates a Renderer targeting w with the requested color mode and
// environment variables (typically os.Environ() from main).
func New(w io.Writer, mode ColorMode, env []string) *Renderer {
	cpw := colorprofile.NewWriter(w, env)
	switch mode {
	case ColorNever:
		cpw.Profile = colorprofile.Ascii
	case ColorAlways:
		if cpw.Profile == colorprofile.Ascii || cpw.Profile == colorprofile.NoTTY {
			cpw.Profile = colorprofile.TrueColor
		}
	}
	return &Renderer{
		out: cpw,
		styles: palette{
			title:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12")),
			subtle:  lipgloss.NewStyle().Foreground(lipgloss.Color("8")),
			layer:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("14")),
			module:  lipgloss.NewStyle().Bold(true),
			version: lipgloss.NewStyle().Foreground(lipgloss.Color("10")),
			tag:     lipgloss.NewStyle().Foreground(lipgloss.Color("11")),
			commit:  lipgloss.NewStyle().Foreground(lipgloss.Color("13")),
			ok:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("10")),
			warn:    lipgloss.NewStyle().Foreground(lipgloss.Color("11")),
			border:  lipgloss.NewStyle().Foreground(lipgloss.Color("8")),
			header:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12")).Padding(0, 1),
		},
	}
}

func writeJSON(w io.Writer, v any) error {
	data, err := json.Marshal(v, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}

func shortID(id string) string {
	if len(id) > 10 {
		return id[:10]
	}
	return id
}
