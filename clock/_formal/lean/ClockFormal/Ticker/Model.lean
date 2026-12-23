import ClockFormal.Common

/-!
# ClockFormal.Ticker.Model

Abstract specification and fine-grained concurrent transition model of
zero-goroutine `clock.eventTicker` over an adversarial single-method `Scheduler`.
-/

namespace ClockFormal.Ticker

inductive AbsState where
  | stopped
  | running
  deriving DecidableEq

inductive TickStage where
  | none
  | pending
  | needSchedule (nextStep : Nat)
  | needCommit (nextStep nextEid : Nat)
  | cancelNew (nextEid : Nat)
  | done
  deriving DecidableEq

structure EventRec where
  gen : Nat
  step : Nat
  state : EventState
  tickStage : TickStage
  deriving DecidableEq

structure State where
  gen : Nat
  stepNum : Nat
  installedE : Option Nat
  ch : Option (Nat × Nat × Int)
  lastRecvStep : Nat
  nextEid : Nat
  events : Nat → Option EventRec
  threads : Nat → ThreadOp

inductive Label where
  | reset
  | stop
  | recv (gen step : Nat) (ts : Int)
  | internal
  deriving DecidableEq

@[grind] def absOfImpl (s : State) : AbsState :=
  if s.stepNum > 0 then .running else .stopped

inductive AbsStep : AbsState → Label → AbsState → Prop where
  | reset (a : AbsState) : AbsStep a .reset .running
  | stop (a : AbsState) : AbsStep a .stop .stopped
  | recv (g k : Nat) (ts : Int) : AbsStep .running (.recv g k ts) .running
  | internal (a : AbsState) : AbsStep a .internal a

def init : State :=
  { gen := 0
    stepNum := 0
    installedE := none
    ch := none
    lastRecvStep := 0
    nextEid := 1
    events := fun _ => none
    threads := fun _ => .idle }

inductive Step : State → Label → State → Prop where
  | resetStart (s : State) (tid : Nat) (hidle : s.threads tid = .idle) :
      Step s .reset
        { s with
          gen := s.gen + 1
          stepNum := 1
          installedE := none
          ch := none
          lastRecvStep := 0
          threads := fnSet s.threads tid (match s.installedE with
            | some oldE => .resetCancelOld (s.gen + 1) oldE
            | none => .resetSchedule (s.gen + 1)) }

  | resetCancelOld (s : State) (tid g oldE : Nat) (ev : EventRec)
      (hop : s.threads tid = .resetCancelOld g oldE)
      (hev : s.events oldE = some ev) :
      Step s .internal
        { s with
          events := fnSet s.events oldE (some { ev with state := ev.state.stop })
          threads := fnSet s.threads tid (.resetSchedule g) }

  | resetSchedule (s : State) (tid g : Nat) (hop : s.threads tid = .resetSchedule g) :
      Step s .internal
        { s with
          nextEid := s.nextEid + 1
          events := fnSet s.events s.nextEid
            (some { gen := g, step := 1, state := .active, tickStage := .none })
          threads := fnSet s.threads tid (.resetInstall g s.nextEid) }

  | resetInstallOk (s : State) (tid g eid : Nat)
      (hop : s.threads tid = .resetInstall g eid)
      (hgen : s.gen = g) (hstep : s.stepNum = 1) :
      Step s .internal
        { s with installedE := some eid, threads := fnSet s.threads tid .idle }

  | resetInstallCancel (s : State) (tid g eid : Nat)
      (hop : s.threads tid = .resetInstall g eid)
      (hnot : ¬ (s.gen = g ∧ s.stepNum = 1)) :
      Step s .internal
        { s with threads := fnSet s.threads tid (.resetCancelNew eid) }

  | resetCancelNew (s : State) (tid eid : Nat) (ev : EventRec)
      (hop : s.threads tid = .resetCancelNew eid)
      (hev : s.events eid = some ev) :
      Step s .internal
        { s with
          events := fnSet s.events eid (some { ev with state := ev.state.stop })
          threads := fnSet s.threads tid .idle }

  | stopStart (s : State) (tid : Nat) (hidle : s.threads tid = .idle) :
      Step s .stop
        { s with
          gen := s.gen + 1
          stepNum := 0
          installedE := none
          ch := none
          lastRecvStep := 0
          threads := fnSet s.threads tid (match s.installedE with
            | some oldE => .stopCancelOld oldE
            | none => .idle) }

  | stopCancelOld (s : State) (tid oldE : Nat) (ev : EventRec)
      (hop : s.threads tid = .stopCancelOld oldE)
      (hev : s.events oldE = some ev) :
      Step s .internal
        { s with
          events := fnSet s.events oldE (some { ev with state := ev.state.stop })
          threads := fnSet s.threads tid .idle }

  | schedExpire (s : State) (eid : Nat) (ev : EventRec)
      (hev : s.events eid = some ev) (hact : ev.state = .active) :
      Step s .internal
        { s with events := fnSet s.events eid (some { ev with state := .fired, tickStage := .pending }) }

  | tickBeginOk (s : State) (eid : Nat) (ev : EventRec)
      (hev : s.events eid = some ev) (hst : ev.tickStage = .pending)
      (hgen : s.gen = ev.gen) (hstep : s.stepNum = ev.step) :
      Step s .internal
        { s with
          stepNum := ev.step + 1
          installedE := none
          events := fnSet s.events eid (some { ev with tickStage := .needSchedule (ev.step + 1) }) }

  | tickBeginStale (s : State) (eid : Nat) (ev : EventRec)
      (hev : s.events eid = some ev) (hst : ev.tickStage = .pending)
      (hstale : ¬ (s.gen = ev.gen ∧ s.stepNum = ev.step)) :
      Step s .internal
        { s with events := fnSet s.events eid (some { ev with tickStage := .done }) }

  | tickSchedule (s : State) (eid nextStep : Nat) (ev : EventRec)
      (hev : s.events eid = some ev) (hst : ev.tickStage = .needSchedule nextStep) :
      Step s .internal
        { s with
          nextEid := s.nextEid + 1
          events := fnSet
            (fnSet s.events eid (some { ev with tickStage := .needCommit nextStep s.nextEid }))
            s.nextEid (some { gen := ev.gen, step := nextStep, state := .active, tickStage := .none }) }

  | tickCommitOk (s : State) (eid nextStep nextEid : Nat) (ev : EventRec) (ts : Int)
      (hev : s.events eid = some ev) (hst : ev.tickStage = .needCommit nextStep nextEid)
      (hgen : s.gen = ev.gen) (hstep : s.stepNum = nextStep) :
      Step s .internal
        { s with
          installedE := some nextEid
          ch := s.ch.or (some (ev.gen, ev.step, ts))
          events := fnSet s.events eid (some { ev with tickStage := .done }) }

  | tickCommitCancel (s : State) (eid nextStep nextEid : Nat) (ev : EventRec)
      (hev : s.events eid = some ev) (hst : ev.tickStage = .needCommit nextStep nextEid)
      (hnot : ¬ (s.gen = ev.gen ∧ s.stepNum = nextStep)) :
      Step s .internal
        { s with events := fnSet s.events eid (some { ev with tickStage := .cancelNew nextEid }) }

  | tickCancelNew (s : State) (eid nextEid : Nat) (ev evNext : EventRec)
      (hev : s.events eid = some ev) (hst : ev.tickStage = .cancelNew nextEid)
      (hevNext : s.events nextEid = some evNext) :
      Step s .internal
        { s with
          events := fnSet
            (fnSet s.events nextEid (some { evNext with state := evNext.state.stop }))
            eid (some { ev with tickStage := .done }) }

  | recv (s : State) (g k : Nat) (ts : Int) (hch : s.ch = some (g, k, ts)) :
      Step s (.recv g k ts) { s with ch := none, lastRecvStep := k }

inductive Reachable : State → Prop where
  | init : Reachable init
  | step {s s' : State} {lbl : Label} : Reachable s → Step s lbl s' → Reachable s'

end ClockFormal.Ticker
