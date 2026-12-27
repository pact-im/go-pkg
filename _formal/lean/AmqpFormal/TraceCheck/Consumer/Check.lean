import AmqpFormal.TraceCheck.Consumer.Decode

namespace AmqpFormal.TraceCheck.Consumer

open Formal.ITF
open AmqpFormal.Consumer

def stepCheck (maxConc : Nat) (a : Action) (s s' : ConsumerState) : Bool :=
  match a with
  | .deliver =>
    s.deliveriesOpen && !s.loopDone &&
      ({ s with
          queued := s.queued + 1, deliveredTotal := s.deliveredTotal + 1 } ==
        s')
  | .workerStart =>
    decide (s.queued > 0) && decide (s.inFlight < maxConc) && !s.runCtxCanceled && !s.loopDone &&
      ({ s with
          queued := s.queued - 1, inFlight := s.inFlight + 1 } ==
        s')
  | .workerFinishAck =>
    decide (s.inFlight > 0) && !s.runCtxCanceled &&
      ({ s with
          inFlight := s.inFlight - 1, acked := s.acked + 1 } ==
        s')
  | .workerFinishCanceled =>
    decide (s.inFlight > 0) && s.runCtxCanceled && ({ s with inFlight := s.inFlight - 1 } == s')
  | .unexpectedClose => s.deliveriesOpen && !s.cbDone && ({ s with deliveriesOpen := false } == s')
  | .beginGracefulStop =>
    !s.cbDone && !s.loopDone && !s.forced &&
      ({ s with
          cbDone := true, canceled := true, deliveriesOpen := false } ==
        s')
  | .beginForcedStop =>
    !s.forced && !s.stopDone &&
      ({ s with
          cbDone := true, forced := true, runCtxCanceled := true } ==
        s')
  | .loopExitNormal =>
    !s.loopDone && !s.deliveriesOpen && s.queued == 0 && s.inFlight == 0 && !s.runCtxCanceled &&
      ({ s with
          loopDone := true, resultErr := if s.canceled then .ok else .consumerClosed } ==
        s')
  | .loopExitForced =>
    !s.loopDone && s.runCtxCanceled && s.inFlight == 0 &&
      ({ s with
          loopDone := true, resultErr := .canceled } ==
        s')
  | .stopFinish =>
    !s.stopDone && s.loopDone &&
      ({ s with
          cbDone := true, stopDone := true } ==
        s')

theorem stepCheck_sound (maxConc : Nat) (a : Action) (s s' : ConsumerState)
    (h : stepCheck maxConc a s s' = true) : Step maxConc s s' := by
  cases a <;>
    simp only [stepCheck, Bool.and_eq_true, beq_iff_eq, decide_eq_true_eq, Bool.not_eq_true'] at h
  case deliver =>
    rw [← h.2]; exact .deliver h.1.1 h.1.2
  case workerStart =>
    rw [← h.2]; exact .workerStart h.1.1.1.1 h.1.1.1.2 h.1.1.2 h.1.2
  case workerFinishAck =>
    rw [← h.2]; exact .workerFinishAck h.1.1 h.1.2
  case workerFinishCanceled =>
    rw [← h.2]; exact .workerFinishCanceled h.1.1 h.1.2
  case unexpectedClose =>
    rw [← h.2]; exact .unexpectedClose h.1.1 h.1.2
  case beginGracefulStop =>
    rw [← h.2]; exact .beginGracefulStop h.1.1.1 h.1.1.2 h.1.2
  case beginForcedStop =>
    rw [← h.2]; exact .beginForcedStop h.1.1 h.1.2
  case loopExitNormal =>
    rw [← h.2]; exact .loopExitNormal h.1.1.1.1.1 h.1.1.1.1.2 h.1.1.1.2 h.1.1.2 h.1.2
  case loopExitForced =>
    rw [← h.2]; exact .loopExitForced h.1.1.1 h.1.1.2 h.1.2
  case stopFinish =>
    rw [← h.2]; exact .stopFinish h.1.1 h.1.2

def checker : ModelChecker :=
  { name := "AmqpFormal.Consumer"
    prefixes := ["consumer"]
    requiredConstructors := requiredConstructors
    checkTrace :=
      checkLoop "AmqpFormal.Consumer" decodeState (· == ConsumerState.init) decodeAction
        (stepCheck 2) Action.ctorName }

end AmqpFormal.TraceCheck.Consumer
