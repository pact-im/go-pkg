import ClockFormal.Ticker.Invariant

/-!
# ClockFormal.Ticker

Unbounded machine-checked safety, ordering, and leak-freedom theorems for
zero-goroutine `clock.eventTicker` over an adversarial single-method `Scheduler`.
-/

namespace ClockFormal.Ticker

/-- Refinement and strict monotonic tick ordering: every received tick belongs to
    the current generation and has a strictly larger step than any prior received tick. -/
theorem refinement_and_monotonic_order {s s' : State} {lbl : Label}
    (hr : Reachable s) (hstep : Step s lbl s') :
    AbsStep (absOfImpl s) lbl (absOfImpl s') ∧
    (∀ g k ts, lbl = .recv g k ts → g = s.gen ∧ s.lastRecvStep < k ∧ k < s.stepNum) := by
  have h := inv_reachable hr
  cases hstep with
  | resetStart => exact ⟨by simp [absOfImpl]; exact AbsStep.reset _, by simp⟩
  | stopStart => exact ⟨by simp [absOfImpl]; exact AbsStep.stop _, by simp⟩
  | recv g k ts hch =>
    have ⟨hg, hlt, hmono, _⟩ := h.chanValid g k ts hch
    exact ⟨by simp [absOfImpl, show 0 < s.stepNum by omega]; exact AbsStep.recv g k ts,
           by intro _ _ _ heq; injection heq; grind⟩
  | tickBeginOk eid ev hev _ _ hstep =>
    have ⟨_, h1, _⟩ := h.eventsBounded eid ev hev
    exact ⟨by simp [absOfImpl, hstep, show 0 < ev.step by omega]; exact AbsStep.internal _, by simp⟩
  | _ => exact ⟨AbsStep.internal _, by simp⟩

/-- Leak-freedom: when stopped and quiescent, zero active scheduler events remain. -/
theorem no_leaked_events_when_stopped {s : State}
    (hr : Reachable s)
    (hidle : ∀ tid, s.threads tid = .idle)
    (htickIdle : ∀ eid ev, s.events eid = some ev → ev.tickStage = .none ∨ ev.tickStage = .done)
    (hstop : absOfImpl s = .stopped) :
    ∀ eid ev, s.events eid = some ev → ev.state ≠ .active := by
  have h := inv_reachable hr
  have hstep0 : s.stepNum = 0 := by grind
  intro eid ev hev hact
  rcases h.activeOwned eid ev hev hact with ⟨o, ho⟩
  cases o with
  | installed => have := (h.installedValid eid ho).1; omega
  | thread tid => simp [ownerHolds, hidle tid, ThreadOp.ownedEvent] at ho
  | tick e0 =>
    rcases ho with ⟨ev0, he0, hown⟩
    rcases htickIdle e0 ev0 he0 with hst | hst <;> simp [hst, TickStage.ownedEvent] at hown

/-- Quiescent uniqueness: when quiescent with an installed event, no other active event exists. -/
theorem single_active_when_quiescent {s : State} {inst : Nat}
    (hr : Reachable s)
    (hidle : ∀ tid, s.threads tid = .idle)
    (htickIdle : ∀ eid ev, s.events eid = some ev → ev.tickStage = .none ∨ ev.tickStage = .done)
    (hinst : s.installedE = some inst) :
    ∀ eid ev, s.events eid = some ev → ev.state = .active → eid = inst := by
  have h := inv_reachable hr
  intro eid ev hev hact
  rcases h.activeOwned eid ev hev hact with ⟨o, ho⟩
  cases o with
  | installed => simp [ownerHolds, hinst] at ho; exact ho.symm
  | thread tid => simp [ownerHolds, hidle tid, ThreadOp.ownedEvent] at ho
  | tick e0 =>
    rcases ho with ⟨ev0, he0, hown⟩
    rcases htickIdle e0 ev0 he0 with hst | hst <;> simp [hst, TickStage.ownedEvent] at hown

end ClockFormal.Ticker
