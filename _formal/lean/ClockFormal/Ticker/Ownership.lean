import ClockFormal.Ticker.Model

/-!
Extends timer ownership to include in-flight tick callbacks holding follow-up
events, ensuring every `(gen, step)` slot and active scheduler event has a
unique owner across concurrent `Reset`, `Stop`, and tick rescheduling.
-/

namespace ClockFormal.Ticker

inductive Owner where
  | installed
  | thread (tid : Nat)
  | tick (eid : Nat)
  deriving DecidableEq

@[grind]
def TickStage.ownedEvent : TickStage → Option Nat
  | .needCommit _ nextEid | .cancelNew nextEid => some nextEid
  | _ => Option.none

@[grind]
def TickStage.slotStep : TickStage → Option Nat
  | .needSchedule k | .needCommit k _ => some k
  | _ => Option.none

@[grind]
def ownerHolds (s : State) (o : Owner) (e : Nat) : Prop :=
  match o with
  | .installed => s.installedE = some e
  | .thread tid => (s.threads tid).ownedEvent = some e
  | .tick eid => ∃ ev, s.events eid = some ev ∧ ev.tickStage.ownedEvent = some e

@[grind]
def slotOfOwner (s : State) (o : Owner) (g k : Nat) : Prop :=
  match o with
  | .installed => s.installedE.isSome ∧ g = s.gen ∧ k = s.stepNum
  | .thread tid => k = 1 ∧ (s.threads tid).resetGen = some g
  | .tick eid => ∃ ev, s.events eid = some ev ∧ ev.gen = g ∧ ev.tickStage.slotStep = some k

@[grind]
def preScheduleOf (s : State) (o : Owner) (g k : Nat) : Prop :=
  match o with
  | .installed => False
  | .thread tid => k = 1 ∧ (s.threads tid).isPreSchedule g
  | .tick eid => ∃ ev, s.events eid = some ev ∧ ev.gen = g ∧ ev.tickStage = .needSchedule k

@[grind]
def genStepLe (s : State) (g k : Nat) : Prop :=
  g < s.gen ∨ (g = s.gen ∧ k ≤ s.stepNum ∧ 0 < s.stepNum)

structure Inv (s : State) : Prop where
  chanValid :
    ∀ g k ts,
      s.ch = some (g, k, ts) →
        g = s.gen ∧
          k < s.stepNum ∧
          s.lastRecvStep < k ∧
          ∃ e0 ev0, s.events e0 = some ev0 ∧ ev0.gen = g ∧ ev0.step = k ∧ ev0.tickStage = .done
  lastRecvValid :
    s.lastRecvStep = 0 ∨
      (s.lastRecvStep < s.stepNum ∧
        ∃ e0 ev0,
          s.events e0 = some ev0 ∧
            ev0.gen = s.gen ∧ ev0.step = s.lastRecvStep ∧ ev0.tickStage = .done)
  installedValid :
    ∀ eid,
      s.installedE = some eid →
        0 < s.stepNum ∧ ∃ ev, s.events eid = some ev ∧ ev.gen = s.gen ∧ ev.step = s.stepNum
  eventsBounded :
    ∀ eid ev, s.events eid = some ev → eid < s.nextEid ∧ 1 ≤ ev.step ∧ genStepLe s ev.gen ev.step
  uniqueEventPerGenStep :
    ∀ e1 e2 ev1 ev2,
      s.events e1 = some ev1 →
        s.events e2 = some ev2 → ev1.gen = ev2.gen → ev1.step = ev2.step → e1 = e2
  tickStageValid :
    ∀ eid ev,
      s.events eid = some ev →
        (ev.tickStage ≠ .none → ev.state = .fired) ∧
          (∀ ns, ev.tickStage = .needSchedule ns → ns = ev.step + 1) ∧
          (∀ ns ne,
            ev.tickStage = .needCommit ns ne →
              ns = ev.step + 1 ∧ ∃ evN, s.events ne = some evN ∧ evN.gen = ev.gen ∧ evN.step = ns)
  installMatches :
    ∀ tid g eid,
      s.threads tid = .resetInstall g eid → ∃ ev, s.events eid = some ev ∧ ev.gen = g ∧ ev.step = 1
  slotBounded : ∀ o g k, slotOfOwner s o g k → genStepLe s g k
  slotUnique : ∀ o1 o2 g k, slotOfOwner s o1 g k → slotOfOwner s o2 g k → o1 = o2
  noEventBeforeSchedule :
    ∀ o g k, preScheduleOf s o g k → ∀ eid ev, s.events eid = some ev → ¬(ev.gen = g ∧ ev.step = k)
  ownedExists : ∀ o e, ownerHolds s o e → ∃ ev, s.events e = some ev
  ownersUnique : ∀ o1 o2 e, ownerHolds s o1 e → ownerHolds s o2 e → o1 = o2
  activeOwned : ∀ eid ev, s.events eid = some ev → ev.state = .active → ∃ o, ownerHolds s o eid

theorem inv_init : Inv init := by
  refine
    { chanValid := by simp [init]
      lastRecvValid := Or.inl rfl
      installedValid := by simp [init]
      eventsBounded := by simp [init]
      uniqueEventPerGenStep := by simp [init]
      tickStageValid := by simp [init]
      installMatches := by simp [init]
      slotBounded := by
        intro o g k ho; cases o <;> simp [slotOfOwner, init, ThreadOp.resetGen] at ho
      slotUnique := by
        intro o1 _ g k h1 _; cases o1 <;> simp [slotOfOwner, init, ThreadOp.resetGen] at h1
      noEventBeforeSchedule := by
        intro o g k ho; cases o <;> simp [preScheduleOf, init, ThreadOp.isPreSchedule] at ho
      ownedExists := by
        intro o e ho; cases o <;> simp [ownerHolds, init, ThreadOp.ownedEvent] at ho
      ownersUnique := by
        intro o1 _ e h1 _; cases o1 <;> simp [ownerHolds, init, ThreadOp.ownedEvent] at h1
      activeOwned := by simp [init] }

theorem fresh_nextEid {s : State} (h : Inv s) : s.events s.nextEid = none := by
  cases he : s.events s.nextEid with
  | none => rfl
  | some ev =>
    have := (h.eventsBounded s.nextEid ev he).1; omega

theorem slotOfOwner_of_preSchedule {s : State} {o : Owner} {g k : Nat} (h : preScheduleOf s o g k) :
    slotOfOwner s o g k := by cases o <;> grind

theorem step_preserves_events {s s' : State} {lbl : Label} (h : Inv s) (hstep : Step s lbl s') :
    ∀ eid ev,
      s.events eid = some ev →
        ∃ ev',
          s'.events eid = some ev' ∧
            ev'.gen = ev.gen ∧
            ev'.step = ev.step ∧ (ev.tickStage = .done → ev'.tickStage = .done) := by
  have hfresh := fresh_nextEid h
  cases hstep with
  | resetStart
  | resetInstallOk
  | resetInstallCancel
  | stopStart
  | recv =>
    intro eid ev hev; exact ⟨ev, hev, rfl, rfl, id⟩
  | resetSchedule =>
    intro eid ev hev; exact ⟨ev, by grind, rfl, rfl, id⟩
  | resetCancelOld _ _ oldE ev0 _ hev0
  | resetCancelNew _ oldE ev0 _ hev0
  | stopCancelOld _ oldE ev0 _ hev0 =>
    intro eid ev hev
    by_cases h1 : eid = oldE
    · exact ⟨{ ev0 with state := ev0.state.stop }, by grind, by grind, by grind, by grind⟩
    · exact ⟨ev, by grind, rfl, rfl, id⟩
  | schedExpire eid0 ev0 hev0 _ =>
    intro eid ev hev
    by_cases h1 : eid = eid0
    · have := (h.tickStageValid eid ev hev).1
      exact
        ⟨{ ev0 with
            state := .fired, tickStage := .pending },
          by grind, by grind, by grind, by grind⟩
    · exact ⟨ev, by grind, rfl, rfl, id⟩
  | tickBeginOk eid0 ev0 hev0 _ _ _ =>
    intro eid ev hev
    by_cases h1 : eid = eid0
    · exact
        ⟨{ ev0 with tickStage := .needSchedule (ev0.step + 1) }, by grind, by grind, by grind, by
          grind⟩
    · exact ⟨ev, by grind, rfl, rfl, id⟩
  | tickBeginStale eid0 ev0 hev0 _ _
  | tickCommitOk eid0 _ _ ev0 _ hev0 _ _ _ =>
    intro eid ev hev
    by_cases h1 : eid = eid0
    · exact ⟨{ ev0 with tickStage := .done }, by grind, by grind, by grind, by grind⟩
    · exact ⟨ev, by grind, rfl, rfl, id⟩
  | tickSchedule eid0 ns ev0 hev0 _ =>
    intro eid ev hev
    by_cases h1 : eid = eid0
    · exact
        ⟨{ ev0 with tickStage := .needCommit ns s.nextEid }, by grind, by grind, by grind, by grind⟩
    · exact ⟨ev, by grind, rfl, rfl, id⟩
  | tickCommitCancel eid0 ns ne ev0 hev0 _
    _ =>
    intro eid ev hev
    by_cases h1 : eid = eid0
    · exact ⟨{ ev0 with tickStage := .cancelNew ne }, by grind, by grind, by grind, by grind⟩
    · exact ⟨ev, by grind, rfl, rfl, id⟩
  | tickCancelNew eid0 ne ev0 evN hev0 _ hevN =>
    intro eid ev hev
    by_cases h1 : eid = eid0
    · exact ⟨{ ev0 with tickStage := .done }, by grind, by grind, by grind, by grind⟩
    · by_cases h2 : eid = ne
      · exact ⟨{ evN with state := evN.state.stop }, by grind, by grind, by grind, by grind⟩
      · exact ⟨ev, by grind, rfl, rfl, id⟩

theorem step_chanValid {s s' : State} {lbl : Label} (h : Inv s) (hstep : Step s lbl s') :
    ∀ g k ts,
      s'.ch = some (g, k, ts) →
        g = s'.gen ∧
          k < s'.stepNum ∧
          s'.lastRecvStep < k ∧
          ∃ e0 ev0,
            s'.events e0 = some ev0 ∧ ev0.gen = g ∧ ev0.step = k ∧ ev0.tickStage = .done := by
  have hevPres := step_preserves_events h hstep
  cases hstep with
  | resetStart
  | stopStart
  | recv => grind
  | tickCommitOk eid ns ne ev ts hev hst hgen
    hstNum =>
    intro g k ts' hch
    cases hch0 : s.ch with
    | none =>
      simp only [hch0, Option.none_or, Option.some.injEq, Prod.mk.injEq] at hch
      rcases hch with ⟨rfl, rfl, rfl⟩
      have hns := (h.tickStageValid eid ev hev).2.2 ns ne hst |>.1
      have hlt : s.lastRecvStep < ev.step := by
        rcases h.lastRecvValid with h0 | ⟨h1, e0, ev0, he0, hg0, hs0, hd0⟩
        · have := (h.eventsBounded eid ev hev).2.1; omega
        · have hne : e0 ≠ eid := by grind
          have hstepNe : ev0.step ≠ ev.step := fun hs =>
            hne (h.uniqueEventPerGenStep e0 eid ev0 ev he0 hev (by omega) hs)
          omega
      exact
        ⟨by grind, by grind, by grind, eid, { ev with tickStage := .done }, by grind, rfl, rfl, rfl⟩
    | some v =>
      rcases v with ⟨vg, vk, vts⟩
      simp only [hch0, Option.some_or, Option.some.injEq, Prod.mk.injEq] at hch
      rcases hch with ⟨rfl, rfl, rfl⟩
      have ⟨_, _, _, e0, ev0, he0, _, _, hd0⟩ := h.chanValid vg vk vts hch0
      have ⟨ev', he', _, _, hd'⟩ := hevPres e0 ev0 he0
      exact ⟨by grind, by grind, by grind, e0, ev', he', by grind, by grind, hd' hd0⟩
  | _ =>
    intro g k ts hch
    have ⟨_, _, _, e0, ev0, he0, _, _, hd0⟩ := h.chanValid g k ts hch
    have ⟨ev', he', _, _, hd'⟩ := hevPres e0 ev0 he0
    exact ⟨by grind, by grind, by grind, e0, ev', he', by grind, by grind, hd' hd0⟩

private theorem tickStage_of_old {s s' : State} (h : Inv s)
    (hevPres :
      ∀ eid ev,
        s.events eid = some ev →
          ∃ ev',
            s'.events eid = some ev' ∧
              ev'.gen = ev.gen ∧
              ev'.step = ev.step ∧ (ev.tickStage = .done → ev'.tickStage = .done))
    {e0 : Nat} {ev0 evS : EventRec} (heS : s.events e0 = some evS) (hgS : evS.gen = ev0.gen)
    (hsS : evS.step = ev0.step) (hstS : evS.tickStage = ev0.tickStage)
    (hfirS : evS.state = .fired → ev0.state = .fired) :
    (ev0.tickStage ≠ .none → ev0.state = .fired) ∧
      (∀ ns, ev0.tickStage = .needSchedule ns → ns = ev0.step + 1) ∧
      (∀ ns ne,
        ev0.tickStage = .needCommit ns ne →
          ns = ev0.step + 1 ∧
            ∃ evN, s'.events ne = some evN ∧ evN.gen = ev0.gen ∧ evN.step = ns) := by
  have ⟨h1, h2, h3⟩ := h.tickStageValid e0 evS heS
  refine
    ⟨fun hne => hfirS (h1 (by grind)), fun ns hns => by
      have := h2 ns (by grind); omega, fun ns ne hnc => ?_⟩
  have ⟨hns, evN, heN, hgN, hsN⟩ := h3 ns ne (by grind)
  have ⟨ev', he', hg', hs', _⟩ := hevPres ne evN heN
  exact ⟨by omega, ev', he', by grind, by grind⟩

theorem step_tickStageValid {s s' : State} {lbl : Label} (h : Inv s) (hstep : Step s lbl s') :
    ∀ eid ev,
      s'.events eid = some ev →
        (ev.tickStage ≠ .none → ev.state = .fired) ∧
          (∀ ns, ev.tickStage = .needSchedule ns → ns = ev.step + 1) ∧
          (∀ ns ne,
            ev.tickStage = .needCommit ns ne →
              ns = ev.step + 1 ∧
                ∃ evN, s'.events ne = some evN ∧ evN.gen = ev.gen ∧ evN.step = ns) := by
  have hevPres := step_preserves_events h hstep
  have hfresh := fresh_nextEid h
  cases hstep with
  | resetStart
  | stopStart
  | resetInstallOk
  | resetInstallCancel
  | recv => exact h.tickStageValid
  | resetSchedule =>
    intro e0 ev0 he0
    by_cases he : e0 = s.nextEid
    · grind
    · have heS : s.events e0 = some ev0 := by grind
      exact tickStage_of_old h hevPres heS rfl rfl rfl id
  | tickSchedule eid ns ev hev hst =>
    intro e0 ev0 he0
    by_cases he1 : e0 = s.nextEid
    · grind
    · by_cases he2 : e0 = eid
      · have ⟨h1, h2, _⟩ := h.tickStageValid eid ev hev
        have := h1 (by grind); have := h2 ns hst
        refine ⟨by grind, by grind, fun ns' ne' hnc => ?_⟩
        exact
          ⟨by grind, { gen := ev.gen, step := ns, state := .active, tickStage := .none }, by grind,
            by grind, by grind⟩
      · have heS : s.events e0 = some ev0 := by grind
        exact tickStage_of_old h hevPres heS rfl rfl rfl id
  | resetCancelOld _ _ oldE ev _ hev
  | resetCancelNew _ oldE ev _ hev
  | stopCancelOld _ oldE ev _ hev =>
    intro e0 ev0 he0
    by_cases he : e0 = oldE
    · have heS : s.events e0 = some ev := by grind
      exact tickStage_of_old h hevPres heS (by grind) (by grind) (by grind) (by grind)
    · have heS : s.events e0 = some ev0 := by grind
      exact tickStage_of_old h hevPres heS rfl rfl rfl id
  | tickCancelNew eid ne ev evN hev _ hevN =>
    intro e0 ev0 he0
    by_cases he1 : e0 = eid
    · have := (h.tickStageValid eid ev hev).1 (by grind); grind
    · by_cases he2 : e0 = ne
      · have heS : s.events e0 = some evN := by grind
        exact tickStage_of_old h hevPres heS (by grind) (by grind) (by grind) (by grind)
      · have heS : s.events e0 = some ev0 := by grind
        exact tickStage_of_old h hevPres heS rfl rfl rfl id
  | schedExpire eid ev hev _
  | tickBeginOk eid ev hev _ _ _
  | tickBeginStale eid ev hev _ _
  | tickCommitOk eid _ _ ev _ hev _ _ _
  | tickCommitCancel eid _ _ ev hev _ _ =>
    intro e0 ev0 he0
    by_cases he : e0 = eid
    · have := (h.tickStageValid eid ev hev).1; grind
    · have heS : s.events e0 = some ev0 := by grind
      exact tickStage_of_old h hevPres heS rfl rfl rfl id

end ClockFormal.Ticker
