import ProcessFormal.TraceCheck.Leaf.Decode

namespace ProcessFormal.TraceCheck.Leaf

open Formal.ITF
open ProcessFormal.Leaf

def eqState (s1 s2 : State) : Bool :=
  s1.hasStop == s2.hasStop && s1.parentCanceled == s2.parentCanceled &&
    s1.bgCanceled == s2.bgCanceled &&
    s1.fg == s2.fg &&
    s1.main == s2.main &&
    s1.cbErr == s2.cbErr &&
    s1.stopErr == s2.stopErr &&
    s1.runErr == s2.runErr &&
    s1.resultErr == s2.resultErr

theorem eqState_eq {s1 s2 : State} (h : eqState s1 s2 = true) : s1 = s2 := by
  cases s1; cases s2
  simp only [eqState, Bool.and_eq_true, beq_iff_eq] at h
  grind

def stepCheck (a : Action) (s s' : State) : Bool :=
  match a with
  | .fgFinish err =>
    s.fg == .running && (err == .none || err == .run) &&
      eqState
        { s with
          fg := .done, bgCanceled := true, runErr := err }
        s'
  | .mainFinishCBStop err =>
    s.main == .inCB && s.hasStop && (err == .none || err == .cb) &&
      eqState
        { s with
          main := .inStop, cbErr := err }
        s'
  | .mainFinishCBNoStop err =>
    s.main == .inCB && !s.hasStop && (err == .none || err == .cb) &&
      eqState
        { s with
          main := .joining, bgCanceled := true, cbErr := err }
        s'
  | .mainFinishStop err =>
    s.main == .inStop && (err == .none || err == .stop) &&
      eqState
        { s with
          main := .joining, bgCanceled := true, stopErr := err }
        s'
  | .mainJoin =>
    s.main == .joining && s.fg == .done &&
      eqState
        { s with
          main := .done, resultErr := firstErr s.cbErr s.stopErr s.runErr }
        s'
  | .parentCancel =>
    s.main != .done &&
      eqState
        { s with
          parentCanceled := true, bgCanceled := true }
        s'

theorem stepCheck_sound (a : Action) (s s' : State) (h : stepCheck a s s' = true) : Step s s' := by
  cases a <;>
    simp only [stepCheck, Bool.and_eq_true, Bool.or_eq_true, beq_iff_eq, bne_iff_ne,
      Bool.not_eq_true'] at h
  case fgFinish err =>
    have hs := eqState_eq h.2; subst hs; exact .fgFinish s err h.1.1 h.1.2
  case mainFinishCBStop err =>
    have hs := eqState_eq h.2; subst hs; exact .mainFinishCBStop s err h.1.1.1 h.1.1.2 h.1.2
  case mainFinishCBNoStop err =>
    have hs := eqState_eq h.2; subst hs; exact .mainFinishCBNoStop s err h.1.1.1 h.1.1.2 h.1.2
  case mainFinishStop err =>
    have hs := eqState_eq h.2; subst hs; exact .mainFinishStop s err h.1.1 h.1.2
  case mainJoin =>
    have hs := eqState_eq h.2; subst hs; exact .mainJoin s h.1.1 h.1.2
  case parentCancel =>
    have hs := eqState_eq h.2; subst hs; exact .parentCancel s h.1

def checker : ModelChecker :=
  { name := "ProcessFormal.Leaf"
    prefixes := ["leaf"]
    requiredConstructors := requiredConstructors
    checkTrace :=
      checkLoop "ProcessFormal.Leaf" decodeState
        (fun s => eqState s (ProcessFormal.Leaf.init s.hasStop)) decodeAction stepCheck
        Action.ctorName }

end ProcessFormal.TraceCheck.Leaf
