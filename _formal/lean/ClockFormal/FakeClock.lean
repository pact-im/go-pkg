/-!
Unbounded proofs for a dual-axis synthetic clock: deadlines advance only on a
monotonic axis while delivered timestamps reflect wall time, keeping ticker
phase lattice-aligned and deadlines overflow-safe across arbitrary wall jumps.
-/

namespace ClockFormal.FakeClock

/-- Next monotonic tick deadline: `when + period * (1 + (now - when) / period)`. -/
def nextTickerWhen (whenMono period nowMono : Int) : Int :=
  whenMono + period * (1 + (nowMono - whenMono) / period)

/-- The rescheduled ticker deadline is always strictly after `nowMono`. -/
theorem nextTickerWhen_gt_now (whenMono period nowMono : Int) (hp : 0 < period) :
    nowMono < nextTickerWhen whenMono period nowMono := by
  unfold nextTickerWhen
  have := Int.emod_lt_of_pos (nowMono - whenMono) hp
  have := Int.mul_ediv_add_emod (nowMono - whenMono) period
  grind

/-- The rescheduled ticker deadline is never more than one `period` after `nowMono`. -/
theorem nextTickerWhen_le_now_add_period (whenMono period nowMono : Int) (hp : 0 < period) :
    nextTickerWhen whenMono period nowMono ≤ nowMono + period := by
  unfold nextTickerWhen
  have := Int.emod_nonneg (nowMono - whenMono) (by omega : period ≠ 0)
  have := Int.mul_ediv_add_emod (nowMono - whenMono) period
  grind

/-- Zero phase drift: `nextTickerWhen` stays on the lattice `originMono + k * period`. -/
theorem nextTickerWhen_phase_aligned (originMono whenMono period nowMono : Int)
    (halign : (whenMono - originMono) % period = 0) :
    (nextTickerWhen whenMono period nowMono - originMono) % period = 0 := by
  unfold nextTickerWhen
  have h :
    whenMono + period * (1 + (nowMono - whenMono) / period) - originMono =
      (whenMono - originMono) + period * (1 + (nowMono - whenMono) / period) := by
    omega
  rw [h, Int.add_mul_emod_self_left, halign]

/-- Exact single-period advance when `nowMono = whenMono` (`fakeclock.Next`). -/
theorem nextTickerWhen_exact (whenMono period : Int) :
    nextTickerWhen whenMono period whenMono = whenMono + period := by simp [nextTickerWhen]

/-- Int64 saturating addition for `mono + d`. -/
def maxInt64 : Int :=
  9223372036854775807

def saturatingAdd (mono d : Int) : Int :=
  if d ≤ 0 then mono else if mono > maxInt64 - d then maxInt64 else mono + d

theorem saturatingAdd_bounds (mono d : Int) (hmax : mono ≤ maxInt64) :
    mono ≤ saturatingAdd mono d ∧ saturatingAdd mono d ≤ maxInt64 := by
  unfold saturatingAdd
  grind

theorem saturatingAdd_gt_when_pos_and_room (mono d : Int) (hd : 0 < d) (hroom : mono < maxInt64) :
    mono < saturatingAdd mono d := by
  unfold saturatingAdd
  grind

inductive ItemKind where
  | timer
  | ticker
  deriving DecidableEq

structure Item where
  kind : ItemKind
  active : Bool
  whenMono : Int
  originMono : Int
  period : Int
  ch : Option Int
  deriving DecidableEq

structure State where
  mono : Int
  wall : Int
  items : Nat → Option Item

def setWall (s : State) (w : Int) : State :=
  { s with wall := w }

def addWall (s : State) (dw : Int) : State :=
  { s with wall := s.wall + dw }

def Inv (s : State) : Prop :=
  0 ≤ s.mono ∧
    ∀ id it,
      s.items id = some it →
        (it.active = true → s.mono < it.whenMono) ∧
          (it.kind = .timer → it.active = true → it.ch = none) ∧
          (it.kind = .ticker → it.active = false → it.ch = none) ∧
          (it.kind = .ticker →
            it.active = true → 0 < it.period ∧ (it.whenMono - it.originMono) % it.period = 0)

theorem setWall_preserves_inv (s : State) (w : Int) (h : Inv s) :
    Inv (setWall s w) ∧ (setWall s w).mono = s.mono ∧ (setWall s w).items = s.items :=
  ⟨h, rfl, rfl⟩

theorem addWall_preserves_inv (s : State) (dw : Int) (h : Inv s) :
    Inv (addWall s dw) ∧ (addWall s dw).mono = s.mono ∧ (addWall s dw).items = s.items :=
  ⟨h, rfl, rfl⟩

def advanceItem (newMono newWall : Int) (it : Item) : Item :=
  if it.active && decide (it.whenMono ≤ newMono) then
    let nextCh := it.ch.or (some newWall)
    match it.kind with
    | .timer =>
      { it with
        active := false, ch := nextCh }
    | .ticker =>
      { it with
        active := true
        whenMono := nextTickerWhen it.whenMono it.period newMono
        ch := nextCh }
  else it

def advance (s : State) (d : Int) : State :=
  let newMono := s.mono + d
  let newWall := s.wall + d
  { mono := newMono
    wall := newWall
    items := fun id => (s.items id).map (advanceItem newMono newWall) }

theorem advance_preserves_inv (s : State) (d : Int) (hd : 0 ≤ d) (h : Inv s) :
    Inv (advance s d) := by
  rcases h with ⟨hmono, hitems⟩
  refine
    ⟨by
      dsimp [advance]; omega, ?_⟩
  intro id it' hget
  dsimp [advance] at hget
  cases horig : s.items id with
  | none => simp [horig] at hget
  | some it =>
    simp only [horig, Option.map_some, Option.some.injEq] at hget
    subst hget
    have ⟨_, htmr, htkStop, htkAct⟩ := hitems id it horig
    unfold advanceItem
    split
    · next hdue =>
        cases hkind : it.kind with
        | timer => simp
        | ticker =>
          have hact : it.active = true := by grind
          have ⟨hper, halign⟩ := htkAct hkind hact
          exact
            ⟨fun _ => nextTickerWhen_gt_now _ _ _ hper, by simp, by simp, fun _ _ =>
              ⟨hper, nextTickerWhen_phase_aligned _ _ _ _ halign⟩⟩
    · next hnot =>
        refine ⟨fun hact => ?_, htmr, htkStop, htkAct⟩
        dsimp [advance]
        simp only [hact, Bool.true_and, decide_eq_true_eq] at hnot
        omega

def fnSetItem (f : Nat → Option Item) (id : Nat) (it : Option Item) : Nat → Option Item := fun k =>
  if k = id then it else f k

def init : State :=
  { mono := 0
    wall := 100
    items := fun id =>
      if id = 1 then
        some
          { kind := .timer, active := false, whenMono := 0, originMono := 0, period := 0,
            ch := none }
      else
        if id = 2 then
          some
            { kind := .ticker, active := false, whenMono := 0, originMono := 0, period := 0,
              ch := none }
        else none }

inductive Step : State → State → Prop where
  |
  timerResetImmediate (s : State) (t : Item) (d : Int) (ht : s.items 1 = some t)
    (hk : t.kind = .timer) (hd : d ≤ 0) :
    Step s
      { s with
        items :=
          fnSetItem s.items 1
            (some
              { t with
                active := false, whenMono := s.mono, ch := some s.wall }) }
  |
  timerResetFuture (s : State) (t : Item) (d : Int) (ht : s.items 1 = some t) (hk : t.kind = .timer)
    (hd : 0 < d) :
    Step s
      { s with
        items :=
          fnSetItem s.items 1
            (some
              { t with
                active := true, whenMono := s.mono + d, ch := none }) }
  |
  timerStop (s : State) (t : Item) (ht : s.items 1 = some t) (hk : t.kind = .timer) :
    Step s
      { s with
        items :=
          fnSetItem s.items 1
            (some
              { t with
                active := false, ch := none }) }
  |
  tickerReset (s : State) (t : Item) (d : Int) (ht : s.items 2 = some t) (hk : t.kind = .ticker)
    (hd : 0 < d) :
    Step s
      { s with
        items :=
          fnSetItem s.items 2
            (some
              { t with
                active := true, whenMono := s.mono + d, originMono := s.mono, period := d,
                ch := none }) }
  |
  tickerStop (s : State) (t : Item) (ht : s.items 2 = some t) (hk : t.kind = .ticker) :
    Step s
      { s with
        items :=
          fnSetItem s.items 2
            (some
              { t with
                active := false, ch := none }) }
  |
  recv (s : State) (id : Nat) (it : Item) (hit : s.items id = some it) (hch : it.ch.isSome = true) :
    Step s { s with items := fnSetItem s.items id (some { it with ch := none }) }
  | advance (s : State) (d : Int) (hd : 0 ≤ d) : Step s (ClockFormal.FakeClock.advance s d)
  | nextEvent (s : State) (d : Int) (hd : 0 < d) : Step s (ClockFormal.FakeClock.advance s d)
  | setWall (s : State) (w : Int) : Step s (ClockFormal.FakeClock.setWall s w)
  | addWall (s : State) (dw : Int) : Step s (ClockFormal.FakeClock.addWall s dw)

theorem inv_init : Inv init := by
  refine ⟨Int.le_refl 0, fun id it h => ?_⟩
  dsimp [init] at h
  split at h
  · cases h; simp
  · split at h
    · cases h; simp
    · cases h

theorem step_preserves_inv {s s' : State} (hinv : Inv s) (hstep : Step s s') : Inv s' := by
  cases hstep with
  | timerResetImmediate t d _ hk _ =>
    refine ⟨hinv.1, fun id it h => ?_⟩
    dsimp [fnSetItem] at h
    split at h
    · cases h; simp [hk]
    · exact hinv.2 id it h
  | timerResetFuture t d _ hk hd =>
    refine ⟨hinv.1, fun id it h => ?_⟩
    dsimp [fnSetItem] at h
    split at h
    · cases h
      refine
        ⟨fun _ => by
          dsimp; omega, fun _ _ => rfl, fun h => by simp [hk] at h, fun h => by simp [hk] at h⟩
    · exact hinv.2 id it h
  | timerStop t _ hk =>
    refine ⟨hinv.1, fun id it h => ?_⟩
    dsimp [fnSetItem] at h
    split at h
    · cases h; simp [hk]
    · exact hinv.2 id it h
  | tickerReset t d _ hk hd =>
    refine ⟨hinv.1, fun id it h => ?_⟩
    dsimp [fnSetItem] at h
    split at h
    · cases h
      refine
        ⟨fun _ => by
          dsimp; omega, fun h _ => by simp [hk] at h, (fun _ h => by cases h), fun _ _ =>
          ⟨hd, by
            dsimp
            have : s.mono + d - s.mono = d := by omega
            rw [this, Int.emod_self]⟩⟩
    · exact hinv.2 id it h
  | tickerStop t _ hk =>
    refine ⟨hinv.1, fun id it h => ?_⟩
    dsimp [fnSetItem] at h
    split at h
    · cases h; simp [hk]
    · exact hinv.2 id it h
  | recv id it hit _ =>
    refine ⟨hinv.1, fun k it' h => ?_⟩
    dsimp [fnSetItem] at h
    split at h
    · cases h
      have ⟨h1, _, _, h4⟩ := hinv.2 id it hit
      exact ⟨h1, fun _ _ => rfl, fun _ _ => rfl, h4⟩
    · exact hinv.2 k it' h
  | advance d hd => exact advance_preserves_inv s d hd hinv
  | nextEvent d hd => exact advance_preserves_inv s d (Int.le_of_lt hd) hinv
  | setWall w => exact (setWall_preserves_inv s w hinv).1
  | addWall dw => exact (addWall_preserves_inv s dw hinv).1

end ClockFormal.FakeClock
