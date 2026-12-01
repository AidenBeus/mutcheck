package app

import (
	"context"
	"errors"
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
