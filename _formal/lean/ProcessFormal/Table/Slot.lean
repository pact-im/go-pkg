import ProcessFormal.Table.Model

/-!
Tracks active operations and per-key references via exact finite cardinality
witnesses (`CardOf`) so ghost-slot GC never evicts a referenced key and
shutdown waits until every lock holder has exited.
-/

namespace ProcessFormal.Table

open Formal.Common

@[grind]
def isActiveOp (s : State) : LockOwner → Prop
  | .thread tid => (s.threads tid).holdsLock.isSome
  | .watcher g => HasSome (s.watchers g) (fun w => w.holdsLock = true)

@[grind]
def holdsRef (s : State) (k : Nat) : LockOwner → Prop
  | .thread tid => s.threads tid = .waitLock k ∨ (s.threads tid).holdsLock = some k
  | .watcher g =>
    HasSome (s.runs g) (fun r => r.key = k ∧ HasSome (s.watchers g) (fun w => w.pastWaiting = true))

@[grind .]
theorem putOrGC_cases (slots : Nat → Option SlotRec) (k k' : Nat) (sl : SlotRec) :
    (k' ≠ k ∧ putOrGC slots k sl k' = slots k') ∨
      (k' = k ∧
        ((sl.refs = 0 ∧ sl.state = .absent ∧ putOrGC slots k sl k' = none) ∨
          (¬(sl.refs = 0 ∧ sl.state = .absent) ∧ putOrGC slots k sl k' = some sl))) := by
  by_cases hk : k' = k
  · subst hk; right; refine ⟨rfl, ?_⟩
    simp only [putOrGC]; split
    · rename_i hc; simp only [Bool.and_eq_true, beq_iff_eq] at hc
      left; exact ⟨hc.1, hc.2, by simp [fnSet]⟩
    · rename_i hc; right; refine ⟨fun ⟨h1, h2⟩ => hc (by simp [h1, h2]), by simp [fnSet]⟩
  · left;
    exact
      ⟨hk, by
        simp only [putOrGC]; split <;> simp [fnSet, hk]⟩

structure Inv (s : State) : Prop where
  runsBounded : ∀ g r, s.runs g = some r → g < s.nextGen
  watchersBounded :
    ∀ g w, s.watchers g = some w → g < s.nextGen ∧ HasSome (s.runs g) (fun _ => True)
  activeCount : CardOf (isActiveOp s) s.activeOps
  slotRefCount : ∀ k sl, s.slots k = some sl → CardOf (holdsRef s k) sl.refs
  refImpliesSlot : ∀ k o, holdsRef s k o → s.slots k ≠ none
  aliveMatchesSlot :
    ∀ g r,
      s.runs g = some r →
        r.alive = true →
        HasSome (s.slots r.key)
          (fun sl =>
            sl.runGen = some g ∧
              (sl.state = .starting ∨ sl.state = .running ∨ sl.state = .stopping))
  stoppedDropInst :
    ∀ k sl,
      s.slots k = some sl →
        (sl.state = .absent ∨ sl.state = .stopped) → sl.hasInst = false ∧ sl.runGen = none
  activeSlotHasRun :
    ∀ k sl,
      s.slots k = some sl →
        (sl.state = .starting ∨ sl.state = .running ∨ sl.state = .stopping) →
        sl.hasInst = true ∧ HasSome sl.runGen (fun g => HasSome (s.runs g) (fun r => r.key = k))
  prevStateValid : ∀ k sl, s.slots k = some sl → sl.prevState = .absent ∨ sl.prevState = .stopped
  noGhostSlots : ∀ k sl, s.slots k = some sl → sl.state = .absent → 0 < sl.refs
  idleIsClean :
    s.phase = .idle →
      (∀ k, s.slots k = none) ∧ s.activeOps = 0 ∧ (∀ g r, s.runs g = some r → r.alive = false)
  lockOwnerMatches :
    (∀ k sl t,
        s.slots k = some sl → sl.lockedBy = some (.thread t) → (s.threads t).holdsLock = some k) ∧
      (∀ k sl g,
        s.slots k = some sl →
          sl.lockedBy = some (.watcher g) →
          HasSome (s.runs g)
            (fun r => r.key = k ∧ HasSome (s.watchers g) (fun w => w.holdsLock = true)))
  slotLockExclusive :
    (∀ t k,
        (s.threads t).holdsLock = some k →
          HasSome (s.slots k) (fun sl => sl.lockedBy = some (.thread t))) ∧
      (∀ g r w,
        s.runs g = some r →
          s.watchers g = some w →
          w.holdsLock = true → HasSome (s.slots r.key) (fun sl => sl.lockedBy = some (.watcher g)))
  threadStarting :
    ∀ t k g,
      s.threads t = .starting k g →
        HasSome (s.slots k)
            (fun sl => sl.state = .starting ∧ sl.runGen = some g ∧ sl.lockedBy = some (.thread t)) ∧
          HasSome (s.runs g)
            (fun r =>
              r.key = k ∧
                r.alive = true ∧
                r.explicitStop = false ∧ r.draining = false ∧ s.onExitCount g = 0) ∧
          s.watchers g = none
  threadStopping :
    ∀ t k g rem,
      (s.threads t = .draining k g rem ∨ s.threads t = .stoppingProc k g rem) →
        HasSome (s.slots k)
            (fun sl => sl.state = .stopping ∧ sl.runGen = some g ∧ sl.lockedBy = some (.thread t)) ∧
          HasSome (s.runs g) (fun r => r.key = k ∧ r.explicitStop = true ∧ r.draining = true)
  watcherPastWaitDead :
    ∀ g w, s.watchers g = some w → w ≠ .waitingProc → HasSome (s.runs g) (fun r => r.alive = false)
  slotRunningNotExplicit :
    ∀ k sl g,
      s.slots k = some sl →
        sl.state = .running →
        sl.runGen = some g →
        HasSome (s.runs g)
          (fun r => r.explicitStop = false ∧ r.draining = false ∧ s.onExitCount g = 0)
  onExitExact :
    ∀ g r, s.runs g = some r → s.onExitCount g ≤ 1 ∧ (r.explicitStop = true → s.onExitCount g = 0)
  watcherInOnExit :
    ∀ g,
      s.watchers g = some .inOnExit →
        HasSome (s.runs g)
          (fun r =>
            HasSome (s.slots r.key)
              (fun sl =>
                sl.lockedBy = some (.watcher g) ∧
                  sl.state = .stopped ∧ sl.runGen = none ∧ sl.hasInst = false))

theorem inv_init : Inv init := by
  constructor
  all_goals try (simp [init]; done)
  · exact
      CardOf.empty (fun o => by cases o <;> simp [isActiveOp, init, ThreadOp.holdsLock, HasSome])
  · intro k o ho; cases o <;> simp [holdsRef, init, ThreadOp.holdsLock, HasSome] at ho
  · refine
      ⟨by
        intro t k ht; simp [init, ThreadOp.holdsLock] at ht, by simp [init]⟩

theorem run_none_at_nextGen {s : State} (h : Inv s) : s.runs s.nextGen = none := by
  cases hr : s.runs s.nextGen with
  | none => rfl
  | some r =>
    have := h.runsBounded s.nextGen r hr; omega

theorem watcher_none_at_nextGen {s : State} (h : Inv s) : s.watchers s.nextGen = none := by
  cases hw : s.watchers s.nextGen with
  | none => rfl
  | some w =>
    have := (h.watchersBounded s.nextGen w hw).1; omega

theorem activeOps_zero_no_lock {s : State} (h : Inv s) (ha : s.activeOps = 0) {k : Nat}
    {sl : SlotRec} (hsl : s.slots k = some sl) : sl.lockedBy = none := by
  have hzero : CardOf (isActiveOp s) 0 := ha ▸ h.activeCount
  cases hlb : sl.lockedBy with
  | none => rfl
  | some o =>
    exfalso; apply hzero.not_of_zero o
    cases o with
    | thread t =>
      have := h.lockOwnerMatches.1 k sl t hsl hlb; simp [isActiveOp, this]
    | watcher g =>
      have hm := h.lockOwnerMatches.2 k sl g hsl hlb
      cases hr : s.runs g with
      | none => simp [hr, HasSome] at hm
      | some r =>
        simp [hr, HasSome] at hm; exact hm.2

theorem activeOps_zero_no_watcher {s : State} (h : Inv s) (ha : s.activeOps = 0) {g : Nat}
    {w : WatcherStage} (hw : s.watchers g = some w) (hl : w.holdsLock = true) : False :=
  (ha ▸ h.activeCount).not_of_zero (.watcher g) (by simp [isActiveOp, hw, HasSome, hl])

private theorem slotRef_remove {s s' : State} (h : Inv s) {k0 : Nat} {sl0 slNew : SlotRec}
    {x : LockOwner} (hsl : s.slots k0 = some sl0) (hslots : s'.slots = putOrGC s.slots k0 slNew)
    (hrefs : slNew.refs = sl0.refs - 1) (hx : holdsRef s k0 x)
    (hiff0 : ∀ o, holdsRef s' k0 o ↔ holdsRef s k0 o ∧ o ≠ x)
    (hiffNe : ∀ k', k' ≠ k0 → ∀ o, holdsRef s k' o ↔ holdsRef s' k' o) :
    (∀ k sl, s'.slots k = some sl → CardOf (holdsRef s' k) sl.refs) ∧
      (∀ k o, holdsRef s' k o → s'.slots k ≠ none) := by
  have hc0 : CardOf (holdsRef s' k0) slNew.refs :=
    hrefs ▸ (h.slotRefCount k0 sl0 hsl).remove hx hiff0
  constructor
  · intro k sl hsl'
    rw [hslots] at hsl'
    by_cases hk : k = k0
    · subst hk; have ⟨rfl, _⟩ : sl = slNew ∧ ¬(slNew.refs = 0 ∧ slNew.state = .absent) := by grind
      exact hc0
    · exact (h.slotRefCount k sl (by grind)).congr (hiffNe k hk)
  · intro k o ho
    rw [hslots]
    by_cases hk : k = k0
    · subst hk; have hpos : 0 < slNew.refs := hc0.pos_of_mem ho; grind
    · have := h.refImpliesSlot k o ((hiffNe k hk o).mpr ho); grind

private theorem slotRef_unchanged_gc {s s' : State} (h : Inv s) {k0 : Nat} {sl0 slNew : SlotRec}
    (hsl : s.slots k0 = some sl0) (hslots : s'.slots = putOrGC s.slots k0 slNew)
    (hrefs : slNew.refs = sl0.refs) (hsame : ∀ k o, holdsRef s k o ↔ holdsRef s' k o) :
    (∀ k sl, s'.slots k = some sl → CardOf (holdsRef s' k) sl.refs) ∧
      (∀ k o, holdsRef s' k o → s'.slots k ≠ none) := by
  have hc0 : CardOf (holdsRef s' k0) slNew.refs :=
    hrefs ▸ (h.slotRefCount k0 sl0 hsl).congr (hsame k0)
  constructor
  · intro k sl hsl'
    rw [hslots] at hsl'
    by_cases hk : k = k0
    · subst hk; have : sl = slNew := by grind
      subst this; exact hc0
    · exact (h.slotRefCount k sl (by grind)).congr (hsame k)
  · intro k o ho
    rw [hslots]
    by_cases hk : k = k0
    · subst hk; have hpos : 0 < slNew.refs := hc0.pos_of_mem ho; grind
    · have := h.refImpliesSlot k o ((hsame k o).mpr ho); grind

private theorem slotRef_same {s s' : State} (h : Inv s)
    (hslots : ∀ k sl, s'.slots k = some sl → ∃ sl0, s.slots k = some sl0 ∧ sl0.refs = sl.refs)
    (hnonnone : ∀ k, s.slots k ≠ none → s'.slots k ≠ none)
    (hsame : ∀ k o, holdsRef s k o ↔ holdsRef s' k o) :
    (∀ k sl, s'.slots k = some sl → CardOf (holdsRef s' k) sl.refs) ∧
      (∀ k o, holdsRef s' k o → s'.slots k ≠ none) :=
  ⟨fun k sl hsl' => by
    have ⟨sl0, hsl0, hrefs⟩ := hslots k sl hsl'
    exact hrefs ▸ (h.slotRefCount k sl0 hsl0).congr (hsame k), fun k o ho =>
    hnonnone k (h.refImpliesSlot k o ((hsame k o).mpr ho))⟩

theorem step_activeCount {s s' : State} (h : Inv s) (hstep : Step s s') :
    CardOf (isActiveOp s') s'.activeOps := by
  have hwn := watcher_none_at_nextGen h
  have hts := h.threadStarting
  cases hstep with
  | editAcquireOk tid _ _ ht _ _ _ =>
    exact h.activeCount.insert (x := .thread tid) (by grind) (fun o => by cases o <;> grind)
  | editRelease tid _ _ ht _ =>
    exact h.activeCount.remove (x := .thread tid) (by grind) (fun o => by cases o <;> grind)
  | watcherAcquireClaim g _ _ _ hw _ _ _ _ _ =>
    exact h.activeCount.insert (x := .watcher g) (by grind) (fun o => by cases o <;> grind)
  | watcherFinishOnExit g _ _ _ _ hw _ =>
    exact h.activeCount.remove (x := .watcher g) (by grind) (fun o => by cases o <;> grind)
  | entryStartOk tid k g _ ht _ =>
    have := (hts tid k g ht).2.2
    exact h.activeCount.congr (fun o => by cases o <;> grind)
  | _ => exact h.activeCount.congr (fun o => by cases o <;> grind)

theorem step_slotRefCount {s s' : State} (h : Inv s) (hstep : Step s s') :
    (∀ k sl, s'.slots k = some sl → CardOf (holdsRef s' k) sl.refs) ∧
      (∀ k o, holdsRef s' k o → s'.slots k ≠ none) := by
  have hrc := h.slotRefCount
  have hri := h.refImpliesSlot
  have hts := h.threadStarting
  have hrn := run_none_at_nextGen h
  have hwn := watcher_none_at_nextGen h
  cases hstep with
  | editEnterWait tid k0 ht
    _ =>
    have hne :
      ∀ k',
        k' ≠ k0 →
          ∀ o,
            holdsRef s k' o ↔
              holdsRef
                { s with
                  slots :=
                    fnSet s.slots k0
                      (some
                        { (s.slots k0).getD emptySlot with
                          refs := ((s.slots k0).getD emptySlot).refs + 1 })
                  threads := fnSet s.threads tid (.waitLock k0) }
                k' o :=
      fun k' hnk o => by cases o <;> grind
    refine ⟨fun k sl hsl' => ?_, fun k o ho => ?_⟩
    · by_cases hk : k = k0
      · subst hk
        cases h0 : s.slots k with
        | none =>
          have : sl = { emptySlot with refs := 1 } := by grind
          subst this
          exact
            (CardOf.singleton (.thread tid)).congr
              (fun o => by
                cases o with
                | thread t =>
                  by_cases hte : t = tid
                  · subst hte; simp [holdsRef, fnSet, ThreadOp.holdsLock]
                  · exact
                      ⟨fun h1 => absurd (LockOwner.thread.inj h1) hte, fun ho =>
                        absurd h0 (hri k (.thread t) (by grind))⟩
                | watcher g =>
                  exact
                    ⟨fun h1 => (by cases h1), fun ho => absurd h0 (hri k (.watcher g) (by grind))⟩)
        | some sl0 =>
          have : sl = { sl0 with refs := sl0.refs + 1 } := by grind
          subst this
          exact (hrc k sl0 h0).insert (x := .thread tid) (by grind) (fun o => by cases o <;> grind)
      · exact (hrc k sl (by grind)).congr (hne k hk)
    · by_cases hk : k = k0
      · subst hk; simp [fnSet]
      · have := hri k o ((hne k hk o).mpr ho); grind
  | editWaitAbort tid k0 sl0 ht hsl =>
    exact
      slotRef_remove h hsl rfl rfl (x := .thread tid) (by grind) (fun o => by cases o <;> grind)
        (fun k' hnk o => by cases o <;> grind)
  | editRelease tid k0 sl0 ht hsl =>
    exact
      slotRef_remove h hsl rfl rfl (x := .thread tid) (by grind) (fun o => by cases o <;> grind)
        (fun k' hnk o => by cases o <;> grind)
  | watcherWakeClaim g0 r0 sl0 hr hw _ _ hsl _
    _ =>
    have hne :
      ∀ k',
        k' ≠ r0.key →
          ∀ o,
            holdsRef s k' o ↔
              holdsRef
                { s with
                  slots := fnSet s.slots r0.key (some { sl0 with refs := sl0.refs + 1 }),
                  watchers := fnSet s.watchers g0 (some .waitLock) }
                k' o :=
      fun k' hnk o => by cases o <;> grind
    refine ⟨fun k sl hsl' => ?_, fun k o ho => ?_⟩
    · by_cases hk : k = r0.key
      · subst hk; have : sl = { sl0 with refs := sl0.refs + 1 } := by grind
        subst this
        exact
          (hrc r0.key sl0 hsl).insert (x := .watcher g0) (by grind) (fun o => by cases o <;> grind)
      · exact (hrc k sl (by grind)).congr (hne k hk)
    · by_cases hk : k = r0.key
      · subst hk; simp [fnSet]
      · have := hri k o ((hne k hk o).mpr ho); grind
  | watcherAcquireSkip g0 r0 sl0 hr hw hsl _ _
  | watcherAbortClose g0 r0 sl0 hr hw _ hsl =>
    exact
      slotRef_remove h hsl rfl rfl (x := .watcher g0) (by grind) (fun o => by cases o <;> grind)
        (fun k' hnk o => by cases o <;> grind)
  | watcherFinishOnExit g0 _ r0 sl0 hr hw hsl =>
    exact
      slotRef_remove h hsl rfl rfl (x := .watcher g0) (by grind) (fun o => by cases o <;> grind)
        (fun k' hnk o => by cases o <;> grind)
  | shutdownStopSlot k0 g0 sl0 r0 _ _ hsl _ _ hr =>
    exact slotRef_unchanged_gc h hsl rfl rfl (fun k o => by cases o <;> grind)
  | shutdownClearStopped k0 sl0 _ _ hsl _ =>
    exact slotRef_unchanged_gc h hsl rfl rfl (fun k o => by cases o <;> grind)
  | entryStartOk tid0 k0 g0 sl0 ht0
    hsl0 =>
    have := (hts tid0 k0 g0 ht0).2.2
    exact
      slotRef_same h
        (fun k sl hsl' => if hk : k = k0 then ⟨sl0, by grind, by grind⟩ else ⟨sl, by grind, rfl⟩)
        (fun k hne => by grind) (fun k o => by cases o <;> grind)
  | runOpen
  | runBeginClose
  | runFinishClose
  | entryDrainDone
  | acquireLease
  | releaseLease
  | procSelfExit
  | watcherWakeSkip =>
    exact
      slotRef_same h (fun k sl hsl' => ⟨sl, hsl', rfl⟩) (fun _ hne => hne)
        (fun k o => by cases o <;> grind)
  | editAcquireOk _ k0 sl0 _ _ hsl0 _
  | entryPutStopped _ k0 sl0 _ hsl0 _
  | entryStartBegin _ k0 sl0 _ hsl0 _
  | entryStartFail _ k0 _ sl0 _ _ hsl0 _
  | entryStopBegin _ k0 _ _ sl0 _ _ hsl0 _ _ _
  | entryStopFinish _ k0 _ _ sl0 _ _ hsl0 _
  | entryRemoveStopped _ k0 sl0 _ hsl0 _ =>
    exact
      slotRef_same h
        (fun k sl hsl' => if hk : k = k0 then ⟨sl0, by grind, by grind⟩ else ⟨sl, by grind, rfl⟩)
        (fun k hne => by grind) (fun k o => by cases o <;> grind)
  | watcherAcquireClaim g0 r0 sl0 _ _ hsl0 _ _ _ _ =>
    exact
      slotRef_same h
        (fun k sl hsl' =>
          if hk : k = r0.key then ⟨sl0, by grind, by grind⟩ else ⟨sl, by grind, rfl⟩)
        (fun k hne => by grind) (fun k o => by cases o <;> grind)

theorem step_noGhostSlots {s s' : State} (h : Inv s) (hstep : Step s s') :
    ∀ k sl, s'.slots k = some sl → sl.state = .absent → 0 < sl.refs := by
  have := h.noGhostSlots
  have hpos : ∀ k sl o, s.slots k = some sl → holdsRef s k o → 0 < sl.refs := fun k sl o hsl ho =>
    (h.slotRefCount k sl hsl).pos_of_mem ho
  cases hstep with
  | editEnterWait _ k0 _ _ => cases h0 : s.slots k0 <;> grind
  | entryStartFail tid k _ sl0 _ ht hsl _ =>
    have : 0 < sl0.refs := hpos k sl0 (.thread tid) hsl (by grind); grind
  | entryStopFinish tid k _ _ sl0 _ ht hsl _ =>
    have : 0 < sl0.refs := hpos k sl0 (.thread tid) hsl (by grind); grind
  | entryRemoveStopped tid k sl0 ht hsl _ =>
    have : 0 < sl0.refs := hpos k sl0 (.thread tid) hsl (by grind); grind
  | _ => grind

theorem step_idleIsClean {s s' : State} (h : Inv s) (hstep : Step s s') :
    s'.phase = .idle →
      (∀ k, s'.slots k = none) ∧
        s'.activeOps = 0 ∧ (∀ g r, s'.runs g = some r → r.alive = false) := by
  have := h.idleIsClean
  cases hstep with
  | runFinishClose =>
    refine fun _ => ⟨by assumption, by assumption, fun g r hr => ?_⟩
    cases ha : r.alive with
    | false => rfl
    | true =>
      have := h.aliveMatchesSlot g r hr ha; grind
  | editEnterWait _ k0 _ _ => cases h0 : s.slots k0 <;> grind
  | _ => grind

theorem step_lockOwnerMatches {s s' : State} (h : Inv s) (hstep : Step s s') :
    (∀ k sl t,
        s'.slots k = some sl → sl.lockedBy = some (.thread t) → (s'.threads t).holdsLock = some k) ∧
      (∀ k sl g,
        s'.slots k = some sl →
          sl.lockedBy = some (.watcher g) →
          HasSome (s'.runs g)
            (fun r => r.key = k ∧ HasSome (s'.watchers g) (fun w => w.holdsLock = true))) := by
  have := h.lockOwnerMatches
  cases hstep with
  | shutdownStopSlot _ _ sl0 _ _ ha hsl _ _ _
  | shutdownClearStopped _ sl0 _ ha hsl _ =>
    have := activeOps_zero_no_lock h ha hsl; grind
  | editEnterWait _ k0 _ _ => cases h0 : s.slots k0 <;> grind
  | entryStartBegin _ k0 sl0 _ hsl0
    _ =>
    refine ⟨by grind, fun k sl g hsl hlb => ?_⟩
    have hm :
      HasSome (s.runs g)
        (fun r => r.key = k ∧ HasSome (s.watchers g) (fun w => w.holdsLock = true)) := by
      by_cases hk : k = k0
      · subst hk; exact h.lockOwnerMatches.2 k sl0 g hsl0 (by grind)
      · exact h.lockOwnerMatches.2 k sl g (by grind) hlb
    cases hr : s.runs g with
    | none => simp [hr, HasSome] at hm
    | some r =>
      have := h.runsBounded g r hr; grind
  | entryStartOk tid k0 g0 sl0 ht
    hsl0 =>
    have hw0 := (h.threadStarting tid k0 g0 ht).2.2
    refine ⟨by grind, fun k' sl' g' hsl' hlb' => ?_⟩
    have hm :
      HasSome (s.runs g')
        (fun r => r.key = k' ∧ HasSome (s.watchers g') (fun w => w.holdsLock = true)) := by
      by_cases hk : k' = k0
      · subst hk; exact h.lockOwnerMatches.2 k' sl0 g' hsl0 (by grind)
      · exact h.lockOwnerMatches.2 k' sl' g' (by grind) hlb'
    cases hr : s.runs g' with
    | none => simp [hr, HasSome] at hm
    | some r =>
      cases hwg : s.watchers g' with
      | none => simp [hr, hwg, HasSome] at hm
      | some w =>
        simp [hr, hwg, HasSome] at hm; grind
  | _ => grind

theorem step_slotLockExclusive {s s' : State} (h : Inv s) (hstep : Step s s')
    (hri' : ∀ k o, holdsRef s' k o → s'.slots k ≠ none) :
    (∀ t k,
        (s'.threads t).holdsLock = some k →
          HasSome (s'.slots k) (fun sl => sl.lockedBy = some (.thread t))) ∧
      (∀ g r w,
        s'.runs g = some r →
          s'.watchers g = some w →
          w.holdsLock = true →
          HasSome (s'.slots r.key) (fun sl => sl.lockedBy = some (.watcher g))) := by
  have hle := h.slotLockExclusive
  constructor
  · intro t k ht'
    have hnn : s'.slots k ≠ none := hri' k (.thread t) (by grind)
    cases hstep with
    | shutdownStopSlot _ _ sl0 _ _ ha hsl _ _ _
    | shutdownClearStopped _ sl0 _ ha hsl _ =>
      have := activeOps_zero_no_lock h ha hsl; grind
    | editEnterWait _ k0 _ _ => cases h0 : s.slots k0 <;> grind
    | editRelease tid k0 _ ht _ =>
      have : t ≠ tid := by grind
      have := hle.1 tid k0 (by grind)
      have := hle.1 t k (by grind)
      grind
    | watcherFinishOnExit g0 _ r0 _ hr hw
      _ =>
      have := hle.2 g0 r0 .inOnExit hr hw rfl
      have := hle.1 t k (by grind)
      grind
    | _ => grind
  · intro g r w hr hw hwl
    have hpw : w.pastWaiting = true := by
      cases w <;> simp [WatcherStage.holdsLock] at hwl <;> decide
    have hnn : s'.slots r.key ≠ none :=
      hri' r.key (.watcher g) (by simp [holdsRef, hr, hw, HasSome, hpw])
    cases hstep with
    | shutdownStopSlot _ _ sl0 _ _ ha hsl _ _ _
    | shutdownClearStopped _ sl0 _ ha hsl _ =>
      have := activeOps_zero_no_lock h ha hsl; grind
    | editEnterWait _ k0 _ _ => cases h0 : s.slots k0 <;> grind
    | editRelease tid k0 _ ht _ =>
      have := hle.1 tid k0 (by grind)
      have := hle.2 g r w hr hw hwl
      grind
    | watcherFinishOnExit g0 _ r0 _ hr0 hw0
      _ =>
      have : g ≠ g0 := by grind
      have := hle.2 g0 r0 .inOnExit hr0 hw0 rfl
      have := hle.2 g r w hr (by grind) hwl
      grind
    | entryStartBegin =>
      have hwn := watcher_none_at_nextGen h
      have : g ≠ s.nextGen := by grind
      have := hle.2 g r w (by grind) hw hwl
      grind
    | entryStartOk tid k g0 _ ht _ =>
      have : g ≠ g0 := by grind
      have := hle.2 g r w hr (by grind) hwl
      grind
    | _ => grind

end ProcessFormal.Table
