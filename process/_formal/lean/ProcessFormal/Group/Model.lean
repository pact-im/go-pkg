import ProcessFormal.Common

/-!
# ProcessFormal.Group.Model

State space and transition relation for `process.Parallel` and LIFO
`process.Sequential` over an arbitrary number of dependencies `N : Nat`.
-/

namespace ProcessFormal.Group

inductive ErrKind where
  | none | fail
  deriving DecidableEq

inductive DepStage where
  | idle | starting | running | waitCB | unwinding | done
  deriving DecidableEq

inductive CoordStage where
  | init | starting | inCB | stopping | done
  deriving DecidableEq

structure MemberRec where
  stage       : DepStage
  entered     : Bool
  readyClosed : Bool
  stopClosed  : Bool
  bgCanceled  : Bool
  err         : ErrKind
  deriving DecidableEq

@[grind] def initMember : MemberRec :=
  { stage := .idle, entered := false, readyClosed := false,
    stopClosed := false, bgCanceled := false, err := .none }

@[grind] def firstErr (a b c : ErrKind) : ErrKind :=
  if a ≠ .none then a else if b ≠ .none then b else c

structure State where
  parallel         : Bool
  coord            : CoordStage
  nextStart        : Nat
  stopRemaining    : Nat
  startDone        : Bool
  startAborted     : Bool
  startCtxCanceled : Bool
  parentCanceled   : Bool
  fgCanceled       : Bool
  cbInvoked        : Bool
  cbDone           : Bool
  cbErr            : ErrKind
  stopErr          : ErrKind
  startErr         : ErrKind
  resultErr        : ErrKind
  members          : Nat → MemberRec
  stopOrder        : List Nat

def init (parallel : Bool) : State :=
  { parallel         := parallel
    coord            := .init
    nextStart        := 0
    stopRemaining    := 0
    startDone        := false
    startAborted     := false
    startCtxCanceled := false
    parentCanceled   := false
    fgCanceled       := false
    cbInvoked        := false
    cbDone           := false
    cbErr            := .none
    stopErr          := .none
    startErr         := .none
    resultErr        := .none
    members          := fun _ => initMember
    stopOrder        := [] }

inductive Step (N : Nat) : State → State → Prop where
  | coordSpawnAll (s : State)
      (hc : s.coord = .init) (hp : s.parallel = true)
      (hnc : s.startCtxCanceled = false) :
      Step N s { s with
        coord     := .starting
        nextStart := N
        members   := fun i => if i < N then { initMember with stage := .starting } else s.members i }

  | coordSpawnNext (s : State)
      (hp : s.parallel = false)
      (hc : s.coord = .init ∨ s.coord = .starting)
      (hna : s.startAborted = false) (hnc : s.startCtxCanceled = false)
      (hlt : s.nextStart < N)
      (hprev : s.nextStart = 0 ∨ (s.members (s.nextStart - 1)).readyClosed = true) :
      Step N s { s with
        coord     := .starting
        nextStart := s.nextStart + 1
        members   := fnSet s.members s.nextStart { s.members s.nextStart with stage := .starting } }

  | depEnterCBOk (s : State) (i : Nat)
      (hi : i < N) (hst : (s.members i).stage = .starting) (hna : s.startAborted = false) :
      Step N s { s with
        members := fnSet s.members i { s.members i with stage := .running, entered := true, readyClosed := true } }

  | depEnterCBAborted (s : State) (i : Nat)
      (hi : i < N) (hst : (s.members i).stage = .starting) (ha : s.startAborted = true) :
      Step N s { s with
        members := fnSet s.members i { s.members i with stage := .unwinding } }

  | depExitEarly (s : State) (i : Nat)
      (hi : i < N) (hst : (s.members i).stage = .starting) :
      Step N s { s with
        startAborted     := if s.startDone = false then true else s.startAborted
        startCtxCanceled := if s.startDone = false then true else s.startCtxCanceled
        members          := fnSet s.members i { s.members i with
                              stage := .done, readyClosed := true, bgCanceled := true, err := .fail } }

  | depCrashRunning (s : State) (i : Nat)
      (hi : i < N) (hst : (s.members i).stage = .running) :
      Step N s { s with
        startAborted     := if s.startDone = false then true else s.startAborted
        startCtxCanceled := if s.startDone = false then true else s.startCtxCanceled
        fgCanceled       := true
        members          := fnSet s.members i { s.members i with stage := .waitCB } }

  | depObserveStop (s : State) (i : Nat)
      (hi : i < N) (hst : (s.members i).stage = .running) (hstop : (s.members i).stopClosed = true) :
      Step N s { s with
        members := fnSet s.members i { s.members i with stage := .unwinding } }

  | depResumeUnwind (s : State) (i : Nat)
      (hi : i < N) (hst : (s.members i).stage = .waitCB) (hstop : (s.members i).stopClosed = true) :
      Step N s { s with
        members := fnSet s.members i { s.members i with stage := .unwinding } }

  | depFinish (s : State) (i : Nat) (err : ErrKind)
      (hi : i < N) (hst : (s.members i).stage = .unwinding) :
      Step N s { s with
        members := fnSet s.members i { s.members i with
                     stage := .done, readyClosed := true, bgCanceled := true, err := err } }

  | parentCancel (s : State)
      (hc : s.coord ≠ .done) :
      Step N s { s with parentCanceled := true, startCtxCanceled := true, fgCanceled := true }

  | coordStartOk (s : State)
      (hc : s.coord = .starting) (hn : s.nextStart = N)
      (hall : ∀ i, i < N → (s.members i).readyClosed = true ∧ (s.members i).entered = true)
      (hna : s.startAborted = false) (hnc : s.startCtxCanceled = false) :
      Step N s { s with coord := .inCB, startDone := true, cbInvoked := true }

  | coordStartAbort (s : State)
      (hc : s.coord = .starting ∨ (s.coord = .init ∧ s.parentCanceled = true))
      (ha : s.startAborted = true ∨ s.startCtxCanceled = true) :
      Step N s { s with
        coord         := .stopping
        startDone     := true
        startAborted  := true
        cbDone        := true
        startErr      := .fail
        stopRemaining := s.nextStart
        members       := fun i =>
          if i < s.nextStart ∧ (s.members i).entered = false then
            { s.members i with bgCanceled := true }
          else if s.parallel = true ∧ i < s.nextStart ∧ (s.members i).entered = true then
            { s.members i with stopClosed := true }
          else
            s.members i }

  | coordFinishCB (s : State) (err : ErrKind)
      (hc : s.coord = .inCB) :
      Step N s { s with
        coord         := .stopping
        cbDone        := true
        cbErr         := err
        stopRemaining := s.nextStart
        members       := if s.parallel = true
          then fun i => if i < N then { s.members i with stopClosed := true } else s.members i
          else s.members }

  | coordSeqIssueStop (s : State)
      (hc : s.coord = .stopping) (hp : s.parallel = false)
      (hrem : 0 < s.stopRemaining)
      (hent : (s.members (s.stopRemaining - 1)).entered = true) :
      Step N s { s with
        members := fnSet s.members (s.stopRemaining - 1)
          { s.members (s.stopRemaining - 1) with stopClosed := true } }

  | coordSeqAdvanceStop (s : State)
      (hc : s.coord = .stopping) (hp : s.parallel = false)
      (hrem : 0 < s.stopRemaining)
      (hdone : (s.members (s.stopRemaining - 1)).stage = .done) :
      Step N s { s with
        stopRemaining := s.stopRemaining - 1
        stopErr       := if (s.members (s.stopRemaining - 1)).err ≠ .none
                         then .fail else s.stopErr
        stopOrder     := s.stopOrder ++ [s.stopRemaining - 1] }

  | coordForceStop (s : State) (i : Nat)
      (hc : s.coord = .stopping) (hp : s.parentCanceled = true) (hi : i < s.nextStart) :
      Step N s { s with
        members := fnSet s.members i { s.members i with bgCanceled := true } }

  | coordFinish (s : State) (finalStopErr : ErrKind)
      (hc : s.coord = .stopping)
      (hseq : s.parallel = true ∨ s.stopRemaining = 0)
      (hall : ∀ i, i < s.nextStart → (s.members i).stage = .done) :
      Step N s { s with
        coord     := .done
        stopErr   := finalStopErr
        resultErr := firstErr s.cbErr finalStopErr s.startErr }

inductive Reachable (N : Nat) (parallel : Bool) : State → Prop where
  | init : Reachable N parallel (init parallel)
  | step {s s' : State} : Reachable N parallel s → Step N s s' → Reachable N parallel s'

end ProcessFormal.Group
