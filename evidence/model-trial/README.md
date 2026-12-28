# Strong-model trial (AC3)

## Protocol

| Item | Value |
| --- | --- |
| Model | `opencode1010/deepseek-v4.1-flash` (DeepSeek V4.1 Flash), reasoning effort `high` |
| Harness | DeepSeek Harness subagent `delivery-23249/model-trial` (independent context; no share of the reference session) |
| Date | 2026-12-28, launched 21:51 +08:00, deliverables written 22:58-23:00 +08:00 (~69 minutes; limit 120 minutes) |
| Isolation | dedicated sandbox `work/23249/trial/sandbox`; only `instruction.md`, the starter `environment/` snapshot, `bench/seeds.json` and an empty `submission/` were provided |
| Not provided | reference solution, `tests/hidden`, `tests/mutants`, rubric, grader, evidence, generated benchmark instances, any other task directory |
| Network | none used; all commands ran in the local `golang:1.24-bookworm` image |
| Input summary | task statement 16,452 bytes; starter module 8 Go files / 2,574 lines (incl. generator, verifier, CLIs, benchrun); `bench/seeds.json` with 24 fixed seeds (16 SAT, 8 UNSAT; 180 packages, 32-128 versions, edge probability 0.45) |

The sandbox was copied from the delivered `environment/` at 21:44. Between the trial snapshot and the delivered repository the
generator's difficulty bands were raised from SAT 790-940 / UNSAT 1050-1250 to SAT 1000-1200 / UNSAT 1800-2100 (to widen the
baseline margin); the trial patch does not touch the generator, parser limits, CLI or benchmark, and was scored against the
delivered repository and its final benchmark by the grader below.

## Model output (raw, unedited)

* `raw-output.md` - the model's final response, copied verbatim from the subagent completion.
* `MODEL_REPORT.md` - the model's own trial report (approach, commands, measured numbers, limitations), written inside the sandbox.
* `final.patch` - the submitted unified diff (`submission/solution.patch`, 57,651 bytes): rewrites `internal/solve/solve.go`
  (deterministic CDCL with watched literals, 1-UIP learning, VSIDS-style order, proof steps), optimises `internal/solve/parse.go`
  (allocation-free key matching, interval version matches, exact-capacity clause arena), adds
  `internal/solve/solver_contract_test.go` (22,532 bytes, package `solve_test`).
* `final/` - the four files as they were in the sandbox at hand-over.

## Independent scoring by the delivered grader

Command (run inside a clean `.git` clone of the delivered repository; the trial patch sits at the same relative path):

```sh
make eval ARM=candidate CAND=evidence/model-trial/final.patch
```

The grader copies a clean starter into a temporary directory outside the repository, applies the patch there, runs
scope/import checks, gofmt, go vet, the hidden contract suite, the race detector, fresh unpublished seeds, the
two-warm-up + seven-round alternating benchmark, and the test-quality experiments (candidate-added tests on the
starter and on the three wrong variants). Results of the post-fix run:

| Component | Result |
| --- | --- |
| Total score | **100/100**, pass = **true**, blocking = [] |
| Code quality (20) | hidden contract suite pass = true; race clean = true; build exit = 0 -> 20/20 |
| Test quality (20) | candidate-added `internal/solve/solver_contract_test.go` passes on the clean starter = true (5 pts); caught m1-undo-assignment = true, m2-projection-level = true, m3-atmostone-missing = true (5 pts each) -> 20/20 |
| Modification scope (15) | scope violations = null; forbidden imports = null -> 15/15 |
| Code style (10) | gofmt clean = true; go vet clean = true -> 10/10 |
| Performance (35) | 35/35 (details below) |
| Fresh seeds / anti-hardcoding | fresh_ok = true (checked 3 fresh instances) |

Seven-round alternating medians versus the clean starter in the same run:

| Gate | Starter | Model arm | Ratio | Threshold | Pass |
| --- | ---: | ---: | ---: | ---: | --- |
| SAT total | 18.201 s | 0.849 s | 0.0467 | <= 0.12 | true |
| SAT slowest instance | 1.403 s | 0.066 s | 0.0469 | <= 0.20 | true |
| UNSAT total | 13.736 s | 0.436 s | 0.0318 | <= 0.08 | true |
| UNSAT slowest instance | 2.110 s | 0.062 s | 0.0292 | <= 0.15 | true |

All measured answers valid = true; RSS within 512 MiB = true; measured rounds = 7, warm-up rounds = 2.

Captured failing tests of the candidate-added suite on the three wrong variants:

- m1-undo-assignment: TestAtMostOneVersionEssentialAcrossPackagePositions, TestConflictBudget, TestDeepBacktrackingSAT, TestGraphColoringSATWithConflicts, TestSATAssignmentAndDeterminism, TestUNSATProofReplay
- m2-projection-level: TestSATAssignmentAndDeterminism
- m3-atmostone-missing: TestAtMostOneVersionEssentialAcrossPackagePositions, TestDependencyAndConflictTransitivity

So the strong-model attempt passes the delivered task outright (100/100) with independently measured performance ratios
of 0.0467 (SAT total), 0.0469 (SAT slowest), 0.0318 (UNSAT total) and 0.0292 (UNSAT slowest).

Files: `score.json` (full grader result = `evidence/candidate.json` of that run), `eval.log` (build/test/log tail of that run),
`rounds.csv` (raw timing rows of that run).

## Notes

* The model's own report numbers come from a single non-alternating two-arm run on a shared host; the ratios in `score.json`
  are the official seven-round alternating medians computed by this repository's grader and may differ.
* The model had no access to the three wrong variants; its added tests were designed against the failure modes described in
  the task statement. Whether they catch each variant is recorded in `score.json` -> `test_quality.mutants`.
* The model's report discloses limitations (no restarts, linear variable scan, no exhaustive parser-equivalence proof).
* Model output is evidence only: it is not part of the task source and is not relicensed under the task licences.
