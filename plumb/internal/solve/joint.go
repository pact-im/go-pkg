package solve

import (
	"go/token"
	"go/types"
	"maps"

	"golang.org/x/exp/collection/hashed"

	"go.pact.im/x/plumb/internal/diag"
	"go.pact.im/x/plumb/internal/discover"
	"go.pact.im/x/plumb/internal/gotypes"
)

// tryJoint instantiates result-generic templates from the demands that are still
// unserved. The pending demands are clustered into one binding per distinct
// pinning, and the template is instantiated once per cluster, lifting the
// parameters no demand pins, so one template may serve several consumers at
// different types (the multi-result analog of pinning a single-result template at
// several types).
//
// This is the general path; the worklist is the fast case ahead of it. The
// worklist first handles every demand that a single result pins completely.
// Whatever it cannot fully pin from one demand (a demand that matches only a
// partial result while another result mentions more parameters, or pinnings that
// arrive jointly across disjoint results) falls to clustering here, where the
// unpinned parameters are lifted. Dispatch is therefore driven by what the
// demands actually pin, not by whether some result structurally covers every
// parameter: a template whose all-covering result is never the one demanded is
// still served, by lifting the parameters its demanded (partial) result leaves free.
//
// Two clusters never produce the same output type, because every distinct pin for
// a parameter lands in exactly one cluster, and clusters seed only from still-
// unsatisfied demands, so a type an existing instance already supplies never
// drives a second instantiation; a genuine duplicate across providers still
// surfaces downstream as an ambiguous producer.
func (s *solver) tryJoint() (bool, *diag.Error) {
	if err := s.checkTemplateAmbiguity(); err != nil {
		return false, err
	}
	for _, p := range s.resGen {
		made := false
		for _, bind := range s.jointClusters(p) {
			if s.jointClusterDone(p, bind) {
				continue
			}
			s.markJointClusterDone(p, bind)
			ok, err := s.instantiateTemplate(p, bind)
			if err != nil {
				return false, err
			}
			if ok {
				made = true
			}
		}
		if made {
			return true, nil
		}
	}
	return false, nil
}

// jointClusters groups the still-unsatisfied demands that pin p’s results into
// consistent bindings: one per distinct pinning. Each demand contributes the
// binding it forces on p’s result parameters; demands whose bindings agree merge
// into one cluster, and conflicting ones form separate clusters, each a distinct
// instantiation. Clusters are built in deterministic demand order, and a
// parameter no demand pins is left for instantiateTemplate to lift. Seeding from
// the unsatisfied demands (not every demand) keeps a type an existing instance
// already supplies from driving a redundant (and possibly conflicting)
// instantiation as later demands arrive across fixpoint passes.
func (s *solver) jointClusters(p *discover.Provider) []map[*types.TypeParam]types.Type {
	var clusters []map[*types.TypeParam]types.Type
	for _, demand := range s.pendingDemands() {
		clusters = s.addJointDemand(p, demand, clusters)
	}
	return clusters
}

// addJointDemand merges one demand into an existing cluster or starts a new one,
// considering exact matches before the pointer bridge.
func (s *solver) addJointDemand(p *discover.Provider, demand types.Type, clusters []map[*types.TypeParam]types.Type) []map[*types.TypeParam]types.Type {
	targets := []types.Type{demand}
	if dual, ok := gotypes.DualType(demand); ok {
		targets = append(targets, dual)
	}
	var fallback map[*types.TypeParam]types.Type
	for _, target := range targets {
		bindings := s.resultBindings(p, target)
		// Prefer a viable merge over a new cluster. A binding can fail on
		// its own when another demand has yet to pin a dependent parameter.
		for _, cluster := range clusters {
			for _, bind := range bindings {
				if len(bind) == 0 || !compatibleBind(cluster, bind) {
					continue
				}
				trial := maps.Clone(cluster)
				maps.Copy(trial, bind)
				if !s.viableBinding(p, trial) {
					continue
				}
				maps.Copy(cluster, bind)
				return clusters
			}
		}
		for _, bind := range bindings {
			if fallback == nil && len(bind) > 0 {
				fallback = bind
			}
			if !s.viableBinding(p, bind) {
				continue
			}
			// A parameter-free result does not drive instantiation, but a
			// viable exact match still takes precedence over the bridge.
			if len(bind) == 0 {
				return clusters
			}
			return append(clusters, bind)
		}
	}
	// Neither form was viable. Leave the first binding for a later demand
	// to complete, or for instantiateTemplate to report as a near-miss.
	if fallback == nil {
		return clusters
	}
	return append(clusters, fallback)
}

// jointClusterDone reports whether p has already been instantiated for a cluster
// with these pinned bindings. A cluster is identified by its pinned bindings
// alone: parameters it leaves to be freshly lifted would otherwise vary the
// instance identity every pass, so the unpinned slots are filled with a
// sentinel that is identical only to itself.
func (s *solver) jointClusterDone(p *discover.Provider, bind map[*types.TypeParam]types.Type) bool {
	m := s.jointDone[p]
	return m != nil && m.Contains(jointBindKey(p, bind))
}

func (s *solver) markJointClusterDone(p *discover.Provider, bind map[*types.TypeParam]types.Type) {
	m := s.jointDone[p]
	if m == nil {
		m = hashed.NewSet(types.Hasher{})
		s.jointDone[p] = m
	}
	m.Insert(jointBindKey(p, bind))
}

// jointUnpinned is a unique sentinel type standing for a cluster parameter no
// demand pinned. Being a fresh named type, it is identical only to itself, so it
// never coincides with a real pinned type.
var jointUnpinned types.Type = types.NewNamed(
	types.NewTypeName(token.NoPos, nil, "unpinned", nil),
	types.NewStruct(nil, nil), nil)

func jointBindKey(p *discover.Provider, bind map[*types.TypeParam]types.Type) *types.Tuple {
	ts := make([]types.Type, 0, p.Rparams.Len()+p.Tparams.Len())
	for param := range p.TypeParams {
		if v, ok := bind[param]; ok {
			ts = append(ts, v)
		} else {
			ts = append(ts, jointUnpinned)
		}
	}
	return gotypes.ListKey(ts)
}
