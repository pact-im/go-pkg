package solve

import (
	"cmp"
	"fmt"
	"go/token"
	"go/types"
	"slices"
	"strconv"

	"go.pact.im/x/plumb/internal/diag"
	"go.pact.im/x/plumb/internal/discover"
	"go.pact.im/x/plumb/internal/gotypes"
)

// liftTypeParams uses supplied bindings and lifts the remaining parameters.
// Constraints are rewritten after all bindings are known.
func (s *solver) liftTypeParams(p *discover.Provider, bind map[*types.TypeParam]types.Type) []types.Type {
	args := make([]types.Type, p.Rparams.Len()+p.Tparams.Len())
	for _, free := range s.bindTypeArgs(p, bind, args) {
		free.Type.SetConstraint(free.Constraint)
	}
	return args
}

// bindTypeArgs fills args and returns the declarations of the free parameters.
// An existing argument in a free slot keeps its identity.
func (s *solver) bindTypeArgs(p *discover.Provider, bind map[*types.TypeParam]types.Type, args []types.Type) []TypeParameter {
	resolved := make(map[*types.TypeParam]types.Type, len(args))
	var free []TypeParameter
	i := 0
	for param := range p.TypeParams {
		arg, bound := bind[param]
		if !bound {
			arg = args[i]
			if arg == nil {
				arg = s.liftOne(param, p)
			}
			free = append(free, TypeParameter{Type: arg.(*types.TypeParam), Constraint: param.Constraint()})
		}
		resolved[param] = arg
		args[i] = arg
		i++
	}
	for i, param := range free {
		free[i].Constraint = gotypes.Subst(s.ctxt, param.Constraint, resolved)
	}
	return free
}

// liftOne creates a fresh injector type parameter standing in for an unpinned
// template parameter. Its name is chosen to avoid the destination’s identifiers
// and the predeclared names the body emits, so it never shadows anything the
// generated body references unqualified.
func (s *solver) liftOne(orig *types.TypeParam, p *discover.Provider) *types.TypeParam {
	name := s.freshLiftedName(orig.Obj().Name())
	// Globally-unique live lifted names are the whole basis of the solver’s
	// determinism: they are the only source of a CmpType weak-order tie (two
	// lifted parameters compare equal iff their names match; see gotypes.CmpType),
	// and a stable sort over the map-ordered demand/input/output slices would
	// otherwise be load-order-dependent. freshLiftedName guarantees uniqueness, so
	// a duplicate here means that guarantee (or rollbackLifts’ name release)
	// regressed; fail loud at the source rather than emit nondeterministic code.
	if s.liftedNames[name] {
		panic(fmt.Sprintf("plumb: lifted name %q reused; determinism relies on unique live lifted names", name))
	}
	tn := types.NewTypeName(token.NoPos, nil, name, nil)
	tp := types.NewTypeParam(tn, nil)
	tp.SetConstraint(orig.Constraint())
	s.liftedNames[name] = true
	s.liftedMeta = append(s.liftedMeta, liftedParam{tp: tp, origin: orig, pos: p.Pos})
	return tp
}

// rollbackLifts undoes the speculative lifts appended since mark: it both
// truncates liftedMeta and releases the names those lifts reserved in liftedNames.
// Releasing the names is what lets a later successful lift reuse a name a failed
// attempt had taken (e.g. T rather than T2); liftedMeta and liftedNames must be
// rolled back together or the two go out of sync.
func (s *solver) rollbackLifts(mark int) {
	for _, m := range s.liftedMeta[mark:] {
		delete(s.liftedNames, m.tp.Obj().Name())
	}
	s.liftedMeta = s.liftedMeta[:mark]
}

// freshLiftedName returns a valid identifier derived from base that collides
// with nothing the body references unqualified.
func (s *solver) freshLiftedName(base string) string {
	if base == "" || base == "_" {
		base = "T"
	}
	name := base
	for i := 2; s.avoid[name] || s.liftedNames[name]; i++ {
		name = base + strconv.Itoa(i)
	}
	return name
}

// orderedLifted returns the lifted parameters in deterministic header order:
// by provider position, then parameter declaration position.
func (s *solver) orderedLifted(constraints map[*types.TypeParam]types.Type) []TypeParameter {
	meta := slices.SortedStableFunc(slices.Values(s.liftedMeta), func(a, b liftedParam) int {
		return cmp.Or(
			diag.CmpPos(a.pos, b.pos),
			cmp.Compare(a.origin.Obj().Pos(), b.origin.Obj().Pos()),
		)
	})
	out := make([]TypeParameter, len(meta))
	for i, m := range meta {
		out[i] = TypeParameter{Type: m.tp, Constraint: cmp.Or(constraints[m.tp], m.tp.Constraint())}
	}
	return out
}
