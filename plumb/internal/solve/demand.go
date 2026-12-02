package solve

import (
	"go/types"
	"slices"

	"go.pact.im/x/plumb/internal/diag"
	"go.pact.im/x/plumb/internal/gotypes"
)

// A demand accepts its exact type first, then an optional alternative. A field
// can read either a struct or its pointer, including an anonymous struct.
type demand struct {
	exact, alternate *demandType
}

// Each distinct Go type has one demandType. Consumers may use different
// spellings of it, including aliases accessible from the destination.
type demandType struct {
	typ       types.Type
	spellings []types.Type

	exactOnly bool        // some input requires this exact type
	alternate *demandType // another form accepted by an input of this type
}

func (d *demandType) match(pattern types.Type, params map[*types.TypeParam]bool) map[*types.TypeParam][]types.Type {
	matches := map[*types.TypeParam][]types.Type{}
	for _, spelling := range d.spellings {
		if !gotypes.Unify(pattern, spelling, params, matches) {
			return nil
		}
	}
	return matches
}

func (s *solver) demandType(t types.Type) *demandType {
	d := s.demandTypes.Get(t)
	if d == nil {
		d = &demandType{typ: t}
		s.demandTypes.Set(t, d)
	}
	if !slices.Contains(d.spellings, t) {
		d.spellings = append(d.spellings, t)
	}
	return d
}

func (s *solver) addDemand(inp InputSlot) {
	d := s.demandType(inp.typ)
	if inp.flexRecv {
		d.alternate = s.demandType(types.NewPointer(inp.typ))
	} else if dual, ok := gotypes.DualType(inp.typ); ok {
		d.alternate = s.demandType(dual)
	} else {
		d.exactOnly = true
	}
}

func (d demand) forms(yield func(*demandType) bool) {
	if yield(d.exact) && d.alternate != nil {
		yield(d.alternate)
	}
}

func (s *solver) suppliedForm(d demand) *demandType {
	for form := range d.forms {
		if s.supply.Contains(form.typ) {
			return form
		}
	}
	return nil
}

func (s *solver) orderedDemands() []demand {
	ordered := slices.SortedStableFunc(s.demandTypes.Values(), func(a, b *demandType) int {
		return gotypes.CmpType(a.typ, b.typ)
	})
	var demands []demand
	for _, t := range ordered {
		// An ordinary input and a field receiver can share the exact type
		// while only the field accepts its pointer. Try the exact-only input first.
		if t.exactOnly {
			demands = append(demands, demand{exact: t})
		}
		if t.alternate != nil {
			demands = append(demands, demand{exact: t, alternate: t.alternate})
		}
	}
	return demands
}

func (s *solver) pendingDemands() []demand {
	return slices.DeleteFunc(s.orderedDemands(), func(d demand) bool {
		return s.suppliedForm(d) != nil
	})
}

// A later consumer can supply an accessible spelling after a template has
// already been instantiated. Changing the spelling of a call can in turn
// expose it to the producers of that call’s inputs. Each argument can change
// only once, from an inaccessible spelling to an accessible one.
func (s *solver) resolveTypeSpellings(constraints map[*types.TypeParam]types.Type) *diag.Error {
	for {
		changed := false
		for _, in := range s.instances {
			pins := s.pinnings[in]
			if !s.improveTypeArguments(in, pins) {
				continue
			}
			args := slices.Collect(in.typeArgs)
			// Go has already checked these parameters. Only the spelling of
			// the constraint in the generated declaration can change.
			for _, free := range s.bindTypeArgs(in.Prov, pins, args) {
				constraints[free.Type] = free.Constraint
			}
			next, err, miss := instantiate(in.Prov, s.ctxt, args)
			if err != nil {
				return err
			}
			if miss != nil {
				return diag.Errorf(in.pos, diag.ErrInvalidType, "provider %s: %w", in.Prov.Name, miss)
			}
			*in = *next
			for _, inp := range in.Inputs {
				s.addDemand(inp)
			}
			changed = true
		}
		if !changed {
			return nil
		}
	}
}

func (s *solver) improveTypeArguments(in *Instance, pins map[*types.TypeParam]types.Type) bool {
	changed := false
	for param, arg := range pins {
		if findUnreachable(arg, s.destPath) == nil {
			continue
		}
		for i, result := range in.Results {
			if result.Kind != ResultKindValue {
				continue
			}
			d := s.demandTypes.Get(result.Typ)
			if d == nil {
				continue
			}
			pattern := s.skel[in.Prov].Results[i].Typ
			matches := d.match(pattern, paramSet(in.Prov))
			if t := s.reachableTypeArgument(matches[param]); t != nil {
				pins[param] = t
				changed = true
				break
			}
		}
	}
	return changed
}
