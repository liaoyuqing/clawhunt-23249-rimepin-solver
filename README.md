# Rimepin task package: package-manager dependency solving under a performance gate

This repository is a complete, offline, reproducible Go 1.24 benchmark task for *performance optimization*
in the package-manager domain. A correct but naive dependency resolver (`environment/`) must be replaced by
a fast one without changing its observable contract. Everything needed to grade, reproduce and audit the task
lives in this repository: task statement, starter, deterministic synthetic registry generator, reference
solution, independent verifier, contract tests, three deliberately wrong solver variants, machine-readable
rubric and blocking criteria, an executable grader, delivery evidence, and licence/provenance notes.

* Task statement for the solver: [`instruction.md`](instruction.md)
* One-page evaluation summary: [`rubric/rubric.yaml`](rubric/rubric.yaml) and [`rubric/blocking.yaml`](rubric/blocking.yaml)
* Evidence from the delivered run: [`evidence/`](evidence/)

## Repository layout

| Path | What it is |
| --- | --- |
| `instruction.md` | Task statement: input format, limits, error classes, SAT/UNSAT semantics, proof format, change scope, performance gates, scoring, submission |
| `environment/` | Go module `rimepin` (Go 1.24, standard library only): starter solver, strict parser, canonical clause builder, verifier, registry generator, CLI, benchmark runner, `Dockerfile` |
| `solution/` | Reference solver overlay (`solve.go`, `cdcl.go`) and an equivalent `reference.patch` against the starter; not part of what the solver sees |
| `bench/seeds.json` | The 24 fixed seeds and parameters of the benchmark (16 SAT, 8 UNSAT) |
| `tests/hidden/contract_test.go` | Black-box contract suite (semantics, proofs, errors, limits, determinism, budget, fresh seeds) |
| `tests/mutants/` | Three wrong solver variants (patches against the reference) + `manifest.json` |
| `rubric/` | `rubric.yaml` (points) and `blocking.yaml` (zero-tolerance criteria) |
| `tools/eval/` | Executable grader (`module rimepin-eval`, standard library only) |
| `evidence/` | Machine-readable results from the delivered runs, model-trial records, build/test logs |
| `licenses/` | Provenance and licence texts for code, text, toolchain and image |
| `Makefile` | `build`, `test`, `gen`, `bench`, `eval`, `fmt`, `clean` |

## Requirements

* Go 1.24 (`golang:1.24-bookworm` is the pinned image used for all recorded evidence);
* GNU make for the convenience targets;
* no network access and no third-party Go modules: `environment/go.mod` declares only `module rimepin` / `go 1.24`.

All commands below are run from the repository root. In a container:

```sh
docker build -f environment/Dockerfile -t rimepin-task .
docker run --rm -it -v "$PWD:/work" -w /work rimepin-task bash
```

## Quick start

```sh
make build                         # go build ./... in environment/
make test                          # go vet ./... and go test ./... in environment/
make gen                           # materialise bench/instances/*.json from bench/seeds.json
make bench                         # generate + time the current environment solver on all 24 instances
make eval ARM=starter              # hidden tests + seven-round benchmark; expected to fail the performance gate
make eval ARM=reference            # full reference arm; expected to score 100 and exit 0
make eval ARM=candidate CAND=path/to/solution.patch   # a submitted patch on top of the starter
make fmt                           # list unformatted files in environment/
```

`make eval` rejects an `ARM=candidate` run without `CAND`. It writes its conclusions to `evidence/<arm>.json`,
`evidence/mutants.json`, `evidence/build.log`, and (when timing runs) `bench/rounds.csv`. Exit status is 0 only
for a passing arm (score at least 90 and no blocking criterion). The starter arm is deliberately failing the
performance gate, so `make eval ARM=starter` is expected to exit non-zero.

Instantiated benchmark documents (`bench/instances/`) and the working directory `.eval/` are generated and
git-ignored. They are regenerated bit-for-bit from `bench/seeds.json` by the generator.

## The task in brief

`solve.Resolve(raw []byte, opt Options) (*Result, error)` receives one registry document: packages with 32-128
versions each, each version carrying range dependencies and conflicts; a list of root requirements. It must
return a valid SAT assignment or an UNSAT answer together with a replayable resolution refutation of the
canonical clause set. The starter is a textbook naive backtracker: it rescans every clause at every node and
rebuilds refutations by hand. The reference replaces it with a clause-learning SAT engine: watched literals,
first-UIP learning, non-chronological backjumping, VSIDS branching, restarts, learnt-clause cleanup, and one
recorded resolution step per reason resolution. The contract (parsing, validation, limits, error sentinels,
proof format, determinism) is unchanged.

Benchmark protocol: 16 SAT + 8 UNSAT fixed-seed instances of 180 packages and roughly 2 MiB each. Two warm-up
rounds are discarded; seven measured rounds alternate the starter binary and the evaluated binary, each run
processing all 24 instances in one fresh process. Per-instance times are medians over the seven rounds.
Ratios are evaluated against the starter on the same machine and image:

| Gate | Threshold |
| --- | --- |
| SAT total time | at most 0.12x starter |
| SAT slowest instance | at most 0.20x starter |
| UNSAT total time | at most 0.08x starter |
| UNSAT slowest instance | at most 0.15x starter |
| peak RSS | at most 512 MiB in every measured process |

Every measured answer is checked by the independent verifier (`internal/verify`): SAT assignments must
satisfy all root, dependency and conflict rules; UNSAT proofs must replay resolution steps from the canonical
input clause set and end in the empty clause. The grader also checks three unpublished fresh seeds for the
same correctness, and runs the contract suite against three wrong solver variants (forgotten undo on
backtracking, wrong learned-clause projection level, omitted at-most-one clauses) to score the quality of
candidate-added tests.

## Scoring

100 points = code quality 20 + test quality 20 + modification scope 15 + code style 10 + performance 35;
at least 90 points and zero blocking criteria are required to pass. See [`rubric/rubric.yaml`](rubric/rubric.yaml)
and [`rubric/blocking.yaml`](rubric/blocking.yaml). Expected reference results: `ARM=starter` scores 48 and
fails the performance gate; `ARM=reference` scores 100 and passes. The exact numbers and ratios of the
delivered run are in `evidence/starter.json` and `evidence/reference.json`.

## Evidence produced by the grader

| File | Content |
| --- | --- |
| `evidence/starter.json` | score breakdown, functional/style/scope results, test-quality result, benchmark ratios and medians for the starter arm |
| `evidence/reference.json` | the same for the reference arm, including all four performance ratios and the RSS check |
| `evidence/mutants.json` | starter passes the contract suite; which tests fail for each of the three wrong variants |
| `evidence/build.log` | go version, gofmt/go build/go vet output, hidden/race/full test tails, fresh-seed and mutant summaries |
| `bench/rounds.csv` | every raw timing row: round, arm, instance, kind, ns, rss_kib, valid, status, conflicts, decisions, proof_steps |
| `evidence/model-trial/` | independent strong-model attempt: model name/version, input summary, raw output, final patch, per-item scoring and clean-directory rerun |

Evidence files are written by the grader; no timing number or pass count is typed by hand. `make eval` rewrites
the files of the arm it evaluates and `evidence/mutants.json` / `evidence/build.log` on each run. The committed
`bench/rounds.csv` is the raw table of the reference-arm run (both arms, all rounds).

## Environment and reproducibility notes

* Image: `golang:1.24-bookworm` (Docker official image), `go version go1.24.13 linux/amd64` in the recorded runs.
* Generator: all registry metadata is synthetic and deterministic. `cmd/genregistry` produces the same bytes
  for the same `bench/seeds.json`; version write order is permuted per package, and the generator accepts only
  graphs whose starter search cost lies in fixed bands (SAT 1000-1200, UNSAT 1800-2100 decision+conflict steps).
* No real registry, no production data, no credentials, no personal data, no third-party datasets or models.
* `Resolve` is deterministic and runs in-process; the solver code in `internal/solve` imports only the Go
  standard library, does not touch files, network, clock or subprocesses, and is checked by the grader for
  forbidden imports and for edits outside `internal/solve`.
* The hidden contract suite under `tests/hidden/` is the local mirror of the grader's authoritative copy; the
  grader also adds unpublished fresh seeds. Do not weaken it.

## Provenance and licences

All names, task text, starter code, reference code, tests, generator, documentation and data were created for
this task. Code and tests are MIT-licensed; the task statement, README and rubric are CC BY 4.0. The only
external components are the Go 1.24 toolchain and the `golang:1.24-bookworm` image. Details and texts are in
[`licenses/`](licenses/).
