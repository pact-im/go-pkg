package gotypes

import (
	"fmt"
	"go/types"
)

// WalkObjects visits the objects named in t’s source representation: type names,
// struct fields, and explicit interface methods. It follows type arguments but
// not the definitions of named types or aliases. Type parameter constraints are
// walked separately. Returning false skips an object’s children; other branches
// are still visited.
func WalkObjects(t types.Type, visit func(types.Object) bool) {
	walkObjects(t, map[types.Type]bool{}, visit)
}

// walkObjects distinguishes type nodes even when types.Identical considers them
// equal, since their source representations can name different objects.
func walkObjects(t types.Type, seen map[types.Type]bool, visit func(types.Object) bool) {
	if seen[t] {
		return
	}
	seen[t] = true
	switch u := t.(type) {
	case *types.Named:
		if !visit(u.Obj()) {
			return
		}
		for arg := range u.TypeArgs().Types() {
			walkObjects(arg, seen, visit)
		}
	case *types.Alias:
		if !visit(u.Obj()) {
			return
		}
		for arg := range u.TypeArgs().Types() {
			walkObjects(arg, seen, visit)
		}
	case *types.Pointer:
		walkObjects(u.Elem(), seen, visit)
	case *types.Slice:
		walkObjects(u.Elem(), seen, visit)
	case *types.Array:
		walkObjects(u.Elem(), seen, visit)
	case *types.Chan:
		walkObjects(u.Elem(), seen, visit)
	case *types.Map:
		walkObjects(u.Key(), seen, visit)
		walkObjects(u.Elem(), seen, visit)
	case *types.Signature:
		walkTuple(u.Params(), seen, visit)
		walkTuple(u.Results(), seen, visit)
	case *types.Struct:
		for field := range u.Fields() {
			if !visit(field) {
				continue
			}
			walkObjects(field.Type(), seen, visit)
		}
	case *types.Interface:
		for etyp := range u.EmbeddedTypes() {
			walkObjects(etyp, seen, visit)
		}
		for method := range u.ExplicitMethods() {
			if !visit(method) {
				continue
			}
			walkObjects(method.Type(), seen, visit)
		}
	case *types.Union:
		for term := range u.Terms() {
			walkObjects(term.Type(), seen, visit)
		}
	case *types.Basic, *types.TypeParam:
		// Basic types name no objects; type parameter constraints are handled separately.
	default:
		panic(fmt.Sprintf("plumb: WalkObjects: unhandled type kind %T", t))
	}
}

func walkTuple(tup *types.Tuple, seen map[types.Type]bool, visit func(types.Object) bool) {
	for v := range tup.Variables() {
		walkObjects(v.Type(), seen, visit)
	}
}

// ContainsInvalid reports whether t mentions the invalid type anywhere, meaning
// it failed to type-check and plumb must not render it.
func ContainsInvalid(t types.Type) bool {
	return asWritten.contains(t, func(x types.Type) bool {
		b, ok := x.(*types.Basic)
		return ok && b.Kind() == types.Invalid
	})
}

// ContainsTypeParam reports whether t mentions any type parameter anywhere:
// the test for a pinning that cannot survive a resolution restart, since lifted
// parameters are per-run objects.
func ContainsTypeParam(t types.Type) bool {
	return asWritten.contains(t, func(x types.Type) bool {
		_, ok := x.(*types.TypeParam)
		return ok
	})
}

// A value interface is identified by its method set. Its spelling can also
// mention types in embeddings or in arguments that an alias does not use.
type typeView int

const (
	asWritten typeView = iota
	byIdentity
)

func (view typeView) contains(t types.Type, match func(types.Type) bool) bool {
	seen := map[types.Type]bool{}
	var visit func(types.Type) bool
	visit = func(t types.Type) bool {
		if seen[t] {
			return false
		}
		seen[t] = true
		return match(t) || view.anyChild(t, visit)
	}
	return visit(t)
}

// HasInterfaceCycle reports whether expanding anonymous interface method sets
// leads back to the same type. The compiler checks for these cycles after type
// checking (go.dev/issue/56103). go/types can panic on them during instantiation.
func HasInterfaceCycle(t types.Type) bool {
	cyclic := map[*types.Interface]bool{}
	var visit func(types.Type) bool
	visit = func(t types.Type) bool {
		switch u := types.Unalias(t).(type) {
		case *types.Named:
			return false
		case *types.Interface:
			if cycle, ok := cyclic[u]; ok {
				return cycle
			}
			cyclic[u] = true
			for method := range u.Methods() {
				if visit(method.Signature()) {
					return true
				}
			}
			cyclic[u] = false
			return false
		default:
			return byIdentity.anyChild(u, visit)
		}
	}
	// A named type ends the current path. Its definition can still contain
	// an anonymous cycle in a method or field that instantiation will visit.
	return asWritten.contains(t, func(t types.Type) bool {
		if named, ok := t.(*types.Named); ok {
			return visit(named.Origin().Underlying())
		}
		if iface, ok := t.(*types.Interface); ok {
			return visit(iface)
		}
		return false
	})
}

// anyChild reports whether visit finds a match among t’s immediate components.
func (view typeView) anyChild(t types.Type, visit func(types.Type) bool) bool {
	switch u := t.(type) {
	case *types.Basic, *types.TypeParam:
		return false
	case *types.Alias:
		if view == asWritten && anyTypeArg(u.TypeArgs(), visit) {
			return true
		}
		return visit(types.Unalias(u))
	case *types.Named:
		return anyTypeArg(u.TypeArgs(), visit)
	case *types.Pointer:
		return visit(u.Elem())
	case *types.Slice:
		return visit(u.Elem())
	case *types.Array:
		return visit(u.Elem())
	case *types.Chan:
		return visit(u.Elem())
	case *types.Map:
		return visit(u.Key()) || visit(u.Elem())
	case *types.Signature:
		return visit(u.Params()) || visit(u.Results())
	case *types.Tuple:
		for v := range u.Variables() {
			if visit(v.Type()) {
				return true
			}
		}
	case *types.Struct:
		for field := range u.Fields() {
			if visit(field.Type()) {
				return true
			}
		}
	case *types.Interface:
		methods := u.Methods()
		if view == asWritten || !u.IsMethodSet() {
			for embed := range u.EmbeddedTypes() {
				if visit(embed) {
					return true
				}
			}
			methods = u.ExplicitMethods()
		}
		for method := range methods {
			if visit(method.Signature()) {
				return true
			}
		}
	case *types.Union:
		for term := range u.Terms() {
			if visit(term.Type()) {
				return true
			}
		}
	default:
		panic(fmt.Sprintf("plumb: unhandled type kind %T", t))
	}
	return false
}

func anyTypeArg(args *types.TypeList, visit func(types.Type) bool) bool {
	for t := range args.Types() {
		if visit(t) {
			return true
		}
	}
	return false
}

// IsUniverseName reports whether name is a predeclared identifier.
func IsUniverseName(name string) bool {
	return types.Universe.Lookup(name) != nil
}
