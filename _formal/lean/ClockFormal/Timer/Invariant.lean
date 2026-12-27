import ClockFormal.Timer.Model

/-!
Tracks exclusive ownership of every active scheduler event (either installed on
the timer or held by a single in-flight caller) so superseded events are always
canceled and never leak.
-/

namespace ClockFormal.Timer

structure Inv (s : State) : Prop where
  chanValid : ∀ g ts, s.ch = some (g, ts) → g = s.seq ∧ s.pending = false
  installedValid :
    ∀ eid,
      s.installedE = some eid → s.pending = true ∧ ∃ ev, s.events eid = some ev ∧ ev.gen = s.seq
  eventsBounded : ∀ eid ev, s.events eid = some ev → eid < s.nextEid ∧ ev.gen ≤ s.seq
  uniqueEventPerGen :
    ∀ e1 e2 ev1 ev2, s.events e1 = some ev1 → s.events e2 = some ev2 → ev1.gen = ev2.gen → e1 = e2
  callbackFired : ∀ eid ev, s.events eid = some ev → ev.callbackPending = true → ev.state = .fired
  threadGenLe : ∀ tid g, (s.threads tid).resetGen = some g → g ≤ s.seq
  threadGenUnique :
    ∀ t1 t2 g, (s.threads t1).resetGen = some g → (s.threads t2).resetGen = some g → t1 = t2
  noEventBeforeSchedule :
    ∀ tid g, (s.threads tid).isPreSchedule g → ∀ eid ev, s.events eid = some ev → ev.gen ≠ g
  installGenMatches :
    ∀ tid g eid, s.threads tid = .resetInstall g eid → ∃ ev, s.events eid = some ev ∧ ev.gen = g
  installedExcludesReset :
    ∀ eid, s.installedE = some eid → ∀ tid, (s.threads tid).resetGen ≠ some s.seq
  threadOwnedExists :
    ∀ tid eid, (s.threads tid).ownedEvent = some eid → ∃ ev, s.events eid = some ev
  installedDisjointThreads :
    ∀ eid tid, s.installedE = some eid → (s.threads tid).ownedEvent ≠ some eid
  threadsDisjoint :
    ∀ t1 t2 eid,
      (s.threads t1).ownedEvent = some eid → (s.threads t2).ownedEvent = some eid → t1 = t2
  activeOwned :
    ∀ eid ev,
      s.events eid = some ev →
        ev.state = .active → s.installedE = some eid ∨ ∃ tid, (s.threads tid).ownedEvent = some eid

theorem inv_init : Inv init := by constructor <;> grind [init]

theorem inv_step {s s' : State} {lbl : Label} (h : Inv s) (hstep : Step s lbl s') : Inv s' := by
  refine
    { chanValid := by
        have := h.chanValid
        cases hstep <;> grind
      installedValid := by
        have := h.installedValid
        have := h.eventsBounded
        have := h.installGenMatches
        have := h.installedDisjointThreads
        cases hstep <;> grind
      eventsBounded := by
        have := h.eventsBounded
        have := h.threadGenLe
        cases hstep <;> grind
      uniqueEventPerGen := by
        have := h.uniqueEventPerGen
        have := h.noEventBeforeSchedule
        cases hstep <;> grind
      callbackFired := by
        have := h.callbackFired
        cases hstep <;> grind
      threadGenLe := by
        have := h.threadGenLe
        cases hstep <;> grind
      threadGenUnique := by
        have := h.threadGenLe
        have := h.threadGenUnique
        cases hstep <;> grind
      noEventBeforeSchedule := by
        have := h.noEventBeforeSchedule
        have := h.eventsBounded
        have := h.threadGenUnique
        cases hstep <;> grind
      installGenMatches := by
        have := h.installGenMatches
        have := h.eventsBounded
        have := h.threadsDisjoint
        cases hstep with
        | resetSchedule tid g hop =>
          intro t g0 eid htr
          by_cases ht : t = tid
          · exact ⟨{ gen := g, state := .active, callbackPending := false }, by grind, by grind⟩
          · have ⟨ev0, _, _⟩ := h.installGenMatches t g0 eid (by grind)
            exact ⟨ev0, by grind, by grind⟩
        | _ => grind
      installedExcludesReset := by
        have := h.installedExcludesReset
        have := h.threadGenUnique
        cases hstep <;> grind
      threadOwnedExists := by
        have := h.threadOwnedExists
        have := h.installedValid
        have := h.eventsBounded
        cases hstep with
        | resetStart tid _
        | stopStart tid _ =>
          intro t eid hown
          by_cases ht : t = tid
          · cases hi : s.installedE with
            | none => grind
            | some oldE =>
              have ⟨_, ev0, _, _⟩ := h.installedValid oldE hi; exact ⟨ev0, by grind⟩
          · exact h.threadOwnedExists t eid (by grind)
        | resetSchedule tid g _ =>
          intro t eid hown
          by_cases ht : t = tid
          · exact ⟨{ gen := g, state := .active, callbackPending := false }, by grind⟩
          · have ⟨ev0, _⟩ := h.threadOwnedExists t eid (by grind)
            exact ⟨ev0, by grind⟩
        | _ => grind
      installedDisjointThreads := by
        have := h.installedDisjointThreads
        have := h.installedValid
        have := h.eventsBounded
        have := h.threadsDisjoint
        cases hstep with
        | resetSchedule tid g hop =>
          intro eid t hi hown
          have ⟨_, ev0, he0, _⟩ := h.installedValid eid hi
          grind
        | _ => grind
      threadsDisjoint := by
        have := h.threadsDisjoint
        have := h.installedDisjointThreads
        have := h.threadOwnedExists
        have := h.eventsBounded
        cases hstep with
        | resetSchedule tid g hop =>
          intro t1 t2 eid h1 h2
          by_cases ht1 : t1 = tid <;> by_cases ht2 : t2 = tid
          · exact ht1.trans ht2.symm
          · have ⟨_, _⟩ := h.threadOwnedExists t2 eid (by grind); grind
          · have ⟨_, _⟩ := h.threadOwnedExists t1 eid (by grind); grind
          · grind
        | _ => grind
      activeOwned := by
        have := h.activeOwned
        have := h.installedValid
        have := h.installedExcludesReset
        have := h.uniqueEventPerGen
        have := h.callbackFired
        cases hstep with
        | resetStart tid hidle
        | stopStart tid hidle =>
          intro eid ev hev hact
          rcases h.activeOwned eid ev hev hact with hi | ⟨t, ht⟩
          · exact Or.inr ⟨tid, by grind⟩
          · exact Or.inr ⟨t, by grind⟩
        | resetSchedule tid g hop =>
          intro eid ev hev hact
          by_cases he : eid = s.nextEid
          · exact Or.inr ⟨tid, by grind⟩
          · rcases h.activeOwned eid ev (by grind) hact with hi | ⟨t, ht⟩
            · exact Or.inl hi
            · exact Or.inr ⟨t, by grind⟩
        | resetInstallOk tid g eid hop hseq
          hpend =>
          intro e0 ev0 he0 hact
          rcases h.activeOwned e0 ev0 he0 hact with hi | ⟨t, ht⟩
          · exact
              absurd (by grind : (s.threads tid).resetGen = some s.seq)
                (h.installedExcludesReset e0 hi tid)
          · by_cases ht' : t = tid
            · exact Or.inl (by grind)
            · exact Or.inr ⟨t, by grind⟩
        | fireCommitHit eid ev ts hev hcb hseq
          hpend =>
          intro e0 ev0 he0 hact
          rcases h.activeOwned e0 ev0 (by grind) (by grind) with hi | ⟨t, ht⟩
          · have ⟨_, ev1, he1, hg1⟩ := h.installedValid e0 hi
            have := h.uniqueEventPerGen e0 eid ev1 ev he1 hev (by omega)
            have := h.callbackFired eid ev hev hcb
            grind
          · exact Or.inr ⟨t, ht⟩
        | _ =>
          intro e0 ev0 he0 hact
          rcases h.activeOwned e0 ev0 (by grind) (by grind) with hi | ⟨t, ht⟩
          · exact Or.inl hi
          · exact Or.inr ⟨t, by grind⟩ }

theorem inv_reachable {s : State} (hr : Reachable s) : Inv s := by
  induction hr with
  | init => exact inv_init
  | step _ hstep ih => exact inv_step ih hstep

end ClockFormal.Timer
