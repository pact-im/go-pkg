import ClockFormal.Common

/-!
Fine-grained transition model of `clock.eventTimer` over an adversarial
single-method scheduler, paired with a two-state abstract specification to
establish linearizability despite unlocked `Schedule` and `Stop` calls.
-/

namespace ClockFormal.Timer

inductive AbsState where
  | stopped
  | armed
  deriving DecidableEq

structure EventRec where
  gen : Nat
  state : EventState
  callbackPending : Bool
  deriving DecidableEq

structure State where
  seq : Nat
  pending : Bool
  installedE : Option Nat
  ch : Option (Nat × Int)
  nextEid : Nat
  events : Nat → Option EventRec
  threads : Nat → ThreadOp

inductive Label where
  | reset (wasActive : Bool)
  | stop (wasActive : Bool)
  | recv (gen : Nat) (ts : Int)
  | internal
  deriving DecidableEq

@[grind]
def absOfImpl (s : State) : AbsState :=
  if s.pending || s.ch.isSome then .armed else .stopped

inductive AbsStep : AbsState → Label → AbsState → Prop where
  | reset (a : AbsState) : AbsStep a (.reset (a == .armed)) .armed
  | stop (a : AbsState) : AbsStep a (.stop (a == .armed)) .stopped
  | recv (g : Nat) (ts : Int) : AbsStep .armed (.recv g ts) .stopped
  | internal (a : AbsState) : AbsStep a .internal a

def init : State :=
  { seq := 0
    pending := false
    installedE := none
    ch := none
    nextEid := 1
    events := fun _ => none
    threads := fun _ => .idle }

inductive Step : State → Label → State → Prop where
  |
  resetStart (s : State) (tid : Nat) (hidle : s.threads tid = .idle) :
    Step s (.reset (s.pending || s.ch.isSome))
      { s with
        seq := s.seq + 1
        pending := true
        installedE := none
        ch := none
        threads :=
          fnSet s.threads tid
            (match s.installedE with
            | some oldE => .resetCancelOld (s.seq + 1) oldE
            | none => .resetSchedule (s.seq + 1)) }
  |
  resetCancelOld (s : State) (tid g oldE : Nat) (ev : EventRec)
    (hop : s.threads tid = .resetCancelOld g oldE) (hev : s.events oldE = some ev) :
    Step s .internal
      { s with
        events := fnSet s.events oldE (some { ev with state := ev.state.stop })
        threads := fnSet s.threads tid (.resetSchedule g) }
  |
  resetSchedule (s : State) (tid g : Nat) (hop : s.threads tid = .resetSchedule g) :
    Step s .internal
      { s with
        nextEid := s.nextEid + 1
        events :=
          fnSet s.events s.nextEid (some { gen := g, state := .active, callbackPending := false })
        threads := fnSet s.threads tid (.resetInstall g s.nextEid) }
  |
  resetInstallOk (s : State) (tid g eid : Nat) (hop : s.threads tid = .resetInstall g eid)
    (hseq : s.seq = g) (hpend : s.pending = true) :
    Step s .internal
      { s with
        installedE := some eid, threads := fnSet s.threads tid .idle }
  |
  resetInstallCancel (s : State) (tid g eid : Nat) (hop : s.threads tid = .resetInstall g eid)
    (hnot : ¬(s.seq = g ∧ s.pending = true)) :
    Step s .internal { s with threads := fnSet s.threads tid (.resetCancelNew eid) }
  |
  resetCancelNew (s : State) (tid eid : Nat) (ev : EventRec)
    (hop : s.threads tid = .resetCancelNew eid) (hev : s.events eid = some ev) :
    Step s .internal
      { s with
        events := fnSet s.events eid (some { ev with state := ev.state.stop })
        threads := fnSet s.threads tid .idle }
  |
  stopStart (s : State) (tid : Nat) (hidle : s.threads tid = .idle) :
    Step s (.stop (s.pending || s.ch.isSome))
      { s with
        seq := s.seq + 1
        pending := false
        installedE := none
        ch := none
        threads :=
          fnSet s.threads tid
            (match s.installedE with
            | some oldE => .stopCancelOld oldE
            | none => .idle) }
  |
  stopCancelOld (s : State) (tid oldE : Nat) (ev : EventRec)
    (hop : s.threads tid = .stopCancelOld oldE) (hev : s.events oldE = some ev) :
    Step s .internal
      { s with
        events := fnSet s.events oldE (some { ev with state := ev.state.stop })
        threads := fnSet s.threads tid .idle }
  |
  schedExpire (s : State) (eid : Nat) (ev : EventRec) (hev : s.events eid = some ev)
    (hact : ev.state = .active) :
    Step s .internal
      { s with
        events :=
          fnSet s.events eid
            (some
              { ev with
                state := .fired, callbackPending := true }) }
  |
  fireCommitHit (s : State) (eid : Nat) (ev : EventRec) (ts : Int) (hev : s.events eid = some ev)
    (hcb : ev.callbackPending = true) (hseq : s.seq = ev.gen) (hpend : s.pending = true) :
    Step s .internal
      { s with
        pending := false
        installedE := none
        ch := some (ev.gen, ts)
        events := fnSet s.events eid (some { ev with callbackPending := false }) }
  |
  fireCommitStale (s : State) (eid : Nat) (ev : EventRec) (hev : s.events eid = some ev)
    (hcb : ev.callbackPending = true) (hstale : ¬(s.seq = ev.gen ∧ s.pending = true)) :
    Step s .internal
      { s with events := fnSet s.events eid (some { ev with callbackPending := false }) }
  |
  recv (s : State) (g : Nat) (ts : Int) (hch : s.ch = some (g, ts)) :
    Step s (.recv g ts) { s with ch := none }

inductive Reachable : State → Prop where
  | init : Reachable init
  | step {s s' : State} {lbl : Label} : Reachable s → Step s lbl s' → Reachable s'

end ClockFormal.Timer
