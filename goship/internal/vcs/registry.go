package vcs

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// BackendAuto selects automatic VCS backend detection.
const BackendAuto = "auto"

// Opener attempts to open a VCS repository containing dir.
type Opener struct {
	Name string
	Open func(ctx context.Context, dir string) (VCS, error)
}

// Registry holds available VCS backend openers without using global mutable state.
type Registry struct {
	openers []Opener
}

// NewRegistry creates a Registry with the given VCS backends in priority order.
func NewRegistry(openers ...Opener) *Registry {
	return &Registry{
		openers: slices.Clone(openers),
	}
}

// Names returns the registered backend names.
func (r *Registry) Names() []string {
	names := make([]string, len(r.openers))
	for i, o := range r.openers {
		names[i] = o.Name
	}
	return names
}

// Open opens the repository at dir using the named backend, or auto-detects
// when name is "" or "auto".
func (r *Registry) Open(ctx context.Context, name, dir string) (VCS, error) {
	if name == "" || name == BackendAuto {
		var errs []string
		for _, o := range r.openers {
			v, err := o.Open(ctx, dir)
			if err == nil {
				return v, nil
			}
			errs = append(errs, fmt.Sprintf("%s: %v", o.Name, err))
		}
		return nil, fmt.Errorf("no supported VCS repository found in %q (%s)", dir, strings.Join(errs, "; "))
	}

	for _, o := range r.openers {
		if o.Name == name {
			return o.Open(ctx, dir)
		}
	}
	return nil, fmt.Errorf("unknown VCS backend %q (available: %s)", name, strings.Join(r.Names(), ", "))
}
