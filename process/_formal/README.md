# Formal Verification of `go.pact.im/x/process`

Machine-checked Quint models and Lean 4 proofs for `go.pact.im/x/process`.

The `_formal` prefix ensures `go list`, `go test`, and `go generate` skip this
directory while keeping specifications versioned alongside the Go source.

## Verification

### Quint + TLC

Bounded exhaustive safety, weak-fairness liveness, and observation reachability
checks using [Quint](https://quint-lang.org/) (`@informalsystems/quint` 0.35+)
and [TLC](https://lamport.azurewebsites.net/tla/tla.html) (JDK 21+).

```bash
cd process/_formal/quint

for f in *.qnt; do
  quint typecheck "$f"
done

quint test --main=leafSmall leaf_check.qnt
quint verify --backend=tlc --main=leafSmall \
  --temporal=livenessAll --search-observations leaf_check.qnt

quint test --main=procSmall process_check.qnt
quint verify --backend=tlc --main=procSmall \
  --temporal=livenessAll --search-observations process_check.qnt

quint test --main=groupParallelSmall group_check.qnt
quint verify --backend=tlc --main=groupParallelSmall \
  --temporal=livenessAll --search-observations group_check.qnt

quint test --main=groupSequentialSmall group_check.qnt
quint verify --backend=tlc --main=groupSequentialSmall \
  --temporal=livenessAll --search-observations group_check.qnt

quint test --main=tableSmall table_check.qnt
quint verify --backend=tlc --main=tableSmall \
  --temporal=livenessAll --search-observations table_check.qnt
```

### Lean 4

Unbounded inductive proofs (zero external dependencies, zero `sorry`, standard
axioms only) in [Lean 4](https://lean-lang.org/) using the toolchain pinned in
[`lean/lean-toolchain`](lean/lean-toolchain).

```bash
cd process/_formal/lean
lake build
```

## Regenerating Test Traces

Model-based replay tests replay recorded ITF traces from `process/testdata/`.
Regenerate both observation witnesses and random traces from `process/` after
changing a Quint model:

```bash
cd process

# Random exploration traces
quint run --mbt --main=leafSmall --seed=0x1 --max-samples=200 --n-traces=20 \
  --max-steps=20 --out-itf='testdata/leaf{seq}.itf.json' _formal/quint/leaf_check.qnt

quint run --mbt --main=procSmall --seed=0x1 --max-samples=200 --n-traces=20 \
  --max-steps=30 --out-itf='testdata/process{seq}.itf.json' _formal/quint/process_check.qnt

quint run --mbt --main=groupParallelSmall --seed=0x1 --max-samples=200 --n-traces=20 \
  --max-steps=40 --out-itf='testdata/groupparallel{seq}.itf.json' _formal/quint/group_check.qnt

quint run --mbt --main=groupSequentialSmall --seed=0x1 --max-samples=200 --n-traces=20 \
  --max-steps=40 --out-itf='testdata/groupsequential{seq}.itf.json' _formal/quint/group_check.qnt

quint run --mbt --main=tableSmall --seed=0x1 --max-samples=200 --n-traces=20 \
  --max-steps=60 --out-itf='testdata/table{seq}.itf.json' _formal/quint/table_check.qnt

# Observation witness traces
for obs in obsGracefulStopWithLiveBg obsFgEarlyExitWhileInCB obsNilGracefulStopDone obsCallbackOverridesStopAndRun; do
  quint run --mbt --main=leafSmall --seed=0x1 --max-samples=5000 --max-steps=20 \
    --observation="$obs" --out-itf="testdata/leaf_${obs}.itf.json" _formal/quint/leaf_check.qnt
done

for obs in obsStopDuringStarting obsEnterCBAborted obsEarlyExitError obsStartCanceledInitial obsStopInitial obsConcurrentStopJoin; do
  quint run --mbt --main=procSmall --seed=0x1 --max-samples=5000 --max-steps=30 \
    --observation="$obs" --out-itf="testdata/process_${obs}.itf.json" _formal/quint/process_check.qnt
done

for obs in obsStartupCrashAbortsWithoutCB obsEarlyExitAbortsStart obsRunningCrashCancelsCB obsForceStopDuringUnwind; do
  quint run --mbt --main=groupParallelSmall --seed=0x1 --max-samples=5000 --max-steps=40 \
    --observation="$obs" --out-itf="testdata/groupparallel_${obs}.itf.json" _formal/quint/group_check.qnt
  quint run --mbt --main=groupSequentialSmall --seed=0x1 --max-samples=5000 --max-steps=40 \
    --observation="$obs" --out-itf="testdata/groupsequential_${obs}.itf.json" _formal/quint/group_check.qnt
done
quint run --mbt --main=groupParallelSmall --step=progressStep --seed=0x1 --max-samples=200 --max-steps=40 \
  --observation=obsHappyReturn --out-itf='testdata/groupparallel_obsHappyReturn.itf.json' _formal/quint/group_check.qnt
quint run --mbt --main=groupSequentialSmall --step=progressStep --seed=0x1 --max-samples=200 --max-steps=40 \
  --observation=obsHappyReturn --out-itf='testdata/groupsequential_obsHappyReturn.itf.json' _formal/quint/group_check.qnt

for obs in obsSelfExitOnExit obsOnExitWithActiveLease obsDrainingWithLeases obsLeaseReleasedAfterDrain obsClosingWithActiveEdit obsRestartedGeneration; do
  quint run --mbt --main=tableSmall --seed=0x1 --max-samples=5000 --max-steps=80 \
    --observation="$obs" --out-itf="testdata/table_${obs}.itf.json" _formal/quint/table_check.qnt
done
quint run --mbt --main=tableSmall --step=watcherAbortStep --seed=0x1 --max-samples=200 --max-steps=30 \
  --observation=obsWatcherAbortClose --out-itf='testdata/table_obsWatcherAbortClose.itf.json' _formal/quint/table_check.qnt
```
