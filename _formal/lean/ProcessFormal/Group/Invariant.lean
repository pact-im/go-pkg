import ProcessFormal.Group.Model

namespace ProcessFormal.Group

open Formal.Common

structure Inv (N : Nat) (s : State) : Prop where
  nextStartLe : s.nextStart ≤ N
  noCallbackOnStartFail : s.startErr ≠ .none → s.cbInvoked = false
  coordFlags :
    (s.coord = .init →
        s.nextStart = 0 ∧
          s.startDone = false ∧ s.cbInvoked = false ∧ s.cbDone = false ∧ s.startErr = .none) ∧
      (s.coord = .starting →
        s.startDone = false ∧ s.cbInvoked = false ∧ s.cbDone = false ∧ s.startErr = .none) ∧
      (s.coord = .inCB →
        s.cbDone = false ∧ s.startErr = .none ∧ s.startDone = true ∧ s.nextStart = N) ∧
      ((s.coord = .stopping ∨ s.coord = .done) → s.cbDone = true)
  unspawnedIdle : ∀ i, s.nextStart ≤ i → s.members i = initMember
  noStopBeforeStopping :
    (s.coord = .init ∨ s.coord = .starting ∨ s.coord = .inCB) →
      ∀ i, (s.members i).stopClosed = false
  enteredStageBeforeCBDone :
    s.cbDone = false →
      ∀ i,
        (s.members i).entered = true →
          (s.members i).stage = .running ∨ (s.members i).stage = .waitCB
  allStoppedOnReturn : s.coord = .done → ∀ i, i < s.nextStart → (s.members i).stage = .done
  seqStopOrder :
    s.parallel = false →
      (s.coord = .init ∨ s.coord = .starting ∨ s.coord = .inCB → s.stopOrder = []) ∧
        (s.coord = .stopping ∨ s.coord = .done →
          s.stopRemaining + s.stopOrder.length = s.nextStart ∧
            ∀ idx, (h : idx < s.stopOrder.length) → s.stopOrder[idx] = s.nextStart - 1 - idx) ∧
        (s.coord = .done → s.stopRemaining = 0)
  errorPrecedence : s.coord = .done → s.resultErr = firstErr s.cbErr s.stopErr s.startErr

theorem inv_init (N : Nat) (parallel : Bool) : Inv N (init parallel) := by
  constructor <;> simp [init, initMember]

theorem inv_step {N : Nat} {s s' : State} (h : Inv N s) (hstep : Step N s s') : Inv N s' := by
  have := h.nextStartLe; have := h.noCallbackOnStartFail; have := h.coordFlags
  have := h.unspawnedIdle
  have := h.noStopBeforeStopping; have := h.enteredStageBeforeCBDone
  have := h.allStoppedOnReturn; have := h.seqStopOrder; have := h.errorPrecedence
  cases hstep with
  | coordSeqAdvanceStop hc hp hrem hdone =>
    refine
      { nextStartLe := by grind
        noCallbackOnStartFail := by grind
        coordFlags := by grind
        unspawnedIdle := by grind
        noStopBeforeStopping := by grind
        enteredStageBeforeCBDone := by grind
        allStoppedOnReturn := by grind
        seqStopOrder := by
          intro hp'
          have ⟨_, hrest, _⟩ := h.seqStopOrder hp'
          have ⟨hsum, hord⟩ := hrest (Or.inl hc)
          refine
            ⟨by grind, fun _ =>
              ⟨by
                simp; omega, fun idx hidx => ?_⟩,
              by grind⟩
          simp only [List.length_append, List.length_singleton] at hidx
          by_cases hlt : idx < s.stopOrder.length
          · rw [List.getElem_append_left hlt]; exact hord idx hlt
          · have heq : idx = s.stopOrder.length := by omega
            subst heq
            rw [List.getElem_append_right (Nat.le_refl _)]
            simp; omega
        errorPrecedence := by grind }
  | coordStartAbort hc ha =>
    refine
      { nextStartLe := by grind
        noCallbackOnStartFail := by grind
        coordFlags := by grind
        unspawnedIdle := by grind
        noStopBeforeStopping := by grind
        enteredStageBeforeCBDone := by grind
        allStoppedOnReturn := by grind
        seqStopOrder := by
          intro hp'
          have ⟨hnil, _, _⟩ := h.seqStopOrder hp'
          have hempty : s.stopOrder = [] := hnil (by grind)
          refine
            ⟨by grind, fun _ => ⟨by simp [hempty], fun idx hidx => by simp [hempty] at hidx⟩, by
              grind⟩
        errorPrecedence := by grind }
  | coordFinishCB err hc =>
    refine
      { nextStartLe := by grind
        noCallbackOnStartFail := by grind
        coordFlags := by grind
        unspawnedIdle := by
          intro i hi; split <;> grind
        noStopBeforeStopping := by grind
        enteredStageBeforeCBDone := by grind
        allStoppedOnReturn := by grind
        seqStopOrder := by
          intro hp'
          have ⟨hnil, _, _⟩ := h.seqStopOrder hp'
          have hempty : s.stopOrder = [] := hnil (by grind)
          refine
            ⟨by grind, fun _ => ⟨by simp [hempty], fun idx hidx => by simp [hempty] at hidx⟩, by
              grind⟩
        errorPrecedence := by grind }
  | coordFinish _ hc hseq hall =>
    refine
      { nextStartLe := by grind
        noCallbackOnStartFail := by grind
        coordFlags := by grind
        unspawnedIdle := by grind
        noStopBeforeStopping := by grind
        enteredStageBeforeCBDone := by grind
        allStoppedOnReturn := by grind
        seqStopOrder := by
          intro hp'
          have ⟨_, hrest, _⟩ := h.seqStopOrder hp'
          exact ⟨by grind, fun _ => hrest (Or.inl hc), by grind⟩
        errorPrecedence := by grind }
  | depObserveStop i hi hst hstop
  | depResumeUnwind i hi hst hstop => cases hc : s.coord <;> constructor <;> grind
  | _ => constructor <;> grind

theorem inv_reachable {N : Nat} {parallel : Bool} {s : State} (hr : Reachable N parallel s) :
    Inv N s := by
  induction hr with
  | init => exact inv_init N parallel
  | step _ hstep ih => exact inv_step ih hstep

end ProcessFormal.Group
