import ProcessFormal.Common

/-!
# ProcessFormal.Process

Unbounded machine-checked proofs for one-shot five-state `process.Process`
(`initial → starting → running → stopping → stopped`) over arbitrary callers:
state monotonicity (`monotonic_state`), terminal-state/Done equivalence
(`stopped_iff_done`), single-spawn (`at_most_one_spawn`), leak-freedom
(`no_goroutine_when_stopped`), Start/Stop postconditions
(`start_ok_implies_init`, `stop_postcondition`), and premature-exit error
reporting (`early_exit_has_error`).
-/

namespace ProcessFormal.Process

inductive ProcState where
  | initial
  | starting
  | running
  | stopping
  | stopped
  deriving DecidableEq

@[grind] def ProcState.rank : ProcState → Nat
  | .initial  => 0
  | .starting => 1
  | .running  => 2
  | .stopping => 3
  | .stopped  => 4

inductive ErrKind where
  | none
  | run
  | earlyExit
  deriving DecidableEq

inductive RunnerStage where
  | idle
  | beforeCB
  | inCB
  | unwinding
  | done
  deriving DecidableEq

inductive CallerStage where
  | idle
  | startWait
  | startDoneOk
  | startDoneErr
  | stopWait
  | stopDone
  deriving DecidableEq

structure State where
  pState     : ProcState
  bgCanceled : Bool
  stopClosed : Bool
  doneClosed : Bool
  errFinal   : ErrKind
  initClosed : Bool
  runner     : RunnerStage
  enteredCB  : Bool
  spawned    : Nat
  callers    : Nat → CallerStage

def init : State :=
  { pState     := .initial
    bgCanceled := false
    stopClosed := false
    doneClosed := false
    errFinal   := .none
    initClosed := false
    runner     := .idle
    enteredCB  := false
    spawned    := 0
    callers    := fun _ => .idle }

inductive Step : State → State → Prop where
  | startBegin (s : State) (tid : Nat)
      (hc : s.callers tid = .idle) (hp : s.pState = .initial) :
      Step s { s with
        pState  := .starting
        runner  := .beforeCB
        spawned := s.spawned + 1
        callers := fnSet s.callers tid .startWait }

  | startCanceledInitial (s : State) (tid : Nat)
      (hc : s.callers tid = .idle) (hp : s.pState = .initial) :
      Step s { s with
        pState     := .stopped
        doneClosed := true
        errFinal   := .run
        callers    := fnSet s.callers tid .startDoneErr }

  | startReject (s : State) (tid : Nat)
      (hc : s.callers tid = .idle) (hp : s.pState ≠ .initial) :
      Step s { s with callers := fnSet s.callers tid .startDoneErr }

  | runnerEnterCBOk (s : State)
      (hr : s.runner = .beforeCB) (hp : s.pState = .starting) :
      Step s { s with
        pState     := .running
        initClosed := true
        enteredCB  := true
        runner     := .inCB }

  | runnerEnterCBAborted (s : State)
      (hr : s.runner = .beforeCB) (hp : s.pState = .stopping) :
      Step s { s with
        enteredCB := true
        runner    := .unwinding }

  | runnerExitEarly (s : State) (err : ErrKind)
      (hr : s.runner = .beforeCB) (herr : err ≠ .none) :
      Step s { s with
        pState     := .stopped
        bgCanceled := true
        doneClosed := true
        errFinal   := err
        runner     := .done }

  | runnerLeaveCB (s : State)
      (hr : s.runner = .inCB) :
      Step s { s with
        pState := if s.pState = .running then .stopping else s.pState
        runner := .unwinding }

  | runnerFinish (s : State) (err : ErrKind)
      (hr : s.runner = .unwinding) (herr : err ≠ .earlyExit) :
      Step s { s with
        pState     := .stopped
        bgCanceled := true
        doneClosed := true
        errFinal   := err
        runner     := .done }

  | startFinishOk (s : State) (tid : Nat)
      (hc : s.callers tid = .startWait) (hi : s.initClosed = true) :
      Step s { s with callers := fnSet s.callers tid .startDoneOk }

  | startFinishDone (s : State) (tid : Nat)
      (hc : s.callers tid = .startWait) (hd : s.doneClosed = true) (hi : s.initClosed = false) :
      Step s { s with callers := fnSet s.callers tid .startDoneErr }

  | startCtxCancel (s : State) (tid : Nat)
      (hc : s.callers tid = .startWait) (hd : s.doneClosed = false) :
      Step s { s with
        pState     := if s.pState = .starting || s.pState = .running then .stopping else s.pState
        stopClosed := if s.pState = .running then true else s.stopClosed
        bgCanceled := true
        callers    := fnSet s.callers tid .stopWait }

  | stopInitial (s : State) (tid : Nat)
      (hc : s.callers tid = .idle) (hp : s.pState = .initial) :
      Step s { s with
        pState     := .stopped
        doneClosed := true
        callers    := fnSet s.callers tid .stopDone }

  | stopStarting (s : State) (tid : Nat)
      (hc : s.callers tid = .idle) (hp : s.pState = .starting) :
      Step s { s with
        pState     := .stopping
        bgCanceled := true
        callers    := fnSet s.callers tid .stopWait }

  | stopRunning (s : State) (tid : Nat)
      (hc : s.callers tid = .idle) (hp : s.pState = .running) :
      Step s { s with
        pState     := .stopping
        stopClosed := true
        callers    := fnSet s.callers tid .stopWait }

  | stopJoin (s : State) (tid : Nat)
      (hc : s.callers tid = .idle) (hp : s.pState = .stopping) :
      Step s { s with callers := fnSet s.callers tid .stopWait }

  | stopAlreadyStopped (s : State) (tid : Nat)
      (hc : s.callers tid = .idle) (hp : s.pState = .stopped) :
      Step s { s with callers := fnSet s.callers tid .stopDone }

  | stopEscalate (s : State) (tid : Nat)
      (hc : s.callers tid = .stopWait) (hd : s.doneClosed = false) :
      Step s { s with bgCanceled := true }

  | stopFinish (s : State) (tid : Nat)
      (hc : s.callers tid = .stopWait) (hd : s.doneClosed = true) :
      Step s { s with callers := fnSet s.callers tid .stopDone }

  | parentCancel (s : State)
      (hp : s.pState = .starting ∨ s.pState = .running ∨ s.pState = .stopping) :
      Step s { s with bgCanceled := true }

inductive Reachable : State → Prop where
  | init : Reachable init
  | step {s s' : State} : Reachable s → Step s s' → Reachable s'

structure Inv (s : State) : Prop where
  stoppedIffDone : s.pState = .stopped ↔ s.doneClosed = true
  spawnedByState :
    (s.pState = .initial → s.spawned = 0 ∧ s.runner = .idle ∧ s.initClosed = false) ∧
    (s.spawned ≤ 1)
  runnerConsistent :
    (s.runner = .idle → s.pState = .initial ∨ s.pState = .stopped) ∧
    (s.runner = .beforeCB → s.pState = .starting ∨ s.pState = .stopping) ∧
    (s.runner = .inCB → (s.pState = .running ∨ s.pState = .stopping) ∧ s.initClosed = true ∧ s.enteredCB = true) ∧
    (s.runner = .unwinding → s.pState = .stopping ∧ s.enteredCB = true) ∧
    (s.runner = .done → s.pState = .stopped)
  runningConsistent :
    s.pState = .running → s.runner = .inCB ∧ s.initClosed = true
  startOkImpliesInit :
    ∀ tid, s.callers tid = .startDoneOk → s.initClosed = true
  stopPostcondition :
    ∀ tid, s.callers tid = .stopDone → s.pState = .stopped ∧ s.doneClosed = true
  earlyExitHasError :
    s.runner = .done → s.enteredCB = false → s.errFinal ≠ .none

theorem inv_init : Inv init := by
  constructor <;> simp [init]

theorem inv_step {s s' : State} (h : Inv s) (hstep : Step s s') : Inv s' := by
  have := h.stoppedIffDone; have := h.spawnedByState; have := h.runnerConsistent
  have := h.runningConsistent; have := h.startOkImpliesInit
  have := h.stopPostcondition; have := h.earlyExitHasError
  cases hstep <;> constructor <;> grind

theorem inv_reachable {s : State} (hr : Reachable s) : Inv s := by
  induction hr with
  | init => exact inv_init
  | step _ hstep ih => exact inv_step ih hstep

/-- Every concrete transition moves `pState` monotonically forward. -/
theorem monotonic_state {s s' : State} (hr : Reachable s) (hstep : Step s s') :
    s.pState.rank ≤ s'.pState.rank := by
  have h := inv_reachable hr
  have := h.stoppedIffDone; have := h.runnerConsistent
  cases hstep <;> grind

theorem stopped_iff_done {s : State} (hr : Reachable s) :
    s.pState = .stopped ↔ s.doneClosed = true :=
  (inv_reachable hr).stoppedIffDone

theorem at_most_one_spawn {s : State} (hr : Reachable s) :
    s.spawned ≤ 1 :=
  (inv_reachable hr).spawnedByState.2

theorem no_goroutine_when_stopped {s : State} (hr : Reachable s) (hp : s.pState = .stopped) :
    s.runner = .idle ∨ s.runner = .done := by
  have := (inv_reachable hr).runnerConsistent
  cases hrn : s.runner <;> grind

theorem start_ok_implies_init {s : State} {tid : Nat} (hr : Reachable s)
    (hc : s.callers tid = .startDoneOk) : s.initClosed = true :=
  (inv_reachable hr).startOkImpliesInit tid hc

theorem stop_postcondition {s : State} {tid : Nat} (hr : Reachable s)
    (hc : s.callers tid = .stopDone) : s.pState = .stopped ∧ s.doneClosed = true :=
  (inv_reachable hr).stopPostcondition tid hc

theorem early_exit_has_error {s : State} (hr : Reachable s)
    (hd : s.runner = .done) (hne : s.enteredCB = false) : s.errFinal ≠ .none :=
  (inv_reachable hr).earlyExitHasError hd hne

end ProcessFormal.Process
