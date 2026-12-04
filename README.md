# mutcheck

`mutcheck` is a custom mutation-testing engine for trusted local Go projects. It makes one AST-level change at a time, runs `go test`, and reports how effectively the existing tests detect those changes.

This is a senior-project MVP: it deliberately favors reliable, explainable behavior over broad language coverage or parallel execution.

## Supported mutations

- `>` / `>=`, `<` / `<=`, and `==` / `!=`
- `+` / `-`
- `&&` / `||`
- `true` / `false`

## Requirements

- Go 1.24 or later
- A trusted target project containing `go.mod` and passing `go test`

## Run locally

From this repository during development:

```powershell
go run ./cmd/mutcheck run `
  --project .\internal\app\testdata\sample `
  --source age.go `
  --packages ./... `
  --report mutation-report.json
```

Once released, install a versioned copy and use it from any Go module:

```powershell
go install github.com/AidenBeus/mutcheck/cmd/mutcheck@v1.2.0
mutcheck run --project C:\code\orders-service --source internal\pricing\discount.go --packages ./internal/pricing --timeout 20s --report mutation-report.json
```

`--source` accepts either a `.go` file or a directory containing one Go package. Directory selection is non-recursive: it includes ordinary `.go` files in that directory, skips `_test.go` and standard generated files, and runs the baseline once before evaluating all discovered mutants. `--packages` is passed as one Go package pattern; it defaults to `./...`.

Use repeatable `--exclude` globs to skip selected files when `--source` is a directory. Globs match the path relative to the project or its base filename.

```powershell
mutcheck run --project C:\code\orders-service --source internal\pricing --packages ./internal/pricing --exclude "*_mock.go" --report mutation-report.json
```

For CI, add `--min-score` to require a score from 0 through 100. `mutcheck` prints and writes its report before exiting with status 1 when the score is below the threshold. A score is unavailable (and therefore fails a configured threshold) when no mutants are killed or survive.

```powershell
mutcheck run --project C:\code\orders-service --source internal\pricing\discount.go --min-score 80 --report mutation-report.json
```

The terminal report shows surviving mutations by default, including the affected source line and its single-change replacement. Add `--verbose` to display every mutant and its outcome. Source context is intentionally excluded from JSON reports.

### Run against another repository

Run the CLI from this repository and point `--project` to the other repository's module root. `--source` is a file or a single package directory relative to that project, and `--packages` is evaluated from the same project root.

```powershell
go run ./cmd/mutcheck run `
  --project C:\code\clock `
  --source clock.go `
  --packages . `
  --timeout 15s `
  --report C:\code\clock\mutation-report.json
```

For a broader run, replace `--packages .` with `--packages ./...`. Confirm the target project has not changed afterward with `git -C C:\code\clock status --short`.

## Results

Each candidate has one isolated temporary project copy. The original project is not edited. The tool checks that the unmodified baseline test suite passes before testing mutants.

- **Killed**: a test failed after the mutation.
- **Survived**: all selected tests passed after the mutation.
- **Timeout**: the test process exceeded its configured timeout.
- **Invalid**: the mutated project could not compile.
- **Error**: the test command failed before reporting a test failure.

The score is `killed / (killed + survived) * 100`. Timeouts, invalid mutants, and errors are reported but excluded from the score.

The JSON report stores only metadata and outcome categories; it intentionally does not store raw test output.

### GitHub Actions summary format

The `summary` command renders a compact, source-free GitHub-flavored Markdown summary from an existing JSON report:

```powershell
go run ./cmd/mutcheck summary --report mutation-report.json
```

It is intended for GitHub Actions' `GITHUB_STEP_SUMMARY` file, so raw console output will contain Markdown and HTML escaping. The reusable workflow writes this summary automatically. It includes counts and at most ten surviving mutants, but never source context or raw test output.

## Validation

Run the project checks with:

```powershell
go test ./...
go vet ./...
```

The automated suite covers supported AST transformations, source preservation, a failed baseline, timeouts, invalid/error classification, report formatting, and process cleanup. The Windows suite confirms that cancellation terminates a spawned child test process.

### External smoke test

An end-to-end run against [`benbjohnson/clock`](https://github.com/benbjohnson/clock) analyzed `clock.go` with package pattern `.`. It generated 22 mutants: 8 killed, 7 survived, 6 timed out, and 1 error, for a 53.3% mutation score. This demonstrates the tool against a separate public Go module; results can vary as that project changes.

## Safety

`mutcheck` runs test code, which can execute arbitrary commands. Use it only on trusted repositories. Temporary workspaces keep source changes away from the original tree, but they are not a security sandbox.

The workspace copier excludes `.git`, `.env`, `.env.*`, `.pem`, and `.key` files. Do not use the initial GitHub Actions integration for tests that need credentials. The process never uses a shell, and every `go test` run has a timeout.

Timed-out or canceled test runs are terminated as a process tree: Windows uses a Job Object, Unix-like systems use a dedicated process group. This prevents spawned test binaries from continuing after the tool has returned. Temporary workspaces are sequential and disposable; parallel mutation execution is intentionally deferred.

## Limitations

- The MVP analyzes one selected Go source file or one non-recursive package directory per run and supports only the operators listed above.
- A surviving mutant can be equivalent to the original behavior; it is a test-suite signal, not proof of a defect.
- Timeouts, invalid mutants, and execution errors are reported but excluded from the score.
- The tool is source-isolated, not sandboxed. Test code can still access resources available to the invoking user.

## GitHub Actions

After publishing this repository at `github.com/AidenBeus/mutcheck` and tagging this change as `v1.2.0`, another repository can call the reusable workflow:

```yaml
name: Mutation testing

on: workflow_dispatch

permissions:
  contents: read

jobs:
  mutation-test:
    uses: AidenBeus/mutcheck/.github/workflows/mutation-test.yml@v1.2.0
    with:
      source: internal/pricing/discount.go
      exclude: "*_mock.go"
      packages: ./internal/pricing
      timeout: 30s
      min_score: "80"
```

The workflow checks out the caller repository, installs the versioned CLI, writes a compact mutation summary to the GitHub Actions run page, and uploads a sanitized JSON report. The job summary includes counts and up to ten surviving mutations; it never includes source context or raw test output. It uses read-only repository permissions and accepts no secrets. `min_score` is optional; omit it to keep the current report-only behavior. When it is set, the report and artifact are still generated before a below-threshold run fails.

### Successful consumer workflow

The reusable workflow was validated from a separate consumer repository. Its boundary-value test killed the generated `>=` to `>` mutation, producing a 100% score and a downloadable JSON artifact.

![GitHub Actions job summary showing a 100% mutation score](docs/images/github-actions-summary.png)
