import ProcessFormal.Group.Invariant

/-!
# ProcessFormal.Group

Unbounded machine-checked safety theorems for `process.Parallel` and LIFO
`process.Sequential` over an arbitrary number of dependencies `N : Nat`.
-/

namespace ProcessFormal.Group

theorem no_callback_on_start_fail {N : Nat} {parallel : Bool} {s : State}
    (hr : Reachable N parallel s) (hf : s.startErr ≠ .none) : s.cbInvoked = false :=
  (inv_reachable hr).noCallbackOnStartFail hf

theorem all_stopped_on_return {N : Nat} {parallel : Bool} {s : State}
    (hr : Reachable N parallel s) (hd : s.coord = .done) :
    ∀ i, i < s.nextStart → (s.members i).stage = .done :=
  (inv_reachable hr).allStoppedOnReturn hd

theorem callback_unwinds_before_dep_stop {N : Nat} {parallel : Bool} {s : State}
    (hr : Reachable N parallel s) (hcb : s.coord = .inCB) :
    ∀ i, (s.members i).entered = true →
      (s.members i).stage = .running ∨ (s.members i).stage = .waitCB := by
  have h := inv_reachable hr
  exact h.enteredStageBeforeCBDone (h.coordFlags.2.2.1 hcb).1

private theorem parallel_const {N : Nat} {p : Bool} {s : State} (hr : Reachable N p s) :
    s.parallel = p := by
  induction hr with
  | init => rfl
  | step _ hstep ih => cases hstep <;> exact ih

theorem sequential_lifo_stop_order {N : Nat} {s : State}
    (hr : Reachable N false s) (hd : s.coord = .done) :
    s.stopOrder.length = s.nextStart ∧
    ∀ idx, (h : idx < s.stopOrder.length) → s.stopOrder[idx] = s.nextStart - 1 - idx := by
  have h := inv_reachable hr
  have hp : s.parallel = false := parallel_const hr
  have ⟨_, hrest, hrem0⟩ := h.seqStopOrder hp
  have ⟨hsum, hord⟩ := hrest (Or.inr hd)
  have := hrem0 hd
  exact ⟨by omega, hord⟩

theorem error_precedence {N : Nat} {parallel : Bool} {s : State}
    (hr : Reachable N parallel s) (hd : s.coord = .done) :
    s.resultErr = firstErr s.cbErr s.stopErr s.startErr :=
  (inv_reachable hr).errorPrecedence hd

end ProcessFormal.Group
