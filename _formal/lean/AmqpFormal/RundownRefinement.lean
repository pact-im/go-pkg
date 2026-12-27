import AmqpFormal.Model
import ProcessFormal.Rundown

/-!
Refinement bridge projecting each `amqpprocess.Channel` epoch onto the concrete
64-bit `ProcessFormal.Rundown` protocol. Because channels reuse across epochs
only after draining to zero leases, each channel step either stutters, takes a
`Rundown.Step`, or cleanly resets to `Rundown.init`.
-/

namespace AmqpFormal

open Formal.Common
open AmqpFormal.Model
open ProcessFormal

/-- A channel's rundown is closed during `.unwinding` (reopen drain)
    and `.draining` (graceful stop). -/
def chanIsDraining : ChanPhase → Bool
  | .unwinding | .draining => true
  | _ => false

/-- Projects a channel state onto the concrete 64-bit `ProcessFormal.Rundown` state. -/
def chanToRundown (c : ChanState) : Rundown.State :=
  Rundown.ofAbstract (chanIsDraining c.phase) c.leases

theorem chanToRundown_init : chanToRundown ChanState.init = Rundown.init :=
  rfl

/-- Every `AmqpFormal.Model.Step` refines `ProcessFormal.Rundown` for every channel `id`. -/
theorem step_refines_rundown [DecidableEq K] {s s' : SysState K} (id : K) (hstep : Model.Step s s')
    (hpre : (s.chans id).leases < Rundown.maxRefs)
    (hbound : (s'.chans id).leases < Rundown.maxRefs) :
    chanToRundown (s'.chans id) = chanToRundown (s.chans id) ∨
      Rundown.Step (chanToRundown (s.chans id)) (chanToRundown (s'.chans id)) ∨
      chanToRundown (s'.chans id) = Rundown.init := by
  cases hstep with
  | connStart _
  | connDialOk _ _ _
  | connHandleNotifyClose _ _ _
  | connBeginClose _ _
  | connFinishClose _
  | chanOpenFailConnAlive _ _ _ _ => exact Or.inl rfl
  | connDrop _ _ _ =>
    dsimp [cascadeDrop]
    split <;> exact Or.inl rfl
  | chanStart cid _ hid =>
    by_cases h : id = cid
    · subst h; left; simp [fnSet, chanToRundown, chanIsDraining, hid]
    · left; simp [fnSet, h]
  | chanAcquireEpoch cid _ hwait _ _ =>
    by_cases h : id = cid
    · subst h; left; simp [fnSet, chanToRundown, chanIsDraining, hwait]
    · left; simp [fnSet, h]
  | chanOpenOk cid hop _ _ =>
    by_cases h : id = cid
    · subst h; left; simp [fnSet, chanToRundown, chanIsDraining, hop]
    · left; simp [fnSet, h]
  | chanOpenFailConnDead cid hop =>
    by_cases h : id = cid
    · subst h; left; simp [fnSet, chanToRundown, chanIsDraining, hop]
    · left; simp [fnSet, h]
  | chanDrop cid _ _ =>
    by_cases h : id = cid
    · subst h; left; simp [fnSet, chanToRundown]
    · left; simp [fnSet, h]
  | chanBeginUnwind cid hact =>
    by_cases h : id = cid
    · subst h
      simp only [fnSet, ↓reduceIte] at hbound ⊢
      exact
        Or.inr
          (Or.inl
            (by
              simpa [chanToRundown, chanIsDraining, hact] using
                Rundown.step_ofAbstract_close (closed := false) hbound))
    · left; simp [fnSet, h]
  | chanFinishUnwindLive cid _ hzero _ _ =>
    by_cases h : id = cid
    · subst h; right; right
      simp [fnSet, chanToRundown, chanIsDraining, hzero, Rundown.ofAbstract_init]
    · left; simp [fnSet, h]
  | chanFinishUnwindDead cid _ hzero =>
    by_cases h : id = cid
    · subst h; right; right
      simp [fnSet, chanToRundown, chanIsDraining, hzero, Rundown.ofAbstract_init]
    · left; simp [fnSet, h]
  | leaseAcquire cid hact =>
    by_cases h : id = cid
    · subst h
      simp only [fnSet, ↓reduceIte] at hbound ⊢
      exact
        Or.inr
          (Or.inl
            (by
              simpa [chanToRundown, chanIsDraining, hact] using
                Rundown.step_ofAbstract_acquire hbound))
    · left; simp [fnSet, h]
  | leaseRelease cid hpos =>
    by_cases h : id = cid
    · subst h
      simp only [fnSet, ↓reduceIte] at hbound ⊢
      exact
        Or.inr
          (Or.inl
            (by
              simpa [chanToRundown] using
                Rundown.step_ofAbstract_release (closed := chanIsDraining (s.chans id).phase) hpos
                  hpre))
    · left; simp [fnSet, h]
  | waiterStart cid _ =>
    by_cases h : id = cid
    · subst h; left; simp [fnSet, chanToRundown]
    · left; simp [fnSet, h]
  | waiterCancel cid _ =>
    by_cases h : id = cid
    · subst h; left; simp [fnSet, chanToRundown]
    · left; simp [fnSet, h]
  | waiterAcquire cid hact _ =>
    by_cases h : id = cid
    · subst h
      simp only [fnSet, ↓reduceIte] at hbound ⊢
      exact
        Or.inr
          (Or.inl
            (by
              simpa [chanToRundown, chanIsDraining, hact] using
                Rundown.step_ofAbstract_acquire hbound))
    · left; simp [fnSet, h]
  | chanBeginGracefulStop cid hact =>
    by_cases h : id = cid
    · subst h
      simp only [fnSet, ↓reduceIte] at hbound ⊢
      exact
        Or.inr
          (Or.inl
            (by
              simpa [chanToRundown, chanIsDraining, hact] using
                Rundown.step_ofAbstract_close (closed := false) hbound))
    · left; simp [fnSet, h]
  | chanFinishGracefulStop cid _ hzero =>
    by_cases h : id = cid
    · subst h; right; right
      simp [fnSet, chanToRundown, chanIsDraining, hzero, Rundown.ofAbstract_init]
    · left; simp [fnSet, h]
  | chanStopWhileWaiting cid hwait =>
    by_cases h : id = cid
    · subst h; left; simp [fnSet, chanToRundown, chanIsDraining, hwait]
    · left; simp [fnSet, h]

/-- Bounded reachability of `AmqpFormal.Model` (lease count below 2^63 at every step)
    implies `ProcessFormal.Rundown.Reachable` for every channel's projected state. -/
inductive BoundedReach [DecidableEq K] : SysState K → Prop where
  | init : BoundedReach (SysState.init K)
  |
  step {s s' : SysState K} :
    BoundedReach s →
      Model.Step s s' → (∀ id, (s'.chans id).leases < Rundown.maxRefs) → BoundedReach s'

theorem channel_rundown_reachable [DecidableEq K] {s : SysState K} (hr : BoundedReach s) (id : K) :
    Rundown.Reachable (chanToRundown (s.chans id)) := by
  induction hr with
  | init => exact .init
  | step _ hstep hbound
    ih =>
    rcases step_refines_rundown id hstep (Rundown.inv_reachable ih).refsBound (hbound id) with heq |
      hst | hinit
    · rw [heq]; exact ih
    · exact .step ih hst
    · rw [hinit]; exact .init

theorem channel_rundown_closed_at_most_once [DecidableEq K] {s : SysState K} (hr : BoundedReach s)
    (id : K) : (chanToRundown (s.chans id)).closedCount ≤ 1 :=
  Rundown.closed_at_most_once (channel_rundown_reachable hr id)

end AmqpFormal
