package ui

import (
	"fmt"
	"io"
	"strings"

	"go.pact.im/x/goupdate/internal/apidiff"
	"go.pact.im/x/goupdate/internal/planner"
	"go.pact.im/x/goupdate/internal/policy"
	"go.pact.im/x/goupdate/internal/testrun"
)

const defaultDocsURL = "https://pkg.go.dev/"

// htmlEscaper escapes HTML entities and converts newlines to &#10; so the output
// embeds cleanly inside GitHub Flavored Markdown without breaking HTML blocks.
var htmlEscaper = strings.NewReplacer(
	"\n", "&#10;",
	"&", "&amp;",
	"'", "&#39;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&#34;",
)

type htmlWriter struct {
	w         io.Writer
	docsURL   string
	hasOutput bool
	err       error
}

func renderHTML(w io.Writer, rep *Report) error {
	hw := &htmlWriter{
		w:       w,
		docsURL: defaultDocsURL,
	}
	hw.writeReport(rep)
	return hw.err
}

func (h *htmlWriter) writeReport(rep *Report) {
	if rep == nil || rep.Plan == nil {
		return
	}
	p := rep.Plan
	if p.GoVersion != "" {
		h.tag("p", func() {
			h.tagText("strong", "Go directive:")
			h.text(" ")
			h.tagText("code", p.GoVersion)
		})
		h.hasOutput = true
	}
	h.writeUpdated(p.Updated, p.APIDiff)
	h.writeModuleRefs("\u2795", p.Added)   // heavy plus sign
	h.writeModuleRefs("\u2796", p.Removed) // heavy minus sign
	h.writeHeld(p.Held)
	if p.APIDiff != nil {
		h.writeCompileErrors(p.APIDiff.CompileErrors)
	}
	h.writeWarnings(p.Warnings)
	if rep.Tests != nil {
		h.writeTests(rep.Tests)
	}
	if !h.hasOutput {
		h.tagText("p", "No dependency updates.")
	}
}

func (h *htmlWriter) writeUpdated(updated []planner.ModuleChange, diffRes *apidiff.Result) {
	if len(updated) == 0 {
		return
	}
	var changed, unchanged []planner.ModuleChange
	for _, u := range updated {
		if md, ok := diffRes.ModuleByPath(u.Path); ok && !md.Unchanged() {
			changed = append(changed, u)
		} else {
			unchanged = append(unchanged, u)
		}
	}
	for _, u := range changed {
		md, _ := diffRes.ModuleByPath(u.Path)
		h.writeUpdatedModule(u, md)
	}
	for _, u := range unchanged {
		md, _ := diffRes.ModuleByPath(u.Path)
		h.writeUpdatedModule(u, md)
	}
}

func (h *htmlWriter) writeUpdatedModule(u planner.ModuleChange, md *apidiff.ModuleDiff) {
	h.hasOutput = true
	h.tag("details", func() {
		h.tag("summary", func() {
			switch {
			case md == nil:
				h.raw("\u2B06\uFE0F ") // up arrow (apidiff not computed)
			case md.Unchanged():
				h.raw("\U0001F7F0 ") // heavy equals sign
			default:
				h.raw("\u2797 ") // heavy divide sign
			}
			h.anchor(h.docsURL+u.Path, u.Path)
			h.text("@")
			h.anchor(h.docsURL+u.Path+"@"+u.OldVersion, u.OldVersion)
			h.raw(" \u27f9 ") // long rightwards double arrow
			h.anchor(h.docsURL+u.Path+"@"+u.NewVersion, u.NewVersion)
		})
		if u.Deprecated != "" {
			h.tag("p", func() {
				h.tag("strong", func() { h.text("Deprecated: ") })
				h.text(u.Deprecated)
			})
		}
		if md == nil {
			return
		}
		h.writePackageDiffs(md.ChangedPackages)
		h.writePackageNames("Removed packages", md.RemovedPackages)
		h.writePackageNames("Added packages", md.AddedPackages)
		h.writeBrokenPackages("Old package errors", md.OldBroken)
		h.writeBrokenPackages("New package errors", md.NewBroken)
	})
}

func (h *htmlWriter) writePackageDiffs(diffs []apidiff.PackageDiff) {
	if len(diffs) == 0 {
		return
	}
	h.tagText("h4", "Changed packages")
	h.tag("ul", func() {
		for _, pd := range diffs {
			h.tag("li", func() {
				h.tagText("code", pd.Path)
				var b strings.Builder
				if len(pd.Incompatible) > 0 {
					b.WriteString("Incompatible changes:\n")
					for _, msg := range pd.Incompatible {
						b.WriteString("- ")
						b.WriteString(msg)
						b.WriteByte('\n')
					}
				}
				if len(pd.Compatible) > 0 {
					b.WriteString("Compatible changes:\n")
					for _, msg := range pd.Compatible {
						b.WriteString("- ")
						b.WriteString(msg)
						b.WriteByte('\n')
					}
				}
				h.preSamp(strings.TrimSuffix(b.String(), "\n"))
			})
		}
	})
}

func (h *htmlWriter) writePackageNames(header string, pkgs []string) {
	if len(pkgs) == 0 {
		return
	}
	h.tagText("h4", header)
	h.tag("ul", func() {
		for _, p := range pkgs {
			h.tag("li", func() {
				h.tagText("code", p)
			})
		}
	})
}

func (h *htmlWriter) writeBrokenPackages(header string, pkgs []apidiff.BrokenPackage) {
	if len(pkgs) == 0 {
		return
	}
	h.tagText("h4", header)
	h.tag("ul", func() {
		for _, pkg := range pkgs {
			h.tag("li", func() {
				h.tagText("code", pkg.Path)
				for _, msg := range pkg.Errors {
					h.preSamp(msg)
				}
			})
		}
	})
}

func (h *htmlWriter) writeModuleRefs(prefix string, refs []planner.ModuleRef) {
	for _, ref := range refs {
		h.hasOutput = true
		h.tag("details", func() {
			h.tag("summary", func() {
				h.raw(prefix + " ")
				h.anchor(h.docsURL+ref.Path, ref.Path)
				h.text("@")
				h.anchor(h.docsURL+ref.Path+"@"+ref.Version, ref.Version)
			})
		})
	}
}

func (h *htmlWriter) writeHeld(held []policy.HoldRecord) {
	if len(held) == 0 {
		return
	}
	h.divider()
	h.hasOutput = true
	h.tag("details", func() {
		h.tagText("summary", fmt.Sprintf("\u23F8\uFE0F Held / skipped dependencies (%d)", len(held)))
		h.tag("ul", func() {
			for _, rec := range held {
				h.tag("li", func() {
					h.tagText("code", rec.Path)
					switch {
					case rec.CurrentVersion != "" && rec.TargetVersion != "":
						h.text(" (" + rec.CurrentVersion + " \u27f9 " + rec.TargetVersion + ")")
					case rec.TargetVersion != "":
						h.text(" (" + rec.TargetVersion + ")")
					case rec.CurrentVersion != "":
						h.text(" (" + rec.CurrentVersion + ")")
					}
					h.text(": " + rec.Reason.String())
				})
			}
		})
	})
}

func (h *htmlWriter) writeCompileErrors(errs []apidiff.CompileError) {
	if len(errs) == 0 {
		return
	}
	h.divider()
	h.hasOutput = true
	h.tag("details", func() {
		h.tagText("summary", fmt.Sprintf("\u274C Workspace compile errors (%d)", len(errs)))
		h.tag("ul", func() {
			for _, ce := range errs {
				h.tag("li", func() {
					h.tagText("code", ce.Package)
					for _, msg := range ce.Errors {
						h.preSamp(msg)
					}
				})
			}
		})
	})
}

func (h *htmlWriter) writeWarnings(warnings []planner.Warning) {
	if len(warnings) == 0 {
		return
	}
	h.divider()
	h.hasOutput = true
	h.tag("details", func() {
		h.tagText("summary", fmt.Sprintf("\u26A0\uFE0F Warnings (%d)", len(warnings)))
		h.tag("ul", func() {
			for _, w := range warnings {
				h.tag("li", func() {
					if w.Module != "" {
						h.tagText("code", w.Module)
						h.text(": ")
					}
					h.text(w.String())
				})
			}
		})
	})
}

func (h *htmlWriter) writeTests(t *testrun.Report) {
	h.divider()
	h.hasOutput = true
	h.tag("details", func() {
		var label string
		switch {
		case t.Failed:
			label = "\u274C Tests: failed"
		case t.DecodeError != "":
			label = "\u26A0\uFE0F Tests: passed (malformed output)"
		default:
			label = "\u2714\uFE0F Tests: passed"
		}
		h.tagText("summary", label)

		var out strings.Builder
		for _, ev := range t.Events {
			if ev.Output == nil {
				continue
			}
			out.WriteString(*ev.Output)
		}
		if out.Len() > 0 {
			h.preSamp(strings.TrimSuffix(out.String(), "\n"))
		}
		if t.DecodeError != "" {
			h.preSamp(t.DecodeError)
			if t.RawTail != "" {
				h.tag("details", func() {
					h.tagText("summary", "Malformed output")
					h.preSamp(t.RawTail)
				})
			}
		}
		if t.Stderr != "" {
			h.preSamp(strings.TrimSuffix(t.Stderr, "\n"))
		}
	})
}

func (h *htmlWriter) divider() {
	if h.hasOutput {
		h.raw("<hr>")
	}
}

func (h *htmlWriter) anchor(href, label string) {
	h.raw(`<a href="`)
	h.text(href)
	h.raw(`">`)
	h.text(label)
	h.raw(`</a>`)
}

func (h *htmlWriter) preSamp(s string) {
	h.tag("pre", func() {
		h.tag("samp", func() {
			h.text(s)
		})
	})
}

func (h *htmlWriter) tagText(name, body string) {
	h.tag(name, func() {
		h.text(body)
	})
}

func (h *htmlWriter) tag(name string, body func()) {
	h.raw("<" + name + ">")
	if body != nil {
		body()
	}
	h.raw("</" + name + ">")
}

func (h *htmlWriter) raw(s string) {
	if h.err != nil {
		return
	}
	_, h.err = io.WriteString(h.w, s)
}

func (h *htmlWriter) text(s string) {
	if h.err != nil {
		return
	}
	_, h.err = htmlEscaper.WriteString(h.w, s)
}
