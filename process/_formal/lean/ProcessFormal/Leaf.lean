/-!
# ProcessFormal.Leaf

Unbounded machine-checked safety proofs for two-goroutine
`process.Leaf(runInForeground, gracefulStop)`:
- `joined_on_return`: foreground goroutine is always joined before `Run` returns;
- `bg_alive_during_graceful_stop`: `bgctx` remains uncanceled during
  `gracefulStop` on normal callback return while foreground is still running;
- `fg_exit_cancels_bg`: early foreground exit cancels `bgctx`;
- `error_precedence`: returned error follows `callback > stop > run`.
-/

namespace ProcessFormal.Leaf

inductive ErrKind where
  | none | cb | stop | run
  deriving DecidableEq

inductive FgStage where
  | running | done
  deriving DecidableEq

inductive MainStage where
  | inCB | inStop | joining | done
  deriving DecidableEq

@[grind] def firstErr (a b c : ErrKind) : ErrKind :=
  if a ≠ .none then a else if b ≠ .none then b else c

structure State where
  hasStop        : Bool
  parentCanceled : Bool
  bgCanceled     : Bool
  fg             : FgStage
  main           : MainStage
  cbErr          : ErrKind
  stopErr        : ErrKind
  runErr         : ErrKind
  resultErr      : ErrKind

def init (hasStop : Bool) : State :=
  { hasStop        := hasStop
    parentCanceled := false
    bgCanceled     := false
    fg             := .running
    main           := .inCB
    cbErr          := .none
    stopErr        := .none
    runErr         := .none
    resultErr      := .none }

inductive Step : State → State → Prop where
  | fgFinish (s : State) (err : ErrKind)
      (hfg : s.fg = .running) (herr : err = .none ∨ err = .run) :
      Step s { s with fg := .done, bgCanceled := true, runErr := err }

  | mainFinishCBStop (s : State) (err : ErrKind)
      (hm : s.main = .inCB) (hs : s.hasStop = true) (herr : err = .none ∨ err = .cb) :
      Step s { s with main := .inStop, cbErr := err }

  | mainFinishCBNoStop (s : State) (err : ErrKind)
      (hm : s.main = .inCB) (hs : s.hasStop = false) (herr : err = .none ∨ err = .cb) :
      Step s { s with main := .joining, bgCanceled := true, cbErr := err }

  | mainFinishStop (s : State) (err : ErrKind)
      (hm : s.main = .inStop) (herr : err = .none ∨ err = .stop) :
      Step s { s with main := .joining, bgCanceled := true, stopErr := err }

  | mainJoin (s : State)
      (hm : s.main = .joining) (hfg : s.fg = .done) :
      Step s { s with main := .done, resultErr := firstErr s.cbErr s.stopErr s.runErr }

  | parentCancel (s : State)
      (hm : s.main ≠ .done) :
      Step s { s with parentCanceled := true, bgCanceled := true }

inductive Reachable (hasStop : Bool) : State → Prop where
  | init : Reachable hasStop (init hasStop)
  | step {s s' : State} : Reachable hasStop s → Step s s' → Reachable hasStop s'

structure Inv (s : State) : Prop where
  joinedOnReturn : s.main = .done → s.fg = .done
  bgAliveDuringGracefulStop :
    (s.main = .inCB ∨ s.main = .inStop) → s.fg = .running → s.parentCanceled = false →
    s.bgCanceled = false
  fgExitCancelsBg : s.fg = .done → s.bgCanceled = true
  errorPrecedence : s.main = .done → s.resultErr = firstErr s.cbErr s.stopErr s.runErr

theorem inv_init (hasStop : Bool) : Inv (init hasStop) := by
  constructor <;> simp [init]

theorem inv_step {s s' : State} (h : Inv s) (hstep : Step s s') : Inv s' := by
  have := h.joinedOnReturn; have := h.bgAliveDuringGracefulStop
  have := h.fgExitCancelsBg; have := h.errorPrecedence
  cases hstep <;> constructor <;> grind

theorem inv_reachable {hasStop : Bool} {s : State} (hr : Reachable hasStop s) : Inv s := by
  induction hr with
  | init => exact inv_init hasStop
  | step _ hstep ih => exact inv_step ih hstep

theorem joined_on_return {hasStop : Bool} {s : State} (hr : Reachable hasStop s)
    (hd : s.main = .done) : s.fg = .done :=
  (inv_reachable hr).joinedOnReturn hd

theorem bg_alive_during_graceful_stop {hasStop : Bool} {s : State} (hr : Reachable hasStop s)
    (hm : s.main = .inStop) (hfg : s.fg = .running) (hp : s.parentCanceled = false) :
    s.bgCanceled = false :=
  (inv_reachable hr).bgAliveDuringGracefulStop (Or.inr hm) hfg hp

theorem fg_exit_cancels_bg {hasStop : Bool} {s : State} (hr : Reachable hasStop s)
    (hfg : s.fg = .done) : s.bgCanceled = true :=
  (inv_reachable hr).fgExitCancelsBg hfg

theorem error_precedence {hasStop : Bool} {s : State} (hr : Reachable hasStop s)
    (hd : s.main = .done) : s.resultErr = firstErr s.cbErr s.stopErr s.runErr :=
  (inv_reachable hr).errorPrecedence hd

end ProcessFormal.Leaf
