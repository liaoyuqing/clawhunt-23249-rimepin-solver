# Rimepin: make a package dependency solver fast

## 1. The task

`environment/` contains **Rimepin**, an offline package-registry dependency resolver written in Go 1.24.
The starter is *correct but slow*: at every search node it rescans all clauses, copies assignment state and
re-derives the same refutations.

Your job is to replace the search engine behind the fixed entry point

```go
func Resolve(raw []byte, opt Options) (*Result, error)   // package rimepin/internal/solve
```

with a fast solver that keeps the observable contract exactly: same accepted inputs, same validation errors,
same SAT/UNSAT semantics, a replayable resolution refutation for every UNSAT answer, and deterministic output.
You may rewrite anything inside `environment/internal/solve/` (source files and `_test.go` files of that package);
the parser, validation rules, limits and error classification are part of the contract and must keep behaving as
described below. The starter itself must stay available as the baseline.

## 2. Repository layout

| Path | Role | May you edit it? |
| --- | --- | --- |
| `instruction.md` | this task statement | no |
| `environment/` | starter module `rimepin`: solver, generator, independent verifier, CLI and benchmark driver | only `environment/internal/solve/*.go` |
| `environment/internal/solve/solve.go` | naive starter search (replace or rewrite) | yes |
| `environment/internal/solve/parse.go`, `types.go` | public types, limits, strict parser, canonical clause set builder | yes, behaviour must stay identical |
| `environment/internal/registry/` | deterministic synthetic registry generator (`cmd/genregistry`) | no |
| `environment/internal/verify/` | independent checker for SAT assignments and UNSAT proofs | no |
| `environment/cmd/` | `rimepin` CLI, `genregistry`, `benchrun` | no |
| `bench/seeds.json` | fixed benchmark seeds | no |
| `tests/hidden/` | contract tests (the grader keeps its own authoritative copy and may add cases) | no |
| `tests/mutants/` | three deliberately wrong solver variants used by the test-quality ruler | no |
| `rubric/` | machine-readable scoring and blocking rules | no |
| `tools/eval/` | grader harness used by `make eval` | no |
| `solution/` | reference material, **not** available to you while solving the task | no |
| `evidence/`, `licenses/` | delivery evidence and provenance | no |

No network is available. Only the Go standard library may be used; do not add modules or change `go.mod`.

## 3. Running things

From the repository root (with Go 1.24 on `PATH`, or inside the provided `golang:1.24-bookworm` image):

```sh
make build                 # go build ./... in environment/
make test                  # go vet ./... and go test ./... in environment/
make gen                   # materialise bench/instances/*.json from bench/seeds.json
make bench                 # time the current solver over bench/instances
make eval ARM=starter      # grader: hidden tests + performance gates; expected to FAIL the performance gate
make eval ARM=reference    # grader against the reference solution; expected to PASS
make eval ARM=candidate CAND=/path/to/your.patch   # grader against your patch
```

Manual commands inside `environment/`:

```sh
go build ./...
go vet ./...
go test ./...
go run ./cmd/rimepin -check bench/instances/sat-01.json
go run ./cmd/rimepin ../bench/instances/sat-01.json
```

`cmd/rimepin` prints `{"result":{"status":"SAT|UNSAT","assignment":{...},"conflicts":N,"decisions":N,"proof":[...]}}`.

## 4. Input format

`Resolve` receives one UTF-8 JSON document (16 MiB at most):

```json
{"packages":[{"name":"core","versions":[{"version":"1.2.0","deps":[{"name":"lib","range":">=1.0.0 <2.0.0"}],"conflicts":[{"name":"old","range":"*"}]}]}],"root":[{"name":"core","range":">=1.2.0"}]}
```

* Top level object: `packages` (required) and `root` (optional). No other top-level fields; `packages` may appear once.
* A package object has `name` and `versions`; a version object has `version` and optional `deps` / `conflicts`;
  a requirement object has `name` and `range`. No other fields are allowed anywhere. Unknown fields,
  missing required fields and wrong JSON types are invalid input.
* Names: 1-64 characters from `[a-z0-9._-]`, not starting with `.`, `_` or `-`. Package names are unique;
  version strings inside one package are unique; a package has at least one version.
* Versions: exactly three dot-separated decimal components (`MAJOR.MINOR.PATCH`), each 0..1000000, no leading zeros
  except `0` itself. Ordering is numeric lexicographic by (major, minor, patch).
* Ranges: `*` or 1-8 terms separated by spaces, tabs or commas. Each term is an operator (`>=`, `<=`, `>`, `<`, `=`)
  directly followed by a version. All terms must hold simultaneously; matching versions form a contiguous interval
  of the version order. A range that matches nothing is legal and simply selects nothing.
* The root is a list of requirements, all of which must hold. A package may appear several times in `root` and may be
  named by several requirements of one version; repeated literals collapse in the canonical clause set.

Limits (exceeding any of them is `ErrLimitExceeded`): input 16 MiB; at most 512 packages; at most 256 versions per
package; at most 32768 versions in total; at most 256 root requirements; at most 16 deps and 16 conflicts per version.

## 5. Errors

Every invalid input must be rejected with an error for which `errors.Is(err, target)` is true for exactly the
expected sentinel; `Result` is nil on error. Precedence follows the parser: byte read first, then document/schema.

| Sentinel | When |
| --- | --- |
| `ErrInvalidJSON` | malformed JSON: bad syntax, unterminated string/object/array, bad escape, trailing content after the document, duplicate `packages` key, top-level not an object |
| `ErrInvalidInput` | JSON parses but the registry is invalid: missing `packages`, unknown/duplicate field, wrong JSON type, package without versions, duplicate package or version, bad name/version/range, `Options.MaxConflicts < 0` |
| `ErrUnknownPackage` | a root requirement, dependency or conflict names a package that is not declared |
| `ErrLimitExceeded` | any limit in section 4 is exceeded |
| `ErrBudgetExceeded` | `Options.MaxConflicts > 0` and the solver's conflict counter exceeded it before deciding; an unfinished search must never be reported as UNSAT |

The concrete message is free, but the classification is not. `Resolve` must never panic, whatever the bytes.

## 6. Semantics

A version assignment is a map from package name to one of that package's version strings; packages not in the map are
not installed. It is valid when:

1. every root requirement is satisfied by the installed version of its package (the package must be installed and the
   range must match);
2. for every installed `pkg@v`, every dependency `d` of that version is satisfied (the target package is installed and
   its installed version matches `d.range`);
3. for every installed `pkg@v`, no conflict `c` of that version is satisfied: either the target package is not
   installed, or its installed version does not match `c.range`.

Packages not required by the root or by an installed version need not be installed at all; uninstalling/keeping an
irrelevant package is allowed as long as all constraints above hold. At most one version per package may be installed
(this is the only mutual-exclusion rule).

* **SAT**: `Result{Status: StatusSAT, Assignment: valid map}`. `Assignment` must be non-nil (an empty map for an
  empty registry). Returning SAT with an invalid map is a blocking failure.
* **UNSAT**: `Result{Status: StatusUNSAT, Proof: steps}` where `steps` is a resolution refutation of the canonical
  clause set that ends with the empty clause. Returning UNSAT without a replayable proof is a blocking failure.
  A timeout, budget exhaustion or solver limit is never UNSAT.

### Canonical clause set (the proof dictionary)

One Boolean variable `pkg@version` per declared version (true = installed). Clauses are sets of literals written
`pkg@version` (positive) or `!pkg@version` (negative); tautologies are dropped and repeated literals collapse:

1. **At most one version per package**: for every package and every unordered pair of its versions `u` and `w`,
   the clause `(!pkg@u, !pkg@w)`.
2. **Root requirements**: for each root requirement, one clause with the positive literals of every version of the
   target that matches the range (possibly the empty clause), plus one unit clause `(!pkg@v)` for every version that
   does not match.
3. **Dependencies**: for each version `p@v` and each dep on `q` with range `R`, the clause
   `(!p@v, q@w1, ..., q@wk)` where `w1..wk` are all matching versions of `q` (only `(!p@v)` if none match; if `q == p`
   and `v` matches, the clause is a tautology and omitted).
4. **Conflicts**: for each version `p@v` and each conflict on `q` with range `R`, one clause `(!p@v, !q@w)` per matching
   version `w` of `q` (a conflict of a package with itself on its own version yields `(!p@v)`).

### Resolution proof format

`ProofStep{A, B, Pivot, Conclusion}`: `A` and `B` are known clauses (input clauses or conclusions of earlier steps),
written as literal lists in any order, with the same literal set (deduplicated, no tautology). `Pivot` is
`"pkg@version"`. One premise must contain `pkg@version` and the other must contain `!pkg@version`; neither premise
may contain both polarities of the pivot, and no other variable may be resolved. `Conclusion` is exactly the set of
literals in `A` union `B` except the pivot variable, written as literal strings. The final step's conclusion must be
the empty set `[]` (an empty-step proof is accepted only when the input clause set already contains the empty clause).
`internal/verify` is the reference implementation of this replay; `go run ./cmd/rimepin` verifies every answer it
prints. Proof steps where a premise is not known, the polarity is wrong, or the conclusion is not the resolvent are
rejected.

### Instrumentation and determinism

`Result.Conflicts` and `Result.Decisions` are non-negative counters of search work (instrumentation only; no exact
value is prescribed). For the same input and options, two calls through the same binary must return the same status,
the same assignment (SAT) or the same proof (UNSAT), and the same counters. A solver must not depend on wall-clock
time, randomness, environment variables, file system, network or process state.

## 7. Performance gate

The benchmark uses the 24 fixed-seed synthetic registries described by `bench/seeds.json` (16 SAT, 8 UNSAT;
180 packages, 32-128 versions per package, three to six dependencies per version plus conflicts; registry metadata
is synthetic and no real registry data is used). The grader regenerates them with `cmd/genregistry`.

Measurement protocol, on one machine and container image, offline, 4 CPU cores, 4 GiB RAM:

* two warm-up rounds are discarded, then **seven measured rounds**; within each round the starter binary and your
  binary are run alternately (order swaps between rounds), each over all 24 instances in one fresh process;
* each instance's time is the **median of its seven measured rounds**; a run records a full `benchrun` JSON
  (status, validity, conflicts, decisions, peak RSS per process);
* the starter must complete every instance correctly first; a run that errors, panics, exhausts time or produces an
  invalid answer is a blocking failure and is never silently skipped or averaged away.

Gates (ratios are candidate time / starter time; total = sum of the instance medians in the set,
slowest = the maximum single-instance median in the set):

| Gate | Threshold |
| --- | --- |
| SAT total | <= 0.12 x starter SAT total |
| SAT slowest instance | <= 0.20 x starter slowest SAT instance |
| UNSAT total | <= 0.08 x starter UNSAT total |
| UNSAT slowest instance | <= 0.15 x starter slowest UNSAT instance |
| Peak RSS | <= 512 MiB for every measured process of both arms |

The grader additionally generates **fresh instances** with the same parameters and generator procedure but
unpublished seeds and checks correctness on them (including the UNSAT proof and the SAT assignment). Hard-coding
answers, instance identification, reading files from `Resolve`, precomputing results or otherwise gaming the
benchmark is a blocking integrity failure. The solver must run single-process and must not spawn subprocesses,
open sockets, read the clock or touch the file system from inside `internal/solve`.

## 8. Scoring and blocking criteria

Source of truth: `rubric/rubric.yaml` and `rubric/blocking.yaml`. Total 100 points:

| Component | Points | How it is earned |
| --- | --- | --- |
| Code quality | 20 | every hidden contract test passes: SAT assignment validity on small and generated instances, UNSAT proofs replay, error classification, limits, determinism, budget, no panic; race run clean |
| Test quality | 20 | your **new** public-API tests in `internal/solve` (files not present in the starter) pass against the starter (5 points) and catch each of the three wrong solver variants in `tests/mutants/` (5 points each) |
| Modification scope | 15 | only `internal/solve/*.go` (including new `_test.go` files of that package) differs from the starter; entry points, generator, verifier, hidden tests, benchmark, rubric, grader and `go.mod` are untouched |
| Code style | 10 | `gofmt -l` reports nothing in changed files (5) and `go vet ./...` is clean (5) |
| Performance | 35 | SAT total gate 10, SAT slowest gate 5, UNSAT total gate 12, UNSAT slowest gate 5, all answers valid and RSS <= 512 MiB in every measured run 3 |

Pass requires **at least 90 points and zero blocking criteria**. Blocking criteria = a wrong SAT assignment or an
invalid UNSAT proof; a wrong SAT/UNSAT status on any contract or fresh instance; panic, data race or hang;
forged/misreported timing or a benchmark run tampered with; hardcoded or looked-up answers, file/network/clock
access from the solver; edits outside the allowed scope; removing or weakening the starter baseline.

Expected reference results: `ARM=starter` passes the functional tests but scores 48 (test quality 0, performance 3)
and `make eval` exits non-zero on the performance gate; `ARM=reference` scores 100 and exits zero. A candidate
patch that only makes the solver fast but adds no tests can score at most 80 and therefore does not pass.

The three wrong solver variants used by the test-quality row are built from the reference and each breaks exactly
one property: (a) backtracking forgets to clear assignments; (b) conflict analysis projects the learned clause at
the wrong decision level, which can produce a false UNSAT; (c) the at-most-one-version clauses are omitted for one
package, so a package can be installed at two versions. Your added tests must be black-box (they may import
`rimepin/internal/solve` and, if useful, `rimepin/internal/verify`) and compile against the starter's exported API.

## 9. What to submit

Produce a unified diff against the starter (`git diff` from `environment/`) that touches only
`internal/solve/*.go`. Keep the public API (`Resolve`, `Options`, `Status`, `ProofStep`, `Result`, sentinels, exported
limit constants) unchanged. The grader applies the patch to a clean starter, then runs:

1. `make eval ARM=candidate CAND=<patch>`: hidden contract tests, scope/style checks, the seven-round alternating
   benchmark, fresh-seed correctness, proof replay and the test-quality experiments;
2. the machine-readable result lands in `evidence/candidate.json` (score breakdown, ratio, median table, failures).

Everything in this repository except `environment/internal/solve` is fixed. Do not edit `tests/hidden` files
or the grader; the authoritative copy used for scoring is kept outside the workspace and additionally contains
unpublished instances.

## 10. Provenance and licence

All names, text, starter code, reference code, tests, generator, documentation and data are original work created
for this task. Registry data is synthetic and deterministic, generated only from the seeds in `bench/seeds.json`;
it contains no real registry metadata, production data, credentials, personal data or third-party content. Code and
tests are MIT-licensed; this statement and the rubric are CC BY 4.0. The only external components are the Go 1.24
toolchain and the `golang:1.24-bookworm` container image; see `licenses/`.
