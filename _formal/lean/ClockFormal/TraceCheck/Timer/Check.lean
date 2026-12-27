import ClockFormal.TraceCheck.Timer.Decode

namespace ClockFormal.TraceCheck.Timer

open Formal.ITF
open ClockFormal.TraceCheck.Common
open ClockFormal.Timer

def eqState (bE bT : Nat) (s1 s2 : State) : Bool :=
  s1.seq == s2.seq && s1.pending == s2.pending && s1.installedE == s2.installedE &&
    s1.ch == s2.ch &&
    s1.nextEid == s2.nextEid &&
    boundedFnEq bE s1.events s2.events &&
    boundedFnEq bT s1.threads s2.threads

theorem eqState_eq {bE bT : Nat} {s1 s2 : State} (h : eqState bE bT s1 s2 = true)
    (he1 : ∀ k, bE ≤ k → s1.events k = none) (he2 : ∀ k, bE ≤ k → s2.events k = none)
    (ht1 : ∀ k, bT ≤ k → s1.threads k = .idle) (ht2 : ∀ k, bT ≤ k → s2.threads k = .idle) :
    s1 = s2 := by
  cases s1; cases s2
  simp only [eqState, Bool.and_eq_true, beq_iff_eq] at h
  rcases h with ⟨⟨⟨⟨⟨⟨h1, h2⟩, h3⟩, h4⟩, h5⟩, h6⟩, h7⟩
  congr
  · exact boundedFnEq_eq he1 he2 h6
  · exact boundedFnEq_eq ht1 ht2 h7

def stepCheck (bE bT : Nat) (a : Action) (s s' : State) : Bool :=
  Id.run do
    match a with
    | .resetStart tid =>
      return s.threads tid == .idle &&
          eqState bE bT
            { s with
              seq := s.seq + 1, pending := true, installedE := none, ch := none
              threads :=
                fnSet s.threads tid
                  (match s.installedE with
                  | some oldE => .resetCancelOld (s.seq + 1) oldE
                  | none => .resetSchedule (s.seq + 1)) }
            s'
    | .resetCancelOld tid =>
      let .resetCancelOld g oldE := s.threads tid | return false
      let some ev := s.events oldE | return false
      return eqState bE bT
          { s with
            events := fnSet s.events oldE (some { ev with state := ev.state.stop })
            threads := fnSet s.threads tid (.resetSchedule g) }
          s'
    | .resetSchedule tid =>
      let .resetSchedule g := s.threads tid | return false
      return eqState bE bT
          { s with
            nextEid := s.nextEid + 1
            events :=
              fnSet s.events s.nextEid
                (some { gen := g, state := .active, callbackPending := false })
            threads := fnSet s.threads tid (.resetInstall g s.nextEid) }
          s'
    | .resetInstallOk tid =>
      let .resetInstall g eid := s.threads tid | return false
      return s.seq == g && s.pending &&
          eqState bE bT
            { s with
              installedE := some eid, threads := fnSet s.threads tid .idle }
            s'
    | .resetInstallCancel tid =>
      let .resetInstall g eid := s.threads tid | return false
      return !(s.seq == g && s.pending) &&
          eqState bE bT { s with threads := fnSet s.threads tid (.resetCancelNew eid) } s'
    | .resetCancelNew tid =>
      let .resetCancelNew eid := s.threads tid | return false
      let some ev := s.events eid | return false
      return eqState bE bT
          { s with
            events := fnSet s.events eid (some { ev with state := ev.state.stop })
            threads := fnSet s.threads tid .idle }
          s'
    | .stopStart tid =>
      return s.threads tid == .idle &&
          eqState bE bT
            { s with
              seq := s.seq + 1, pending := false, installedE := none, ch := none
              threads :=
                fnSet s.threads tid
                  (match s.installedE with
                  | some oldE => .stopCancelOld oldE
                  | none => .idle) }
            s'
    | .stopCancelOld tid =>
      let .stopCancelOld oldE := s.threads tid | return false
      let some ev := s.events oldE | return false
      return eqState bE bT
          { s with
            events := fnSet s.events oldE (some { ev with state := ev.state.stop })
            threads := fnSet s.threads tid .idle }
          s'
    | .schedExpire eid =>
      let some ev := s.events eid | return false
      return ev.state == .active &&
          eqState bE bT
            { s with
              events :=
                fnSet s.events eid
                  (some
                    { ev with
                      state := .fired, callbackPending := true }) }
            s'
    | .fireCommitHit eid ts =>
      let some ev := s.events eid | return false
      return ev.callbackPending && s.seq == ev.gen && s.pending &&
          eqState bE bT
            { s with
              pending := false, installedE := none, ch := some (ev.gen, ts)
              events := fnSet s.events eid (some { ev with callbackPending := false }) }
            s'
    | .fireCommitStale eid =>
      let some ev := s.events eid | return false
      return ev.callbackPending && !(s.seq == ev.gen && s.pending) &&
          eqState bE bT
            { s with events := fnSet s.events eid (some { ev with callbackPending := false }) } s'
    | .recv =>
      let some _ := s.ch | return false
      return eqState bE bT { s with ch := none } s'

theorem stepCheck_sound {bE bT : Nat} (a : Action) (s s' : State)
    (he1 : ∀ k, bE ≤ k → s.events k = none) (he2 : ∀ k, bE ≤ k → s'.events k = none)
    (ht1 : ∀ k, bT ≤ k → s.threads k = .idle) (ht2 : ∀ k, bT ≤ k → s'.threads k = .idle)
    (hne : s.nextEid < bE) (htid : a.tidBound ≤ bT) (h : stepCheck bE bT a s s' = true) :
    ∃ lbl, Step s lbl s' := by
  dsimp only [stepCheck, Id.run, Pure.pure] at h
  cases a with
  | resetStart tid =>
    simp only [Action.tidBound] at htid
    simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs := eqState_eq h.2 he1 he2 (fnSet_hi ht1 (by omega)) ht2; subst hs
    exact ⟨_, .resetStart s tid h.1⟩
  | resetCancelOld tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i g oldE
    cases hev : s.events oldE <;> simp only [hev] at h <;> try cases h
    rename_i ev
    have hs := eqState_eq h (fnSet_hi he1 (lt_of_some he1 hev)) he2 (fnSet_hi ht1 (by omega)) ht2;
    subst hs
    exact ⟨_, .resetCancelOld s tid g oldE ev hth hev⟩
  | resetSchedule tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i g
    have hs := eqState_eq h (fnSet_hi he1 hne) he2 (fnSet_hi ht1 (by omega)) ht2; subst hs
    exact ⟨_, .resetSchedule s tid g hth⟩
  | resetInstallOk tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i g eid; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs := eqState_eq h.2 he1 he2 (fnSet_hi ht1 (by omega)) ht2; subst hs
    exact ⟨_, .resetInstallOk s tid g eid hth h.1.1 h.1.2⟩
  | resetInstallCancel tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i g eid; simp only [Bool.and_eq_true, Bool.not_eq_true'] at h
    have hnot : ¬(s.seq = g ∧ s.pending = true) := by
      intro ⟨h1, h2⟩; subst h1; simp [h2] at h
    have hs := eqState_eq h.2 he1 he2 (fnSet_hi ht1 (by omega)) ht2; subst hs
    exact ⟨_, .resetInstallCancel s tid g eid hth hnot⟩
  | resetCancelNew tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i eid
    cases hev : s.events eid <;> simp only [hev] at h <;> try cases h
    rename_i ev
    have hs := eqState_eq h (fnSet_hi he1 (lt_of_some he1 hev)) he2 (fnSet_hi ht1 (by omega)) ht2;
    subst hs
    exact ⟨_, .resetCancelNew s tid eid ev hth hev⟩
  | stopStart tid =>
    simp only [Action.tidBound] at htid
    simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs := eqState_eq h.2 he1 he2 (fnSet_hi ht1 (by omega)) ht2; subst hs
    exact ⟨_, .stopStart s tid h.1⟩
  | stopCancelOld tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i oldE
    cases hev : s.events oldE <;> simp only [hev] at h <;> try cases h
    rename_i ev
    have hs := eqState_eq h (fnSet_hi he1 (lt_of_some he1 hev)) he2 (fnSet_hi ht1 (by omega)) ht2;
    subst hs
    exact ⟨_, .stopCancelOld s tid oldE ev hth hev⟩
  | schedExpire eid =>
    cases hev : s.events eid <;> simp only [hev] at h <;> try cases h
    rename_i ev; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs := eqState_eq h.2 (fnSet_hi he1 (lt_of_some he1 hev)) he2 ht1 ht2; subst hs
    exact ⟨_, .schedExpire s eid ev hev h.1⟩
  | fireCommitHit eid
    ts =>
    cases hev : s.events eid <;> simp only [hev] at h <;> try cases h
    rename_i ev; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs := eqState_eq h.2 (fnSet_hi he1 (lt_of_some he1 hev)) he2 ht1 ht2; subst hs
    exact ⟨_, .fireCommitHit s eid ev ts hev h.1.1.1 h.1.1.2 h.1.2⟩
  | fireCommitStale
    eid =>
    cases hev : s.events eid <;> simp only [hev] at h <;> try cases h
    rename_i ev; simp only [Bool.and_eq_true, Bool.not_eq_true'] at h
    have hstale : ¬(s.seq = ev.gen ∧ s.pending = true) := by
      intro ⟨h1, h2⟩; simp [h1, h2] at h
    have hs := eqState_eq h.2 (fnSet_hi he1 (lt_of_some he1 hev)) he2 ht1 ht2; subst hs
    exact ⟨_, .fireCommitStale s eid ev hev h.1.1 hstale⟩
  | recv =>
    cases hch : s.ch <;> simp only [hch] at h <;> try cases h
    rename_i p; rcases p with ⟨g, ts⟩
    have hs := eqState_eq h he1 he2 ht1 ht2; subst hs
    exact ⟨_, .recv s g ts hch⟩

def checker : ModelChecker :=
  { name := "ClockFormal.Timer"
    prefixes := ["timer"]
    requiredConstructors := requiredConstructors
    checkTrace :=
      checkLoop "ClockFormal.Timer" decodeState
        (fun (s, bE, bT) => eqState bE bT s ClockFormal.Timer.init) decodeAction
        (fun act (s1, bE1, bT1) (s2, bE2, bT2) => stepCheck (max bE1 bE2) (max bT1 bT2) act s1 s2)
        Action.ctorName }

end ClockFormal.TraceCheck.Timer
