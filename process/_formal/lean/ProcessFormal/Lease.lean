/-!
# ProcessFormal.Lease

Machine-checked proof of the 64-bit bit-packed atomic lease protocol in
`process/lease.go` (`drainBit = 1 << 63`, `acquire`, `release`, `startDrain`).

`acquire` runs under `tableCore.mu.RLock` on `EntryRunning` and `startDrain`
runs under `tableCore.mu.Lock` when leaving `EntryRunning`, so `acquire` never
executes after `startDrain` (as proved in `ProcessFormal.Table.running_not_draining`).
Under that exclusion and the 63-bit lease-count bound, this module proves:
- `closed_at_most_once`: `close(r.drained)` executes at most once (no double close);
- `closed_iff_drained`: `r.drained` is closed iff draining has begun and zero
  leases remain;
- `drainBit_set_while_draining`: once `startDrain` runs, `drainBit` remains set
  in the packed atomic word across all subsequent `release` calls.
-/

namespace ProcessFormal.Lease

def drainBit : UInt64 := (1 : UInt64) <<< 63

def maxLeases : Nat := 2 ^ 63

def packWord (draining : Bool) (leases : Nat) : UInt64 :=
  UInt64.ofNat (leases + if draining then maxLeases else 0)

def decWord (w : UInt64) : UInt64 :=
  w + UInt64.ofNat (2 ^ 64 - 1)

structure State where
  word        : UInt64
  draining    : Bool
  leases      : Nat
  closedCount : Nat
  deriving DecidableEq

def init : State :=
  { word := 0, draining := false, leases := 0, closedCount := 0 }

/-- Atomic transitions mirroring `activeRun` in `process/lease.go`:
    - `acquire`: wait-free `state.Add(1)` while `draining = false`;
    - `release`: lock-free `state.Add(^uint64(0))` closing `drained` iff the
      result equals `drainBit`;
    - `startDrain`: single-shot `state.Or(drainBit)` closing `drained` iff the
      prior word was `0`. -/
inductive Step : State → State → Prop where
  | acquire (s : State)
      (hopen : s.draining = false)
      (hbound : s.leases + 1 < maxLeases) :
      Step s { s with word := s.word + 1, leases := s.leases + 1 }

  | release (s : State)
      (hpos : 0 < s.leases) :
      Step s { s with
        word        := decWord s.word
        leases      := s.leases - 1
        closedCount := s.closedCount + if decWord s.word == drainBit then 1 else 0 }

  | startDrain (s : State)
      (hfirst : s.draining = false) :
      Step s { s with
        word        := s.word ||| drainBit
        draining    := true
        closedCount := s.closedCount + if s.word == 0 then 1 else 0 }

inductive Reachable : State → Prop where
  | init : Reachable init
  | step {s s' : State} : Reachable s → Step s s' → Reachable s'

structure Inv (s : State) : Prop where
  leasesBound : s.leases < maxLeases
  wordExact   : s.word = packWord s.draining s.leases
  closedExact : s.closedCount = if s.draining && (s.leases == 0) then 1 else 0

private theorem uint64_eq_of_toNat {a b : UInt64} (h : a.toNat = b.toNat) : a = b :=
  UInt64.toNat_inj.mp h

private theorem drainBit_toNat : drainBit.toNat = maxLeases := by
  decide

private theorem packWord_toNat {d : Bool} {n : Nat} (hn : n < maxLeases) :
    (packWord d n).toNat = n + if d then maxLeases else 0 := by
  unfold packWord maxLeases at *
  cases d <;> simp [UInt64.toNat_ofNat] <;> omega

private theorem packWord_and_drainBit_true {n : Nat} (hn : n < maxLeases) :
    packWord true n &&& drainBit = drainBit := by
  apply uint64_eq_of_toNat
  rw [UInt64.toNat_and, packWord_toNat hn, drainBit_toNat]
  simp only [↓reduceIte]
  unfold maxLeases at *
  exact Nat.eq_of_testBit_eq fun i => by
    simp only [Nat.testBit_and, Nat.testBit_two_pow]
    by_cases hi : 63 = i
    · subst hi
      have hbit : (n + 2 ^ 63).testBit 63 = true := by
        rw [Nat.testBit_eq_decide_div_mod_eq]
        have : (n + 2 ^ 63) / 2 ^ 63 = 1 := by omega
        simp [this]
      simp [hbit]
    · simp [hi]

private theorem packWord_or_drainBit {n : Nat} (hn : n < maxLeases) :
    packWord false n ||| drainBit = packWord true n := by
  apply uint64_eq_of_toNat
  rw [UInt64.toNat_or, packWord_toNat hn, packWord_toNat hn, drainBit_toNat]
  simp only [Bool.false_eq_true, ↓reduceIte, Nat.add_zero]
  unfold maxLeases at *
  exact Nat.eq_of_testBit_eq fun i => by
    simp only [Nat.testBit_or, Nat.testBit_two_pow]
    by_cases hi : 63 = i
    · subst hi
      have hbit : (n + 2 ^ 63).testBit 63 = true := by
        rw [Nat.testBit_eq_decide_div_mod_eq]
        have : (n + 2 ^ 63) / 2 ^ 63 = 1 := by omega
        simp [this]
      simp [hbit]
    · simp only [hi, decide_false, Bool.or_false]
      rw [Nat.testBit_eq_decide_div_mod_eq, Nat.testBit_eq_decide_div_mod_eq]
      by_cases hlt : i < 63
      · have hdiv : 2 ^ 63 = 2 ^ i * 2 ^ (63 - i) := by
          rw [← Nat.pow_add]; congr 1; omega
        have hpos : 0 < 2 ^ i := Nat.two_pow_pos i
        have h1 : (n + 2 ^ 63) / 2 ^ i = n / 2 ^ i + 2 ^ (63 - i) := by
          rw [hdiv, Nat.add_mul_div_left _ _ hpos]
        have h2 : 2 ^ (63 - i) % 2 = 0 := by
          have hk : 63 - i = (62 - i) + 1 := by omega
          rw [hk, Nat.pow_succ]; omega
        rw [h1, Nat.add_mod, h2, Nat.add_zero, Nat.mod_mod]
      · have hgt : 2 ^ 63 * 2 ≤ 2 ^ i := by
          have : 64 ≤ i := by omega
          calc 2 ^ 63 * 2 = 2 ^ 64 := by decide
            _ ≤ 2 ^ i := Nat.pow_le_pow_right (by decide) this
        have hzero1 : n / 2 ^ i = 0 := Nat.div_eq_of_lt (by omega)
        have hzero2 : (n + 2 ^ 63) / 2 ^ i = 0 := Nat.div_eq_of_lt (by omega)
        simp [hzero1, hzero2]

private theorem packWord_add_one {n : Nat} (hn : n + 1 < maxLeases) :
    packWord false n + 1 = packWord false (n + 1) := by
  apply uint64_eq_of_toNat
  rw [UInt64.toNat_add, packWord_toNat (by omega), packWord_toNat hn]
  unfold maxLeases at *
  simp [UInt64.toNat_one]
  omega

private theorem decWord_packWord {d : Bool} {n : Nat} (hpos : 0 < n) (hn : n < maxLeases) :
    decWord (packWord d n) = packWord d (n - 1) := by
  apply uint64_eq_of_toNat
  unfold decWord
  rw [UInt64.toNat_add, packWord_toNat hn, packWord_toNat (by omega)]
  unfold maxLeases at *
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
    have hbound := h.leasesBound
    have hlt : s.leases - 1 < maxLeases := by omega
    have hword' : decWord s.word = packWord s.draining (s.leases - 1) := by
      rw [h.wordExact, decWord_packWord hpos hbound]
    have hprev : s.closedCount = 0 := by
      have := h.closedExact
      have hne : (s.leases == 0) = false := beq_false_of_ne (by omega)
      simp [hne] at this
      exact this
    have heq : (packWord s.draining (s.leases - 1) == drainBit) = (s.draining && (s.leases - 1 == 0)) := by
      cases hd : s.draining with
      | false =>
        simp only [Bool.false_and]
        apply beq_false_of_ne
        intro heq'
        have ht := congrArg UInt64.toNat heq'
        rw [packWord_toNat hlt, drainBit_toNat] at ht
        simp at ht; omega
      | true =>
        simp only [Bool.true_and]
        by_cases h1 : s.leases - 1 = 0
        · simp [h1]; decide
        · have hf : (s.leases - 1 == 0) = false := beq_false_of_ne h1
          rw [hf]
          apply beq_false_of_ne
          intro heq'
          have ht := congrArg UInt64.toNat heq'
          rw [packWord_toNat hlt, drainBit_toNat] at ht
          simp at ht; omega
    refine ⟨hlt, hword', ?_⟩
    dsimp only
    rw [hword', hprev, heq]
    cases (s.draining && (s.leases - 1 == 0)) <;> rfl
  | startDrain hfirst =>
    have hprev : s.closedCount = 0 := by
      simpa [hfirst] using h.closedExact
    have hzero : (s.word == 0) = (s.leases == 0) := by
      rw [h.wordExact, hfirst]
      by_cases h0 : s.leases = 0
      · simp [h0, packWord]
      · have hf : (s.leases == 0) = false := beq_false_of_ne h0
        rw [hf]
        apply beq_false_of_ne
        intro heq'
        have ht := congrArg UInt64.toNat heq'
        rw [packWord_toNat h.leasesBound] at ht
        simp at ht; exact h0 ht
    refine ⟨h.leasesBound, ?_, ?_⟩
    · rw [h.wordExact, hfirst, packWord_or_drainBit h.leasesBound]
    · simp only [Bool.true_and, hprev, hzero]
      cases (s.leases == 0) <;> rfl

theorem inv_reachable {s : State} (hr : Reachable s) : Inv s := by
  induction hr with
  | init => exact inv_init
  | step _ hstep ih => exact inv_step ih hstep

/-- `close(r.drained)` executes at most once in any reachable execution. -/
theorem closed_at_most_once {s : State} (hr : Reachable s) : s.closedCount ≤ 1 := by
  have := (inv_reachable hr).closedExact
  split at this <;> omega

/-- `r.drained` is closed iff draining has started and zero leases remain. -/
theorem closed_iff_drained {s : State} (hr : Reachable s) :
    s.closedCount = 1 ↔ s.draining = true ∧ s.leases = 0 := by
  have h := (inv_reachable hr).closedExact
  cases hd : s.draining <;> by_cases hl : s.leases = 0 <;> simp [hd, hl] at h ⊢ <;> omega

/-- Once `startDrain` has set `drainBit`, the bit remains set across all
    subsequent `release` transitions. -/
theorem drainBit_set_while_draining {s : State} (hr : Reachable s) (hd : s.draining = true) :
    s.word &&& drainBit = drainBit := by
  have h := inv_reachable hr
  rw [h.wordExact, hd, packWord_and_drainBit_true h.leasesBound]

end ProcessFormal.Lease
