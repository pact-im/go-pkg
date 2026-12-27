/-!
Shared total-map updates, quantifier-free option predicates, exact finite
cardinality witnesses, and ownership-uniqueness combinators so all model proofs
discharge inductive steps without existential witness boilerplate.
-/

namespace Formal.Common

@[grind]
def fnSet {K α : Type} [DecidableEq K] (f : K → α) (k : K) (v : α) : K → α := fun x =>
  if x = k then v else f x

theorem fnSet_hi {α : Type} {f : Nat → α} {b k : Nat} {v d : α} (hf : ∀ x, b ≤ x → f x = d)
    (hk : k < b) : ∀ x, b ≤ x → fnSet f k v x = d := by
  intro x hx
  have hne : x ≠ k := by omega
  simp [fnSet, hne, hf x hx]

/-- Quantifier-free equivalent of `∃ x, o = some x ∧ P x`, enabling `grind` to
    close inductive proofs over option-valued maps without manual witnesses. -/
@[grind]
def HasSome {α : Type} (o : Option α) (P : α → Prop) : Prop :=
  match o with
  | some x => P x
  | none => False

theorem hasSome_iff {α : Type} {o : Option α} {P : α → Prop} :
    HasSome o P ↔ ∃ x, o = some x ∧ P x := by cases o <;> simp [HasSome]

/-- `CardOf P n` witnesses that `{x | P x}` has exact finite cardinality `n`. -/
def CardOf {α : Type} (P : α → Prop) (n : Nat) : Prop :=
  ∃ l : List α, l.Nodup ∧ l.length = n ∧ ∀ x, x ∈ l ↔ P x

private theorem nodup_erase_props {α : Type} [DecidableEq α] {x : α} {l : List α} (hnd : l.Nodup)
    (hmem : x ∈ l) :
    (l.erase x).Nodup ∧ (l.erase x).length + 1 = l.length ∧ ∀ y, y ∈ l.erase x ↔ y ∈ l ∧ y ≠ x := by
  induction l with
  | nil => cases hmem
  | cons a t ih =>
    simp only [List.nodup_cons] at hnd
    rcases hnd with ⟨ha, hndT⟩
    by_cases hxa : a = x
    · subst hxa
      refine ⟨by simpa using hndT, by simp, fun y => ?_⟩
      simp only [List.erase_cons_head, List.mem_cons]
      exact ⟨fun hy => ⟨Or.inr hy, fun h => ha (h ▸ hy)⟩, fun ⟨h1, h2⟩ => h1.resolve_left h2⟩
    · have hmemT : x ∈ t := by
        rcases List.mem_cons.mp hmem with rfl | h
        · exact absurd rfl hxa
        · exact h
      have ⟨hndE, hlenE, hmemE⟩ := ih hndT hmemT
      have hne : (a == x) = false := beq_false_of_ne hxa
      have hcons : (a :: t).erase x = a :: t.erase x := by simp [hne]
      refine ⟨?_, ?_, fun y => ?_⟩
      · rw [hcons, List.nodup_cons]
        exact ⟨fun h => ha ((hmemE a).mp h).1, hndE⟩
      · rw [hcons, List.length_cons, List.length_cons]
        omega
      · rw [hcons, List.mem_cons, List.mem_cons, hmemE]
        constructor
        · rintro (rfl | ⟨hy, hne⟩)
          · exact ⟨Or.inl rfl, hxa⟩
          · exact ⟨Or.inr hy, hne⟩
        · rintro ⟨rfl | hy, hne⟩
          · exact Or.inl rfl
          · exact Or.inr ⟨hy, hne⟩

theorem CardOf.empty {α : Type} {P : α → Prop} (h : ∀ x, ¬P x) : CardOf P 0 :=
  ⟨[], List.nodup_nil, rfl, fun x => ⟨by simp, fun hp => absurd hp (h x)⟩⟩

theorem CardOf.singleton {α : Type} (x : α) : CardOf (fun y => y = x) 1 :=
  ⟨[x], by simp, rfl, by simp⟩

theorem CardOf.congr {α : Type} {P Q : α → Prop} {n : Nat} (hc : CardOf P n)
    (hiff : ∀ x, P x ↔ Q x) : CardOf Q n := by
  rcases hc with ⟨l, hnd, hlen, hmem⟩
  exact ⟨l, hnd, hlen, fun x => (hmem x).trans (hiff x)⟩

theorem CardOf.insert {α : Type} {P Q : α → Prop} {n : Nat} {x : α} (hc : CardOf P n) (hnot : ¬P x)
    (hiff : ∀ y, Q y ↔ y = x ∨ P y) : CardOf Q (n + 1) := by
  rcases hc with ⟨l, hnd, hlen, hmem⟩
  refine
    ⟨x :: l, List.nodup_cons.mpr ⟨fun hx => hnot ((hmem x).mp hx), hnd⟩, by simp [hlen], fun y =>
      ?_⟩
  simp [hiff, hmem]

theorem CardOf.remove {α : Type} [DecidableEq α] {P Q : α → Prop} {n : Nat} {x : α}
    (hc : CardOf P n) (hx : P x) (hiff : ∀ y, Q y ↔ P y ∧ y ≠ x) : CardOf Q (n - 1) := by
  rcases hc with ⟨l, hnd, hlen, hmem⟩
  have ⟨hndE, hlenE, hmemE⟩ := nodup_erase_props hnd ((hmem x).mpr hx)
  exact ⟨l.erase x, hndE, by omega, fun y => (hmemE y).trans (by simp [hmem, hiff])⟩

theorem CardOf.pos_of_mem {α : Type} {P : α → Prop} {n : Nat} {x : α} (hc : CardOf P n) (hx : P x) :
    0 < n := by
  rcases hc with ⟨l, _, hlen, hmem⟩
  cases l with
  | nil => exact absurd ((hmem x).mpr hx) (by simp)
  | cons _ _ =>
    simp only [List.length_cons] at hlen; omega

theorem CardOf.not_of_zero {α : Type} {P : α → Prop} (hc : CardOf P 0) (x : α) : ¬P x := fun hx =>
  by
  have := hc.pos_of_mem hx; omega

/-- Preserves uniqueness of an ownership relation when ownership transfers from `a` to `b`. -/
theorem unique_transfer {α β : Type} {P Q : α → β → Prop} (hP : ∀ x y v, P x v → P y v → x = y)
    {a b : α} (hmap : ∀ x v, Q x v → (x = b ∧ P a v) ∨ (x ≠ b ∧ x ≠ a ∧ P x v)) :
    ∀ x y v, Q x v → Q y v → x = y := by
  intro x y v hx hy
  rcases hmap x v hx with ⟨rfl, h1⟩ | ⟨_, hxa, h1⟩ <;>
    rcases hmap y v hy with ⟨rfl, h2⟩ | ⟨_, hya, h2⟩
  · rfl
  · exact absurd (hP a y v h1 h2) (Ne.symm hya)
  · exact absurd (hP x a v h1 h2) hxa
  · exact hP x y v h1 h2

/-- Preserves uniqueness of an ownership relation when `b` acquires a fresh value `v0`. -/
theorem unique_fresh {α β : Type} {P Q : α → β → Prop} (hP : ∀ x y v, P x v → P y v → x = y) {b : α}
    {v0 : β} (hfresh : ∀ x, ¬P x v0) (hmap : ∀ x v, Q x v → (x = b ∧ v = v0) ∨ (x ≠ b ∧ P x v)) :
    ∀ x y v, Q x v → Q y v → x = y := by
  intro x y v hx hy
  rcases hmap x v hx with ⟨rfl, hv⟩ | ⟨_, h1⟩ <;> rcases hmap y v hy with ⟨rfl, hv2⟩ | ⟨_, h2⟩
  · rfl
  · subst hv; exact absurd h2 (hfresh y)
  · subst hv2; exact absurd h1 (hfresh x)
  · exact hP x y v h1 h2

end Formal.Common
