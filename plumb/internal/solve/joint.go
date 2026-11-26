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

// A jointPlan groups the bindings one template would use for the current
// demands. Its outputs are the types it can supply with those bindings.
type jointPlan struct {
	provider *discover.Provider
	clusters []map[*types.TypeParam]types.Type
	outputs  *hashed.Set[types.Type]
}

func (plan jointPlan) suppliesAll(demands []types.Type) bool {
	for _, d := range demands {
		if !plan.outputs.Contains(d) {
			return false
		}
	}
	return true
}

// tryJoint considers all templates against the same pending demands before
// registering any instances.
func (s *solver) tryJoint() (bool, *diag.Error) {
	if len(s.resGen) == 0 {
		return false, nil
	}
	demands := s.pendingDemands()
	if len(demands) == 0 {
		return false, nil
	}
	var plans []jointPlan
	for _, p := range s.resGen {
		plans = append(plans, s.planJoint(p, demands))
	}
	preferred, err := s.preferredJointPlans(plans, demands)
	if err != nil {
		return false, err
	}
	// Register the exact producers together so that an incidental pointer
	// result from one cannot take another’s demand on the next pass.
	made := false
	for _, plan := range preferred {
		ok, err := s.applyJointPlan(plan)
		if err != nil {
			return false, err
		}
		made = made || ok
	}
	if made {
		return true, nil
	}
	for _, plan := range plans {
		if ok, err := s.applyJointPlan(plan); ok || err != nil {
			return ok, err
		}
	}
	return false, nil
}

func (s *solver) applyJointPlan(plan jointPlan) (bool, *diag.Error) {
	p := plan.provider
	made := false
	for _, bind := range plan.clusters {
		if s.jointClusterDone(p, bind) {
			continue
		}
		s.markJointClusterDone(p, bind)
		ok, err := s.instantiateTemplate(p, bind)
		if err != nil {
			return false, err
		}
		made = made || ok
	}
	return made, nil
}

// preferredJointPlans checks competing offers for the same demand. An exact
// producer precedes every template that would supply the demand by a bridge.
func (s *solver) preferredJointPlans(plans []jointPlan, demands []types.Type) ([]jointPlan, *diag.Error) {
	preferred := hashed.NewMap[types.Type, *discover.Provider](types.Hasher{})
	for _, d := range demands {
		exact := jointProducers(plans, d)
		if len(exact) > 1 {
			return nil, ambiguousTemplatesFor(exact, d)
		}
		dual, ok := gotypes.DualType(d)
		if !ok {
			continue
		}
		bridged := jointProducers(plans, dual)
		if len(exact) == 0 {
			if len(bridged) > 1 {
				return nil, ambiguousTemplatesFor(bridged, dual)
			}
			continue
		}
		for _, p := range bridged {
			if p != exact[0] {
				preferred.Set(d, exact[0])
				break
			}
		}
	}
	if preferred.Len() == 0 {
		return nil, nil
	}

	var winners []jointPlan
	for _, plan := range plans {
		var open, won []types.Type
		for _, d := range demands {
			owner := preferred.Get(d)
			if owner == plan.provider {
				won = append(won, d)
			}
			if owner == nil || owner == plan.provider {
				open = append(open, d)
			}
		}
		if len(won) == 0 {
			continue
		}
		if len(open) < len(demands) {
			// Lift around another exact producer wherever the remaining
			// pins still suffice for this template’s own exact results.
			revised := s.planJoint(plan.provider, open)
			if revised.suppliesAll(won) {
				plan = revised
			}
		}
		winners = append(winners, plan)
	}
	return winners, nil
}

func jointProducers(plans []jointPlan, d types.Type) []*discover.Provider {
	var producers []*discover.Provider
	for _, plan := range plans {
		if plan.outputs.Contains(d) {
			producers = append(producers, plan.provider)
		}
	}
	return producers
}

func (s *solver) planJoint(p *discover.Provider, demands []types.Type) jointPlan {
	plan := jointPlan{provider: p, outputs: hashed.NewSet(types.Hasher{})}
	for _, d := range demands {
		s.addJointDemand(&plan, d)
	}
	// A result can become viable only after another demand completes the
	// binding. Compare the outputs of the completed clusters across templates.
	for _, bind := range plan.clusters {
		in, _, _ := s.previewInstance(p, bind)
		if in == nil {
			continue
		}
		for _, t := range in.valueOuts() {
			plan.outputs.Insert(t)
		}
	}
	return plan
}

// addJointDemand merges one demand into an existing cluster or starts a new one,
// considering exact matches before the pointer bridge.
func (s *solver) addJointDemand(plan *jointPlan, demand types.Type) {
	p := plan.provider
	targets := []types.Type{demand}
	if dual, ok := gotypes.DualType(demand); ok {
		targets = append(targets, dual)
	}
	var fallback map[*types.TypeParam]types.Type
	for _, target := range targets {
		bindings := s.resultBindings(p, target)
		// Prefer a viable merge over a new cluster. A binding can fail on
		// its own when another demand has yet to pin a dependent parameter.
		for i, cluster := range plan.clusters {
			for _, bind := range bindings {
				if len(bind) == 0 || !compatibleBind(cluster, bind) {
					continue
				}
				trial := maps.Clone(cluster)
				maps.Copy(trial, bind)
				if in, _, _ := s.previewInstance(p, trial); in == nil {
					continue
				}
				plan.clusters[i] = trial
				return
			}
		}
		for _, bind := range bindings {
			if fallback == nil && len(bind) > 0 {
				fallback = bind
			}
			if in, _, _ := s.previewInstance(p, bind); in == nil {
				continue
			}
			// A fixed exact result pins no parameters and precedes the bridge.
			if len(bind) == 0 {
				return
			}
			plan.clusters = append(plan.clusters, bind)
			return
		}
	}
	// Leave the first failed binding for a later demand to complete or for
	// instantiateTemplate to report as a near-miss.
	if fallback != nil {
		plan.clusters = append(plan.clusters, fallback)
	}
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
