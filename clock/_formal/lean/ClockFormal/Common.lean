/-!
# ClockFormal.Common

Shared primitives for the concurrent `eventTimer` and `eventTicker` proofs:
scheduler event lifecycle, caller thread stages, map updates annotated for
Lean 4's `grind` solver, and generic uniqueness-preservation lemmas.
-/

namespace ClockFormal

inductive EventState where
  | active
  | stopped
  | fired
  deriving DecidableEq

/-- Cancels an active event while leaving already-stopped or fired events intact. -/
@[grind] def EventState.stop : EventState → EventState
  | .active => .stopped
  | st => st

@[grind .] theorem EventState.stop_ne_active (st : EventState) : st.stop ≠ .active := by
  cases st <;> decide

@[grind =] theorem EventState.stop_of_fired {st : EventState} (h : st = .fired) :
    st.stop = .fired := by
  subst h; rfl

inductive ThreadOp where
  | idle
  | resetCancelOld (gen oldE : Nat)
  | resetSchedule (gen : Nat)
  | resetInstall (gen eid : Nat)
  | resetCancelNew (eid : Nat)
  | stopCancelOld (oldE : Nat)
  deriving DecidableEq

@[grind] def ThreadOp.resetGen : ThreadOp → Option Nat
  | .resetCancelOld g _ | .resetSchedule g | .resetInstall g _ => some g
  | _ => Option.none

@[grind] def ThreadOp.ownedEvent : ThreadOp → Option Nat
  | .resetCancelOld _ e | .resetInstall _ e | .resetCancelNew e | .stopCancelOld e => some e
  | _ => Option.none

@[grind] def ThreadOp.isPreSchedule (g : Nat) : ThreadOp → Prop
  | .resetSchedule g' | .resetCancelOld g' _ => g' = g
  | _ => False

@[grind →] theorem ThreadOp.resetGen_of_isPreSchedule {op : ThreadOp} {g : Nat}
    (h : op.isPreSchedule g) : op.resetGen = some g := by
  cases op <;> simp_all [isPreSchedule, resetGen]

@[grind] def fnSet {α : Type} (f : Nat → α) (k : Nat) (v : α) : Nat → α :=
  fun x => if x = k then v else f x

/-- Preserves uniqueness of an ownership relation when ownership transfers from `a` to `b`. -/
theorem unique_transfer {α β : Type} {P Q : α → β → Prop}
    (hP : ∀ x y v, P x v → P y v → x = y) {a b : α}
    (hmap : ∀ x v, Q x v → (x = b ∧ P a v) ∨ (x ≠ b ∧ x ≠ a ∧ P x v)) :
    ∀ x y v, Q x v → Q y v → x = y := by
  intro x y v hx hy
  rcases hmap x v hx with ⟨rfl, h1⟩ | ⟨_, hxa, h1⟩ <;>
  rcases hmap y v hy with ⟨rfl, h2⟩ | ⟨_, hya, h2⟩
  · rfl
  · exact absurd (hP a y v h1 h2) (Ne.symm hya)
  · exact absurd (hP x a v h1 h2) hxa
  · exact hP x y v h1 h2

/-- Preserves uniqueness of an ownership relation when `b` acquires a fresh value `v0`. -/
theorem unique_fresh {α β : Type} {P Q : α → β → Prop}
    (hP : ∀ x y v, P x v → P y v → x = y) {b : α} {v0 : β}
    (hfresh : ∀ x, ¬ P x v0)
    (hmap : ∀ x v, Q x v → (x = b ∧ v = v0) ∨ (x ≠ b ∧ P x v)) :
    ∀ x y v, Q x v → Q y v → x = y := by
  intro x y v hx hy
  rcases hmap x v hx with ⟨rfl, hv⟩ | ⟨_, h1⟩ <;>
  rcases hmap y v hy with ⟨rfl, hv2⟩ | ⟨_, h2⟩
  · rfl
  · subst hv; exact absurd h2 (hfresh y)
  · subst hv2; exact absurd h1 (hfresh x)
  · exact hP x y v h1 h2

end ClockFormal
