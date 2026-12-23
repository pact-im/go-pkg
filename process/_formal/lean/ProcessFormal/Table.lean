import ProcessFormal.Table.Watcher

/-!
# ProcessFormal.Table

Unbounded machine-checked safety theorems for `process.Table[K, T]` and
`Entry[T]` over arbitrary keys (`Nat`), arbitrary caller threads (`Nat`), and
unbounded run generations (`Nat`).
-/

namespace ProcessFormal.Table

theorem at_most_one_alive_per_key {s : State} {g1 g2 : Nat} {r1 r2 : RunRec}
    (hr : Reachable s)
    (h1 : s.runs g1 = some r1) (h2 : s.runs g2 = some r2)
    (ha1 : r1.alive = true) (ha2 : r2.alive = true)
    (hk : r1.key = r2.key) : g1 = g2 := by
  have h := inv_reachable hr
  have m1 := h.aliveMatchesSlot g1 r1 h1 ha1
  have m2 := h.aliveMatchesSlot g2 r2 h2 ha2
  rw [hk] at m1
  cases hsl : s.slots r2.key <;> simp [hsl, HasSome] at m1 m2
  grind

theorem stopped_and_absent_drop_inst {s : State} {k : Nat} {sl : SlotRec}
    (hr : Reachable s) (hsl : s.slots k = some sl)
    (hst : sl.state = .absent ∨ sl.state = .stopped) :
    sl.hasInst = false ∧ sl.runGen = none :=
  (inv_reachable hr).stoppedDropInst k sl hsl hst

theorem idle_is_clean {s : State} (hr : Reachable s) (hp : s.phase = .idle) :
    (∀ k, s.slots k = none) ∧ s.activeOps = 0 ∧ (∀ g r, s.runs g = some r → r.alive = false) :=
  (inv_reachable hr).idleIsClean hp

theorem no_ghost_slots {s : State} {k : Nat} {sl : SlotRec}
    (hr : Reachable s) (hsl : s.slots k = some sl) (ha : sl.state = .absent) :
    0 < sl.refs :=
  (inv_reachable hr).noGhostSlots k sl hsl ha

theorem onExit_exact {s : State} {g : Nat} {r : RunRec}
    (hr : Reachable s) (hrun : s.runs g = some r) :
    s.onExitCount g ≤ 1 ∧ (r.explicitStop = true → s.onExitCount g = 0) :=
  (inv_reachable hr).onExitExact g r hrun

theorem active_slot_has_valid_run {s : State} {k : Nat} {sl : SlotRec}
    (hr : Reachable s) (hsl : s.slots k = some sl)
    (hst : sl.state = .starting ∨ sl.state = .running ∨ sl.state = .stopping) :
    sl.hasInst = true ∧ ∃ g r, sl.runGen = some g ∧ s.runs g = some r ∧ r.key = k := by
  have ⟨hi, hm⟩ := (inv_reachable hr).activeSlotHasRun k sl hsl hst
  rcases hasSome_iff.mp hm with ⟨g, hrg, hr2⟩
  rcases hasSome_iff.mp hr2 with ⟨r, hrun, hkey⟩
  exact ⟨hi, g, r, hrg, hrun, hkey⟩

theorem running_not_draining {s : State} {k : Nat} {sl : SlotRec}
    (hr : Reachable s) (hsl : s.slots k = some sl) (hst : sl.state = .running) :
    ∃ g r, sl.runGen = some g ∧ s.runs g = some r ∧ r.draining = false := by
  have h := inv_reachable hr
  have ⟨_, hm⟩ := h.activeSlotHasRun k sl hsl (Or.inr (Or.inl hst))
  rcases hasSome_iff.mp hm with ⟨g, hrg, _⟩
  have hne := h.slotRunningNotExplicit k sl g hsl hst hrg
  rcases hasSome_iff.mp hne with ⟨r, hrun, _, hnd, _⟩
  exact ⟨g, r, hrg, hrun, hnd⟩

end ProcessFormal.Table
