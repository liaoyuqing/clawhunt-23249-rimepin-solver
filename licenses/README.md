# Provenance and licences

All task content in this repository is original work created for this task package. Nothing is copied from a
real package registry, production system, private dataset or third-party codebase.

| Component | Where | Origin | Licence |
| --- | --- | --- | --- |
| Task statement and README | `instruction.md`, `README.md`, `rubric/` | original text | CC BY 4.0 (see `CC-BY-4.0.txt`) |
| Starter solver, parser, clause builder, verifier, generator, CLIs, benchmark driver | `environment/` | original Go code | MIT (see `MIT.txt`) |
| Reference solver | `solution/` | original Go code | MIT |
| Contract tests, mutants, grader | `tests/`, `tools/eval/` | original code | MIT |
| Benchmark data | generated from `bench/seeds.json` | synthetic, deterministic, fixed-seed generation | MIT / CC BY 4.0 (data) |
| Go 1.24 toolchain | container image | The Go Authors | BSD 3-Clause (see `Go-toolchain-BSD-3-Clause.txt`) |
| `golang:1.24-bookworm` image | container runtime | Docker Official Images, based on Debian | image notices in the image; see https://github.com/docker-library/golang |

## What is NOT used

* No real registry metadata, package bodies, timestamps, authors, download counts or registry responses.
* No production data, no valid credentials, no personal data, no trademarks or logos.
* No third-party Go modules: `environment/go.mod` has no `require` directives; `tools/eval/go.mod` has no
  dependencies. Only the Go standard library is used.
* No external services or paid assets. The task runs fully offline.

## Data generation statement

Every benchmark instance is produced by `environment/internal/registry/gen.go` from a seed in
`bench/seeds.json`. Names are `pkg-000` ... `pkg-179`; versions are `N.0.0`; dependencies, conflicts and the
underlying small graph are drawn from a documented deterministic generator (math/rand with the seed).
The generator keeps a graph only if the starter's simulated search cost falls in fixed bands, so the
benchmark difficulty is stable; this filter is deterministic for a given seed. Version write order is shuffled
per package. Regenerating with the same seeds reproduces identical bytes (SHA-256 manifest printed by
`cmd/genregistry` and recorded in `evidence/build.log` / benchmark manifests).

## AI assistance disclosure

The task package was authored with AI assistance (DeepSeek Harness agents) and reviewed and executed by the
delivery operator. All code and text are original outputs of this work; no third-party content was ingested.
The recorded model trial in `evidence/model-trial/` is evidence only: its output is not included in the task
source and is not relicensed by the task licence.

## Attribution for reuse

"Rimepin task package (package-manager dependency solving under a performance gate), 2026, original work
created for this repository." When redistributing code, keep the MIT notice; when redistributing the text,
credit the task package under CC BY 4.0 and indicate changes.
