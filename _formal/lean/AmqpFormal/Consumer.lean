/-!
Models bounded-concurrency AMQP delivery consumption and shutdown. Graceful
stop closes delivery admission while keeping worker contexts live so every
received delivery acknowledges; forced stop cancels worker contexts immediately
even if broker `Cancel` stalls.
-/

namespace AmqpFormal.Consumer

inductive ConsumerResult where
  | none
  | ok
  | consumerClosed
  | canceled
  deriving Repr, DecidableEq

structure ConsumerState where
  deliveriesOpen : Bool
  queued : Nat
  deliveredTotal : Nat
  inFlight : Nat
  acked : Nat
  canceled : Bool
  forced : Bool
  runCtxCanceled : Bool
  loopDone : Bool
  cbDone : Bool
  stopDone : Bool
  resultErr : ConsumerResult
  deriving Repr, DecidableEq

def ConsumerState.init : ConsumerState :=
  { deliveriesOpen := true
    queued := 0
    deliveredTotal := 0
    inFlight := 0
    acked := 0
    canceled := false
    forced := false
    runCtxCanceled := false
    loopDone := false
    cbDone := false
    stopDone := false
    resultErr := .none }

inductive Step (maxConc : Nat) : ConsumerState → ConsumerState → Prop where
  |
  deliver {s : ConsumerState} (hopen : s.deliveriesOpen = true) (hnd : s.loopDone = false) :
    Step maxConc s
      { s with
        queued := s.queued + 1, deliveredTotal := s.deliveredTotal + 1 }
  |
  workerStart {s : ConsumerState} (hq : s.queued > 0) (hc : s.inFlight < maxConc)
    (hnrc : s.runCtxCanceled = false) (hnd : s.loopDone = false) :
    Step maxConc s
      { s with
        queued := s.queued - 1, inFlight := s.inFlight + 1 }
  |
  workerFinishAck {s : ConsumerState} (hif : s.inFlight > 0) (hnrc : s.runCtxCanceled = false) :
    Step maxConc s
      { s with
        inFlight := s.inFlight - 1, acked := s.acked + 1 }
  |
  workerFinishCanceled {s : ConsumerState} (hif : s.inFlight > 0) (hrc : s.runCtxCanceled = true) :
    Step maxConc s { s with inFlight := s.inFlight - 1 }
  |
  unexpectedClose {s : ConsumerState} (hopen : s.deliveriesOpen = true) (hncb : s.cbDone = false) :
    Step maxConc s { s with deliveriesOpen := false }
  |
  beginGracefulStop {s : ConsumerState} (hncb : s.cbDone = false) (hnd : s.loopDone = false)
    (hnf : s.forced = false) :
    Step maxConc s
      { s with
        cbDone := true, canceled := true, deliveriesOpen := false }
  |
  beginForcedStop {s : ConsumerState} (hnf : s.forced = false) (hnsd : s.stopDone = false) :
    Step maxConc s
      { s with
        cbDone := true, forced := true, runCtxCanceled := true }
  |
  loopExitNormal {s : ConsumerState} (hnd : s.loopDone = false) (hclosed : s.deliveriesOpen = false)
    (hq : s.queued = 0) (hif : s.inFlight = 0) (hnrc : s.runCtxCanceled = false) :
    Step maxConc s
      { s with
        loopDone := true, resultErr := if s.canceled then .ok else .consumerClosed }
  |
  loopExitForced {s : ConsumerState} (hnd : s.loopDone = false) (hrc : s.runCtxCanceled = true)
    (hif : s.inFlight = 0) :
    Step maxConc s
      { s with
        loopDone := true, resultErr := .canceled }
  |
  stopFinish {s : ConsumerState} (hnsd : s.stopDone = false) (hld : s.loopDone = true) :
    Step maxConc s
      { s with
        cbDone := true, stopDone := true }

inductive Reach (maxConc : Nat) : ConsumerState → Prop where
  | init : Reach maxConc ConsumerState.init
  | step {s s' : ConsumerState} : Reach maxConc s → Step maxConc s s' → Reach maxConc s'

def consumerInv (maxConc : Nat) (s : ConsumerState) : Prop :=
  s.inFlight ≤ maxConc ∧
    s.acked + s.inFlight + s.queued ≤ s.deliveredTotal ∧
    (s.forced = false →
      s.runCtxCanceled = false ∧ s.acked + s.inFlight + s.queued = s.deliveredTotal) ∧
    (s.loopDone = true → s.inFlight = 0) ∧
    (s.loopDone = true →
      s.canceled = true →
      s.forced = false → s.queued = 0 ∧ s.acked = s.deliveredTotal ∧ s.resultErr = .ok) ∧
    (s.loopDone = true → s.canceled = false → s.forced = false → s.resultErr = .consumerClosed)

theorem consumerInv_init (maxConc : Nat) : consumerInv maxConc ConsumerState.init := by
  refine
    ⟨Nat.zero_le _, Nat.le_refl 0, fun _ => ⟨rfl, rfl⟩, (fun h => by cases h),
      (fun h => by cases h), (fun h => by cases h)⟩

theorem consumerInv_step {maxConc : Nat} {s s' : ConsumerState} (hinv : consumerInv maxConc s)
    (hstep : Step maxConc s s') : consumerInv maxConc s' := by
  rcases hinv with ⟨hconc, hsum, hgrace, hdone0, hgraceRes, hunexpRes⟩
  cases hstep <;> dsimp [consumerInv]
  case deliver hopen
    hnd =>
    refine
      ⟨hconc, by omega, fun hf => ?_,
        (fun h => by
          rw [hnd] at h; cases h),
        (fun h => by
          rw [hnd] at h; cases h),
        (fun h => by
          rw [hnd] at h; cases h)⟩
    rcases hgrace hf with ⟨hrc, heq⟩
    exact ⟨hrc, by omega⟩
  case workerStart hq hc hnrc
    hnd =>
    refine
      ⟨by omega, by omega, fun hf => ?_,
        (fun h => by
          rw [hnd] at h; cases h),
        (fun h => by
          rw [hnd] at h; cases h),
        (fun h => by
          rw [hnd] at h; cases h)⟩
    rcases hgrace hf with ⟨hrc, heq⟩
    exact ⟨hrc, by omega⟩
  case workerFinishAck hif
    hnrc =>
    refine
      ⟨by omega, by omega, fun hf => ?_,
        (fun hd => by
          have := hdone0 hd; omega),
        (fun hd _ _ => by
          have := hdone0 hd; omega),
        (fun hd _ _ => by
          have := hdone0 hd; omega)⟩
    rcases hgrace hf with ⟨hrc, heq⟩
    exact ⟨hrc, by omega⟩
  case workerFinishCanceled hif hrc =>
    refine
      ⟨by omega, by omega, fun hf => absurd (hgrace hf).1 (by simp [hrc]),
        (fun hd => by
          have := hdone0 hd; omega),
        (fun hd _ _ => by
          have := hdone0 hd; omega),
        (fun hd _ _ => by
          have := hdone0 hd; omega)⟩
  case unexpectedClose hopen hncb => exact ⟨hconc, hsum, hgrace, hdone0, hgraceRes, hunexpRes⟩
  case beginGracefulStop hncb hnd hnf =>
    refine
      ⟨hconc, hsum, hgrace,
        (fun h => by
          rw [hnd] at h; cases h),
        (fun h => by
          rw [hnd] at h; cases h),
        (fun h => by
          rw [hnd] at h; cases h)⟩
  case beginForcedStop hnf hnsd =>
    refine
      ⟨hconc, hsum, (fun h => by cases h), hdone0, (fun _ _ h => by cases h),
        (fun _ _ h => by cases h)⟩
  case loopExitNormal hnd hclosed hq hif
    hnrc =>
    refine ⟨hconc, hsum, hgrace, fun _ => hif, ?_, ?_⟩
    · intro _ hcan hf
      have heq := (hgrace hf).2
      exact ⟨hq, by omega, by simp [hcan]⟩
    · intro _ hncan _
      simp [hncan]
  case loopExitForced hnd hrc hif =>
    refine
      ⟨hconc, hsum, hgrace, fun _ => hif, (fun _ _ hf => absurd (hgrace hf).1 (by simp [hrc])),
        (fun _ _ hf => absurd (hgrace hf).1 (by simp [hrc]))⟩
  case stopFinish hnsd hld => exact ⟨hconc, hsum, hgrace, hdone0, hgraceRes, hunexpRes⟩

theorem consumerInv_reach {maxConc : Nat} {s : ConsumerState} (hr : Reach maxConc s) :
    consumerInv maxConc s := by
  induction hr with
  | init => exact consumerInv_init maxConc
  | step _ hstep ih => exact consumerInv_step ih hstep

theorem graceful_drain_acks_all {maxConc : Nat} {s : ConsumerState} (hr : Reach maxConc s)
    (hdone : s.loopDone = true) (hcan : s.canceled = true) (hnf : s.forced = false) :
    s.acked = s.deliveredTotal ∧ s.resultErr = .ok := by
  have ⟨_, ha, hres⟩ := (consumerInv_reach hr).2.2.2.2.1 hdone hcan hnf
  exact ⟨ha, hres⟩

theorem unexpected_close_returns_err {maxConc : Nat} {s : ConsumerState} (hr : Reach maxConc s)
    (hdone : s.loopDone = true) (hncan : s.canceled = false) (hnf : s.forced = false) :
    s.resultErr = .consumerClosed :=
  (consumerInv_reach hr).2.2.2.2.2 hdone hncan hnf

end AmqpFormal.Consumer
