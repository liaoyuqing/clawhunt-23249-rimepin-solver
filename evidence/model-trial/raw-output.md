# Raw model output (final response of the trial subagent, copied verbatim)

> Agent delivery-23249/model-trial sent a message:

Trial complete. Deliverables under <trial-sandbox>\submission:
- solution.patch (57,651 bytes; only internal/solve/parse.go, solve.go, new solver_contract_test.go; verified on a fresh starter: git apply --check OK, git apply OK, go test ./internal/solve ok 0.666s)
- MODEL_REPORT.md
- final/{parse.go,solve.go,types.go,solver_contract_test.go}

Built: deterministic CDCL solver (two-watched literals, 1-UIP learning, VSIDS-style activity, saved phases, resolution-proof recording including level-0 reverse-trail resolution, budget handling, full valid SAT model). types.go untouched; parser internally optimized (interval range matches, allocation-free JSON keys, pre-sized clause arena) while preserving canonical clause sets/errors.

Measured timings (single non-alternating 24-instance benchrun run on shared host; same-run ratios):
- SAT total: starter 40,389.9 ms -> candidate 1,223.7 ms = 0.0303x (gate <=0.12)
- UNSAT total: starter 15,656.4 ms -> candidate 594.8 ms = 0.0380x (gate <=0.08)
- SAT slowest: 3,491.2 ms -> 153.7 ms = 0.0440x (gate <=0.20)
- UNSAT slowest: 3,531.8 ms -> 149.7 ms = 0.0424x (gate <=0.15)
All 24 statuses valid via verify.Check. Candidate conflicts 0-11 per instance. Parse microbench: 99.0/120.6 ms -> 40.8/42.2 ms, allocs 281,855/294,550 -> 125,527/131,137.

Tests: go build/vet clean; gofmt -l empty; go test ./... final ok 0.604s; go test -race ./internal/solve ok 8.044s; same test file on untouched starter ok 10.071s. Differential checks: canonical clause-set SHA-256 matched starter on all 24 instances; 52-case parser error/status corpus matched starter 52/52. Tests include planted 3-colouring SAT graphs, deep backtracking chain, K4 proof replay, at-most-one selector registries covering package indices 0..250 and names pkg-000..pkg-250, root-range/dependency/conflict/determinism/errors/limits/budget.

Known gaps: did not run official 7-round alternating grader or the three hidden mutants; test-mutant capture is inferred by design. Perf numbers are single-run, not medians. No further work outstanding. gen/ scratch removed.

---

Redaction note: the host path of the trial sandbox in the raw message was replaced by <trial-sandbox>; the
verbatim message is kept outside the repository in the work directory. The same files are stored here as
final.patch, MODEL_REPORT.md and final/.
