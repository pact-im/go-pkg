import ClockFormal.Timer.Invariant

/-!
# ClockFormal.Timer

Unbounded machine-checked safety and linearizability theorems for
`clock.eventTimer` over an adversarial single-method `Scheduler`.
-/

namespace ClockFormal.Timer

/-- Forward-simulation linearizability: every concrete transition refines `AbsStep`. -/
theorem refinement_linearizability {s s' : State} {lbl : Label}
    (hr : Reachable s) (hstep : Step s lbl s') :
    AbsStep (absOfImpl s) lbl (absOfImpl s') := by
  have h := inv_reachable hr
  cases hstep with
  | resetStart =>
    have h2 : (s.pending || s.ch.isSome) = (absOfImpl s == .armed) := by grind
    rw [h2]; simp only [absOfImpl, Bool.true_or, ↓reduceIte]; exact AbsStep.reset _
  | stopStart =>
    have h2 : (s.pending || s.ch.isSome) = (absOfImpl s == .armed) := by grind
    rw [h2]; simp only [absOfImpl, Option.isSome_none, Bool.or_self, Bool.false_eq_true, ↓reduceIte]
    exact AbsStep.stop _
  | recv g ts hch =>
    have ⟨_, hpend⟩ := h.chanValid g ts hch
    have h1 : absOfImpl s = .armed := by simp [absOfImpl, hch]
    have h2 : absOfImpl { s with ch := none } = .stopped := by simp [absOfImpl, hpend]
    rw [h1, h2]; exact AbsStep.recv g ts
  | fireCommitHit eid ev ts hev hcb hseq hpend =>
    have h1 : absOfImpl s = .armed := by simp [absOfImpl, hpend]
    have h2 : absOfImpl
        { s with pending := false, installedE := none, ch := some (ev.gen, ts),
                 events := fnSet s.events eid (some { ev with callbackPending := false }) } = .armed := by
      simp [absOfImpl]
    rw [h1, h2]; exact AbsStep.internal _
  | _ =>
    exact AbsStep.internal _

/-- Stale-freedom: any received timestamp belongs to the current generation. -/
theorem recv_never_stale {s : State} {g : Nat} {ts : Int}
    (hr : Reachable s) (hch : s.ch = some (g, ts)) :
    g = s.seq ∧ s.pending = false :=
  (inv_reachable hr).chanValid g ts hch

/-- Non-blocking send: when `fireCommitHit` writes to `ch`, `ch` is guaranteed empty. -/
theorem fireCommit_channel_empty {s : State} (hr : Reachable s) (hpend : s.pending = true) :
    s.ch = none := by
  cases hch : s.ch with
  | none => rfl
  | some p => exact absurd ((inv_reachable hr).chanValid p.1 p.2 hch).2 (by simp [hpend])

/-- Leak-freedom: when stopped and all callers are idle, zero active scheduler events remain. -/
theorem no_leaked_events_when_stopped {s : State}
    (hr : Reachable s)
    (hidle : ∀ tid, s.threads tid = .idle)
    (hstop : absOfImpl s = .stopped) :
    ∀ eid ev, s.events eid = some ev → ev.state ≠ .active := by
  have h := inv_reachable hr
  have hpend : s.pending = false := by grind
  intro eid ev hev hact
  rcases h.activeOwned eid ev hev hact with hinst | ⟨tid, hown⟩
  · have := (h.installedValid eid hinst).1; grind
  · simp [hidle tid, ThreadOp.ownedEvent] at hown

end ClockFormal.Timer
