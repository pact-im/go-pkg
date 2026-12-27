import Formal.Common

/-!
Models AMQP connection epoch publication and independent per-channel recovery
over an arbitrary channel index type `K`. Network frames are abstracted to
liveness flags so channel-drop isolation, stale-epoch exclusion, and waiter /
lease draining are proved for unbounded generations and channel counts.
-/

namespace AmqpFormal.Model

open Formal.Common

inductive ConnPhase where
  | idle
  | running
  | closing
  deriving Repr, DecidableEq

inductive ChanPhase where
  | idle
  | waitingEpoch
  | opening
  | active
  | unwinding
  | draining
  deriving Repr, DecidableEq

structure ChanState where
  phase : ChanPhase
  epGen : Nat
  afterGen : Nat
  chAlive : Bool
  leases : Nat
  waiters : Nat
  deriving Repr, DecidableEq

def ChanState.init : ChanState :=
  { phase := .idle, epGen := 0, afterGen := 0, chAlive := false, leases := 0, waiters := 0 }

structure SysState (K : Type) where
  connPhase : ConnPhase
  nextGen : Nat
  curGen : Nat
  connAlive : Bool
  chans : K → ChanState

def SysState.init (K : Type) : SysState K :=
  { connPhase := .idle
    nextGen := 0
    curGen := 0
    connAlive := false
    chans := fun _ => ChanState.init }

/-- Per-channel local invariant parameterized by the connection's
    `nextGen`, `curGen`, and `connAlive`. -/
def chanInv (nextGen curGen : Nat) (connAlive : Bool) (c : ChanState) : Prop :=
  c.epGen ≤ nextGen ∧
    c.afterGen ≤ nextGen ∧
    (c.phase = .idle → c.epGen = 0 ∧ c.chAlive = false ∧ c.waiters = 0) ∧
    (c.phase = .draining → c.waiters = 0) ∧
    ((c.phase = .idle ∨ c.phase = .waitingEpoch ∨ c.phase = .opening) → c.leases = 0) ∧
    (c.phase = .active → c.chAlive = true → connAlive = true → curGen > 0 → c.epGen = curGen)

def sysInv (s : SysState K) : Prop :=
  s.curGen ≤ s.nextGen ∧
    (s.connPhase ≠ .running → s.curGen = 0 ∧ s.connAlive = false) ∧
    ∀ id, chanInv s.nextGen s.curGen s.connAlive (s.chans id)

private theorem fnSet_inv [DecidableEq K] {s : SysState K} {id : K} {c : ChanState}
    (hinv : sysInv s) (hc : chanInv s.nextGen s.curGen s.connAlive c) :
    sysInv { s with chans := fnSet s.chans id c } := by
  rcases hinv with ⟨h1, h2, h3⟩
  refine ⟨h1, h2, fun k => ?_⟩
  by_cases hk : k = id
  · subst hk; simpa [fnSet] using hc
  · simpa [fnSet, hk] using h3 k

/-- Connection drop cascades `chAlive := false` to all channels of `curGen`
    (matching AMQP 0-9-1 and `amqp.qnt`). -/
def cascadeDrop (curGen : Nat) (f : K → ChanState) : K → ChanState := fun k =>
  if (f k).epGen = curGen then { f k with chAlive := false } else f k

inductive Step [DecidableEq K] : SysState K → SysState K → Prop where
  | connStart {s : SysState K} (h : s.connPhase = .idle) : Step s { s with connPhase := .running }
  |
  connDialOk {s : SysState K} (hrun : s.connPhase = .running) (hcur : s.curGen = 0)
    (hnoLive : ∀ id, (s.chans id).phase = .active → (s.chans id).chAlive = false) :
    Step s
      { s with
        nextGen := s.nextGen + 1, curGen := s.nextGen + 1, connAlive := true }
  |
  connDrop {s : SysState K} (hrun : s.connPhase = .running) (hcur : s.curGen > 0)
    (halive : s.connAlive = true) :
    Step s
      { s with
        connAlive := false, chans := cascadeDrop s.curGen s.chans }
  |
  connHandleNotifyClose {s : SysState K} (hrun : s.connPhase = .running) (hcur : s.curGen > 0)
    (hdead : s.connAlive = false) : Step s { s with curGen := 0 }
  |
  connBeginClose {s : SysState K} (hrun : s.connPhase = .running)
    (hall : ∀ id, (s.chans id).phase = .idle) :
    Step s
      { s with
        connPhase := .closing, curGen := 0, connAlive := false }
  |
  connFinishClose {s : SysState K} (hcls : s.connPhase = .closing) :
    Step s { s with connPhase := .idle }
  |
  chanStart {s : SysState K} (id : K) (hrun : s.connPhase = .running)
    (hidle : (s.chans id).phase = .idle) :
    Step s
      { s with
        chans :=
          fnSet s.chans id
            { s.chans id with
              phase := .waitingEpoch, epGen := 0, afterGen := 0, chAlive := false } }
  |
  chanAcquireEpoch {s : SysState K} (id : K) (hrun : s.connPhase = .running)
    (hwait : (s.chans id).phase = .waitingEpoch) (hgt : s.curGen > (s.chans id).afterGen)
    (halive : s.connAlive = true) :
    Step s
      { s with
        chans :=
          fnSet s.chans id
            { s.chans id with
              phase := .opening, epGen := s.curGen, afterGen := s.curGen } }
  |
  chanOpenOk {s : SysState K} (id : K) (hop : (s.chans id).phase = .opening)
    (halive : s.connAlive = true) (hgen : s.curGen = (s.chans id).epGen) :
    Step s
      { s with
        chans :=
          fnSet s.chans id
            { s.chans id with
              phase := .active, chAlive := true } }
  |
  chanOpenFailConnAlive {s : SysState K} (id : K) (hop : (s.chans id).phase = .opening)
    (halive : s.connAlive = true) (hgen : s.curGen = (s.chans id).epGen) : Step s s
  |
  chanOpenFailConnDead {s : SysState K} (id : K) (hop : (s.chans id).phase = .opening) :
    Step s
      { s with
        chans :=
          fnSet s.chans id
            { s.chans id with
              phase := .waitingEpoch, epGen := 0 } }
  |
  chanDrop {s : SysState K} (id : K) (hact : (s.chans id).phase = .active)
    (halive : (s.chans id).chAlive = true) :
    Step s { s with chans := fnSet s.chans id { s.chans id with chAlive := false } }
  |
  chanBeginUnwind {s : SysState K} (id : K) (hact : (s.chans id).phase = .active) :
    Step s { s with chans := fnSet s.chans id { s.chans id with phase := .unwinding } }
  |
  chanFinishUnwindLive {s : SysState K} (id : K) (hunw : (s.chans id).phase = .unwinding)
    (hzero : (s.chans id).leases = 0) (halive : s.connAlive = true)
    (hgen : s.curGen = (s.chans id).epGen) :
    Step s
      { s with
        chans :=
          fnSet s.chans id
            { s.chans id with
              phase := .opening, chAlive := false } }
  |
  chanFinishUnwindDead {s : SysState K} (id : K) (hunw : (s.chans id).phase = .unwinding)
    (hzero : (s.chans id).leases = 0) :
    Step s
      { s with
        chans :=
          fnSet s.chans id
            { s.chans id with
              phase := .waitingEpoch, epGen := 0, chAlive := false } }
  |
  leaseAcquire {s : SysState K} (id : K) (hact : (s.chans id).phase = .active) :
    Step s
      { s with chans := fnSet s.chans id { s.chans id with leases := (s.chans id).leases + 1 } }
  |
  leaseRelease {s : SysState K} (id : K) (hpos : (s.chans id).leases > 0) :
    Step s
      { s with chans := fnSet s.chans id { s.chans id with leases := (s.chans id).leases - 1 } }
  |
  waiterStart {s : SysState K} (id : K)
    (hph :
      (s.chans id).phase = .waitingEpoch ∨
        (s.chans id).phase = .opening ∨ (s.chans id).phase = .unwinding) :
    Step s
      { s with chans := fnSet s.chans id { s.chans id with waiters := (s.chans id).waiters + 1 } }
  |
  waiterCancel {s : SysState K} (id : K) (hpos : (s.chans id).waiters > 0) :
    Step s
      { s with chans := fnSet s.chans id { s.chans id with waiters := (s.chans id).waiters - 1 } }
  |
  waiterAcquire {s : SysState K} (id : K) (hact : (s.chans id).phase = .active)
    (hpos : (s.chans id).waiters > 0) :
    Step s
      { s with
        chans :=
          fnSet s.chans id
            { s.chans id with
              waiters := (s.chans id).waiters - 1
              leases := (s.chans id).leases + 1 } }
  |
  chanBeginGracefulStop {s : SysState K} (id : K) (hact : (s.chans id).phase = .active) :
    Step s
      { s with
        chans :=
          fnSet s.chans id
            { s.chans id with
              phase := .draining, waiters := 0 } }
  |
  chanFinishGracefulStop {s : SysState K} (id : K) (hdr : (s.chans id).phase = .draining)
    (hzero : (s.chans id).leases = 0) :
    Step s
      { s with
        chans :=
          fnSet s.chans id
            { s.chans id with
              phase := .idle, epGen := 0, afterGen := 0, chAlive := false, waiters := 0 } }
  |
  chanStopWhileWaiting {s : SysState K} (id : K) (hwait : (s.chans id).phase = .waitingEpoch) :
    Step s
      { s with
        chans :=
          fnSet s.chans id
            { s.chans id with
              phase := .idle, epGen := 0, afterGen := 0, chAlive := false, waiters := 0 } }

inductive Reach [DecidableEq K] : SysState K → Prop where
  | init : Reach (SysState.init K)
  | step {s s' : SysState K} : Reach s → Step s s' → Reach s'

theorem sysInv_init (K : Type) : sysInv (SysState.init K) := by
  refine
    ⟨Nat.le_refl 0, fun _ => ⟨rfl, rfl⟩, fun _ =>
      ⟨Nat.le_refl 0, Nat.le_refl 0, fun _ => ⟨rfl, rfl, rfl⟩, fun _ => rfl, fun _ => rfl, fun h =>
        by cases h⟩⟩

theorem sysInv_step [DecidableEq K] {s s' : SysState K} (hinv : sysInv s) (hstep : Step s s') :
    sysInv s' := by
  have hinv0 := hinv
  rcases hinv with ⟨hcur, hnotrun, hch⟩
  cases hstep with
  | connStart _ => exact ⟨hcur, fun h => absurd rfl h, hch⟩
  | connDialOk hrun _
    hnoLive =>
    refine ⟨Nat.le_refl _, fun h => absurd hrun h, fun id => ?_⟩
    rcases hch id with ⟨he, ha, hi, hdr, hl, _⟩
    exact
      ⟨Nat.le_trans he (Nat.le_succ _), Nat.le_trans ha (Nat.le_succ _), hi, hdr, hl,
        fun hact hal => absurd hal (by simp [hnoLive id hact])⟩
  | connDrop hrun _ _ =>
    refine ⟨hcur, fun h => absurd hrun h, fun id => ?_⟩
    rcases hch id with ⟨he, ha, hi, hdr, hl, _⟩
    dsimp [cascadeDrop]
    split
    · exact ⟨he, ha, fun h => ⟨(hi h).1, rfl, (hi h).2.2⟩, hdr, hl, fun _ _ h => by cases h⟩
    · exact ⟨he, ha, hi, hdr, hl, fun _ _ h => by cases h⟩
  | connHandleNotifyClose hrun _
    _ =>
    refine ⟨Nat.zero_le _, fun h => absurd hrun h, fun id => ?_⟩
    rcases hch id with ⟨he, ha, hi, hdr, hl, _⟩
    exact ⟨he, ha, hi, hdr, hl, fun _ _ _ h => by simp at h⟩
  | connBeginClose _ _ =>
    refine ⟨Nat.zero_le _, fun _ => ⟨rfl, rfl⟩, fun id => ?_⟩
    rcases hch id with ⟨he, ha, hi, hdr, hl, _⟩
    exact ⟨he, ha, hi, hdr, hl, fun _ _ h => by cases h⟩
  | connFinishClose hcls =>
    have ⟨hc0, ha0⟩ := hnotrun (by simp [hcls])
    exact ⟨by omega, fun _ => ⟨hc0, ha0⟩, hch⟩
  | chanStart id _ hid =>
    rcases hch id with ⟨_, _, _, _, hl, _⟩
    exact
      fnSet_inv hinv0
        ⟨Nat.zero_le _, Nat.zero_le _, by simp, by simp, fun _ => hl (Or.inl hid), by simp⟩
  | chanAcquireEpoch id _ hwait _
    _ =>
    rcases hch id with ⟨_, _, _, _, hl, _⟩
    exact
      fnSet_inv hinv0 ⟨hcur, hcur, by simp, by simp, fun _ => hl (Or.inr (Or.inl hwait)), by simp⟩
  | chanOpenOk id _ _ hgen =>
    rcases hch id with ⟨he, ha, _, _, _, _⟩
    exact fnSet_inv hinv0 ⟨he, ha, by simp, by simp, by simp, fun _ _ _ _ => hgen.symm⟩
  | chanOpenFailConnAlive _ _ _ _ => exact hinv0
  | chanOpenFailConnDead id hop =>
    rcases hch id with ⟨_, ha, _, _, hl, _⟩
    exact
      fnSet_inv hinv0
        ⟨Nat.zero_le _, ha, by simp, by simp, fun _ => hl (Or.inr (Or.inr hop)), by simp⟩
  | chanDrop id hact _ =>
    rcases hch id with ⟨he, ha, _, _, _, _⟩
    exact
      fnSet_inv hinv0
        ⟨he, ha, by simp [hact], by simp [hact], by simp [hact], fun _ h => by cases h⟩
  | chanBeginUnwind id _ =>
    rcases hch id with ⟨he, ha, _, _, _, _⟩
    exact fnSet_inv hinv0 ⟨he, ha, by simp, by simp, by simp, by simp⟩
  | chanFinishUnwindLive id _ hzero _
    _ =>
    rcases hch id with ⟨he, ha, _, _, _, _⟩
    exact fnSet_inv hinv0 ⟨he, ha, by simp, by simp, fun _ => hzero, by simp⟩
  | chanFinishUnwindDead id _
    hzero =>
    rcases hch id with ⟨_, ha, _, _, _, _⟩
    exact fnSet_inv hinv0 ⟨Nat.zero_le _, ha, by simp, by simp, fun _ => hzero, by simp⟩
  | leaseAcquire id hact =>
    rcases hch id with ⟨he, ha, _, _, _, hgen⟩
    exact fnSet_inv hinv0 ⟨he, ha, by simp [hact], by simp [hact], by simp [hact], hgen⟩
  | leaseRelease id hpos =>
    rcases hch id with ⟨he, ha, hi, hdr, hl, hgen⟩
    exact
      fnSet_inv hinv0
        ⟨he, ha, fun h => absurd (hl (Or.inl h)) (by omega), hdr, fun h => absurd (hl h) (by omega),
          hgen⟩
  | waiterStart id hph =>
    rcases hch id with ⟨he, ha, _, _, hl, hgen⟩
    rcases hph with hw | ho | hu
    · exact
        fnSet_inv hinv0
          ⟨he, ha, by simp [hw], by simp [hw], fun _ => hl (Or.inr (Or.inl hw)), by simp [hw]⟩
    · exact
        fnSet_inv hinv0
          ⟨he, ha, by simp [ho], by simp [ho], fun _ => hl (Or.inr (Or.inr ho)), by simp [ho]⟩
    · exact fnSet_inv hinv0 ⟨he, ha, by simp [hu], by simp [hu], by simp [hu], by simp [hu]⟩
  | waiterCancel id hpos =>
    rcases hch id with ⟨he, ha, hi, hdr, hl, hgen⟩
    exact
      fnSet_inv hinv0
        ⟨he, ha, fun h => absurd (hi h).2.2 (by omega), fun h => absurd (hdr h) (by omega), hl,
          hgen⟩
  | waiterAcquire id hact _ =>
    rcases hch id with ⟨he, ha, _, _, _, hgen⟩
    exact fnSet_inv hinv0 ⟨he, ha, by simp [hact], by simp [hact], by simp [hact], hgen⟩
  | chanBeginGracefulStop id _ =>
    rcases hch id with ⟨he, ha, _, _, _, _⟩
    exact fnSet_inv hinv0 ⟨he, ha, by simp, fun _ => rfl, by simp, by simp⟩
  | chanFinishGracefulStop id _ hzero =>
    exact
      fnSet_inv hinv0
        ⟨Nat.zero_le _, Nat.zero_le _, fun _ => ⟨rfl, rfl, rfl⟩, by simp, fun _ => hzero, by simp⟩
  | chanStopWhileWaiting id hwait =>
    rcases hch id with ⟨_, _, _, _, hl, _⟩
    exact
      fnSet_inv hinv0
        ⟨Nat.zero_le _, Nat.zero_le _, fun _ => ⟨rfl, rfl, rfl⟩, by simp, fun _ =>
          hl (Or.inr (Or.inl hwait)), by simp⟩

theorem sysInv_reach [DecidableEq K] {s : SysState K} (hr : Reach s) : sysInv s := by
  induction hr with
  | init => exact sysInv_init K
  | step _ hstep ih => exact sysInv_step ih hstep

theorem channel_drop_isolates_peers [DecidableEq K] {s : SysState K} (id peer : K)
    (hne : peer ≠ id) :
    let s' := { s with chans := fnSet s.chans id { s.chans id with chAlive := false } };
    s'.connPhase = s.connPhase ∧
      s'.connAlive = s.connAlive ∧ s'.curGen = s.curGen ∧ s'.chans peer = s.chans peer := by
  simp [fnSet, hne]

theorem nextGen_monotonic [DecidableEq K] {s s' : SysState K} (hstep : Step s s') :
    s.nextGen ≤ s'.nextGen := by cases hstep <;> simp

end AmqpFormal.Model
