import Formal.Common

/-!
Event lifecycle and caller thread states shared across the timer and ticker
scheduler protocols, where `Schedule` and `Stop` execute outside the mutex.
-/

namespace ClockFormal

export Formal.Common (fnSet fnSet_hi unique_transfer unique_fresh)

inductive EventState where
  | active
  | stopped
  | fired
  deriving DecidableEq

/-- Cancels an active event while leaving already-stopped or fired events intact. -/
@[grind]
def EventState.stop : EventState → EventState
  | .active => .stopped
  | st => st

@[grind .]
theorem EventState.stop_ne_active (st : EventState) : st.stop ≠ .active := by cases st <;> decide

@[grind =]
theorem EventState.stop_of_fired {st : EventState} (h : st = .fired) : st.stop = .fired := by
  subst h; rfl

inductive ThreadOp where
  | idle
  | resetCancelOld (gen oldE : Nat)
  | resetSchedule (gen : Nat)
  | resetInstall (gen eid : Nat)
  | resetCancelNew (eid : Nat)
  | stopCancelOld (oldE : Nat)
  deriving DecidableEq

@[grind]
def ThreadOp.resetGen : ThreadOp → Option Nat
  | .resetCancelOld g _ | .resetSchedule g | .resetInstall g _ => some g
  | _ => Option.none

@[grind]
def ThreadOp.ownedEvent : ThreadOp → Option Nat
  | .resetCancelOld _ e | .resetInstall _ e | .resetCancelNew e | .stopCancelOld e => some e
  | _ => Option.none

@[grind]
def ThreadOp.isPreSchedule (g : Nat) : ThreadOp → Prop
  | .resetSchedule g' | .resetCancelOld g' _ => g' = g
  | _ => False

@[grind →]
theorem ThreadOp.resetGen_of_isPreSchedule {op : ThreadOp} {g : Nat} (h : op.isPreSchedule g) :
    op.resetGen = some g := by cases op <;> simp_all [isPreSchedule, resetGen]

end ClockFormal
