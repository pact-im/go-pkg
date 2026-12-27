import Std.Tactic.BVDecide

/-!
Models the lock-free single-word rundown protocol (`process.Rundown`), where a
63-bit active reference count shares one 64-bit atomic word with a monotonic
drain bit. Abstracting away channel allocation, the proof establishes that
concurrent `Acquire`, `Release`, and idempotent `Close` trigger drain
completion at most once and exactly when closed with zero active references.
-/

namespace ProcessFormal.Rundown

def drainBit : UInt64 :=
  (1 : UInt64) <<< 63

def maxRefs : Nat :=
  2 ^ 63

def packWord (closed : Bool) (refs : Nat) : UInt64 :=
  UInt64.ofNat (refs + if closed then maxRefs else 0)

def decWord (w : UInt64) : UInt64 :=
  w + UInt64.ofNat (2 ^ 64 - 1)

structure State where
  word : UInt64
  closed : Bool
  refs : Nat
  closedCount : Nat
  deriving DecidableEq

def init : State :=
  { word := 0, closed := false, refs := 0, closedCount := 0 }

/-- Atomic transitions mirroring `process.Rundown` in `process/rundown.go`:
    - `acquire`: CAS `state` (`+1`) while `drainBit` is clear (`closed = false`);
    - `release`: lock-free `state.Add(^uint64(0))` closing `drained` iff the
      result equals `drainBit`;
    - `close`: idempotent `state.Or(drainBit)` closing `drained` iff the prior
      word was `0`. -/
inductive Step : State → State → Prop where
  |
  acquire (s : State) (hopen : s.closed = false) (hbound : s.refs + 1 < maxRefs) :
    Step s
      { s with
        word := s.word + 1, refs := s.refs + 1 }
  |
  release (s : State) (hpos : 0 < s.refs) :
    Step s
      { s with
        word := decWord s.word
        refs := s.refs - 1
        closedCount := s.closedCount + if decWord s.word == drainBit then 1 else 0 }
  |
  close (s : State) :
    Step s
      { s with
        word := s.word ||| drainBit
        closed := true
        closedCount := s.closedCount + if s.word == 0 then 1 else 0 }

inductive Reachable : State → Prop where
  | init : Reachable init
  | step {s s' : State} : Reachable s → Step s s' → Reachable s'

structure Inv (s : State) : Prop where
  refsBound : s.refs < maxRefs
  wordExact : s.word = packWord s.closed s.refs
  closedExact : s.closedCount = if s.closed && (s.refs == 0) then 1 else 0

private theorem uint64_eq_of_toNat {a b : UInt64} (h : a.toNat = b.toNat) : a = b :=
  UInt64.toNat_inj.mp h

private theorem drainBit_toNat : drainBit.toNat = maxRefs := by decide

private theorem packWord_toNat {d : Bool} {n : Nat} (hn : n < maxRefs) :
    (packWord d n).toNat = n + if d then maxRefs else 0 := by
  unfold packWord maxRefs at *
  cases d <;> simp [UInt64.toNat_ofNat] <;> omega

private theorem uint64_add_and_drainBit (x : UInt64) (hx : x < drainBit) :
    (x + drainBit) &&& drainBit = drainBit := by
  unfold drainBit at *; bv_decide

private theorem uint64_or_drainBit_eq_add (x : UInt64) (hx : x < drainBit) :
    x ||| drainBit = x + drainBit := by
  unfold drainBit at *; bv_decide

private theorem uint64_add_or_drainBit (x : UInt64) (hx : x < drainBit) :
    (x + drainBit) ||| drainBit = x + drainBit := by
  unfold drainBit at *; bv_decide

private theorem packWord_true_eq_add {n : Nat} (hn : n < maxRefs) :
    packWord true n = UInt64.ofNat n + drainBit := by
  apply uint64_eq_of_toNat
  rw [packWord_toNat hn, UInt64.toNat_add, drainBit_toNat]
  unfold maxRefs at *; simp; omega

private theorem ofNat_lt_drainBit {n : Nat} (hn : n < maxRefs) : UInt64.ofNat n < drainBit := by
  rw [UInt64.lt_iff_toNat_lt, drainBit_toNat]
  unfold maxRefs at *; simp; omega

private theorem packWord_and_drainBit_true {n : Nat} (hn : n < maxRefs) :
    packWord true n &&& drainBit = drainBit := by
  rw [packWord_true_eq_add hn]
  exact uint64_add_and_drainBit _ (ofNat_lt_drainBit hn)

private theorem packWord_or_drainBit {n : Nat} (hn : n < maxRefs) :
    packWord false n ||| drainBit = packWord true n := by
  rw [packWord_true_eq_add hn]
  simpa [packWord] using uint64_or_drainBit_eq_add _ (ofNat_lt_drainBit hn)

private theorem packWord_or_drainBit_any (d : Bool) {n : Nat} (hn : n < maxRefs) :
    packWord d n ||| drainBit = packWord true n := by
  cases d with
  | false => exact packWord_or_drainBit hn
  | true =>
    rw [packWord_true_eq_add hn]
    exact uint64_add_or_drainBit _ (ofNat_lt_drainBit hn)

private theorem packWord_add_one {n : Nat} (hn : n + 1 < maxRefs) :
    packWord false n + 1 = packWord false (n + 1) := by
  apply uint64_eq_of_toNat
  rw [UInt64.toNat_add, packWord_toNat (by omega), packWord_toNat hn]
  unfold maxRefs at *
  simp [UInt64.toNat_one]
  omega

private theorem decWord_packWord {d : Bool} {n : Nat} (hpos : 0 < n) (hn : n < maxRefs) :
    decWord (packWord d n) = packWord d (n - 1) := by
  apply uint64_eq_of_toNat
  unfold decWord
  rw [UInt64.toNat_add, packWord_toNat hn, packWord_toNat (by omega)]
  unfold maxRefs at *
  cases d <;> simp [UInt64.toNat_ofNat] <;> omega

theorem inv_init : Inv init := by
  refine ⟨by decide, ?_, rfl⟩
  rfl

theorem inv_step {s s' : State} (h : Inv s) (hstep : Step s s') : Inv s' := by
  cases hstep with
  | acquire hopen hbound =>
    refine ⟨hbound, ?_, ?_⟩
    · rw [h.wordExact, hopen, packWord_add_one hbound]
    · simp [hopen, h.closedExact]
  | release hpos =>
    have hbound := h.refsBound
    have hlt : s.refs - 1 < maxRefs := by omega
    have hword' : decWord s.word = packWord s.closed (s.refs - 1) := by
      rw [h.wordExact, decWord_packWord hpos hbound]
    have hprev : s.closedCount = 0 := by
      have := h.closedExact
      have hne : (s.refs == 0) = false := beq_false_of_ne (by omega)
      simp [hne] at this
      exact this
    have heq : (packWord s.closed (s.refs - 1) == drainBit) = (s.closed && (s.refs - 1 == 0)) := by
      cases hd : s.closed with
      | false =>
        simp only [Bool.false_and]
        apply beq_false_of_ne
        intro heq'
        have ht := congrArg UInt64.toNat heq'
        rw [packWord_toNat hlt, drainBit_toNat] at ht
        simp at ht; omega
      | true =>
        simp only [Bool.true_and]
        by_cases h1 : s.refs - 1 = 0
        · simp [h1]; decide
        · have hf : (s.refs - 1 == 0) = false := beq_false_of_ne h1
          rw [hf]
          apply beq_false_of_ne
          intro heq'
          have ht := congrArg UInt64.toNat heq'
          rw [packWord_toNat hlt, drainBit_toNat] at ht
          simp at ht; omega
    refine ⟨hlt, hword', ?_⟩
    dsimp only
    rw [hword', hprev, heq]
    cases (s.closed && (s.refs - 1 == 0)) <;> rfl
  | close =>
    cases hd : s.closed with
    | false =>
      have hprev : s.closedCount = 0 := by simpa [hd] using h.closedExact
      have hzero : (s.word == 0) = (s.refs == 0) := by
        rw [h.wordExact, hd]
        by_cases h0 : s.refs = 0
        · simp [h0, packWord]
        · have hf : (s.refs == 0) = false := beq_false_of_ne h0
          rw [hf]
          apply beq_false_of_ne
          intro heq'
          have ht := congrArg UInt64.toNat heq'
          rw [packWord_toNat h.refsBound] at ht
          simp at ht; exact h0 ht
      refine ⟨h.refsBound, ?_, ?_⟩
      · rw [h.wordExact, hd, packWord_or_drainBit h.refsBound]
      · simp only [Bool.true_and, hprev, hzero]
        cases (s.refs == 0) <;> rfl
    | true =>
      have hnz : (s.word == 0) = false := by
        apply beq_false_of_ne
        intro heq'
        have ht := congrArg UInt64.toNat heq'
        rw [h.wordExact, hd, packWord_toNat h.refsBound] at ht
        unfold maxRefs at ht; simp at ht
      refine ⟨h.refsBound, ?_, ?_⟩
      · rw [h.wordExact, hd, packWord_or_drainBit_any true h.refsBound]
      · simp only [Bool.true_and, hnz, Bool.false_eq_true, ↓reduceIte, Nat.add_zero]
        simpa [hd] using h.closedExact

theorem inv_reachable {s : State} (hr : Reachable s) : Inv s := by
  induction hr with
  | init => exact inv_init
  | step _ hstep ih => exact inv_step ih hstep

/-- `closeDrained` executes at most once in any reachable execution. -/
theorem closed_at_most_once {s : State} (hr : Reachable s) : s.closedCount ≤ 1 := by
  have := (inv_reachable hr).closedExact
  split at this <;> omega

/-- `Done()` is closed iff `Close()` has been called and zero references remain. -/
theorem closed_iff_drained {s : State} (hr : Reachable s) :
    s.closedCount = 1 ↔ s.closed = true ∧ s.refs = 0 := by
  have h := (inv_reachable hr).closedExact
  cases hd : s.closed <;> by_cases hl : s.refs = 0 <;> simp [hd, hl] at h ⊢ <;> omega

/-- Once `Close()` has set `drainBit`, the bit remains set across all
    subsequent `Release()` and `Close()` transitions. -/
theorem drainBit_set_while_closed {s : State} (hr : Reachable s) (hd : s.closed = true) :
    s.word &&& drainBit = drainBit := by
  have h := inv_reachable hr
  rw [h.wordExact, hd, packWord_and_drainBit_true h.refsBound]

/-- Canonical concrete `Rundown.State` corresponding to abstract `(closed, refs)`.
    Used by refinement proofs in `ProcessFormal.Table` and `AmqpFormal.Model`. -/
def ofAbstract (closed : Bool) (refs : Nat) : State :=
  { word := packWord closed refs
    closed := closed
    refs := refs
    closedCount := if closed && (refs == 0) then 1 else 0 }

theorem ofAbstract_init : ofAbstract false 0 = init :=
  rfl

private theorem eq_ofAbstract_of_inv {s : State} (h : Inv s) : s = ofAbstract s.closed s.refs := by
  cases s
  simp only [ofAbstract, State.mk.injEq]
  exact ⟨h.wordExact, trivial, trivial, h.closedExact⟩

theorem step_ofAbstract_acquire {refs : Nat} (hbound : refs + 1 < maxRefs) :
    Step (ofAbstract false refs) (ofAbstract false (refs + 1)) := by
  have hstep := Step.acquire (ofAbstract false refs) rfl hbound
  have hinv :=
    inv_step
      ⟨by
        dsimp [ofAbstract]; omega, rfl, rfl⟩
      hstep
  have heq :
    { ofAbstract false refs with
        word := (ofAbstract false refs).word + 1
        refs := (ofAbstract false refs).refs + 1 } =
      ofAbstract false (refs + 1) := by
    exact eq_ofAbstract_of_inv hinv
  exact heq ▸ hstep

theorem step_ofAbstract_release {closed : Bool} {refs : Nat} (hpos : 0 < refs)
    (hbound : refs < maxRefs) : Step (ofAbstract closed refs) (ofAbstract closed (refs - 1)) := by
  have hstep := Step.release (ofAbstract closed refs) hpos
  have hinv := inv_step ⟨hbound, rfl, rfl⟩ hstep
  have heq :
    { ofAbstract closed refs with
        word := decWord (ofAbstract closed refs).word
        refs := (ofAbstract closed refs).refs - 1
        closedCount :=
          (ofAbstract closed refs).closedCount +
            if decWord (ofAbstract closed refs).word == drainBit then 1 else 0 } =
      ofAbstract closed (refs - 1) := by
    exact eq_ofAbstract_of_inv hinv
  exact heq ▸ hstep

theorem step_ofAbstract_close {closed : Bool} {refs : Nat} (hbound : refs < maxRefs) :
    Step (ofAbstract closed refs) (ofAbstract true refs) := by
  have hstep := Step.close (ofAbstract closed refs)
  have hinv := inv_step ⟨hbound, rfl, rfl⟩ hstep
  have heq := eq_ofAbstract_of_inv hinv
  change _ = ofAbstract true refs at heq
  rw [← heq]
  exact hstep

end ProcessFormal.Rundown
