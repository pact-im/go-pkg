import ProcessFormal.TraceCheck.Process.Decode

namespace ProcessFormal.TraceCheck.Process

open Formal.ITF
open Formal.TraceCommon
open ProcessFormal.Process

def eqState (bC : Nat) (s1 s2 : State) : Bool :=
  s1.pState == s2.pState && s1.bgCanceled == s2.bgCanceled && s1.stopClosed == s2.stopClosed &&
    s1.doneClosed == s2.doneClosed &&
    s1.errFinal == s2.errFinal &&
    s1.initClosed == s2.initClosed &&
    s1.runner == s2.runner &&
    s1.enteredCB == s2.enteredCB &&
    s1.spawned == s2.spawned &&
    boundedFnEq bC s1.callers s2.callers

theorem eqState_eq {bC : Nat} {s1 s2 : State} (h : eqState bC s1 s2 = true)
    (hc1 : ∀ k, bC ≤ k → s1.callers k = .idle) (hc2 : ∀ k, bC ≤ k → s2.callers k = .idle) :
    s1 = s2 := by
  cases s1; cases s2
  simp only [eqState, Bool.and_eq_true, beq_iff_eq] at h
  rcases h with ⟨⟨⟨⟨⟨⟨⟨⟨⟨h1, h2⟩, h3⟩, h4⟩, h5⟩, h6⟩, h7⟩, h8⟩, h9⟩, h10⟩
  congr
  exact boundedFnEq_eq hc1 hc2 h10

def stepCheck (bC : Nat) (a : Action) (s s' : State) : Bool :=
  match a with
  | .startBegin tid =>
    s.callers tid == .idle && s.pState == .initial &&
      eqState bC
        { s with
          pState := .starting, runner := .beforeCB, spawned := s.spawned + 1
          callers := fnSet s.callers tid .startWait }
        s'
  | .startCanceledInitial tid =>
    s.callers tid == .idle && s.pState == .initial &&
      eqState bC
        { s with
          pState := .stopped, doneClosed := true, errFinal := .run
          callers := fnSet s.callers tid .startDoneErr }
        s'
  | .startReject tid =>
    s.callers tid == .idle && s.pState != .initial &&
      eqState bC { s with callers := fnSet s.callers tid .startDoneErr } s'
  | .runnerEnterCBOk =>
    s.runner == .beforeCB && s.pState == .starting &&
      eqState bC
        { s with
          pState := .running, initClosed := true, enteredCB := true, runner := .inCB }
        s'
  | .runnerEnterCBAborted =>
    s.runner == .beforeCB && s.pState == .stopping &&
      eqState bC
        { s with
          enteredCB := true, runner := .unwinding }
        s'
  | .runnerExitEarly err =>
    s.runner == .beforeCB && err != .none &&
      eqState bC
        { s with
          pState := .stopped, bgCanceled := true, doneClosed := true
          errFinal := err, runner := .done }
        s'
  | .runnerLeaveCB =>
    s.runner == .inCB &&
      eqState bC
        { s with
          pState := if s.pState = .running then .stopping else s.pState
          runner := .unwinding }
        s'
  | .runnerFinish err =>
    s.runner == .unwinding && err != .earlyExit &&
      eqState bC
        { s with
          pState := .stopped, bgCanceled := true, doneClosed := true
          errFinal := err, runner := .done }
        s'
  | .startFinishOk tid =>
    s.callers tid == .startWait && s.initClosed &&
      eqState bC { s with callers := fnSet s.callers tid .startDoneOk } s'
  | .startFinishDone tid =>
    s.callers tid == .startWait && s.doneClosed && !s.initClosed &&
      eqState bC { s with callers := fnSet s.callers tid .startDoneErr } s'
  | .startCtxCancel tid =>
    s.callers tid == .startWait && !s.doneClosed &&
      eqState bC
        { s with
          pState := if s.pState = .starting || s.pState = .running then .stopping else s.pState
          stopClosed := if s.pState = .running then true else s.stopClosed
          bgCanceled := true
          callers := fnSet s.callers tid .stopWait }
        s'
  | .stopInitial tid =>
    s.callers tid == .idle && s.pState == .initial &&
      eqState bC
        { s with
          pState := .stopped, doneClosed := true
          callers := fnSet s.callers tid .stopDone }
        s'
  | .stopStarting tid =>
    s.callers tid == .idle && s.pState == .starting &&
      eqState bC
        { s with
          pState := .stopping, bgCanceled := true
          callers := fnSet s.callers tid .stopWait }
        s'
  | .stopRunning tid =>
    s.callers tid == .idle && s.pState == .running &&
      eqState bC
        { s with
          pState := .stopping, stopClosed := true
          callers := fnSet s.callers tid .stopWait }
        s'
  | .stopJoin tid =>
    s.callers tid == .idle && s.pState == .stopping &&
      eqState bC { s with callers := fnSet s.callers tid .stopWait } s'
  | .stopAlreadyStopped tid =>
    s.callers tid == .idle && s.pState == .stopped &&
      eqState bC { s with callers := fnSet s.callers tid .stopDone } s'
  | .stopEscalate tid =>
    s.callers tid == .stopWait && !s.doneClosed && eqState bC { s with bgCanceled := true } s'
  | .stopFinish tid =>
    s.callers tid == .stopWait && s.doneClosed &&
      eqState bC { s with callers := fnSet s.callers tid .stopDone } s'
  | .parentCancel =>
    (s.pState == .starting || s.pState == .running || s.pState == .stopping) &&
      eqState bC { s with bgCanceled := true } s'

theorem stepCheck_sound {bC : Nat} (a : Action) (s s' : State)
    (hc1 : ∀ k, bC ≤ k → s.callers k = .idle) (hc2 : ∀ k, bC ≤ k → s'.callers k = .idle)
    (htid : a.tidBound ≤ bC) (h : stepCheck bC a s s' = true) : Step s s' := by
  cases a <;> simp only [Action.tidBound] at htid <;>
    simp only [stepCheck, Bool.and_eq_true, Bool.or_eq_true, beq_iff_eq, bne_iff_ne,
      Bool.not_eq_true'] at h
  case startBegin tid =>
    have hs := eqState_eq h.2 (fnSet_hi hc1 (by omega)) hc2; subst hs
    exact .startBegin s tid h.1.1 h.1.2
  case startCanceledInitial
    tid =>
    have hs := eqState_eq h.2 (fnSet_hi hc1 (by omega)) hc2; subst hs
    exact .startCanceledInitial s tid h.1.1 h.1.2
  case startReject tid =>
    have hs := eqState_eq h.2 (fnSet_hi hc1 (by omega)) hc2; subst hs
    exact .startReject s tid h.1.1 h.1.2
  case runnerEnterCBOk =>
    have hs := eqState_eq h.2 hc1 hc2; subst hs; exact .runnerEnterCBOk s h.1.1 h.1.2
  case runnerEnterCBAborted =>
    have hs := eqState_eq h.2 hc1 hc2; subst hs; exact .runnerEnterCBAborted s h.1.1 h.1.2
  case runnerExitEarly err =>
    have hs := eqState_eq h.2 hc1 hc2; subst hs; exact .runnerExitEarly s err h.1.1 h.1.2
  case runnerLeaveCB =>
    have hs := eqState_eq h.2 hc1 hc2; subst hs; exact .runnerLeaveCB s h.1
  case runnerFinish err =>
    have hs := eqState_eq h.2 hc1 hc2; subst hs; exact .runnerFinish s err h.1.1 h.1.2
  case startFinishOk tid =>
    have hs := eqState_eq h.2 (fnSet_hi hc1 (by omega)) hc2; subst hs
    exact .startFinishOk s tid h.1.1 h.1.2
  case startFinishDone
    tid =>
    have hs := eqState_eq h.2 (fnSet_hi hc1 (by omega)) hc2; subst hs
    exact .startFinishDone s tid h.1.1.1 h.1.1.2 h.1.2
  case startCtxCancel
    tid =>
    have hs := eqState_eq h.2 (fnSet_hi hc1 (by omega)) hc2; subst hs
    simpa only [Bool.or_eq_true] using Step.startCtxCancel s tid h.1.1 h.1.2
  case stopInitial tid =>
    have hs := eqState_eq h.2 (fnSet_hi hc1 (by omega)) hc2; subst hs
    exact .stopInitial s tid h.1.1 h.1.2
  case stopStarting tid =>
    have hs := eqState_eq h.2 (fnSet_hi hc1 (by omega)) hc2; subst hs
    exact .stopStarting s tid h.1.1 h.1.2
  case stopRunning tid =>
    have hs := eqState_eq h.2 (fnSet_hi hc1 (by omega)) hc2; subst hs
    exact .stopRunning s tid h.1.1 h.1.2
  case stopJoin tid =>
    have hs := eqState_eq h.2 (fnSet_hi hc1 (by omega)) hc2; subst hs
    exact .stopJoin s tid h.1.1 h.1.2
  case stopAlreadyStopped
    tid =>
    have hs := eqState_eq h.2 (fnSet_hi hc1 (by omega)) hc2; subst hs
    exact .stopAlreadyStopped s tid h.1.1 h.1.2
  case stopEscalate tid =>
    have hs := eqState_eq h.2 hc1 hc2; subst hs; exact .stopEscalate s tid h.1.1 h.1.2
  case stopFinish tid =>
    have hs := eqState_eq h.2 (fnSet_hi hc1 (by omega)) hc2; subst hs
    exact .stopFinish s tid h.1.1 h.1.2
  case parentCancel =>
    have hs := eqState_eq h.2 hc1 hc2; subst hs
    rcases h.1 with (h1 | h2) | h3
    · exact .parentCancel s (Or.inl h1)
    · exact .parentCancel s (Or.inr (Or.inl h2))
    · exact .parentCancel s (Or.inr (Or.inr h3))

def checker : ModelChecker :=
  { name := "ProcessFormal.Process"
    prefixes := ["process"]
    requiredConstructors := requiredConstructors
    checkTrace :=
      checkLoop "ProcessFormal.Process" decodeState
        (fun (s, bC) => eqState bC s ProcessFormal.Process.init) decodeAction
        (fun act (s1, b1) (s2, b2) => stepCheck (max b1 b2) act s1 s2) Action.ctorName }

end ProcessFormal.TraceCheck.Process
