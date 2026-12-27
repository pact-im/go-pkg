# Formal Verification

Machine-checked specifications and proofs for concurrency-critical packages in
this repository:

- `quint/` — bounded state-machine specs checked with TLC (safety, weak-fairness
  liveness, observation reachability, and `--mbt` ITF trace generation).
- `lean/` — unbounded Lean 4 proofs (zero proof dependencies, zero `sorry`,
  pinned in [`lean/lean-toolchain`](lean/lean-toolchain)) plus a unified
  `tracecheck` checker that validates both Quint-generated traces
  (`<pkg>/testdata/*.itf.json`) and Go runtime traces (`go test -artifacts`).

The `_formal` prefix keeps these files out of published Go module zips and
skips them in `go list`, `go test`, and `go generate`. Recorded traces stay
under each module's `testdata/` so `go test` remains self-contained.

## Verification

### Lean 4 Proofs, Formatting & `Quint → Lean` Trace Validation

```bash
(cd _formal/lean && lake build &&
  lake exe lean-fmt format --check &&
  lake exe lean-fmt check &&
  lake exe tracecheck --require-coverage ../../*/testdata)
```

To auto-format and sort imports in place, run `lake exe lean-fmt organize` and
`lake exe lean-fmt format` inside `_formal/lean` (on Windows PowerShell, ensure
GNU `stat` — e.g. `C:\Program Files\Git\usr\bin` — is on `PATH`).

### Go Tests & `Go → Lean` Reverse Trace Validation

```bash
mkdir -p _formal/out
GOWORK="$PWD/go.work.example" go test -count=1 -artifacts -outputdir=_formal/out \
  -run='TestRecord.*GoTraces' work
(cd _formal/lean && lake exe tracecheck --require-coverage ../out)
rm -rf _formal/out
```

### Quint + TLC & Trace Regeneration

Requires [Quint](https://quint-lang.org/) (`@informalsystems/quint` 0.35+) and
[TLC](https://lamport.azurewebsites.net/tla/tla.html) (JDK 21+).

```bash
# Typecheck all specs
for f in _formal/quint/*/*.qnt; do quint typecheck "$f"; done

# Unit tests & TLC model checking for a *_check.qnt spec
quint test --main=<module> _formal/quint/<pkg>/<spec>_check.qnt
quint verify --backend=tlc --main=<module> --temporal=livenessAll \
  --search-observations _formal/quint/<pkg>/<spec>_check.qnt

# Regenerate ITF traces after editing a Quint spec
quint run --mbt --main=<module> --seed=0x1 --max-samples=200 --n-traces=20 \
  --max-steps=<N> --out-itf='<pkg>/testdata/<prefix>{seq}.itf.json' \
  _formal/quint/<pkg>/<spec>_check.qnt
```
