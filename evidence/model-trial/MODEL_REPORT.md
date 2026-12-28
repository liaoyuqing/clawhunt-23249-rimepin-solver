# Rimepin solver trial report

## What I built

A deterministic CDCL solver for `rimepin/internal/solve`, plus a parser/compiler performance pass, and a black-box contract test suite.

### Search engine (`internal/solve/solve.go`, rewritten)

- Two-watched-literal unit propagation over the canonical clause set.
- 1-UIP conflict analysis with clause learning, asserting-literal placement and saved decision phases.
- Deterministic VSIDS-style activity ordering (initial phase positive, ties broken by variable index) and deterministic activity decay.
- Every resolution performed during conflict analysis is emitted as a `ProofStep`; the final resolvent is the learned clause. At decision level 0 the conflict clause is resolved against propagation/unit reasons in reverse trail order until the empty clause is reached. An input empty clause returns an empty proof, which the verifier accepts.
- Conflict budget: the conflict counter is incremented on every conflict; if `MaxConflicts > 0` and the counter exceeds it before analysis/decision, `Resolve` returns `ErrBudgetExceeded` with a nil result. Unfinished searches are never reported UNSAT.
- SAT returns a non-nil assignment map built from the complete model; every variable is assigned, so the map is valid under the task semantics.
- No globals, clock, filesystem, network, randomness or subprocesses are used.

### Parser / clause builder (`internal/solve/parse.go`, behaviour-preserving internal changes)

- JSON object keys are matched as bytes without allocating strings (escaped keys fall back to the original `parseString` path, so decoded keys behave identically).
- Requirement arrays are preallocated.
- A range's matching versions are stored as the half-open interval `[lo, hi)` over the package's ascending version list instead of allocating a `matches []int` slice per dependency/conflict/root requirement; an inverse `ascPos` array provides O(1) membership tests. This also keeps the emitted canonical clause sets identical to the starter.
- `buildClauses` pre-counts clauses/literals and a single flat arena/offset array is allocated with exact capacity.
- `types.go` was not modified. Error sentinels, limits and parser semantics are unchanged.

### Tests (`internal/solve/solver_contract_test.go`, package `solve_test`)

Black-box tests using only `rimepin/internal/solve` and `rimepin/internal/verify`:

- Empty registry SAT / non-nil empty assignment.
- SAT correctness checked by `verify.Check`, determinism (status, assignment, proof, counters) for SAT and UNSAT.
- Root range endpoints, mixed separators, repeated root requirements, empty ranges, exact version selection.
- Dependency/conflict transitivity, self-dependency tautology, self-conflict unit, conflicts with uninstalled packages, dependency with no matching version.
- A deep SAT backtracking chain: the low-index/high-version branch leads through a 9-package chain to a conflict; only `p0@1.0.0` is satisfiable.
- SAT 3-colouring graphs (14/18 vertices) with planted colourings that require many conflicts; each result is verified and checked for determinism. These exercise multi-level conflict analysis/backtracking and target the wrong-decision-level mutant.
- At-most-one-version tests: single packages (including `pkg-000`, `core`, `a`, `top`, `lib`, and a 250-version package) forced to own two versions must be UNSAT with a proof; two 250-package selector registries make every package index 0..250 / name `pkg-000..pkg-250` essential to the contradiction, so omitting the at-most-one clauses for essentially any one package turns the instance SAT.
- UNSAT proof replay for K4 (no input empty clause/unit clauses, so a real resolution proof is required).
- Error sentinels for malformed JSON, schema errors, unknown packages, range-term limit, dependency/conflict/package/version/root/total-version limits, input-size limit, and negative budget.
- Conflict budget: K4 with `MaxConflicts: 1` must return `ErrBudgetExceeded` and a nil result; large/unlimited budgets must return UNSAT with a replayable proof.

## Files changed

- `environment/internal/solve/solve.go` (rewritten search)
- `environment/internal/solve/parse.go` (performance-only internal changes)
- `environment/internal/solve/solver_contract_test.go` (new)
- `types.go` unchanged.

The submitted patch contains only these three files. Patch generated from `a/internal/solve` vs `b/internal/solve` with `git diff --no-index --no-prefix a b`.

## Commands run and key output

All Go work ran in `golang:1.24-bookworm` (host has no Go toolchain) with the sandbox mounted at `/sandbox`.

```
docker run --rm -v "<sandbox>:/sandbox" -w /sandbox/environment golang:1.24-bookworm \
  bash -c 'export PATH=/usr/local/go/bin:$PATH; go build ./... && go vet ./...'
# BUILD_OK / VET_OK (go vet clean); gofmt -l ./internal/solve printed nothing

go test ./... -count=1
# ok rimepin/internal/solve 0.604s

go test -race ./internal/solve -count=1
# ok rimepin/internal/solve 8.044s

# same test file placed in the untouched starter copy
go test ./internal/solve -count=1
# ok rimepin/internal/solve 10.071s
```

Patch verification on a fresh copy of the starter:

```
git apply --check -p1 /sandbox/submission/solution.patch
# APPLY_CHECK_OK
git apply -p1 /sandbox/submission/solution.patch
# APPLIED_OK
go test ./internal/solve -count=1
# ok rimepin/internal/solve 0.666s
```

Integration checks:

- Generator: 24 instances generated from `bench/seeds.json` (180 packages, ~6.3k-6.9k versions each).
- Full 24-instance `cmd/benchrun` run (starter vs candidate, both verified by `internal/verify`): all 24 statuses valid in both arms.
- Canonical-clause-set differential: SHA-256 over sorted clause literal sets matched starter for all 24 instances.
- Parser error-corpus differential (52 malformed/schema/escaped-key/limit cases): error/status classes matched starter on all 52.

## Measured timings (real numbers)

Measurement was a single non-alternating run over all 24 instances using `cmd/benchrun` (times are `Result` wall time including parsing/clause building, verification outside the timed region) on a shared host. Absolute starter times varied between runs, so ratios below are computed within the same run.

| Set | Starter total | Candidate total | Ratio | Gate |
| --- | ---: | ---: | ---: | ---: |
| SAT total (16 instances) | 40389.9 ms | 1223.7 ms | 0.0303 | <= 0.12 |
| UNSAT total (8 instances) | 15656.4 ms | 594.8 ms | 0.0380 | <= 0.08 |

| Slowest instance | Starter | Candidate | Ratio | Gate |
| --- | ---: | ---: | ---: | ---: |
| SAT slowest (`sat-06` vs `sat-01`) | 3491.2 ms | 153.7 ms | 0.0440 | <= 0.20 |
| UNSAT slowest (`unsat-07` vs `unsat-08`) | 3531.8 ms | 149.7 ms | 0.0424 | <= 0.15 |

Candidate per-instance times in that run (ms):

- SAT: 153.7, 103.2, 119.0, 75.8, 72.4, 62.0, 61.0, 63.0, 88.9, 66.7, 44.2, 62.7, 53.7, 59.2, 59.9, 78.3
- UNSAT: 65.2, 69.4, 54.3, 65.5, 70.6, 61.9, 58.2, 149.7

Candidate conflict/decision counts were tiny on the generated instances (SAT 0-6 conflicts, 3-10 decisions; UNSAT 7-11 conflicts, 6-12 decisions) versus starter 224-282 conflicts/562-668 decisions for SAT and 388-471 conflicts/662-778 decisions for UNSAT.

Parse-only microbenchmark (`go test -bench BenchmarkParse` over `sat-01`/`unsat-07`, 5 iterations):

- Starter `parseInstance`: ~99.0 ms/op and ~120.6 ms/op; 281,855 / 294,550 allocs/op.
- Optimized: ~40.8 ms/op and ~42.2 ms/op; 125,527 / 131,137 allocs/op.

An earlier full run before the parser optimization had candidate totals of about 1.65 s SAT / 0.76 s UNSAT; the run above is the final code.

## Limitations / known gaps

- The official grader uses two warm-up plus seven measured alternating rounds and medians. I did not run that harness: I only have single-run measurements from a shared, noisy host. The ratios above are therefore indicative, not the grader's official numbers; the margin under the gates is substantial in both full runs.
- I did not have access to the hidden contract tests, the reference solution, or the three mutant binaries, so I could not confirm that my tests catch the exact mutants. The tests were designed against the three described failure modes (forgotten backtracking undo, wrong conflict-analysis back-level, omitted at-most-one clauses) and all pass on the untouched starter and on my solver. In particular, the at-most-one tests cover package indices 0..250 and names `pkg-000..pkg-250` via two selector registries, plus single-package cases.
- The parser's internal storage of range matches changed from per-requirement slices to interval bounds. Behaviour was validated by clause-set hashes on all 24 benchmark instances and a 52-case error/status differential against the starter, but not by an exhaustive equivalence proof.
- The candidate solver has no restarts and uses a linear variable-selection scan. That is sufficient for the measured synthetic instances; unknown pathological larger inputs could be slower than a mature SAT solver.
- Peak RSS was not independently analyzed beyond `benchrun` reporting (~20-31 MiB observed on the two-instance runs); it is far below the 512 MiB limit.

## Deliverables

- `submission/solution.patch` (unified diff against starter `environment/`, paths `a/internal/solve/...`, `b/internal/solve/...`)
- `submission/final/parse.go`, `solve.go`, `types.go`, `solver_contract_test.go`
- `submission/MODEL_REPORT.md`
