package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AidenBeus/mutcheck/internal/domain"
	"github.com/AidenBeus/mutcheck/internal/execution"
	"github.com/AidenBeus/mutcheck/internal/mutation"
)

func TestRunClassifiesKilledAndSurvivingMutants(t *testing.T) {
	project := filepath.Join("testdata", "sample")
	sourcePath := filepath.Join(project, "age.go")
	before, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := New().Run(context.Background(), Config{
		ProjectRoot: project, SourcePath: "age.go", PackagePattern: "./...", Timeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if summary.Count(domain.StatusKilled) != 1 {
		t.Fatalf("killed = %d, want 1; results: %#v", summary.Count(domain.StatusKilled), summary.Results)
	}
	if summary.Count(domain.StatusSurvived) != 2 {
		t.Fatalf("survived = %d, want 2; results: %#v", summary.Count(domain.StatusSurvived), summary.Results)
	}
	after, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("mutation run changed the original project source")
	}
}

func TestRunStopsWhenBaselineFails(t *testing.T) {
	project := filepath.Join("testdata", "baseline_failure")
	_, err := New().Run(context.Background(), Config{
		ProjectRoot: project, SourcePath: "value.go", PackagePattern: "./...", Timeout: 20 * time.Second,
	})
	if err == nil || !strings.Contains(err.Error(), "baseline tests failed") {
		t.Fatalf("Run() error = %v; want baseline failure", err)
	}
}

func TestRunCombinesConfiguredSourceFiles(t *testing.T) {
	project := t.TempDir()
	sources := map[string]string{
		"go.mod":    "module example.com/multiple\n\ngo 1.24\n",
		"first.go":  "package sample\n\nfunc First() bool { return true && false }\n",
		"second.go": "package sample\n\nfunc Second() bool { return false || true }\n",
	}
	for name, contents := range sources {
		if err := os.WriteFile(filepath.Join(project, name), []byte(contents), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	runner := &baselineThenKilledRunner{sources: map[string]string{
		"first.go":  sources["first.go"],
		"second.go": sources["second.go"],
	}}
	summary, err := (App{runner: runner}).Run(context.Background(), Config{
		ProjectRoot:    project,
		SourcePath:     ".",
		SourcePaths:    []string{"first.go", "second.go"},
		PackagePattern: "./...",
		Timeout:        time.Second,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if runner.calls != 7 {
		t.Fatalf("runner calls = %d, want baseline plus six mutants", runner.calls)
	}
	if summary.Count(domain.StatusKilled) != 6 {
		t.Fatalf("killed = %d, want 6; results: %#v", summary.Count(domain.StatusKilled), summary.Results)
	}
	if got := []string{summary.Results[0].Mutant.ID, summary.Results[1].Mutant.ID, summary.Results[2].Mutant.ID, summary.Results[3].Mutant.ID, summary.Results[4].Mutant.ID, summary.Results[5].Mutant.ID}; strings.Join(got, ",") != "M001,M002,M003,M004,M005,M006" {
		t.Fatalf("mutant IDs = %q, want M001 through M006", got)
	}
	if got := []string{summary.Results[0].Mutant.SourcePath, summary.Results[1].Mutant.SourcePath, summary.Results[2].Mutant.SourcePath, summary.Results[3].Mutant.SourcePath, summary.Results[4].Mutant.SourcePath, summary.Results[5].Mutant.SourcePath}; strings.Join(got, ",") != "first.go,first.go,first.go,second.go,second.go,second.go" {
		t.Fatalf("mutant source paths = %q, want three results per source", got)
	}
	if got := []int{summary.Results[0].Mutant.CandidateIndex, summary.Results[1].Mutant.CandidateIndex, summary.Results[2].Mutant.CandidateIndex, summary.Results[3].Mutant.CandidateIndex, summary.Results[4].Mutant.CandidateIndex, summary.Results[5].Mutant.CandidateIndex}; fmt.Sprint(got) != "[1 2 3 1 2 3]" {
		t.Fatalf("candidate indexes = %v, want [1 2 3 1 2 3]", got)
	}
	if len(runner.workspaceProblems) != 0 {
		t.Fatalf("mutant workspaces were not isolated: %s", strings.Join(runner.workspaceProblems, "; "))
	}
	if got := strings.Join(runner.mutatedSourcePaths, ","); got != "first.go,first.go,first.go,second.go,second.go,second.go" {
		t.Fatalf("mutated workspace source paths = %q, want one matching source per mutant", got)
	}
	for sourcePath, want := range runner.sources {
		got, err := os.ReadFile(filepath.Join(project, sourcePath))
		if err != nil || string(got) != want {
			t.Fatalf("original %s changed or unreadable: %v", sourcePath, err)
		}
	}
}

func TestRunMutantClassifiesExecutionFailures(t *testing.T) {
	project := filepath.Join("testdata", "sample")
	mutants, err := mutation.Discover(filepath.Join(project, "age.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(mutants) == 0 {
		t.Fatal("fixture did not produce a mutant")
	}
	config := Config{ProjectRoot: project, SourcePath: "age.go", PackagePattern: "./...", Timeout: time.Second}
	testCases := []struct {
		name string
		run  execution.TestRun
		err  error
		want domain.Status
	}{
		{
			name: "timeout",
			run:  execution.TestRun{TimedOut: true},
			want: domain.StatusTimeout,
		},
		{
			name: "invalid mutated build",
			run:  execution.TestRun{ExitCode: 1, BuildFailed: true},
			want: domain.StatusInvalid,
		},
		{
			name: "test command error",
			err:  errors.New("go executable unavailable"),
			want: domain.StatusError,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			runner := &fakeRunner{run: testCase.run, err: testCase.err, sourcePath: config.SourcePath}
			app := App{runner: runner}
			result := app.runMutant(context.Background(), config, mutants[0])
			if result.Status != testCase.want {
				t.Fatalf("runMutant() status = %q, want %q; result: %#v", result.Status, testCase.want, result)
			}
			if filepath.Clean(runner.directory) == filepath.Clean(project) {
				t.Fatalf("runMutant() passed original project directory to runner: %q", runner.directory)
			}
			if !runner.workspaceExists || !strings.HasPrefix(filepath.Base(runner.directory), "mutcheck-") {
				t.Fatalf("runMutant() did not pass a temporary workspace: %#v", runner)
			}
			if runner.sourceErr != nil || !strings.Contains(runner.source, "||") {
				t.Fatalf("runMutant() did not pass a copied, mutated source file: %#v", runner)
			}
			if runner.packagePattern != config.PackagePattern {
				t.Fatalf("runMutant() package pattern = %q, want %q", runner.packagePattern, config.PackagePattern)
			}
		})
	}
}

type fakeRunner struct {
	run             execution.TestRun
	err             error
	directory       string
	packagePattern  string
	sourcePath      string
	workspaceExists bool
	source          string
	sourceErr       error
}

type baselineThenKilledRunner struct {
	calls              int
	sources            map[string]string
	workspaceProblems  []string
	mutatedSourcePaths []string
}

func (runner *baselineThenKilledRunner) Run(_ context.Context, directory, _ string) (execution.TestRun, error) {
	runner.calls++
	if runner.calls == 1 {
		return execution.TestRun{}, nil
	}
	changed := 0
	changedPath := ""
	for sourcePath, original := range runner.sources {
		contents, err := os.ReadFile(filepath.Join(directory, sourcePath))
		if err != nil {
			runner.workspaceProblems = append(runner.workspaceProblems, fmt.Sprintf("read %s: %v", sourcePath, err))
			continue
		}
		if string(contents) != original {
			changed++
			changedPath = sourcePath
		}
	}
	if changed != 1 {
		runner.workspaceProblems = append(runner.workspaceProblems, fmt.Sprintf("changed %d source files", changed))
	} else {
		runner.mutatedSourcePaths = append(runner.mutatedSourcePaths, changedPath)
	}
	return execution.TestRun{ExitCode: 1, TestFailed: true}, nil
}

func (runner *fakeRunner) Run(_ context.Context, directory, packagePattern string) (execution.TestRun, error) {
	runner.directory = directory
	runner.packagePattern = packagePattern
	if info, statErr := os.Stat(directory); statErr == nil && info.IsDir() {
		runner.workspaceExists = true
	}
	source, sourceErr := os.ReadFile(filepath.Join(directory, runner.sourcePath))
	runner.source = string(source)
	runner.sourceErr = sourceErr
	return runner.run, runner.err
}
