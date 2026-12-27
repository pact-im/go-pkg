import ProcessFormal.TraceCheck.Table.Decode

namespace ProcessFormal.TraceCheck.Table

open Formal.ITF
open Formal.TraceCommon
open ProcessFormal.Table

def eqState (b : Bounds) (s1 s2 : State) : Bool :=
  s1.phase == s2.phase && s1.activeOps == s2.activeOps && s1.nextGen == s2.nextGen &&
    boundedFnEq b.bK s1.slots s2.slots &&
    boundedFnEq b.bG s1.runs s2.runs &&
    boundedFnEq b.bG s1.watchers s2.watchers &&
    boundedFnEq b.bT s1.threads s2.threads &&
    boundedFnEq b.bG s1.onExitCount s2.onExitCount

theorem eqState_eq {b : Bounds} {s1 s2 : State} (h : eqState b s1 s2 = true)
    (hk1 : ∀ k, b.bK ≤ k → s1.slots k = none) (hk2 : ∀ k, b.bK ≤ k → s2.slots k = none)
    (hr1 : ∀ g, b.bG ≤ g → s1.runs g = none) (hr2 : ∀ g, b.bG ≤ g → s2.runs g = none)
    (hw1 : ∀ g, b.bG ≤ g → s1.watchers g = none) (hw2 : ∀ g, b.bG ≤ g → s2.watchers g = none)
    (ht1 : ∀ t, b.bT ≤ t → s1.threads t = .idle) (ht2 : ∀ t, b.bT ≤ t → s2.threads t = .idle)
    (ho1 : ∀ g, b.bG ≤ g → s1.onExitCount g = 0) (ho2 : ∀ g, b.bG ≤ g → s2.onExitCount g = 0) :
    s1 = s2 := by
  cases s1; cases s2
  simp only [eqState, Bool.and_eq_true, beq_iff_eq] at h
  rcases h with ⟨⟨⟨⟨⟨⟨⟨h1, h2⟩, h3⟩, h4⟩, h5⟩, h6⟩, h7⟩, h8⟩
  congr
  · exact boundedFnEq_eq hk1 hk2 h4
  · exact boundedFnEq_eq hr1 hr2 h5
  · exact boundedFnEq_eq hw1 hw2 h6
  · exact boundedFnEq_eq ht1 ht2 h7
  · exact boundedFnEq_eq ho1 ho2 h8

private theorem putOrGC_hi {f : Nat → Option SlotRec} {b k : Nat} {sl : SlotRec}
    (hf : ∀ x, b ≤ x → f x = none) (hk : k < b) : ∀ x, b ≤ x → putOrGC f k sl x = none := by
  intro x hx
  unfold putOrGC
  split <;> exact fnSet_hi hf hk x hx

def allSlotsNone (bK : Nat) (s : State) : Bool :=
  (List.range bK).all fun k => (s.slots k).isNone

def allWatchersDone (bG : Nat) (s : State) : Bool :=
  (List.range bG).all fun g =>
    match s.watchers g with
    | none | some .done => true
    | _ => false

def stepCheck (b : Bounds) (a : Action) (s s' : State) : Bool :=
  Id.run do
    match a with
    | .runOpen =>
      return s.phase == .idle && eqState b { s with phase := .open_ } s'
    | .runBeginClose =>
      return s.phase == .open_ && eqState b { s with phase := .closing } s'
    | .shutdownStopSlot k =>
      let some sl := s.slots k | return false
      let some g := sl.runGen | return false
      let some r := s.runs g | return false
      return s.phase == .closing && s.activeOps == 0 && sl.state == .running &&
          eqState b
            { s with
              runs :=
                fnSet s.runs g
                  (some
                    { r with
                      alive := false, draining := true, explicitStop := true })
              slots :=
                putOrGC s.slots k
                  { sl with
                    state := .absent, runGen := none, hasInst := false } }
            s'
    | .shutdownClearStopped k =>
      let some sl := s.slots k | return false
      return s.phase == .closing && s.activeOps == 0 && sl.state == .stopped &&
          eqState b
            { s with
              slots :=
                putOrGC s.slots k
                  { sl with
                    state := .absent, runGen := none, hasInst := false } }
            s'
    | .runFinishClose =>
      return s.phase == .closing && s.activeOps == 0 && allSlotsNone b.bK s &&
          allWatchersDone b.bG s &&
          eqState b { s with phase := .idle } s'
    | .editEnterWait tid k =>
      return s.threads tid == .idle && s.phase == .open_ &&
          eqState b
            { s with
              slots :=
                fnSet s.slots k
                  (some
                    { (s.slots k).getD emptySlot with
                      refs := ((s.slots k).getD emptySlot).refs + 1 })
              threads := fnSet s.threads tid (.waitLock k) }
            s'
    | .editAcquireOk tid =>
      let .waitLock k := s.threads tid | return false
      let some sl := s.slots k | return false
      return s.phase == .open_ && sl.lockedBy == none &&
          eqState b
            { s with
              activeOps := s.activeOps + 1
              slots := fnSet s.slots k (some { sl with lockedBy := some (.thread tid) })
              threads := fnSet s.threads tid (.inEdit k) }
            s'
    | .editWaitAbort tid =>
      let .waitLock k := s.threads tid | return false
      let some sl := s.slots k | return false
      return eqState b
          { s with
            slots := putOrGC s.slots k { sl with refs := sl.refs - 1 }
            threads := fnSet s.threads tid .idle }
          s'
    | .editRelease tid =>
      let .inEdit k := s.threads tid | return false
      let some sl := s.slots k | return false
      return eqState b
          { s with
            activeOps := s.activeOps - 1
            slots :=
              putOrGC s.slots k
                { sl with
                  lockedBy := none, refs := sl.refs - 1 }
            threads := fnSet s.threads tid .idle }
          s'
    | .entryPutStopped tid =>
      let .inEdit k := s.threads tid | return false
      let some sl := s.slots k | return false
      return sl.state == .absent &&
          eqState b { s with slots := fnSet s.slots k (some { sl with state := .stopped }) } s'
    | .entryStartBegin tid =>
      let .inEdit k := s.threads tid | return false
      let some sl := s.slots k | return false
      return (sl.state == .absent || sl.state == .stopped) &&
          eqState b
            { s with
              nextGen := s.nextGen + 1
              slots :=
                fnSet s.slots k
                  (some
                    { sl with
                      state := .starting, prevState := sl.state, runGen := some s.nextGen,
                      hasInst := true })
              runs :=
                fnSet s.runs s.nextGen
                  (some
                    { key := k, alive := true, leases := 0, draining := false,
                      explicitStop := false })
              onExitCount := fnSet s.onExitCount s.nextGen 0
              threads := fnSet s.threads tid (.starting k s.nextGen) }
            s'
    | .entryStartOk tid =>
      let .starting k g := s.threads tid | return false
      let some sl := s.slots k | return false
      return eqState b
          { s with
            slots := fnSet s.slots k (some { sl with state := .running })
            watchers := fnSet s.watchers g (some .waitingProc)
            threads := fnSet s.threads tid (.inEdit k) }
          s'
    | .entryStartFail tid =>
      let .starting k g := s.threads tid | return false
      let some sl := s.slots k | return false
      let some r := s.runs g | return false
      return eqState b
          { s with
            slots :=
              fnSet s.slots k
                (some
                  { sl with
                    state := sl.prevState, runGen := none, hasInst := false })
            runs :=
              fnSet s.runs g
                (some
                  { r with
                    alive := false, draining := true, explicitStop := true })
            threads := fnSet s.threads tid (.inEdit k) }
          s'
    | .entryStopBegin tid remove =>
      let .inEdit k := s.threads tid | return false
      let some sl := s.slots k | return false
      let some g := sl.runGen | return false
      let some r := s.runs g | return false
      return sl.state == .running &&
          eqState b
            { s with
              slots := fnSet s.slots k (some { sl with state := .stopping })
              runs :=
                fnSet s.runs g
                  (some
                    { r with
                      draining := true, explicitStop := true })
              threads := fnSet s.threads tid (.draining k g remove) }
            s'
    | .entryDrainDone tid timedOut =>
      let .draining k g remove := s.threads tid | return false
      let some r := s.runs g | return false
      return (timedOut || r.leases == 0) &&
          eqState b { s with threads := fnSet s.threads tid (.stoppingProc k g remove) } s'
    | .entryStopFinish tid =>
      let .stoppingProc k g remove := s.threads tid | return false
      let some sl := s.slots k | return false
      let some r := s.runs g | return false
      return eqState b
          { s with
            runs := fnSet s.runs g (some { r with alive := false })
            slots :=
              fnSet s.slots k
                (some
                  { sl with
                    state := if remove then .absent else .stopped, runGen := none,
                    hasInst := false })
            threads := fnSet s.threads tid (.inEdit k) }
          s'
    | .entryRemoveStopped tid =>
      let .inEdit k := s.threads tid | return false
      let some sl := s.slots k | return false
      return sl.state == .stopped &&
          eqState b { s with slots := fnSet s.slots k (some { sl with state := .absent }) } s'
    | .acquireLease k =>
      let some sl := s.slots k | return false
      let some g := sl.runGen | return false
      let some r := s.runs g | return false
      return s.phase == .open_ && sl.state == .running && !r.draining &&
          eqState b { s with runs := fnSet s.runs g (some { r with leases := r.leases + 1 }) } s'
    | .releaseLease g =>
      let some r := s.runs g | return false
      return decide (0 < r.leases) &&
          eqState b { s with runs := fnSet s.runs g (some { r with leases := r.leases - 1 }) } s'
    | .procSelfExit g =>
      let some r := s.runs g | return false
      return s.watchers g == some .waitingProc && r.alive &&
          eqState b { s with runs := fnSet s.runs g (some { r with alive := false }) } s'
    | .watcherWakeSkip g =>
      let some r := s.runs g | return false
      let skip :=
        s.phase != .open_ ||
          match s.slots r.key with
          | none => true
          | some sl => sl.runGen != some g || sl.state != .running
      return s.watchers g == some .waitingProc && !r.alive && skip &&
          eqState b { s with watchers := fnSet s.watchers g (some .done) } s'
    | .watcherWakeClaim g =>
      let some r := s.runs g | return false
      let some sl := s.slots r.key | return false
      return s.watchers g == some .waitingProc && !r.alive && s.phase == .open_ &&
          sl.runGen == some g &&
          sl.state == .running &&
          eqState b
            { s with
              slots := fnSet s.slots r.key (some { sl with refs := sl.refs + 1 })
              watchers := fnSet s.watchers g (some .waitLock) }
            s'
    | .watcherAcquireClaim g =>
      let some r := s.runs g | return false
      let some sl := s.slots r.key | return false
      return s.watchers g == some .waitLock && sl.lockedBy == none && s.phase == .open_ &&
          sl.runGen == some g &&
          sl.state == .running &&
          eqState b
            { s with
              activeOps := s.activeOps + 1
              runs := fnSet s.runs g (some { r with draining := true })
              slots :=
                fnSet s.slots r.key
                  (some
                    { sl with
                      state := .stopped, runGen := none, hasInst := false,
                      lockedBy := some (.watcher g) })
              onExitCount := fnSet s.onExitCount g (s.onExitCount g + 1)
              watchers := fnSet s.watchers g (some .inOnExit) }
            s'
    | .watcherAcquireSkip g =>
      let some r := s.runs g | return false
      let some sl := s.slots r.key | return false
      return s.watchers g == some .waitLock && sl.lockedBy == none &&
          (s.phase != .open_ || sl.runGen != some g || sl.state != .running) &&
          eqState b
            { s with
              slots := putOrGC s.slots r.key { sl with refs := sl.refs - 1 }
              watchers := fnSet s.watchers g (some .done) }
            s'
    | .watcherAbortClose g =>
      let some r := s.runs g | return false
      let some sl := s.slots r.key | return false
      return s.watchers g == some .waitLock && s.phase == .closing &&
          eqState b
            { s with
              slots := putOrGC s.slots r.key { sl with refs := sl.refs - 1 }
              watchers := fnSet s.watchers g (some .done) }
            s'
    | .watcherFinishOnExit g remove =>
      let some r := s.runs g | return false
      let some sl := s.slots r.key | return false
      return s.watchers g == some .inOnExit &&
          eqState b
            { s with
              activeOps := s.activeOps - 1
              slots :=
                putOrGC s.slots r.key
                  { sl with
                    state := if remove then .absent else sl.state, lockedBy := none,
                    refs := sl.refs - 1 }
              watchers := fnSet s.watchers g (some .done) }
            s'

theorem stepCheck_sound {b : Bounds} (a : Action) (s s' : State)
    (hk1 : ∀ k, b.bK ≤ k → s.slots k = none) (hk2 : ∀ k, b.bK ≤ k → s'.slots k = none)
    (hr1 : ∀ g, b.bG ≤ g → s.runs g = none) (hr2 : ∀ g, b.bG ≤ g → s'.runs g = none)
    (hw1 : ∀ g, b.bG ≤ g → s.watchers g = none) (hw2 : ∀ g, b.bG ≤ g → s'.watchers g = none)
    (ht1 : ∀ t, b.bT ≤ t → s.threads t = .idle) (ht2 : ∀ t, b.bT ≤ t → s'.threads t = .idle)
    (ho1 : ∀ g, b.bG ≤ g → s.onExitCount g = 0) (ho2 : ∀ g, b.bG ≤ g → s'.onExitCount g = 0)
    (hng : s.nextGen < b.bG) (htid : a.tidBound ≤ b.bT) (hkey : a.keyBound ≤ b.bK)
    (hstartG : ∀ t k g, s.threads t = .starting k g → g < b.bG) (h : stepCheck b a s s' = true) :
    Step s s' := by
  dsimp only [stepCheck, Id.run, Pure.pure] at h
  cases a with
  | runOpen =>
    simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs := eqState_eq h.2 hk1 hk2 hr1 hr2 hw1 hw2 ht1 ht2 ho1 ho2; subst hs
    exact .runOpen s h.1
  | runBeginClose =>
    simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs := eqState_eq h.2 hk1 hk2 hr1 hr2 hw1 hw2 ht1 ht2 ho1 ho2; subst hs
    exact .runBeginClose s h.1
  | shutdownStopSlot
    k =>
    cases hsl : s.slots k <;> simp only [hsl] at h <;> try cases h
    rename_i sl; cases hrg : sl.runGen <;> simp only [hrg] at h <;> try cases h
    rename_i g; cases hr : s.runs g <;> simp only [hr] at h <;> try cases h
    rename_i r; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs :=
      eqState_eq h.2 (putOrGC_hi hk1 (lt_of_some hk1 hsl)) hk2 (fnSet_hi hr1 (lt_of_some hr1 hr))
        hr2 hw1 hw2 ht1 ht2 ho1 ho2;
    subst hs
    exact .shutdownStopSlot s k g sl r h.1.1.1 h.1.1.2 hsl h.1.2 hrg hr
  | shutdownClearStopped
    k =>
    cases hsl : s.slots k <;> simp only [hsl] at h <;> try cases h
    rename_i sl; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs :=
      eqState_eq h.2 (putOrGC_hi hk1 (lt_of_some hk1 hsl)) hk2 hr1 hr2 hw1 hw2 ht1 ht2 ho1 ho2;
    subst hs
    exact .shutdownClearStopped s k sl h.1.1.1 h.1.1.2 hsl h.1.2
  | runFinishClose =>
    simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hslots : ∀ k, s.slots k = none := by
      intro k
      by_cases hk : k < b.bK
      · have ha := h.1.1.2
        simp only [allSlotsNone, List.all_eq_true, List.mem_range, Option.isNone_iff_eq_none] at ha
        exact ha k hk
      · exact hk1 k (Nat.le_of_not_lt hk)
    have hwatch : ∀ g st, s.watchers g = some st → st = .done := by
      intro g st hwg
      have hg := lt_of_some hw1 hwg
      have ha := h.1.2
      simp only [allWatchersDone, List.all_eq_true, List.mem_range] at ha
      have := ha g hg
      rw [hwg] at this
      cases st <;> simp at this ⊢
    have hs := eqState_eq h.2 hk1 hk2 hr1 hr2 hw1 hw2 ht1 ht2 ho1 ho2; subst hs
    exact .runFinishClose s h.1.1.1.1 h.1.1.1.2 hslots hwatch
  | editEnterWait tid k =>
    simp only [Action.tidBound] at htid; simp only [Action.keyBound] at hkey
    simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs :=
      eqState_eq h.2 (fnSet_hi hk1 (by omega)) hk2 hr1 hr2 hw1 hw2 (fnSet_hi ht1 (by omega)) ht2 ho1
        ho2;
    subst hs
    exact .editEnterWait s tid k h.1.1 h.1.2
  | editAcquireOk tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i k; cases hsl : s.slots k <;> simp only [hsl] at h <;> try cases h
    rename_i sl; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs :=
      eqState_eq h.2 (fnSet_hi hk1 (lt_of_some hk1 hsl)) hk2 hr1 hr2 hw1 hw2
        (fnSet_hi ht1 (by omega)) ht2 ho1 ho2;
    subst hs
    exact .editAcquireOk s tid k sl hth h.1.1 hsl h.1.2
  | editWaitAbort tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i k; cases hsl : s.slots k <;> simp only [hsl] at h <;> try cases h
    rename_i sl
    have hs :=
      eqState_eq h (putOrGC_hi hk1 (lt_of_some hk1 hsl)) hk2 hr1 hr2 hw1 hw2
        (fnSet_hi ht1 (by omega)) ht2 ho1 ho2;
    subst hs
    exact .editWaitAbort s tid k sl hth hsl
  | editRelease tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i k; cases hsl : s.slots k <;> simp only [hsl] at h <;> try cases h
    rename_i sl
    have hs :=
      eqState_eq h (putOrGC_hi hk1 (lt_of_some hk1 hsl)) hk2 hr1 hr2 hw1 hw2
        (fnSet_hi ht1 (by omega)) ht2 ho1 ho2;
    subst hs
    exact .editRelease s tid k sl hth hsl
  | entryPutStopped tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i k; cases hsl : s.slots k <;> simp only [hsl] at h <;> try cases h
    rename_i sl; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs :=
      eqState_eq h.2 (fnSet_hi hk1 (lt_of_some hk1 hsl)) hk2 hr1 hr2 hw1 hw2 ht1 ht2 ho1 ho2;
    subst hs
    exact .entryPutStopped s tid k sl hth hsl h.1
  | entryStartBegin tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i k; cases hsl : s.slots k <;> simp only [hsl] at h <;> try cases h
    rename_i sl; simp only [Bool.and_eq_true, Bool.or_eq_true, beq_iff_eq] at h
    have hs :=
      eqState_eq h.2 (fnSet_hi hk1 (lt_of_some hk1 hsl)) hk2 (fnSet_hi hr1 hng) hr2 hw1 hw2
        (fnSet_hi ht1 (by omega)) ht2 (fnSet_hi ho1 hng) ho2
    subst hs
    exact .entryStartBegin s tid k sl hth hsl h.1
  | entryStartOk tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i k g; cases hsl : s.slots k <;> simp only [hsl] at h <;> try cases h
    rename_i sl
    have hs :=
      eqState_eq h (fnSet_hi hk1 (lt_of_some hk1 hsl)) hk2 hr1 hr2
        (fnSet_hi hw1 (hstartG tid k g hth)) hw2 (fnSet_hi ht1 (by omega)) ht2 ho1 ho2;
    subst hs
    exact .entryStartOk s tid k g sl hth hsl
  | entryStartFail tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i k g
    cases hsl : s.slots k <;> cases hr : s.runs g <;> simp only [hsl, hr] at h <;> try cases h
    rename_i sl r
    have hs :=
      eqState_eq h (fnSet_hi hk1 (lt_of_some hk1 hsl)) hk2 (fnSet_hi hr1 (lt_of_some hr1 hr)) hr2
        hw1 hw2 (fnSet_hi ht1 (by omega)) ht2 ho1 ho2
    subst hs
    exact .entryStartFail s tid k g sl r hth hsl hr
  | entryStopBegin tid remove =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i k; cases hsl : s.slots k <;> simp only [hsl] at h <;> try cases h
    rename_i sl; cases hrg : sl.runGen <;> simp only [hrg] at h <;> try cases h
    rename_i g; cases hr : s.runs g <;> simp only [hr] at h <;> try cases h
    rename_i r; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs :=
      eqState_eq h.2 (fnSet_hi hk1 (lt_of_some hk1 hsl)) hk2 (fnSet_hi hr1 (lt_of_some hr1 hr)) hr2
        hw1 hw2 (fnSet_hi ht1 (by omega)) ht2 ho1 ho2
    subst hs
    simpa [hrg] using Step.entryStopBegin s tid k g remove sl r hth hsl h.1 hrg hr
  | entryDrainDone tid timedOut =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i k g remove; cases hr : s.runs g <;> simp only [hr] at h <;> try cases h
    rename_i r; simp only [Bool.and_eq_true, Bool.or_eq_true, beq_iff_eq] at h
    have hs := eqState_eq h.2 hk1 hk2 hr1 hr2 hw1 hw2 (fnSet_hi ht1 (by omega)) ht2 ho1 ho2
    subst hs
    exact .entryDrainDone s tid k g remove timedOut r hth hr h.1
  | entryStopFinish tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i k g remove
    cases hsl : s.slots k <;> cases hr : s.runs g <;> simp only [hsl, hr] at h <;> try cases h
    rename_i sl r
    have hs :=
      eqState_eq h (fnSet_hi hk1 (lt_of_some hk1 hsl)) hk2 (fnSet_hi hr1 (lt_of_some hr1 hr)) hr2
        hw1 hw2 (fnSet_hi ht1 (by omega)) ht2 ho1 ho2
    subst hs
    exact .entryStopFinish s tid k g remove sl r hth hsl hr
  | entryRemoveStopped tid =>
    simp only [Action.tidBound] at htid
    cases hth : s.threads tid <;> simp only [hth] at h <;> try cases h
    rename_i k; cases hsl : s.slots k <;> simp only [hsl] at h <;> try cases h
    rename_i sl; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs :=
      eqState_eq h.2 (fnSet_hi hk1 (lt_of_some hk1 hsl)) hk2 hr1 hr2 hw1 hw2 ht1 ht2 ho1 ho2;
    subst hs
    exact .entryRemoveStopped s tid k sl hth hsl h.1
  | acquireLease k =>
    cases hsl : s.slots k <;> simp only [hsl] at h <;> try cases h
    rename_i sl; cases hrg : sl.runGen <;> simp only [hrg] at h <;> try cases h
    rename_i g; cases hr : s.runs g <;> simp only [hr] at h <;> try cases h
    rename_i r; simp only [Bool.and_eq_true, beq_iff_eq, Bool.not_eq_true'] at h
    have hs :=
      eqState_eq h.2 hk1 hk2 (fnSet_hi hr1 (lt_of_some hr1 hr)) hr2 hw1 hw2 ht1 ht2 ho1 ho2;
    subst hs
    exact .acquireLease s k g sl r h.1.1.1 hsl h.1.1.2 hrg hr h.1.2
  | releaseLease g =>
    cases hr : s.runs g <;> simp only [hr] at h <;> try cases h
    rename_i r; simp only [Bool.and_eq_true, decide_eq_true_eq] at h
    have hs :=
      eqState_eq h.2 hk1 hk2 (fnSet_hi hr1 (lt_of_some hr1 hr)) hr2 hw1 hw2 ht1 ht2 ho1 ho2;
    subst hs
    exact .releaseLease s g r hr h.1
  | procSelfExit g =>
    cases hr : s.runs g <;> simp only [hr] at h <;> try cases h
    rename_i r; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs :=
      eqState_eq h.2 hk1 hk2 (fnSet_hi hr1 (lt_of_some hr1 hr)) hr2 hw1 hw2 ht1 ht2 ho1 ho2;
    subst hs
    exact .procSelfExit s g r hr h.1.1 h.1.2
  | watcherWakeSkip g =>
    cases hr : s.runs g <;> simp only [hr] at h <;> try cases h
    rename_i r
    simp only [Bool.and_eq_true, Bool.or_eq_true, beq_iff_eq, bne_iff_ne, Bool.not_eq_true'] at h
    have hskip :
      s.phase ≠ .open_ ∨
        ∀ sl, s.slots r.key = some sl → sl.runGen ≠ some g ∨ sl.state ≠ .running := by
      rcases h.1.2 with hp | hrest
      · exact Or.inl hp
      · right; intro sl hsl; rw [hsl] at hrest
        simp only [Bool.or_eq_true, bne_iff_ne] at hrest; exact hrest
    have hs :=
      eqState_eq h.2 hk1 hk2 hr1 hr2 (fnSet_hi hw1 (lt_of_some hr1 hr)) hw2 ht1 ht2 ho1 ho2;
    subst hs
    exact .watcherWakeSkip s g r hr h.1.1.1 h.1.1.2 hskip
  | watcherWakeClaim g =>
    cases hr : s.runs g <;> simp only [hr] at h <;> try cases h
    rename_i r; cases hsl : s.slots r.key <;> simp only [hsl] at h <;> try cases h
    rename_i sl; simp only [Bool.and_eq_true, beq_iff_eq, Bool.not_eq_true'] at h
    have hs :=
      eqState_eq h.2 (fnSet_hi hk1 (lt_of_some hk1 hsl)) hk2 hr1 hr2
        (fnSet_hi hw1 (lt_of_some hr1 hr)) hw2 ht1 ht2 ho1 ho2;
    subst hs
    exact .watcherWakeClaim s g r sl hr h.1.1.1.1.1 h.1.1.1.1.2 h.1.1.1.2 hsl h.1.1.2 h.1.2
  | watcherAcquireClaim
    g =>
    cases hr : s.runs g <;> simp only [hr] at h <;> try cases h
    rename_i r; cases hsl : s.slots r.key <;> simp only [hsl] at h <;> try cases h
    rename_i sl; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hg := lt_of_some hr1 hr
    have hs :=
      eqState_eq h.2 (fnSet_hi hk1 (lt_of_some hk1 hsl)) hk2 (fnSet_hi hr1 hg) hr2 (fnSet_hi hw1 hg)
        hw2 ht1 ht2 (fnSet_hi ho1 hg) ho2;
    subst hs
    exact .watcherAcquireClaim s g r sl hr h.1.1.1.1.1 hsl h.1.1.1.1.2 h.1.1.1.2 h.1.1.2 h.1.2
  | watcherAcquireSkip
    g =>
    cases hr : s.runs g <;> simp only [hr] at h <;> try cases h
    rename_i r; cases hsl : s.slots r.key <;> simp only [hsl] at h <;> try cases h
    rename_i sl; simp only [Bool.and_eq_true, Bool.or_eq_true, beq_iff_eq, bne_iff_ne] at h
    have hskip : s.phase ≠ .open_ ∨ sl.runGen ≠ some g ∨ sl.state ≠ .running := by
      rcases h.1.2 with (h1 | h2) | h3
      · exact Or.inl h1
      · exact Or.inr (Or.inl h2)
      · exact Or.inr (Or.inr h3)
    have hs :=
      eqState_eq h.2 (putOrGC_hi hk1 (lt_of_some hk1 hsl)) hk2 hr1 hr2
        (fnSet_hi hw1 (lt_of_some hr1 hr)) hw2 ht1 ht2 ho1 ho2;
    subst hs
    exact .watcherAcquireSkip s g r sl hr h.1.1.1 hsl h.1.1.2 hskip
  | watcherAbortClose
    g =>
    cases hr : s.runs g <;> simp only [hr] at h <;> try cases h
    rename_i r; cases hsl : s.slots r.key <;> simp only [hsl] at h <;> try cases h
    rename_i sl; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs :=
      eqState_eq h.2 (putOrGC_hi hk1 (lt_of_some hk1 hsl)) hk2 hr1 hr2
        (fnSet_hi hw1 (lt_of_some hr1 hr)) hw2 ht1 ht2 ho1 ho2;
    subst hs
    exact .watcherAbortClose s g r sl hr h.1.1 h.1.2 hsl
  | watcherFinishOnExit g
    remove =>
    cases hr : s.runs g <;> simp only [hr] at h <;> try cases h
    rename_i r; cases hsl : s.slots r.key <;> simp only [hsl] at h <;> try cases h
    rename_i sl; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs :=
      eqState_eq h.2 (putOrGC_hi hk1 (lt_of_some hk1 hsl)) hk2 hr1 hr2
        (fnSet_hi hw1 (lt_of_some hr1 hr)) hw2 ht1 ht2 ho1 ho2;
    subst hs
    exact .watcherFinishOnExit s g remove r sl hr h.1 hsl

def checker : ModelChecker :=
  { name := "ProcessFormal.Table"
    prefixes := ["table"]
    requiredConstructors := requiredConstructors
    checkTrace :=
      checkLoop "ProcessFormal.Table" decodeState
        (fun (s, b) => eqState b s ProcessFormal.Table.init) decodeAction
        (fun act (s1, b1) (s2, b2) => stepCheck (b1.join b2) act s1 s2) Action.ctorName }

end ProcessFormal.TraceCheck.Table
