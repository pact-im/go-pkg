import ClockFormal.TraceCheck.FakeClock.Decode

namespace ClockFormal.TraceCheck.FakeClock

open Formal.ITF
open ClockFormal.TraceCheck.Common
open ClockFormal.FakeClock

def eqState (s1 s2 : State) : Bool :=
  s1.mono == s2.mono && s1.wall == s2.wall && boundedFnEq 3 s1.items s2.items

theorem eqState_eq {s1 s2 : State} (h : eqState s1 s2 = true) (h1 : ∀ k, 3 ≤ k → s1.items k = none)
    (h2 : ∀ k, 3 ≤ k → s2.items k = none) : s1 = s2 := by
  cases s1; cases s2
  simp only [eqState, Bool.and_eq_true, beq_iff_eq] at h
  rcases h with ⟨⟨hm, hw⟩, hi⟩
  congr
  exact boundedFnEq_eq h1 h2 hi

private def withItem (s : State) (id : Nat) (it : Item) : State :=
  { s with items := fnSetItem s.items id (some it) }

def stepCheck (a : Action) (s s' : State) : Bool :=
  Id.run do
    match a with
    | .timerResetImmediate d =>
      let some t := s.items 1 | return false
      return t.kind == .timer && decide (d ≤ 0) &&
          eqState
            (withItem s 1
              { t with
                active := false, whenMono := s.mono, ch := some s.wall })
            s'
    | .timerResetFuture d =>
      let some t := s.items 1 | return false
      return t.kind == .timer && decide (0 < d) &&
          eqState
            (withItem s 1
              { t with
                active := true, whenMono := s.mono + d, ch := none })
            s'
    | .timerStop =>
      let some t := s.items 1 | return false
      return t.kind == .timer &&
          eqState
            (withItem s 1
              { t with
                active := false, ch := none })
            s'
    | .tickerReset d =>
      let some t := s.items 2 | return false
      return t.kind == .ticker && decide (0 < d) &&
          eqState
            (withItem s 2
              { t with
                active := true, whenMono := s.mono + d, originMono := s.mono, period := d,
                ch := none })
            s'
    | .tickerStop =>
      let some t := s.items 2 | return false
      return t.kind == .ticker &&
          eqState
            (withItem s 2
              { t with
                active := false, ch := none })
            s'
    | .recv id =>
      let some it := s.items id | return false
      return it.ch.isSome && eqState (withItem s id { it with ch := none }) s'
    | .advance d =>
      return decide (0 ≤ d) && eqState (ClockFormal.FakeClock.advance s d) s'
    | .nextEvent d =>
      return decide (0 < d) && eqState (ClockFormal.FakeClock.advance s d) s'
    | .setWall w =>
      return eqState (ClockFormal.FakeClock.setWall s w) s'
    | .addWall dw =>
      return eqState (ClockFormal.FakeClock.addWall s dw) s'

private theorem fnSetItem_hi {f : Nat → Option Item} {k : Nat} {v : Option Item}
    (hf : ∀ x, 3 ≤ x → f x = none) (hk : k < 3) : ∀ x, 3 ≤ x → fnSetItem f k v x = none := by
  intro x hx
  have hne : x ≠ k := by omega
  simp [fnSetItem, hne, hf x hx]

theorem stepCheck_sound (a : Action) (s s' : State) (h1 : ∀ k, 3 ≤ k → s.items k = none)
    (h2 : ∀ k, 3 ≤ k → s'.items k = none) (h : stepCheck a s s' = true) : Step s s' := by
  have adv_hi : ∀ d k, 3 ≤ k → (ClockFormal.FakeClock.advance s d).items k = none := by
    intro d k hk; simp [ClockFormal.FakeClock.advance, h1 k hk]
  dsimp only [stepCheck, withItem, Id.run, Pure.pure] at h
  cases a with
  | timerResetImmediate
    d =>
    cases ht : s.items 1 <;> simp only [ht] at h <;> try cases h
    rename_i t; simp only [Bool.and_eq_true, beq_iff_eq, decide_eq_true_eq] at h
    have hs := eqState_eq h.2 (fnSetItem_hi h1 (by omega)) h2; subst hs
    exact .timerResetImmediate s t d ht h.1.1 h.1.2
  | timerResetFuture
    d =>
    cases ht : s.items 1 <;> simp only [ht] at h <;> try cases h
    rename_i t; simp only [Bool.and_eq_true, beq_iff_eq, decide_eq_true_eq] at h
    have hs := eqState_eq h.2 (fnSetItem_hi h1 (by omega)) h2; subst hs
    exact .timerResetFuture s t d ht h.1.1 h.1.2
  | timerStop =>
    cases ht : s.items 1 <;> simp only [ht] at h <;> try cases h
    rename_i t; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs := eqState_eq h.2 (fnSetItem_hi h1 (by omega)) h2; subst hs
    exact .timerStop s t ht h.1
  | tickerReset d =>
    cases ht : s.items 2 <;> simp only [ht] at h <;> try cases h
    rename_i t; simp only [Bool.and_eq_true, beq_iff_eq, decide_eq_true_eq] at h
    have hs := eqState_eq h.2 (fnSetItem_hi h1 (by omega)) h2; subst hs
    exact .tickerReset s t d ht h.1.1 h.1.2
  | tickerStop =>
    cases ht : s.items 2 <;> simp only [ht] at h <;> try cases h
    rename_i t; simp only [Bool.and_eq_true, beq_iff_eq] at h
    have hs := eqState_eq h.2 (fnSetItem_hi h1 (by omega)) h2; subst hs
    exact .tickerStop s t ht h.1
  | recv id =>
    cases hit : s.items id <;> simp only [hit] at h <;> try cases h
    rename_i it; simp only [Bool.and_eq_true] at h
    have hs := eqState_eq h.2 (fnSetItem_hi h1 (lt_of_some h1 hit)) h2; subst hs
    exact .recv s id it hit h.1
  | advance d =>
    simp only [Bool.and_eq_true, decide_eq_true_eq] at h
    have hs := eqState_eq h.2 (adv_hi d) h2; subst hs; exact .advance s d h.1
  | nextEvent d =>
    simp only [Bool.and_eq_true, decide_eq_true_eq] at h
    have hs := eqState_eq h.2 (adv_hi d) h2; subst hs; exact .nextEvent s d h.1
  | setWall w =>
    have hs := eqState_eq h h1 h2; subst hs; exact .setWall s w
  | addWall dw =>
    have hs := eqState_eq h h1 h2; subst hs; exact .addWall s dw

def checker : ModelChecker :=
  { name := "ClockFormal.FakeClock"
    prefixes := ["fakeclock"]
    requiredConstructors := requiredConstructors
    checkTrace :=
      checkLoop "ClockFormal.FakeClock" decodeState (eqState · ClockFormal.FakeClock.init)
        decodeAction stepCheck Action.ctorName }

end ClockFormal.TraceCheck.FakeClock
