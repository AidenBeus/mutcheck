# Final Project Report: mutcheck

## Project summary

`mutcheck` is a Go mutation-testing CLI that deliberately makes one small AST-level change at a time in an isolated copy of a trusted Go project, runs the existing tests, and reports whether those tests detected the change. It helps developers find gaps that ordinary line or branch coverage can miss, and it can run locally or through a reusable GitHub Actions workflow.

## Diagrams

### Local execution flow

```mermaid
flowchart LR
    A[Developer selects Go file or package directory] --> B[Validate source selection and Go build settings]
    B --> C[Discover supported AST mutations]
    C --> D[Run unmodified baseline tests once]
    D -->|Baseline passes| E[Copy project to an isolated temporary workspace]
    E --> F[Apply one mutation]
    F --> G[Run go test with timeout]
    G --> H[Classify result: killed, survived, timeout, invalid, or error]
    H --> I[Terminal report, JSON report, and optional GitHub summary]
    D -->|Baseline fails| J[Stop: mutation score is not meaningful]
```

### Component diagram

```mermaid
flowchart TB
    CLI[cmd/mutcheck\nCLI and input validation] --> App[internal/app\nrun coordination]
    App --> Mutation[internal/mutation\nGo AST discovery and mutation]
    App --> Execution[internal/execution\nworkspace copying, go test, timeouts]
    App --> Domain[internal/domain\nmutant/result/summary models]
    Domain --> Report[internal/report\nterminal, JSON, GitHub Markdown]
    Report --> Local[Local developer]
    Report --> Actions[GitHub Actions summary and artifact]
```

## How to Run

The recommended sequence is:

1. Run `go run ./cmd/mutcheck run --project .\internal\app\testdata\sample --source . --packages ./...`.
2. View and understand a killed mutation and a surviving mutation with its source context.
3. Understand that the original project was not modified because each mutant uses a temporary workspace.
4. This workflow can be used by any other Github Repo.

![GitHub Actions mutation-testing summary](docs/images/github-actions-summary.png)

## What I learned

1. **Test execution is the hardest part of developer tooling.** A useful mutation engine needs isolated workspaces, a passing baseline, timeouts, process-tree cleanup, and clear classification of test failures versus compile or execution errors.

2. **Cross-platform process cleanup matters.** A timeout must end the test process and its children. The project uses Windows Job Objects on Windows and process groups on Unix-like systems to avoid leaving test binaries running.

3. **Mutation score needs context.** A surviving mutant can identify a missing test, but it can also be an equivalent mutation. Timeouts, invalid code, and execution errors are reported separately and are excluded from the score.

4. **CI integration needs secure defaults.** The GitHub workflow uses read-only permissions, avoids secrets, stores source-free JSON, and writes a bounded summary instead of dumping test output into the Actions page.

## Does the project integrate with AI?

The released mutation-testing program does **not** integrate AI at runtime. It does not send target source code or test output to an AI service; all mutation discovery, workspace creation, test execution, and reporting happen locally or in GitHub Actions.

## How I used AI to build the project

I used Codex as a development assistant for planning, implementing Go code, writing tests, improving documentation, and explaining design tradeoffs. I also used an OpenCode agent as an independent reviewer to examine safety, timeout cleanup, GitHub Actions behavior, report ordering, source discovery, and cross-platform edge cases. I treated AI suggestions as review input rather than as final authority: fixes were added to the repository and then checked with `go test`, `go vet`, focused failure-path tests, and manual workflow runs.

## Why this project is interesting to me

This project is interesting to me because it combines Go, automated testing, developer tooling, and CI/CD in one practical system. My workplace uses Go, so building a tool that operates on real Go modules gave me experience with the language ecosystem beyond a typical application project. I also like that mutation testing produces an actionable question: not merely whether code executed, but whether the tests would notice if behavior changed.

## Reliability, scaling, performance, authentication, and concurrency

### Failover and failure handling

The tool first runs the unmodified baseline tests. If they fail, the run stops because a mutation score would not be meaningful. Each mutant then has an independent temporary workspace and is classified as killed, survived, timeout, invalid, or error. A timeout terminates the full test process tree, and temporary workspaces are cleaned up after use. This is failure isolation rather than distributed failover; one mutant failure does not corrupt the original project or prevent the report from describing other completed mutants.

### Scaling and performance

`mutcheck` is intentionally sequential in this MVP. Runtime grows roughly with the number of mutation candidates because every candidate gets its own copied workspace and test execution. The baseline runs once per selected file/directory run, while directory mode combines eligible files into one report. Parallel mutation execution, caching, and distributed workers are deferred because correctness, reproducibility, and safe cleanup were higher priorities for this project.

### Authentication and sensitive data

The local CLI has no accounts, network authentication, or credential storage. The GitHub Actions workflow uses read-only repository permissions and accepts no secrets. Workspace copying excludes `.git`, `.env`, `.env.*`, `.pem`, and `.key` files, and JSON reports omit raw test output and target source context. The tool should only be run on trusted repositories because tests are executable code, not sandboxed input.

### Concurrency

Mutants execute sequentially, which avoids race conditions between temporary workspaces and keeps CPU, disk, and test-process usage predictable. Process-tree handling is still concurrent by nature: the runner must safely stop spawned child processes when a test exceeds its timeout. The current design favors bounded, reliable execution over maximum throughput.

## Evidence of validation

- The automated suite covers AST mutation behavior, report formatting, source preservation, failed baselines, invalid/error classification, timeouts, and process cleanup.
- The tool was tested against an external Go module (`benbjohnson/clock`), producing 22 mutations and a 53.3% score in the documented smoke test.
- The reusable GitHub Actions workflow was validated from a separate consumer repository and produced a 100% mutation score, summary, and downloadable sanitized report artifact.
