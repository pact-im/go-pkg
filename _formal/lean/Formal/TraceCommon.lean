import Formal.Common

namespace Formal.TraceCommon

export Formal.Common (fnSet fnSet_hi)

def boundedFnEq [BEq α] (n : Nat) (f g : Nat → α) : Bool :=
  (List.range n).all fun k => f k == g k

theorem boundedFnEq_eq [BEq α] [LawfulBEq α] {n : Nat} {d : α} {f g : Nat → α}
    (hf : ∀ k, n ≤ k → f k = d) (hg : ∀ k, n ≤ k → g k = d) (heq : boundedFnEq n f g = true) :
    f = g := by
  funext k
  by_cases hk : k < n
  · simp only [boundedFnEq, List.all_eq_true, List.mem_range, beq_iff_eq] at heq
    exact heq k hk
  · rw [hf k (Nat.le_of_not_lt hk), hg k (Nat.le_of_not_lt hk)]

theorem lt_of_some {α : Type} {f : Nat → Option α} {b k : Nat} {v : α}
    (hf : ∀ x, b ≤ x → f x = none) (hk : f k = some v) : k < b := by
  if h : k < b then exact h
  else
    have := hf k (Nat.le_of_not_lt h)
    rw [hk] at this
    cases this

def evalMap (entries : List (Nat × α)) (dflt : α) (k : Nat) : α :=
  match entries.find? (fun p => p.1 == k) with
  | some (_, v) => v
  | none => dflt

def mapBound (entries : List (Nat × α)) : Nat :=
  entries.foldl (fun acc p => max acc (p.1 + 1)) 0

end Formal.TraceCommon
