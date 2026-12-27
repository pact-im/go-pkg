import AmqpFormal.TraceCheck.Model.Decode

namespace AmqpFormal.TraceCheck.Model

open Formal.Common
open Formal.ITF
open AmqpFormal.Model

def eqSysState (s1 s2 : SysState (Fin 2)) : Bool :=
  s1.connPhase == s2.connPhase && s1.nextGen == s2.nextGen && s1.curGen == s2.curGen &&
    s1.connAlive == s2.connAlive &&
    s1.chans 0 == s2.chans 0 &&
    s1.chans 1 == s2.chans 1

theorem eqSysState_eq {s1 s2 : SysState (Fin 2)} (h : eqSysState s1 s2 = true) : s1 = s2 := by
  cases s1; cases s2
  simp only [eqSysState, Bool.and_eq_true, beq_iff_eq] at h
  rcases h with ⟨⟨⟨⟨⟨h1, h2⟩, h3⟩, h4⟩, h5⟩, h6⟩
  congr
  funext k
  match k with
  | ⟨0, _⟩ => exact h5
  | ⟨1, _⟩ => exact h6

def allIdle (s : SysState (Fin 2)) : Bool :=
  (s.chans 0).phase == .idle && (s.chans 1).phase == .idle

theorem allIdle_spec {s : SysState (Fin 2)} (h : allIdle s = true) :
    ∀ id : Fin 2, (s.chans id).phase = .idle := by
  simp only [allIdle, Bool.and_eq_true, beq_iff_eq] at h
  intro id;
  match id with
  | ⟨0, _⟩ => exact h.1
  | ⟨1, _⟩ => exact h.2

def noLiveActive (s : SysState (Fin 2)) : Bool :=
  ((s.chans 0).phase != .active || !(s.chans 0).chAlive) &&
    ((s.chans 1).phase != .active || !(s.chans 1).chAlive)

theorem noLiveActive_spec {s : SysState (Fin 2)} (h : noLiveActive s = true) :
    ∀ id : Fin 2, (s.chans id).phase = .active → (s.chans id).chAlive = false := by
  simp only [noLiveActive, Bool.and_eq_true, Bool.or_eq_true, bne_iff_ne, Bool.not_eq_true'] at h
  intro id hact
  match id with
  | ⟨0, _⟩ =>
    rcases h.1 with hne | hf; exact absurd hact hne; exact hf
  | ⟨1, _⟩ =>
    rcases h.2 with hne | hf; exact absurd hact hne; exact hf

private def withChan (s : SysState (Fin 2)) (id : Fin 2) (c : ChanState) : SysState (Fin 2) :=
  { s with chans := fnSet s.chans id c }

def stepCheck (a : Action) (s s' : SysState (Fin 2)) : Bool :=
  match a with
  | .connStart => s.connPhase == .idle && eqSysState { s with connPhase := .running } s'
  | .connDialOk =>
    s.connPhase == .running && s.curGen == 0 && noLiveActive s &&
      eqSysState
        { s with
          nextGen := s.nextGen + 1, curGen := s.nextGen + 1, connAlive := true }
        s'
  | .connDrop =>
    s.connPhase == .running && decide (s.curGen > 0) && s.connAlive &&
      eqSysState
        { s with
          connAlive := false, chans := cascadeDrop s.curGen s.chans }
        s'
  | .connHandleNotifyClose =>
    s.connPhase == .running && decide (s.curGen > 0) && !s.connAlive &&
      eqSysState { s with curGen := 0 } s'
  | .connBeginClose =>
    s.connPhase == .running && allIdle s &&
      eqSysState
        { s with
          connPhase := .closing, curGen := 0, connAlive := false }
        s'
  | .connFinishClose => s.connPhase == .closing && eqSysState { s with connPhase := .idle } s'
  | .chanStart id =>
    s.connPhase == .running && (s.chans id).phase == .idle &&
      eqSysState
        (withChan s id
          { s.chans id with
            phase := .waitingEpoch, epGen := 0, afterGen := 0, chAlive := false })
        s'
  | .chanAcquireEpoch id =>
    s.connPhase == .running && (s.chans id).phase == .waitingEpoch &&
      decide (s.curGen > (s.chans id).afterGen) &&
      s.connAlive &&
      eqSysState
        (withChan s id
          { s.chans id with
            phase := .opening, epGen := s.curGen, afterGen := s.curGen })
        s'
  | .chanOpenOk id =>
    (s.chans id).phase == .opening && s.connAlive && s.curGen == (s.chans id).epGen &&
      eqSysState
        (withChan s id
          { s.chans id with
            phase := .active, chAlive := true })
        s'
  | .chanOpenFailConnAlive id =>
    (s.chans id).phase == .opening && s.connAlive && s.curGen == (s.chans id).epGen &&
      eqSysState s s'
  | .chanOpenFailConnDead id =>
    (s.chans id).phase == .opening &&
      eqSysState
        (withChan s id
          { s.chans id with
            phase := .waitingEpoch, epGen := 0 })
        s'
  | .chanDrop id =>
    (s.chans id).phase == .active && (s.chans id).chAlive &&
      eqSysState (withChan s id { s.chans id with chAlive := false }) s'
  | .chanBeginUnwind id =>
    (s.chans id).phase == .active &&
      eqSysState (withChan s id { s.chans id with phase := .unwinding }) s'
  | .chanFinishUnwindLive id =>
    (s.chans id).phase == .unwinding && (s.chans id).leases == 0 && s.connAlive &&
      s.curGen == (s.chans id).epGen &&
      eqSysState
        (withChan s id
          { s.chans id with
            phase := .opening, chAlive := false })
        s'
  | .chanFinishUnwindDead id =>
    (s.chans id).phase == .unwinding && (s.chans id).leases == 0 &&
      eqSysState
        (withChan s id
          { s.chans id with
            phase := .waitingEpoch, epGen := 0, chAlive := false })
        s'
  | .leaseAcquire id =>
    (s.chans id).phase == .active &&
      eqSysState (withChan s id { s.chans id with leases := (s.chans id).leases + 1 }) s'
  | .leaseRelease id =>
    decide ((s.chans id).leases > 0) &&
      eqSysState (withChan s id { s.chans id with leases := (s.chans id).leases - 1 }) s'
  | .waiterStart id =>
    ((s.chans id).phase == .waitingEpoch || (s.chans id).phase == .opening ||
        (s.chans id).phase == .unwinding) &&
      eqSysState (withChan s id { s.chans id with waiters := (s.chans id).waiters + 1 }) s'
  | .waiterCancel id =>
    decide ((s.chans id).waiters > 0) &&
      eqSysState (withChan s id { s.chans id with waiters := (s.chans id).waiters - 1 }) s'
  | .waiterAcquire id =>
    (s.chans id).phase == .active && decide ((s.chans id).waiters > 0) &&
      eqSysState
        (withChan s id
          { s.chans id with
            waiters := (s.chans id).waiters - 1, leases := (s.chans id).leases + 1 })
        s'
  | .chanBeginGracefulStop id =>
    (s.chans id).phase == .active &&
      eqSysState
        (withChan s id
          { s.chans id with
            phase := .draining, waiters := 0 })
        s'
  | .chanFinishGracefulStop id =>
    (s.chans id).phase == .draining && (s.chans id).leases == 0 &&
      eqSysState
        (withChan s id
          { s.chans id with
            phase := .idle, epGen := 0, afterGen := 0, chAlive := false, waiters := 0 })
        s'
  | .chanStopWhileWaiting id =>
    (s.chans id).phase == .waitingEpoch &&
      eqSysState
        (withChan s id
          { s.chans id with
            phase := .idle, epGen := 0, afterGen := 0, chAlive := false, waiters := 0 })
        s'

theorem stepCheck_sound (a : Action) (s s' : SysState (Fin 2)) (h : stepCheck a s s' = true) :
    Step s s' := by
  cases a <;>
    simp only [stepCheck, withChan, Bool.and_eq_true, Bool.or_eq_true, beq_iff_eq,
      decide_eq_true_eq, Bool.not_eq_true'] at h
  case connStart =>
    rw [← eqSysState_eq h.2]; exact .connStart h.1
  case connDialOk =>
    rw [← eqSysState_eq h.2]; exact .connDialOk h.1.1.1 h.1.1.2 (noLiveActive_spec h.1.2)
  case connDrop =>
    rw [← eqSysState_eq h.2]; exact .connDrop h.1.1.1 h.1.1.2 h.1.2
  case connHandleNotifyClose =>
    rw [← eqSysState_eq h.2]; exact .connHandleNotifyClose h.1.1.1 h.1.1.2 h.1.2
  case connBeginClose =>
    rw [← eqSysState_eq h.2]; exact .connBeginClose h.1.1 (allIdle_spec h.1.2)
  case connFinishClose =>
    rw [← eqSysState_eq h.2]; exact .connFinishClose h.1
  case chanStart id =>
    rw [← eqSysState_eq h.2]; exact .chanStart id h.1.1 h.1.2
  case chanAcquireEpoch id =>
    rw [← eqSysState_eq h.2]; exact .chanAcquireEpoch id h.1.1.1.1 h.1.1.1.2 h.1.1.2 h.1.2
  case chanOpenOk id =>
    rw [← eqSysState_eq h.2]; exact .chanOpenOk id h.1.1.1 h.1.1.2 h.1.2
  case chanOpenFailConnAlive id =>
    rw [← eqSysState_eq h.2]; exact .chanOpenFailConnAlive id h.1.1.1 h.1.1.2 h.1.2
  case chanOpenFailConnDead id =>
    rw [← eqSysState_eq h.2]; exact .chanOpenFailConnDead id h.1
  case chanDrop id =>
    rw [← eqSysState_eq h.2]; exact .chanDrop id h.1.1 h.1.2
  case chanBeginUnwind id =>
    rw [← eqSysState_eq h.2]; exact .chanBeginUnwind id h.1
  case chanFinishUnwindLive id =>
    rw [← eqSysState_eq h.2]; exact .chanFinishUnwindLive id h.1.1.1.1 h.1.1.1.2 h.1.1.2 h.1.2
  case chanFinishUnwindDead id =>
    rw [← eqSysState_eq h.2]; exact .chanFinishUnwindDead id h.1.1 h.1.2
  case leaseAcquire id =>
    rw [← eqSysState_eq h.2]; exact .leaseAcquire id h.1
  case leaseRelease id =>
    rw [← eqSysState_eq h.2]; exact .leaseRelease id h.1
  case waiterStart id =>
    rw [← eqSysState_eq h.2]
    rcases h.1 with (h1 | h2) | h3
    · exact .waiterStart id (Or.inl h1)
    · exact .waiterStart id (Or.inr (Or.inl h2))
    · exact .waiterStart id (Or.inr (Or.inr h3))
  case waiterCancel id =>
    rw [← eqSysState_eq h.2]; exact .waiterCancel id h.1
  case waiterAcquire id =>
    rw [← eqSysState_eq h.2]; exact .waiterAcquire id h.1.1 h.1.2
  case chanBeginGracefulStop id =>
    rw [← eqSysState_eq h.2]; exact .chanBeginGracefulStop id h.1
  case chanFinishGracefulStop id =>
    rw [← eqSysState_eq h.2]; exact .chanFinishGracefulStop id h.1.1 h.1.2
  case chanStopWhileWaiting id =>
    rw [← eqSysState_eq h.2]; exact .chanStopWhileWaiting id h.1

def checker : ModelChecker :=
  { name := "AmqpFormal.Model"
    prefixes := ["amqp"]
    requiredConstructors := requiredConstructors
    checkTrace :=
      checkLoop "AmqpFormal.Model" decodeState (eqSysState · (SysState.init (Fin 2))) decodeAction
        stepCheck Action.ctorName }

end AmqpFormal.TraceCheck.Model
