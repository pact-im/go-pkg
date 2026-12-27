import ProcessFormal.TraceCheck.Group.Decode

namespace ProcessFormal.TraceCheck.Group

open Formal.ITF
open Formal.TraceCommon
open ProcessFormal.Group

def eqState (N : Nat) (s1 s2 : State) : Bool :=
  s1.parallel == s2.parallel && s1.coord == s2.coord && s1.nextStart == s2.nextStart &&
    s1.stopRemaining == s2.stopRemaining &&
    s1.startDone == s2.startDone &&
    s1.startAborted == s2.startAborted &&
    s1.startCtxCanceled == s2.startCtxCanceled &&
    s1.parentCanceled == s2.parentCanceled &&
    s1.fgCanceled == s2.fgCanceled &&
    s1.cbInvoked == s2.cbInvoked &&
    s1.cbDone == s2.cbDone &&
    s1.cbErr == s2.cbErr &&
    s1.stopErr == s2.stopErr &&
    s1.startErr == s2.startErr &&
    s1.resultErr == s2.resultErr &&
    boundedFnEq N s1.members s2.members &&
    s1.stopOrder == s2.stopOrder

theorem eqState_eq {N : Nat} {s1 s2 : State} (h : eqState N s1 s2 = true)
    (hm1 : ∀ k, N ≤ k → s1.members k = initMember) (hm2 : ∀ k, N ≤ k → s2.members k = initMember) :
    s1 = s2 := by
  cases s1; cases s2
  simp only [eqState, Bool.and_eq_true, beq_iff_eq] at h
  rcases h with
    ⟨⟨⟨⟨⟨⟨⟨⟨⟨⟨⟨⟨⟨⟨⟨⟨h1, h2⟩, h3⟩, h4⟩, h5⟩, h6⟩, h7⟩, h8⟩, h9⟩, h10⟩, h11⟩, h12⟩, h13⟩, h14⟩, h15⟩,
        h16⟩,
      h17⟩
  congr
  exact boundedFnEq_eq hm1 hm2 h16

def allReadyEntered (N : Nat) (s : State) : Bool :=
  (List.range N).all fun i => (s.members i).readyClosed && (s.members i).entered

def allStartedDone (s : State) : Bool :=
  (List.range s.nextStart).all fun i => (s.members i).stage == .done

def stepCheck (N : Nat) (a : Action) (s s' : State) : Bool :=
  match a with
  | .coordSpawnAll =>
    s.coord == .init && s.parallel && !s.startCtxCanceled &&
      eqState N
        { s with
          coord := .starting, nextStart := N
          members := fun i =>
            if i < N then { initMember with stage := .starting } else s.members i }
        s'
  | .coordSpawnNext =>
    !s.parallel && (s.coord == .init || s.coord == .starting) && !s.startAborted &&
      !s.startCtxCanceled &&
      decide (s.nextStart < N) &&
      (s.nextStart == 0 || (s.members (s.nextStart - 1)).readyClosed) &&
      eqState N
        { s with
          coord := .starting, nextStart := s.nextStart + 1
          members := fnSet s.members s.nextStart { s.members s.nextStart with stage := .starting } }
        s'
  | .depEnterCBOk i =>
    decide (i < N) && (s.members i).stage == .starting && !s.startAborted &&
      eqState N
        { s with
          members :=
            fnSet s.members i
              { s.members i with
                stage := .running, entered := true, readyClosed := true } }
        s'
  | .depEnterCBAborted i =>
    decide (i < N) && (s.members i).stage == .starting && s.startAborted &&
      eqState N { s with members := fnSet s.members i { s.members i with stage := .unwinding } } s'
  | .depExitEarly i =>
    decide (i < N) && (s.members i).stage == .starting &&
      eqState N
        { s with
          startAborted := if s.startDone = false then true else s.startAborted
          startCtxCanceled := if s.startDone = false then true else s.startCtxCanceled
          members :=
            fnSet s.members i
              { s.members i with
                stage := .done, readyClosed := true, bgCanceled := true, err := .fail } }
        s'
  | .depCrashRunning i =>
    decide (i < N) && (s.members i).stage == .running &&
      eqState N
        { s with
          startAborted := if s.startDone = false then true else s.startAborted
          startCtxCanceled := if s.startDone = false then true else s.startCtxCanceled
          fgCanceled := true
          members := fnSet s.members i { s.members i with stage := .waitCB } }
        s'
  | .depObserveStop i =>
    decide (i < N) && (s.members i).stage == .running && (s.members i).stopClosed &&
      eqState N { s with members := fnSet s.members i { s.members i with stage := .unwinding } } s'
  | .depResumeUnwind i =>
    decide (i < N) && (s.members i).stage == .waitCB && (s.members i).stopClosed &&
      eqState N { s with members := fnSet s.members i { s.members i with stage := .unwinding } } s'
  | .depFinish i err =>
    decide (i < N) && (s.members i).stage == .unwinding &&
      eqState N
        { s with
          members :=
            fnSet s.members i
              { s.members i with
                stage := .done, readyClosed := true, bgCanceled := true, err := err } }
        s'
  | .parentCancel =>
    s.coord != .done &&
      eqState N
        { s with
          parentCanceled := true, startCtxCanceled := true, fgCanceled := true }
        s'
  | .coordStartOk =>
    s.coord == .starting && s.nextStart == N && allReadyEntered N s && !s.startAborted &&
      !s.startCtxCanceled &&
      eqState N
        { s with
          coord := .inCB, startDone := true, cbInvoked := true }
        s'
  | .coordStartAbort =>
    (s.coord == .starting || (s.coord == .init && s.parentCanceled)) &&
      (s.startAborted || s.startCtxCanceled) &&
      eqState N
        { s with
          coord := .stopping, startDone := true, startAborted := true
          cbDone := true, startErr := .fail, stopRemaining := s.nextStart
          members := fun i =>
            if i < s.nextStart ∧ (s.members i).entered = false then
              { s.members i with bgCanceled := true }
            else
              if s.parallel = true ∧ i < s.nextStart ∧ (s.members i).entered = true then
                { s.members i with stopClosed := true }
              else s.members i }
        s'
  | .coordFinishCB err =>
    s.coord == .inCB &&
      eqState N
        { s with
          coord := .stopping, cbDone := true, cbErr := err, stopRemaining := s.nextStart
          members :=
            if s.parallel = true then fun i =>
              if i < N then { s.members i with stopClosed := true } else s.members i
            else s.members }
        s'
  | .coordSeqIssueStop =>
    s.coord == .stopping && !s.parallel && decide (0 < s.stopRemaining) &&
      (s.members (s.stopRemaining - 1)).entered &&
      eqState N
        { s with
          members :=
            fnSet s.members (s.stopRemaining - 1)
              { s.members (s.stopRemaining - 1) with stopClosed := true } }
        s'
  | .coordSeqAdvanceStop =>
    s.coord == .stopping && !s.parallel && decide (0 < s.stopRemaining) &&
      (s.members (s.stopRemaining - 1)).stage == .done &&
      eqState N
        { s with
          stopRemaining := s.stopRemaining - 1
          stopErr := if (s.members (s.stopRemaining - 1)).err ≠ .none then .fail else s.stopErr
          stopOrder := s.stopOrder ++ [s.stopRemaining - 1] }
        s'
  | .coordForceStop i =>
    s.coord == .stopping && s.parentCanceled && decide (i < s.nextStart) &&
      eqState N { s with members := fnSet s.members i { s.members i with bgCanceled := true } } s'
  | .coordFinish finalStopErr =>
    s.coord == .stopping && (s.parallel || s.stopRemaining == 0) && allStartedDone s &&
      eqState N
        { s with
          coord := .done, stopErr := finalStopErr
          resultErr := firstErr s.cbErr finalStopErr s.startErr }
        s'

theorem stepCheck_sound {N : Nat} (a : Action) (s s' : State)
    (hm1 : ∀ k, N ≤ k → s.members k = initMember) (hm2 : ∀ k, N ≤ k → s'.members k = initMember)
    (hns : s.nextStart ≤ N) (hsr : s.stopRemaining ≤ N) (h : stepCheck N a s s' = true) :
    Step N s s' := by
  cases a <;>
    simp only [stepCheck, Bool.and_eq_true, Bool.or_eq_true, beq_iff_eq, bne_iff_ne,
      decide_eq_true_eq, Bool.not_eq_true'] at h
  case
    coordSpawnAll =>
    have hs := eqState_eq h.2 (fun k hk => by simp [Nat.not_lt_of_le hk, hm1 k hk]) hm2; subst hs
    exact .coordSpawnAll s h.1.1.1 h.1.1.2 h.1.2
  case coordSpawnNext =>
    have hs := eqState_eq h.2 (fnSet_hi hm1 h.1.1.2) hm2; subst hs
    exact .coordSpawnNext s h.1.1.1.1.1.1 h.1.1.1.1.1.2 h.1.1.1.1.2 h.1.1.1.2 h.1.1.2 h.1.2
  case depEnterCBOk i =>
    have hs := eqState_eq h.2 (fnSet_hi hm1 h.1.1.1) hm2; subst hs
    exact .depEnterCBOk s i h.1.1.1 h.1.1.2 h.1.2
  case depEnterCBAborted
    i =>
    have hs := eqState_eq h.2 (fnSet_hi hm1 h.1.1.1) hm2; subst hs
    exact .depEnterCBAborted s i h.1.1.1 h.1.1.2 h.1.2
  case depExitEarly i =>
    have hs := eqState_eq h.2 (fnSet_hi hm1 h.1.1) hm2; subst hs
    exact .depExitEarly s i h.1.1 h.1.2
  case depCrashRunning i =>
    have hs := eqState_eq h.2 (fnSet_hi hm1 h.1.1) hm2; subst hs
    exact .depCrashRunning s i h.1.1 h.1.2
  case depObserveStop i =>
    have hs := eqState_eq h.2 (fnSet_hi hm1 h.1.1.1) hm2; subst hs
    exact .depObserveStop s i h.1.1.1 h.1.1.2 h.1.2
  case depResumeUnwind i =>
    have hs := eqState_eq h.2 (fnSet_hi hm1 h.1.1.1) hm2; subst hs
    exact .depResumeUnwind s i h.1.1.1 h.1.1.2 h.1.2
  case depFinish i err =>
    have hs := eqState_eq h.2 (fnSet_hi hm1 h.1.1) hm2; subst hs
    exact .depFinish s i err h.1.1 h.1.2
  case parentCancel =>
    have hs := eqState_eq h.2 hm1 hm2; subst hs; exact .parentCancel s h.1
  case
    coordStartOk =>
    have hall : ∀ i, i < N → (s.members i).readyClosed = true ∧ (s.members i).entered = true := by
      have ha := h.1.1.1.2
      simp only [allReadyEntered, List.all_eq_true, List.mem_range, Bool.and_eq_true] at ha
      exact ha
    have hs := eqState_eq h.2 hm1 hm2; subst hs
    exact .coordStartOk s h.1.1.1.1.1 h.1.1.1.1.2 hall h.1.1.2 h.1.2
  case
    coordStartAbort =>
    have hhi :
      ∀ k,
        N ≤ k →
          (if k < s.nextStart ∧ (s.members k).entered = false then
              { s.members k with bgCanceled := true }
            else
              if s.parallel = true ∧ k < s.nextStart ∧ (s.members k).entered = true then
                { s.members k with stopClosed := true }
              else s.members k) =
            initMember := by
      intro k hk; have hnl : ¬(k < s.nextStart) := by omega
      simp [hnl, hm1 k hk]
    have hs := eqState_eq h.2 hhi hm2; subst hs
    exact .coordStartAbort s h.1.1 h.1.2
  case coordFinishCB
    err =>
    have hhi :
      ∀ k,
        N ≤ k →
          (if s.parallel = true then fun i =>
                if i < N then { s.members i with stopClosed := true } else s.members i
              else s.members)
              k =
            initMember := by
      intro k hk; split <;> simp [Nat.not_lt_of_le hk, hm1 k hk]
    have hs := eqState_eq h.2 hhi hm2; subst hs
    exact .coordFinishCB s err h.1
  case coordSeqIssueStop =>
    have hs := eqState_eq h.2 (fnSet_hi hm1 (by omega)) hm2; subst hs
    exact .coordSeqIssueStop s h.1.1.1.1 h.1.1.1.2 h.1.1.2 h.1.2
  case coordSeqAdvanceStop =>
    have hs := eqState_eq h.2 hm1 hm2; subst hs
    exact .coordSeqAdvanceStop s h.1.1.1.1 h.1.1.1.2 h.1.1.2 h.1.2
  case coordForceStop i =>
    have hs := eqState_eq h.2 (fnSet_hi hm1 (by omega)) hm2; subst hs
    exact .coordForceStop s i h.1.1.1 h.1.1.2 h.1.2
  case coordFinish
    finalStopErr =>
    have hall : ∀ i, i < s.nextStart → (s.members i).stage = .done := by
      have ha := h.1.2
      simp only [allStartedDone, List.all_eq_true, List.mem_range, beq_iff_eq] at ha
      exact ha
    have hs := eqState_eq h.2 hm1 hm2; subst hs
    exact .coordFinish s finalStopErr h.1.1.1 h.1.1.2 hall

def checker : ModelChecker :=
  { name := "ProcessFormal.Group"
    prefixes := ["groupparallel", "groupsequential"]
    requiredConstructors := requiredConstructors
    checkTrace :=
      checkLoop "ProcessFormal.Group" decodeState
        (fun s => eqState 2 s (ProcessFormal.Group.init s.parallel)) decodeAction (stepCheck 2)
        Action.ctorName }

end ProcessFormal.TraceCheck.Group
