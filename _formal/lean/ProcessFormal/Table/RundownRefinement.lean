import ProcessFormal.Rundown
import ProcessFormal.Table.Watcher

/-!
Refinement bridge projecting each `Table` run generation onto the concrete
64-bit `ProcessFormal.Rundown` protocol, transferring single-close and
drain-completion guarantees to every run in `process.Table`.
-/

namespace ProcessFormal.Table

open Formal.Common

/-- Projects a table run record onto the concrete 64-bit `ProcessFormal.Rundown` state. -/
def runToRundown (r : RunRec) : Rundown.State :=
  Rundown.ofAbstract r.draining r.leases

/-- Every `Table.Step` from an invariant state refines `ProcessFormal.Rundown`
    for every run generation `g`. -/
theorem step_refines_rundown {s s' : State} {g : Nat} {r' : RunRec} (hinv : Inv s)
    (hstep : Step s s') (hr' : s'.runs g = some r')
    (hpre : ∀ r, s.runs g = some r → r.leases < Rundown.maxRefs)
    (hbound : r'.leases < Rundown.maxRefs) :
    (s.runs g = none ∧ runToRundown r' = Rundown.init) ∨
      (∃ r,
        s.runs g = some r ∧
          (runToRundown r' = runToRundown r ∨
            Rundown.Step (runToRundown r) (runToRundown r'))) := by
  cases hstep with
  | entryStartBegin _ _ _ _ _ _ =>
    simp only [fnSet] at hr'
    by_cases hgk : g = s.nextGen
    · subst hgk
      simp only [↓reduceIte, Option.some.injEq] at hr'
      subst hr'
      exact Or.inl ⟨run_none_at_nextGen hinv, Rundown.ofAbstract_init⟩
    · simp only [hgk, ↓reduceIte] at hr'
      exact Or.inr ⟨r', hr', Or.inl rfl⟩
  | acquireLease _ g0 _ r _ _ _ _ hrun
    hnd =>
    simp only [fnSet] at hr'
    by_cases hgk : g = g0
    · subst hgk
      simp only [↓reduceIte, Option.some.injEq] at hr'
      subst hr'
      exact
        Or.inr
          ⟨r, hrun,
            Or.inr (by simpa [runToRundown, hnd] using Rundown.step_ofAbstract_acquire hbound)⟩
    · simp only [hgk, ↓reduceIte] at hr'
      exact Or.inr ⟨r', hr', Or.inl rfl⟩
  | releaseLease g0 r hrun hpos =>
    simp only [fnSet] at hr'
    by_cases hgk : g = g0
    · subst hgk
      simp only [↓reduceIte, Option.some.injEq] at hr'
      subst hr'
      have hprev : r.leases < Rundown.maxRefs := hpre r hrun
      exact
        Or.inr
          ⟨r, hrun,
            Or.inr
              (by
                simpa [runToRundown] using
                  Rundown.step_ofAbstract_release (closed := r.draining) hpos hprev)⟩
    · simp only [hgk, ↓reduceIte] at hr'
      exact Or.inr ⟨r', hr', Or.inl rfl⟩
  | shutdownStopSlot _ g0 _ r _ _ _ _ _
    hrun =>
    simp only [fnSet] at hr'
    by_cases hgk : g = g0
    · subst hgk
      simp only [↓reduceIte, Option.some.injEq] at hr'
      subst hr'
      exact Or.inr ⟨r, hrun, Or.inr (Rundown.step_ofAbstract_close hbound)⟩
    · simp only [hgk, ↓reduceIte] at hr'
      exact Or.inr ⟨r', hr', Or.inl rfl⟩
  | entryStartFail _ _ g0 _ r _ _ hrun =>
    simp only [fnSet] at hr'
    by_cases hgk : g = g0
    · subst hgk
      simp only [↓reduceIte, Option.some.injEq] at hr'
      subst hr'
      exact Or.inr ⟨r, hrun, Or.inr (Rundown.step_ofAbstract_close hbound)⟩
    · simp only [hgk, ↓reduceIte] at hr'
      exact Or.inr ⟨r', hr', Or.inl rfl⟩
  | entryStopBegin _ _ g0 _ _ r _ _ _ _
    hrun =>
    simp only [fnSet] at hr'
    by_cases hgk : g = g0
    · subst hgk
      simp only [↓reduceIte, Option.some.injEq] at hr'
      subst hr'
      exact Or.inr ⟨r, hrun, Or.inr (Rundown.step_ofAbstract_close hbound)⟩
    · simp only [hgk, ↓reduceIte] at hr'
      exact Or.inr ⟨r', hr', Or.inl rfl⟩
  | watcherAcquireClaim g0 r _ hrun _ _ _ _ _
    _ =>
    simp only [fnSet] at hr'
    by_cases hgk : g = g0
    · subst hgk
      simp only [↓reduceIte, Option.some.injEq] at hr'
      subst hr'
      exact Or.inr ⟨r, hrun, Or.inr (Rundown.step_ofAbstract_close hbound)⟩
    · simp only [hgk, ↓reduceIte] at hr'
      exact Or.inr ⟨r', hr', Or.inl rfl⟩
  | entryStopFinish _ _ g0 _ _ r _ _ hrun =>
    simp only [fnSet] at hr'
    by_cases hgk : g = g0
    · subst hgk
      simp only [↓reduceIte, Option.some.injEq] at hr'
      subst hr'
      exact Or.inr ⟨r, hrun, Or.inl rfl⟩
    · simp only [hgk, ↓reduceIte] at hr'
      exact Or.inr ⟨r', hr', Or.inl rfl⟩
  | procSelfExit g0 r hrun _ _ =>
    simp only [fnSet] at hr'
    by_cases hgk : g = g0
    · subst hgk
      simp only [↓reduceIte, Option.some.injEq] at hr'
      subst hr'
      exact Or.inr ⟨r, hrun, Or.inl rfl⟩
    · simp only [hgk, ↓reduceIte] at hr'
      exact Or.inr ⟨r', hr', Or.inl rfl⟩
  | runOpen _
  | runBeginClose _
  | shutdownClearStopped _ _ _ _ _ _
  | runFinishClose _ _ _ _
  | editEnterWait _ _ _ _
  | editAcquireOk _ _ _ _ _ _ _
  | editWaitAbort _ _ _ _ _
  | editRelease _ _ _ _ _
  | entryPutStopped _ _ _ _ _ _
  | entryStartOk _ _ _ _ _ _
  | entryDrainDone _ _ _ _ _ _ _ _ _
  | entryRemoveStopped _ _ _ _ _ _
  | watcherWakeSkip _ _ _ _ _ _
  | watcherWakeClaim _ _ _ _ _ _ _ _ _ _
  | watcherAcquireSkip _ _ _ _ _ _ _ _
  | watcherAbortClose _ _ _ _ _ _ _
  | watcherFinishOnExit _ _ _ _ _ _ _ => exact Or.inr ⟨r', hr', Or.inl rfl⟩

/-- Bounded reachability of `ProcessFormal.Table` (lease count below 2^63 at every step)
    implies `ProcessFormal.Rundown.Reachable` for every active run's projected state. -/
inductive BoundedReach : State → Prop where
  | init : BoundedReach init
  |
  step {s s' : State} :
    BoundedReach s →
      Step s s' → (∀ g r, s'.runs g = some r → r.leases < Rundown.maxRefs) → BoundedReach s'

theorem boundedReach_to_reachable {s : State} (h : BoundedReach s) : Reachable s := by
  induction h with
  | init => exact .init
  | step _ hstep _ ih => exact .step ih hstep

theorem run_rundown_reachable {s : State} (hr : BoundedReach s) {g : Nat} {r : RunRec}
    (hrun : s.runs g = some r) : Rundown.Reachable (runToRundown r) := by
  induction hr generalizing r with
  | init => cases hrun
  | step hbr hstep hbound
    ih =>
    have hinv := inv_reachable (boundedReach_to_reachable hbr)
    rcases
      step_refines_rundown hinv hstep hrun (fun _ hr0 => (Rundown.inv_reachable (ih hr0)).refsBound)
        (hbound g r hrun) with
      ⟨_, hinit⟩ | ⟨r0, hrun0, heq | hst⟩
    · rw [hinit]; exact .init
    · rw [heq]; exact ih hrun0
    · exact .step (ih hrun0) hst

theorem run_rundown_closed_at_most_once {s : State} (hr : BoundedReach s) {g : Nat} {r : RunRec}
    (hrun : s.runs g = some r) : (runToRundown r).closedCount ≤ 1 :=
  Rundown.closed_at_most_once (run_rundown_reachable hr hrun)

end ProcessFormal.Table
