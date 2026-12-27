import ProcessFormal.TraceCheck.Rundown.Decode

namespace ProcessFormal.TraceCheck.Rundown

open Formal.ITF
open ProcessFormal.Rundown

def stepCheck (a : Action) (s s' : State) : Bool :=
  match a with
  | .acquire =>
    !s.closed && decide (s.refs + 1 < maxRefs) &&
      ({ s with
          word := s.word + 1, refs := s.refs + 1 } ==
        s')
  | .release =>
    decide (0 < s.refs) &&
      ({ s with
          word := decWord s.word
          refs := s.refs - 1
          closedCount := s.closedCount + if decWord s.word == drainBit then 1 else 0 } ==
        s')
  | .close =>
    ({ s with
        word := s.word ||| drainBit
        closed := true
        closedCount := s.closedCount + if s.word == 0 then 1 else 0 } ==
      s')

theorem stepCheck_sound (a : Action) (s s' : State) (h : stepCheck a s s' = true) : Step s s' := by
  cases a with
  | acquire =>
    simp only [stepCheck, Bool.and_eq_true, decide_eq_true_eq, Bool.not_eq_true'] at h
    rw [← beq_iff_eq.mp h.2]
    exact .acquire s h.1.1 h.1.2
  | release =>
    simp only [stepCheck, Bool.and_eq_true, decide_eq_true_eq] at h
    rw [← beq_iff_eq.mp h.2]
    exact .release s h.1
  | close =>
    simp only [stepCheck] at h
    rw [← beq_iff_eq.mp h]
    exact .close s

def checker : ModelChecker :=
  { name := "ProcessFormal.Rundown"
    prefixes := ["rundown"]
    requiredConstructors := requiredConstructors
    checkTrace :=
      checkLoop "ProcessFormal.Rundown" decodeState (· == ProcessFormal.Rundown.init) decodeAction
        stepCheck Action.ctorName }

end ProcessFormal.TraceCheck.Rundown
