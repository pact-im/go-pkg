# Formal Verification of `go.pact.im/x/clock`

Machine-checked Quint models and Lean 4 proofs for `go.pact.im/x/clock`.

The `_formal` prefix ensures `go list`, `go test`, and `go generate` skip this
directory while keeping specifications versioned alongside the Go source.

## Verification

### Quint + TLC

Bounded exhaustive safety, weak-fairness liveness, and observation reachability
checks using [Quint](https://quint-lang.org/) (`@informalsystems/quint` 0.35+)
and [TLC](https://lamport.azurewebsites.net/tla/tla.html) (JDK 21+).

```bash
cd clock/_formal/quint

for f in *.qnt; do
  quint typecheck "$f"
done

quint test --main=timerSmall timer_check.qnt
quint verify --backend=tlc --main=timerSmall \
  --temporal=livenessAll --search-observations timer_check.qnt

quint test --main=tickerSmall ticker_check.qnt
quint verify --backend=tlc --main=tickerSmall \
  --temporal=livenessAll --search-observations ticker_check.qnt

quint test --main=fakeclockSmall fakeclock_check.qnt
quint verify --backend=tlc --main=fakeclockSmall \
  --step=boundedStep --search-observations fakeclock_check.qnt
```

### Lean 4

Unbounded inductive proofs (zero external dependencies, zero `sorry`, standard
axioms only) in [Lean 4](https://lean-lang.org/) using the toolchain pinned in
[`lean/lean-toolchain`](lean/lean-toolchain).

```bash
cd clock/_formal/lean
lake build
```

## Regenerating Test Traces

Model-based replay tests replay recorded ITF traces from `clock/testdata/`.
Regenerate both observation witnesses and random traces from `clock/` after
changing a Quint model:

```bash
cd clock

# Random exploration traces
quint run --mbt --main=timerSmall --seed=0x1 --max-samples=200 --n-traces=20 \
  --max-steps=40 --out-itf='testdata/timer{seq}.itf.json' _formal/quint/timer_check.qnt

quint run --mbt --main=tickerSmall --seed=0x1 --max-samples=200 --n-traces=20 \
  --max-steps=40 --out-itf='testdata/ticker{seq}.itf.json' _formal/quint/ticker_check.qnt

quint run --mbt --main=fakeclockSmall --seed=0x1 --max-samples=200 --n-traces=20 \
  --max-steps=40 --out-itf='testdata/fakeclock{seq}.itf.json' _formal/quint/fakeclock_check.qnt

# Observation witness traces
for obs in obsFiredAndBuffered obsFireBeforeInstall obsConcurrentStopAndReset obsStopCanceledActive; do
  quint run --mbt --main=timerSmall --seed=0x1 --max-samples=5000 --max-steps=40 \
    --observation="$obs" --out-itf="testdata/timer_${obs}.itf.json" _formal/quint/timer_check.qnt
done

for obs in obsMonotonicMultiTick obsTickCancelSuperseded obsOvertakenTickDropped obsStopCanceledActive; do
  quint run --mbt --main=tickerSmall --seed=0x1 --max-samples=5000 --max-steps=40 \
    --observation="$obs" --out-itf="testdata/ticker_${obs}.itf.json" _formal/quint/ticker_check.qnt
done

for obs in obsWallJumpWithActiveTimer obsTickerDelivered obsTimerImmediate; do
  quint run --mbt --main=fakeclockSmall --seed=0x1 --max-samples=5000 --max-steps=40 \
    --observation="$obs" --out-itf="testdata/fakeclock_${obs}.itf.json" _formal/quint/fakeclock_check.qnt
done
```
