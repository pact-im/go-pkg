import ClockFormal.Ticker.Ownership

namespace ClockFormal.Ticker

private theorem step_slotUnique {s s' : State} {lbl : Label} (h : Inv s) (hstep : Step s lbl s') :
    ∀ o1 o2 g k, slotOfOwner s' o1 g k → slotOfOwner s' o2 g k → o1 = o2 := by
  have hfresh := fresh_nextEid h
  have hU :
    ∀ o1 o2 (p : Nat × Nat), slotOfOwner s o1 p.1 p.2 → slotOfOwner s o2 p.1 p.2 → o1 = o2 :=
    fun o1 o2 p => h.slotUnique o1 o2 p.1 p.2
  cases hstep with
  | resetStart tid hidle =>
    intro o1 o2 g k h1 h2
    exact
      unique_fresh (Q := fun o (p : Nat × Nat) => slotOfOwner _ o p.1 p.2) hU (b := .thread tid)
        (v0 := (s.gen + 1, 1))
        (fun x hx => by
          have := h.slotBounded x _ _ hx; grind)
        (fun o p ho => by cases o <;> grind) o1 o2 (g, k) h1 h2
  | tickBeginOk eid ev hev hst hgen hstNum =>
    intro o1 o2 g k h1 h2
    exact
      unique_fresh (Q := fun o (p : Nat × Nat) => slotOfOwner _ o p.1 p.2) hU (b := .tick eid)
        (v0 := (ev.gen, ev.step + 1))
        (fun x hx => by
          have := h.slotBounded x _ _ hx; grind)
        (fun o p ho => by cases o <;> grind) o1 o2 (g, k) h1 h2
  | resetInstallOk tid g0 eid hop hgen hst =>
    intro o1 o2 g k h1 h2
    exact
      unique_transfer (Q := fun o (p : Nat × Nat) => slotOfOwner _ o p.1 p.2) hU (a := .thread tid)
        (b := .installed) (fun o p ho => by cases o <;> grind) o1 o2 (g, k) h1 h2
  | tickCommitOk eid ns ne ev ts hev hst hgen
    hstNum =>
    intro o1 o2 g k h1 h2
    exact
      unique_transfer (Q := fun o (p : Nat × Nat) => slotOfOwner _ o p.1 p.2) hU (a := .tick eid)
        (b := .installed) (fun o p ho => by cases o <;> grind) o1 o2 (g, k) h1 h2
  | _ =>
    intro o1 o2 g k h1 h2
    exact h.slotUnique o1 o2 g k (by cases o1 <;> grind) (by cases o2 <;> grind)

private theorem step_ownersUnique {s s' : State} {lbl : Label} (h : Inv s) (hstep : Step s lbl s') :
    ∀ o1 o2 e, ownerHolds s' o1 e → ownerHolds s' o2 e → o1 = o2 := by
  have hfresh := fresh_nextEid h
  cases hstep with
  | resetStart tid _
  | stopStart tid _ =>
    exact
      unique_transfer h.ownersUnique (a := .installed) (b := .thread tid)
        (fun o e ho => by cases o <;> grind)
  | resetSchedule tid g _ =>
    exact
      unique_fresh h.ownersUnique (b := .thread tid) (v0 := s.nextEid)
        (fun x hx => by
          have ⟨_, _⟩ := h.ownedExists x s.nextEid hx; grind)
        (fun o e ho => by cases o <;> grind)
  | tickSchedule eid ns ev hev hst =>
    exact
      unique_fresh h.ownersUnique (b := .tick eid) (v0 := s.nextEid)
        (fun x hx => by
          have ⟨_, _⟩ := h.ownedExists x s.nextEid hx; grind)
        (fun o e ho => by cases o <;> grind)
  | resetInstallOk tid g eid hop _ _ =>
    exact
      unique_transfer h.ownersUnique (a := .thread tid) (b := .installed)
        (fun o e ho => by cases o <;> grind)
  | tickCommitOk eid ns ne ev ts hev hst _ _ =>
    exact
      unique_transfer h.ownersUnique (a := .tick eid) (b := .installed)
        (fun o e ho => by cases o <;> grind)
  | _ =>
    intro o1 o2 e h1 h2
    exact h.ownersUnique o1 o2 e (by cases o1 <;> grind) (by cases o2 <;> grind)

private theorem step_ownedExists {s s' : State} {lbl : Label} (h : Inv s) (hstep : Step s lbl s') :
    ∀ o e, ownerHolds s' o e → ∃ ev, s'.events e = some ev := by
  have hevPres := step_preserves_events h hstep
  have hfresh := fresh_nextEid h
  cases hstep with
  | resetStart tid _
  | stopStart tid _ =>
    intro o e ho
    have hos : ownerHolds s (if o = .thread tid then .installed else o) e := by cases o <;> grind
    exact h.ownedExists _ e hos
  | resetSchedule tid g _ =>
    intro o e ho
    by_cases hnew : o = .thread tid
    · exact ⟨{ gen := g, step := 1, state := .active, tickStage := .none }, by grind⟩
    · have ⟨ev0, he0⟩ := h.ownedExists o e (by cases o <;> grind)
      have ⟨ev', he', _⟩ := hevPres e ev0 he0; exact ⟨ev', he'⟩
  | tickSchedule eid ns ev hev hst =>
    intro o e ho
    by_cases hnew : o = .tick eid
    · exact ⟨{ gen := ev.gen, step := ns, state := .active, tickStage := .none }, by grind⟩
    · have ⟨ev0, he0⟩ := h.ownedExists o e (by cases o <;> grind)
      have ⟨ev', he', _⟩ := hevPres e ev0 he0; exact ⟨ev', he'⟩
  | resetInstallOk tid g eid hop _ _ =>
    intro o e ho
    cases o with
    | installed =>
      have ⟨ev0, he0, _⟩ := h.installMatches tid g eid hop; exact ⟨ev0, by grind⟩
    | thread t => exact h.ownedExists (.thread t) e (by grind)
    | tick e0 => exact h.ownedExists (.tick e0) e ho
  | tickCommitOk eid _ _ _ _ _ _ _ _ =>
    intro o e ho
    have hos : ownerHolds s (if o = .installed then .tick eid else o) e := by cases o <;> grind
    have ⟨ev0, he0⟩ := h.ownedExists _ e hos
    have ⟨ev', he', _⟩ := hevPres e ev0 he0; exact ⟨ev', he'⟩
  | _ =>
    intro o e ho
    have ⟨ev0, he0⟩ := h.ownedExists o e (by cases o <;> grind)
    have ⟨ev', he', _⟩ := hevPres e ev0 he0; exact ⟨ev', he'⟩

private theorem step_activeOwned {s s' : State} {lbl : Label} (h : Inv s) (hstep : Step s lbl s') :
    ∀ eid ev, s'.events eid = some ev → ev.state = .active → ∃ o, ownerHolds s' o eid := by
  have hfresh := fresh_nextEid h
  have htv := h.tickStageValid
  cases hstep with
  | resetStart tid _
  | stopStart tid _ =>
    intro eid ev hev hact
    rcases h.activeOwned eid ev hev hact with ⟨o, ho⟩
    exact ⟨if o = .installed then .thread tid else o, by cases o <;> grind⟩
  | resetSchedule tid g _ =>
    intro eid ev hev hact
    by_cases he : eid = s.nextEid
    · exact ⟨.thread tid, by grind⟩
    · rcases h.activeOwned eid ev (by grind) hact with ⟨o, ho⟩
      exact ⟨o, by cases o <;> grind⟩
  | tickSchedule eid ns ev hev hst =>
    intro e0 ev0 he0 hact
    by_cases he1 : e0 = s.nextEid
    · exact ⟨.tick eid, by grind⟩
    · have := (htv eid ev hev).1 (by grind)
      rcases h.activeOwned e0 ev0 (by grind) hact with ⟨o, ho⟩
      exact ⟨o, by cases o <;> grind⟩
  | resetInstallOk tid g eid hop hgen hst =>
    intro e0 ev0 he0 hact
    rcases h.activeOwned e0 ev0 he0 hact with ⟨o, ho⟩
    cases o with
    | installed => cases h.slotUnique .installed (.thread tid) s.gen s.stepNum (by grind) (by grind)
    | thread t => exact ⟨if t = tid then .installed else .thread t, by grind⟩
    | tick e1 => exact ⟨.tick e1, ho⟩
  | tickCommitOk eid ns ne ev ts hev hst hgen
    hstNum =>
    intro e0 ev0 he0 hact
    have := (htv eid ev hev).1 (by grind)
    rcases h.activeOwned e0 ev0 (by grind) hact with ⟨o, ho⟩
    cases o with
    | installed =>
      cases
        h.slotUnique .installed (.tick eid) s.gen s.stepNum (by grind)
          ⟨ev, hev, hgen.symm, by grind⟩
    | thread t => exact ⟨.thread t, ho⟩
    | tick e1 => exact ⟨if e1 = eid then .installed else .tick e1, by grind⟩
  | tickBeginOk eid ev hev hst hgen hstNum =>
    intro e0 ev0 he0 hact
    have := (htv eid ev hev).1 (by grind)
    rcases h.activeOwned e0 ev0 (by grind) hact with ⟨o, ho⟩
    cases o with
    | installed =>
      have ⟨_, ev1, he1, _, _⟩ := h.installedValid e0 ho
      have := h.uniqueEventPerGenStep e0 eid ev1 ev he1 hev (by omega) (by omega); grind
    | thread t => exact ⟨.thread t, ho⟩
    | tick e1 => exact ⟨.tick e1, by grind⟩
  | resetCancelOld _ _ oldE ev _ hev
  | resetCancelNew _ oldE ev _ hev
  | stopCancelOld _ oldE ev _ hev =>
    intro e0 ev0 he0 hact
    rcases h.activeOwned e0 ev0 (by grind) hact with ⟨o, ho⟩
    cases o with
    | installed => exact ⟨.installed, ho⟩
    | thread t => exact ⟨.thread t, by grind⟩
    | tick e1 =>
      by_cases h1 : e1 = oldE
      · exact ⟨.tick e1, { ev with state := ev.state.stop }, by grind, by grind⟩
      · exact ⟨.tick e1, by grind⟩
  | tickCancelNew eid ne ev evN hev _ hevN =>
    intro e0 ev0 he0 hact
    have := (htv eid ev hev).1 (by grind)
    rcases h.activeOwned e0 ev0 (by grind) hact with ⟨o, ho⟩
    cases o with
    | installed => exact ⟨.installed, ho⟩
    | thread t => exact ⟨.thread t, ho⟩
    | tick e1 =>
      by_cases h1 : e1 = ne
      · exact ⟨.tick e1, { evN with state := evN.state.stop }, by grind, by grind⟩
      · exact ⟨.tick e1, by grind⟩
  | tickCommitCancel eid ns ne ev hev _ _ =>
    intro e0 ev0 he0 hact
    have := (htv eid ev hev).1 (by grind)
    rcases h.activeOwned e0 ev0 (by grind) hact with ⟨o, ho⟩
    cases o with
    | installed => exact ⟨.installed, ho⟩
    | thread t => exact ⟨.thread t, ho⟩
    | tick e1 =>
      by_cases h1 : e1 = eid
      · exact ⟨.tick eid, { ev with tickStage := .cancelNew ne }, by grind, by grind⟩
      · exact ⟨.tick e1, by grind⟩
  | schedExpire eid ev hev _ =>
    intro e0 ev0 he0 hact0
    have := (htv eid ev hev).1
    rcases h.activeOwned e0 ev0 (by grind) hact0 with ⟨o, ho⟩
    exact ⟨o, by cases o <;> grind⟩
  | tickBeginStale eid ev hev _ _ =>
    intro e0 ev0 he0 hact
    have := (htv eid ev hev).1 (by grind)
    rcases h.activeOwned e0 ev0 (by grind) hact with ⟨o, ho⟩
    exact ⟨o, by cases o <;> grind⟩
  | resetInstallCancel _ _ _ _ _ =>
    intro e0 ev0 he0 hact
    rcases h.activeOwned e0 ev0 he0 hact with ⟨o, ho⟩
    exact ⟨o, by cases o <;> grind⟩
  | recv => exact h.activeOwned

theorem inv_step {s s' : State} {lbl : Label} (h : Inv s) (hstep : Step s lbl s') : Inv s' := by
  have hfresh := fresh_nextEid h
  refine
    { chanValid := step_chanValid h hstep
      lastRecvValid := by
        have hevPres := step_preserves_events h hstep
        cases hstep with
        | resetStart
        | stopStart => exact Or.inl rfl
        | recv g k ts
          hch =>
          have ⟨_, hk1, _, e0, ev0, he0, _, hs0, hd0⟩ := h.chanValid g k ts hch
          exact Or.inr ⟨hk1, e0, ev0, he0, by grind, hs0, hd0⟩
        | _ =>
          rcases h.lastRecvValid with h0 | ⟨_, e0, ev0, he0, _, _, hd0⟩
          · exact Or.inl h0
          · have ⟨ev', he', _, _, hd'⟩ := hevPres e0 ev0 he0
            exact Or.inr ⟨by grind, e0, ev', he', by grind, by grind, hd' hd0⟩
      installedValid := by
        have hevPres := step_preserves_events h hstep
        cases hstep with
        | resetStart
        | stopStart
        | tickBeginOk => grind
        | resetInstallOk tid g eid hop _ _ =>
          intro e0 hi; injection hi with r; subst r
          have ⟨ev0, he0, _, _⟩ := h.installMatches tid g eid hop
          exact ⟨by grind, ev0, he0, by grind, by grind⟩
        | tickCommitOk eid ns ne ev _ hev hst _
          _ =>
          intro e0 hi; injection hi with r; subst r
          have ⟨_, evN, heN, _, _⟩ := (h.tickStageValid eid ev hev).2.2 ns ne hst
          have ⟨ev', he', _, _, _⟩ := hevPres ne evN heN
          exact ⟨by grind, ev', he', by grind, by grind⟩
        | _ =>
          intro e0 hi
          have ⟨_, ev0, he0, _, _⟩ := h.installedValid e0 hi
          have ⟨ev', he', _, _, _⟩ := hevPres e0 ev0 he0
          exact ⟨by grind, ev', he', by grind, by grind⟩
      eventsBounded := by
        have := h.eventsBounded
        cases hstep with
        | resetSchedule tid g _ =>
          have := h.slotBounded (.thread tid) g 1 (by grind); grind
        | tickSchedule eid ns ev hev
          hst =>
          have := h.slotBounded (.tick eid) ev.gen ns ⟨ev, hev, rfl, by grind⟩
          have := (h.tickStageValid eid ev hev).2.1 ns hst; grind
        | _ => grind
      uniqueEventPerGenStep := by
        have := h.uniqueEventPerGenStep
        cases hstep with
        | resetSchedule tid g _ =>
          have := h.noEventBeforeSchedule (.thread tid) g 1 ⟨rfl, by grind⟩; grind
        | tickSchedule eid ns ev hev hst =>
          have := h.noEventBeforeSchedule (.tick eid) ev.gen ns ⟨ev, hev, rfl, hst⟩; grind
        | _ => grind
      tickStageValid := step_tickStageValid h hstep
      installMatches := by
        have hevPres := step_preserves_events h hstep
        cases hstep with
        | resetStart tid _
        | stopStart tid _ =>
          intro t g eid ht
          have hne : t ≠ tid := by
            intro r; subst r; cases hi : s.installedE <;> simp [fnSet, hi] at ht
          exact h.installMatches t g eid (by grind)
        | resetSchedule tid g _ =>
          intro t g0 eid ht
          by_cases heq : t = tid
          · exact
              ⟨{ gen := g, step := 1, state := .active, tickStage := .none }, by grind, by grind, by
                grind⟩
          · have ⟨ev0, he0, _, _⟩ := h.installMatches t g0 eid (by grind)
            have ⟨ev', he', _, _, _⟩ := hevPres eid ev0 he0
            exact ⟨ev', he', by grind, by grind⟩
        | _ =>
          intro t g0 e0 ht
          have ⟨ev0, he0, _, _⟩ := h.installMatches t g0 e0 (by grind)
          have ⟨ev', he', _, _, _⟩ := hevPres e0 ev0 he0
          exact ⟨ev', he', by grind, by grind⟩
      slotBounded := by
        have := h.installedValid; have := h.eventsBounded; have := h.tickStageValid
        cases hstep with
        | resetInstallOk tid _ _ _ _ _ =>
          intro o g k ho
          cases o with
          | installed =>
            have := h.slotBounded (.thread tid) g k; grind
          | thread t =>
            have := h.slotBounded (.thread t) g k; grind
          | tick e =>
            have := h.slotBounded (.tick e) g k; grind
        | tickCommitOk eid _ _ _ _ _ _ _ _ =>
          intro o g k ho
          cases o with
          | installed =>
            have := h.slotBounded (.tick eid) g k; grind
          | thread t =>
            have := h.slotBounded (.thread t) g k; grind
          | tick e =>
            have := h.slotBounded (.tick e) g k; grind
        | _ =>
          intro o g k ho
          cases o with
          | installed =>
            have := h.slotBounded .installed g k; grind
          | thread t =>
            have := h.slotBounded (.thread t) g k; grind
          | tick e =>
            have := h.slotBounded (.tick e) g k; grind
      slotUnique := step_slotUnique h hstep
      noEventBeforeSchedule := by
        have hfresh := fresh_nextEid h
        have heb := h.eventsBounded
        cases hstep with
        | resetSchedule tid g _ =>
          intro o g0 k0 hpre eid ev hev
          have hpreS : preScheduleOf s o g0 k0 := by cases o <;> grind
          have hne : o ≠ .thread tid := by cases o <;> grind
          by_cases he : eid = s.nextEid
          · intro ⟨_, _⟩
            exact
              hne
                (h.slotUnique o (.thread tid) g 1 (slotOfOwner_of_preSchedule (by grind))
                  ⟨rfl, by grind⟩)
          · exact h.noEventBeforeSchedule o g0 k0 hpreS eid ev (by grind)
        | tickSchedule eid ns ev hev hst =>
          intro o g0 k0 hpre e0 ev0 he0
          have hpreS : preScheduleOf s o g0 k0 := by cases o <;> grind
          have hne : o ≠ .tick eid := by cases o <;> grind
          by_cases he1 : e0 = s.nextEid
          · intro ⟨_, _⟩
            exact
              hne
                (h.slotUnique o (.tick eid) ev.gen ns (slotOfOwner_of_preSchedule (by grind))
                  ⟨ev, hev, rfl, by grind⟩)
          · have :=
              h.noEventBeforeSchedule o g0 k0 hpreS e0 (if e0 = eid then ev else ev0) (by grind)
            grind
        | tickCancelNew eid0 ne0 ev0 evN0 hev0 _
          hevN0 =>
          intro o g0 k0 hpre eid ev hev
          have hpreS : preScheduleOf s o g0 k0 := by cases o <;> grind
          by_cases h1 : eid = eid0
          · have := h.noEventBeforeSchedule o g0 k0 hpreS eid0 ev0 hev0; grind
          · by_cases h2 : eid = ne0
            · have := h.noEventBeforeSchedule o g0 k0 hpreS ne0 evN0 hevN0; grind
            · exact h.noEventBeforeSchedule o g0 k0 hpreS eid ev (by grind)
        | resetStart tid _ =>
          intro o g0 k0 hpre eid ev hev
          cases o with
          | installed => simp [preScheduleOf] at hpre
          | thread t =>
            by_cases ht : t = tid
            · have := heb eid ev hev; grind
            · exact h.noEventBeforeSchedule (.thread t) g0 k0 (by grind) eid ev hev
          | tick e => exact h.noEventBeforeSchedule (.tick e) g0 k0 hpre eid ev hev
        | tickBeginOk eid0 ev0 hev0 _ hgen
          hst =>
          intro o g0 k0 hpre eid ev hev
          have hevOld : ∃ evS, s.events eid = some evS ∧ evS.gen = ev.gen ∧ evS.step = ev.step := by
            by_cases h1 : eid = eid0
            · exact ⟨ev0, by grind, by grind, by grind⟩
            · exact ⟨ev, by grind, rfl, rfl⟩
          rcases hevOld with ⟨evS, heS, hgS, hsS⟩
          cases o with
          | installed => simp [preScheduleOf] at hpre
          | thread t =>
            have := h.noEventBeforeSchedule (.thread t) g0 k0 hpre eid evS heS; grind
          | tick e =>
            by_cases h2 : e = eid0
            · have := heb eid evS heS; grind
            · have := h.noEventBeforeSchedule (.tick e) g0 k0 (by grind) eid evS heS; grind
        | _ =>
          intro o g0 k0 hpre eid ev hev
          cases o with
          | installed => simp [preScheduleOf] at hpre
          | thread t =>
            have := h.noEventBeforeSchedule (.thread t) g0 k0; grind
          | tick e =>
            have := h.noEventBeforeSchedule (.tick e) g0 k0; grind
      ownedExists := step_ownedExists h hstep
      ownersUnique := step_ownersUnique h hstep
      activeOwned := step_activeOwned h hstep }

theorem inv_reachable {s : State} (hr : Reachable s) : Inv s := by
  induction hr with
  | init => exact inv_init
  | step _ hstep ih => exact inv_step ih hstep

end ClockFormal.Ticker
