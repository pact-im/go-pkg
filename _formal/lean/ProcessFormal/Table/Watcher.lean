import ProcessFormal.Table.Slot

namespace ProcessFormal.Table

open Formal.Common

private theorem step_aliveMatchesSlot {s s' : State} (h : Inv s) (hstep : Step s s') :
    ∀ g r,
      s'.runs g = some r →
        r.alive = true →
        HasSome (s'.slots r.key)
          (fun sl =>
            sl.runGen = some g ∧
              (sl.state = .starting ∨ sl.state = .running ∨ sl.state = .stopping)) := by
  have hrn := run_none_at_nextGen h; have hwn := watcher_none_at_nextGen h
  have := h.aliveMatchesSlot; have := h.runsBounded
  have := h.threadStarting; have := h.threadStopping
  have := h.watcherPastWaitDead; have := h.watcherInOnExit
  cases hstep with
  | shutdownStopSlot _ _ sl0 _ _ ha hsl _ _ _
  | shutdownClearStopped _ sl0 _ ha hsl _ =>
    have := activeOps_zero_no_lock h ha hsl; grind
  | editEnterWait _ k0 _ _ => cases h0 : s.slots k0 <;> grind
  | entryStartFail tid k g sl0 r0 ht hsl
    hr =>
    have := (h.threadStarting tid k g ht).1
    intro g' r' hr' ha'; have := h.aliveMatchesSlot g' r' (by grind) ha'; grind
  | entryStopFinish tid k g _ sl0 r0 ht hsl
    hr =>
    have := (h.threadStopping tid k g _ (Or.inr ht)).1
    intro g' r' hr' ha'; have := h.aliveMatchesSlot g' r' (by grind) ha'; grind
  | watcherAcquireClaim g0 r0 sl0 hr0 hw0 hsl0 _ _ hrg0
    _ =>
    have := h.watcherPastWaitDead g0 .waitLock hw0 (by decide)
    intro g' r' hr' ha'; have := h.aliveMatchesSlot g' r' (by grind) ha'; grind
  | _ => grind

private theorem step_activeSlotHasRun {s s' : State} (h : Inv s) (hstep : Step s s') :
    ∀ k sl,
      s'.slots k = some sl →
        (sl.state = .starting ∨ sl.state = .running ∨ sl.state = .stopping) →
        sl.hasInst = true ∧
          HasSome sl.runGen (fun g => HasSome (s'.runs g) (fun r => r.key = k)) := by
  have hrn := run_none_at_nextGen h
  have := h.activeSlotHasRun; have := h.runsBounded
  have := h.threadStarting; have := h.prevStateValid
  cases hstep with
  | editEnterWait _ k0 _ _ => cases h0 : s.slots k0 <;> grind
  | entryStartBegin _ k0 _ _ _ _ =>
    intro k' sl' hsl' hst'
    by_cases hk : k' = k0
    · grind
    · have ⟨hi, hm⟩ := h.activeSlotHasRun k' sl' (by grind) hst'
      refine ⟨hi, ?_⟩
      cases hrg : sl'.runGen with
      | none => simp [hrg, HasSome] at hm
      | some g' =>
        simp only [hrg, HasSome] at hm ⊢
        cases hr' : s.runs g' with
        | none => simp [hr'] at hm
        | some r' =>
          have := h.runsBounded g' r' hr'; grind
  | _ => grind

private theorem step_threadStarting {s s' : State} (h : Inv s) (hstep : Step s s')
    (hri' : ∀ k o, holdsRef s' k o → s'.slots k ≠ none) :
    ∀ t k g,
      s'.threads t = .starting k g →
        HasSome (s'.slots k)
            (fun sl => sl.state = .starting ∧ sl.runGen = some g ∧ sl.lockedBy = some (.thread t)) ∧
          HasSome (s'.runs g)
            (fun r =>
              r.key = k ∧
                r.alive = true ∧
                r.explicitStop = false ∧ r.draining = false ∧ s'.onExitCount g = 0) ∧
          s'.watchers g = none := by
  intro t k g ht'
  have hnn : s'.slots k ≠ none := hri' k (.thread t) (by grind)
  have hts := h.threadStarting
  cases hstep with
  | shutdownStopSlot _ _ _ _ _ ha _ _ _ _
  | shutdownClearStopped _ _ _ ha _ _ =>
    exact
      ((ha ▸ h.activeCount).not_of_zero (.thread t)
          (by
            dsimp at ht'; simp [isActiveOp, ht', ThreadOp.holdsLock])).elim
  | editEnterWait _ k0 _ _ => cases h0 : s.slots k0 <;> grind
  | editRelease tid k0 _ ht _ =>
    have := h.slotLockExclusive.1 tid k0 (by grind); grind
  | entryStartBegin tid k0 sl0 ht hsl
    _ =>
    have hrn := run_none_at_nextGen h; have hwn := watcher_none_at_nextGen h
    have := h.slotLockExclusive.1 tid k0 (by grind)
    by_cases hte : t = tid
    · grind
    · have := hts t k g (by grind)
      have hrg := (hts t k g (by grind)).2.1
      cases hr : s.runs g with
      | none => simp [hr, HasSome] at hrg
      | some r =>
        have := h.runsBounded g r hr; grind
  | entryStartOk tid k0 g0 _ ht _ =>
    have hne : t ≠ tid := by grind
    have ⟨hs1, hr1, hw1⟩ := hts t k g (by grind)
    have ⟨hs0, hr0, _⟩ := hts tid k0 g0 ht
    have hkne : k ≠ k0 := by grind
    have hgne : g ≠ g0 := by
      intro hge; subst hge
      cases hr : s.runs g <;> simp [hr, HasSome] at hr1 hr0
      exact hkne (hr1.1.symm.trans hr0.1)
    grind
  | entryStartFail tid k0 g0 _ _ ht _
    _ =>
    have hne : t ≠ tid := by grind
    have ⟨hs1, hr1, hw1⟩ := hts t k g (by grind)
    have ⟨hs0, hr0, _⟩ := hts tid k0 g0 ht
    have hkne : k ≠ k0 := by grind
    have hgne : g ≠ g0 := by
      intro hge; subst hge
      cases hr : s.runs g <;> simp [hr, HasSome] at hr1 hr0
      exact hkne (hr1.1.symm.trans hr0.1)
    grind
  | entryStopBegin tid k0 g0 _ sl0 _ ht hsl0 hst0 hrg0
    _ =>
    have ⟨hs1, hr1, _⟩ := hts t k g (by grind)
    have := h.slotLockExclusive.1 tid k0 (by grind)
    have hkne : k ≠ k0 := by grind
    have hgne : g ≠ g0 := by
      intro hge; subst hge
      have hne := h.slotRunningNotExplicit k0 sl0 g hsl0 hst0 hrg0
      cases hr : s.runs g <;> simp [hr, HasSome] at hr1 hne
      have := h.activeSlotHasRun k0 sl0 hsl0 (Or.inr (Or.inl hst0))
      simp [hrg0, hr, HasSome] at this
      exact hkne (hr1.1.symm.trans this.2)
    grind
  | entryStopFinish tid k0 g0 _ _ _ ht _
    _ =>
    have ⟨hs1, hr1, _⟩ := hts t k g (by grind)
    have ⟨hs0, hr0⟩ := h.threadStopping tid k0 g0 _ (Or.inr ht)
    have hkne : k ≠ k0 := by grind
    have hgne : g ≠ g0 := by
      intro hge; subst hge
      cases hr : s.runs g <;> simp [hr, HasSome] at hr1 hr0
      exact hkne (hr1.1.symm.trans hr0.1)
    grind
  | entryPutStopped tid k0 _ ht _ _
  | entryRemoveStopped tid k0 _ ht _ _ =>
    have := h.slotLockExclusive.1 tid k0 (by grind); grind
  | watcherAcquireClaim g0 r0 _ _ hw _ _ _ _
    _ =>
    have ⟨hs1, hr1, hw1⟩ := hts t k g ht'
    have hgne : g ≠ g0 := by grind
    have hkne : k ≠ r0.key := by grind
    grind
  | watcherFinishOnExit g0 _ r0 _ _ hw
    _ =>
    have ⟨hs1, hr1, hw1⟩ := hts t k g ht'
    have := h.watcherInOnExit g0 hw
    have hgne : g ≠ g0 := by grind
    have hkne : k ≠ r0.key := by grind
    grind
  | procSelfExit g0 _ _ hw _ =>
    have ⟨_, _, hw1⟩ := hts t k g ht'
    have : g ≠ g0 := by grind
    grind
  | _ => grind

private theorem step_threadStopping {s s' : State} (h : Inv s) (hstep : Step s s')
    (hri' : ∀ k o, holdsRef s' k o → s'.slots k ≠ none) :
    ∀ t k g rem,
      (s'.threads t = .draining k g rem ∨ s'.threads t = .stoppingProc k g rem) →
        HasSome (s'.slots k)
            (fun sl => sl.state = .stopping ∧ sl.runGen = some g ∧ sl.lockedBy = some (.thread t)) ∧
          HasSome (s'.runs g) (fun r => r.key = k ∧ r.explicitStop = true ∧ r.draining = true) := by
  intro t k g rem ht'
  have hnn : s'.slots k ≠ none := hri' k (.thread t) (by cases ht' <;> grind)
  have hts := h.threadStopping
  cases hstep with
  | shutdownStopSlot _ _ sl0 _ _ ha hsl _ _ _
  | shutdownClearStopped _ sl0 _ ha hsl _ =>
    have := activeOps_zero_no_lock h ha hsl; grind
  | editEnterWait _ k0 _ _ => cases h0 : s.slots k0 <;> grind
  | editRelease tid k0 _ ht _
  | entryPutStopped tid k0 _ ht _ _
  | entryRemoveStopped tid k0 _ ht _ _ =>
    have := h.slotLockExclusive.1 tid k0 (by grind); grind
  | entryStartBegin tid k0 _ ht _
    _ =>
    have := h.slotLockExclusive.1 tid k0 (by grind)
    have hrg := (hts t k g rem (by grind)).2
    cases hr : s.runs g with
    | none => simp [hr, HasSome] at hrg
    | some r =>
      have := h.runsBounded g r hr; grind
  | entryStartOk tid k0 _ _ ht _
  | entryStartFail tid k0 _ _ _ ht _
    _ =>
    have := h.slotLockExclusive.1 tid k0 (by grind)
    have ⟨hs1, hr1⟩ := hts t k g rem (by grind)
    have hkne : k ≠ k0 := by grind
    cases hr : s.runs g <;> simp [hr, HasSome] at hr1 <;> grind
  | entryStopBegin tid k0 g0 _ sl0 _ ht hsl0 hst0 hrg0
    _ =>
    have := h.slotLockExclusive.1 tid k0 (by grind)
    by_cases hte : t = tid
    · have := h.activeSlotHasRun k0 sl0 hsl0 (Or.inr (Or.inl hst0))
      grind
    · have ⟨hs1, hr1⟩ := hts t k g rem (by grind)
      have hkne : k ≠ k0 := by grind
      grind
  | entryStopFinish tid k0 g0 _ _ _ ht _
    _ =>
    have hne : t ≠ tid := by grind
    have := h.slotLockExclusive.1 tid k0 (by grind)
    have ⟨hs1, hr1⟩ := hts t k g rem (by grind)
    have hkne : k ≠ k0 := by grind
    grind
  | watcherAcquireClaim g0 r0 _ _ _ _ _ _ _
    _ =>
    have ⟨hs1, _⟩ := hts t k g rem ht'
    have hkne : k ≠ r0.key := by grind
    grind
  | watcherFinishOnExit g0 _ r0 _ _ hw
    _ =>
    have := h.watcherInOnExit g0 hw
    have ⟨hs1, _⟩ := hts t k g rem ht'
    have hkne : k ≠ r0.key := by grind
    grind
  | _ => grind

private theorem step_watcherPastWaitDead {s s' : State} (h : Inv s) (hstep : Step s s') :
    ∀ g w,
      s'.watchers g = some w →
        w ≠ .waitingProc → HasSome (s'.runs g) (fun r => r.alive = false) := by
  have hrn := run_none_at_nextGen h; have hwn := watcher_none_at_nextGen h
  have := h.watcherPastWaitDead; have := h.threadStarting; have := h.runsBounded
  cases hstep <;> grind

private theorem step_slotRunningNotExplicit {s s' : State} (h : Inv s) (hstep : Step s s') :
    ∀ k sl g,
      s'.slots k = some sl →
        sl.state = .running →
        sl.runGen = some g →
        HasSome (s'.runs g)
          (fun r => r.explicitStop = false ∧ r.draining = false ∧ s'.onExitCount g = 0) := by
  intro k sl g hsl hst hrg
  have hsr := h.slotRunningNotExplicit
  cases hstep with
  | editEnterWait _ k0 _ _ => cases h0 : s.slots k0 <;> grind
  | entryStartBegin =>
    have := hsr k sl g (by grind) hst hrg
    cases hr : s.runs g with
    | none => simp [hr, HasSome] at this
    | some r =>
      have := h.runsBounded g r hr; grind
  | entryStartOk tid k0 g0 _ ht _ =>
    by_cases hk : k = k0
    · subst hk
      have ⟨hs0, hr0, hw0⟩ := h.threadStarting tid k g0 ht
      have hge : g = g0 := by grind
      subst hge
      cases hr : s.runs g with
      | none => simp [hr, HasSome] at hr0
      | some r => grind
    · grind
  | entryStartFail tid k0 g0 _ _ ht _
    _ =>
    have ⟨hs0, hr0, _⟩ := h.threadStarting tid k0 g0 ht
    have hkne : k ≠ k0 := by grind
    have := hsr k sl g (by grind) hst hrg
    have hgne : g ≠ g0 := by
      intro hge; subst hge
      cases hr : s.runs g <;> simp [hr, HasSome] at hr0
      have := h.activeSlotHasRun k sl (by grind) (Or.inr (Or.inl hst))
      simp [hrg, hr, HasSome] at this
      exact hkne (this.2.symm.trans hr0.1)
    grind
  | entryStopBegin tid k0 g0 _ sl0 _ ht hsl0 hst0 hrg0
    _ =>
    have hkne : k ≠ k0 := by grind
    have := hsr k sl g (by grind) hst hrg
    have hgne : g ≠ g0 := by
      intro hge; subst hge
      have h1 := h.activeSlotHasRun k sl (by grind) (Or.inr (Or.inl hst))
      have h2 := h.activeSlotHasRun k0 sl0 hsl0 (Or.inr (Or.inl hst0))
      simp [hrg, hrg0, HasSome] at h1 h2
      cases hr : s.runs g <;> simp [hr] at h1 h2
      exact hkne (h1.2.symm.trans h2.2)
    grind
  | shutdownStopSlot k0 g0 sl0 _ _ _ hsl0 hst0 hrg0
    _ =>
    have hkne : k ≠ k0 := by grind
    have := hsr k sl g (by grind) hst hrg
    have hgne : g ≠ g0 := by
      intro hge; subst hge
      have h1 := h.activeSlotHasRun k sl (by grind) (Or.inr (Or.inl hst))
      have h2 := h.activeSlotHasRun k0 sl0 hsl0 (Or.inr (Or.inl hst0))
      simp [hrg, hrg0, HasSome] at h1 h2
      cases hr : s.runs g <;> simp [hr] at h1 h2
      exact hkne (h1.2.symm.trans h2.2)
    grind
  | watcherAcquireClaim g0 r0 sl0 _ _ hsl0 _ _ hrg0
    hst0 =>
    have hkne : k ≠ r0.key := by grind
    have := hsr k sl g (by grind) hst hrg
    have hgne : g ≠ g0 := by
      intro hge; subst hge
      have h1 := h.activeSlotHasRun k sl (by grind) (Or.inr (Or.inl hst))
      have h2 := h.activeSlotHasRun r0.key sl0 hsl0 (Or.inr (Or.inl hst0))
      simp [hrg, hrg0, HasSome] at h1 h2
      cases hr : s.runs g <;> simp [hr] at h1 h2
      exact hkne (h1.2.symm.trans h2.2)
    grind
  | _ => grind

private theorem step_onExitExact {s s' : State} (h : Inv s) (hstep : Step s s') :
    ∀ g r,
      s'.runs g = some r →
        s'.onExitCount g ≤ 1 ∧ (r.explicitStop = true → s'.onExitCount g = 0) := by
  intro g r hr'
  have hoe := h.onExitExact
  cases hstep with
  | entryStartBegin =>
    by_cases hge : g = s.nextGen
    · grind
    · have := hoe g r (by grind); grind
  | entryStartFail tid k g0 _ r0 ht _ hr0 =>
    by_cases hge : g = g0
    · subst hge
      have := (h.threadStarting tid k g ht).2.1
      grind
    · have := hoe g r (by grind); grind
  | entryStopBegin tid k g0 _ sl0 r0 ht hsl0 hst0 hrg0
    hr0 =>
    by_cases hge : g = g0
    · subst hge
      have := h.slotRunningNotExplicit k sl0 g hsl0 hst0 hrg0
      grind
    · have := hoe g r (by grind); grind
  | shutdownStopSlot k0 g0 sl0 r0 _ _ hsl0 hst0 hrg0
    hr0 =>
    by_cases hge : g = g0
    · subst hge
      have := h.slotRunningNotExplicit k0 sl0 g hsl0 hst0 hrg0
      grind
    · have := hoe g r (by grind); grind
  | watcherAcquireClaim g0 r0 sl0 hr0 _ hsl0 _ _ hrg0
    hst0 =>
    by_cases hge : g = g0
    · subst hge
      have := h.slotRunningNotExplicit r0.key sl0 g hsl0 hst0 hrg0
      grind
    · have := hoe g r (by grind); grind
  | acquireLease _ g0 _ r0 _ _ _ _ hr0 _
  | releaseLease g0 r0 hr0 _
  | procSelfExit g0 r0 hr0 _ _
  | entryStopFinish _ _ g0 _ _ r0 _ _ hr0 =>
    by_cases hge : g = g0
    · subst hge; have := hoe g r0 hr0; grind
    · have := hoe g r (by grind); grind
  | _ =>
    have := hoe g r (by grind); grind

private theorem step_watcherInOnExit {s s' : State} (h : Inv s) (hstep : Step s s')
    (hri' : ∀ k o, holdsRef s' k o → s'.slots k ≠ none) :
    ∀ g,
      s'.watchers g = some .inOnExit →
        HasSome (s'.runs g)
          (fun r =>
            HasSome (s'.slots r.key)
              (fun sl =>
                sl.lockedBy = some (.watcher g) ∧
                  sl.state = .stopped ∧ sl.runGen = none ∧ sl.hasInst = false)) := by
  intro g hw'
  have hwi := h.watcherInOnExit
  cases hstep with
  | shutdownStopSlot _ _ _ _ _ ha _ _ _ _
  | shutdownClearStopped _ _ _ ha _ _ =>
    exact absurd hw' (fun hw0 => activeOps_zero_no_watcher h ha hw0 rfl)
  | editEnterWait _ k0 _ _ =>
    have hm := hwi g hw'
    cases hr : s.runs g <;> simp [hr, HasSome] at hm ⊢
    cases h0 : s.slots k0 <;> grind
  | entryStartBegin tid k0 _ ht _
    _ =>
    have hwn := watcher_none_at_nextGen h
    have : g ≠ s.nextGen := by grind
    have := h.slotLockExclusive.1 tid k0 (by grind)
    have hm := hwi g hw'
    cases hr : s.runs g <;> simp [hr, HasSome] at hm ⊢
    grind
  | entryStartOk tid k0 g0 _ ht _ =>
    have : g ≠ g0 := by grind
    have := h.slotLockExclusive.1 tid k0 (by grind)
    have hm := hwi g (by grind)
    cases hr : s.runs g <;> simp [hr, HasSome] at hm ⊢
    grind
  | editRelease tid k0 _ ht _
  | entryPutStopped tid k0 _ ht _ _
  | entryRemoveStopped tid k0 _ ht _ _
  | entryStartFail tid k0 _ _ _ ht _ _
  | entryStopBegin tid k0 _ _ _ _ ht _ _ _ _
  | entryStopFinish tid k0 _ _ _ _ ht _
    _ =>
    have := h.slotLockExclusive.1 tid k0 (by grind)
    have hm := hwi g hw'
    cases hr : s.runs g <;> simp [hr, HasSome] at hm ⊢
    rename_i r
    have hnn := hri' r.key (.watcher g) (by grind)
    grind
  | watcherAcquireClaim g0 r0 _ _ _ _ _ _ _
    _ =>
    by_cases hge : g = g0
    · grind
    · have hm := hwi g (by grind)
      cases hr : s.runs g <;> simp [hr, HasSome] at hm ⊢
      grind
  | watcherFinishOnExit g0 _ r0 _ hr0 hw0
    _ =>
    have : g ≠ g0 := by grind
    have hm0 := hwi g0 hw0
    have hm := hwi g (by grind)
    cases hr : s.runs g <;> simp [hr, HasSome] at hm ⊢
    rename_i r
    have hnn := hri' r.key (.watcher g) (by grind)
    grind
  | _ =>
    have hm := hwi g (by grind)
    cases hr : s.runs g <;> simp [hr, HasSome] at hm ⊢
    rename_i r
    have hnn := hri' r.key (.watcher g) (by grind)
    grind

theorem inv_step {s s' : State} (h : Inv s) (hstep : Step s s') : Inv s' := by
  have hrc := step_slotRefCount h hstep
  refine
    { runsBounded := by
        have := h.runsBounded; cases hstep <;> grind
      watchersBounded := by
        have := h.watchersBounded; have := h.runsBounded
        cases hstep with
        | entryStartOk tid k g _ ht
          _ =>
          have hrg := (h.threadStarting tid k g ht).2.1
          cases hr : s.runs g with
          | none => simp [hr, HasSome] at hrg
          | some r =>
            have := h.runsBounded g r hr; grind
        | _ => grind
      activeCount := step_activeCount h hstep
      slotRefCount := hrc.1
      refImpliesSlot := hrc.2
      aliveMatchesSlot := step_aliveMatchesSlot h hstep
      stoppedDropInst := by
        have := h.stoppedDropInst; have := h.prevStateValid; have := h.watcherInOnExit
        cases hstep with
        | editEnterWait _ k0 _ _ => cases h0 : s.slots k0 <;> grind
        | _ => grind
      activeSlotHasRun := step_activeSlotHasRun h hstep
      prevStateValid := by
        have := h.prevStateValid
        cases hstep with
        | editEnterWait _ k0 _ _ => cases h0 : s.slots k0 <;> grind
        | _ => grind
      noGhostSlots := step_noGhostSlots h hstep
      idleIsClean := step_idleIsClean h hstep
      lockOwnerMatches := step_lockOwnerMatches h hstep
      slotLockExclusive := step_slotLockExclusive h hstep hrc.2
      threadStarting := step_threadStarting h hstep hrc.2
      threadStopping := step_threadStopping h hstep hrc.2
      watcherPastWaitDead := step_watcherPastWaitDead h hstep
      slotRunningNotExplicit := step_slotRunningNotExplicit h hstep
      onExitExact := step_onExitExact h hstep
      watcherInOnExit := step_watcherInOnExit h hstep hrc.2 }

theorem inv_reachable {s : State} (hr : Reachable s) : Inv s := by
  induction hr with
  | init => exact inv_init
  | step _ hstep ih => exact inv_step ih hstep

end ProcessFormal.Table
