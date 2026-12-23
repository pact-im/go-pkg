import ProcessFormal.Common
import ProcessFormal.Lease
import ProcessFormal.Process
import ProcessFormal.Leaf
import ProcessFormal.Group
import ProcessFormal.Table

/-!
# ProcessFormal

Unbounded machine-checked safety proofs for `go.pact.im/x/process`:
- `ProcessFormal.Lease`: 64-bit bit-packed atomic draining leases (`lease.go`).
- `ProcessFormal.Process`: one-shot five-state `process.Process`.
- `ProcessFormal.Leaf`: two-goroutine `process.Leaf`.
- `ProcessFormal.Group`: `process.Parallel` and LIFO `process.Sequential`.
- `ProcessFormal.Table`: dynamic keyed `process.Table[K, T]` and `Entry[T]`.
-/
