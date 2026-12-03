package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AidenBeus/mutcheck/internal/app"
	"github.com/AidenBeus/mutcheck/internal/domain"
	"github.com/AidenBeus/mutcheck/internal/report"
)

func TestParseMinimumScore(t *testing.T) {
	tests := []struct {
		value      string
		want       float64
		configured bool
		wantError  bool
	}{
		{value: "", configured: false},
		{value: "0", want: 0, configured: true},
		{value: "80.5", want: 80.5, configured: true},
		{value: "100", want: 100, configured: true},
		{value: "-1", wantError: true},
		{value: "-1e-324", wantError: true},
		{value: "101", wantError: true},
		{value: "NaN", wantError: true},
		{value: "Inf", wantError: true},
		{value: "not-a-number", wantError: true},
	}

	for _, test := range tests {
		t.Run(test.value, func(t *testing.T) {
			got, configured, err := parseMinimumScore(test.value)
			if (err != nil) != test.wantError {
				t.Fatalf("parseMinimumScore(%q) error = %v, want error %t", test.value, err, test.wantError)
			}
			if err == nil && (got != test.want || configured != test.configured) {
				t.Fatalf("parseMinimumScore(%q) = %v, %t; want %v, %t", test.value, got, configured, test.want, test.configured)
			}
		})
	}
}

type staticRunner struct {
	summary domain.Summary
	err     error
	calls   int
}

func (runner *staticRunner) Run(_ context.Context, _ app.Config) (domain.Summary, error) {
	runner.calls++
	return runner.summary, runner.err
}

func TestRunCommandMinimumScoreExitCodesAndReporting(t *testing.T) {
	scoredSummary := domain.Summary{Results: []domain.Result{
		{Status: domain.StatusKilled},
		{Status: domain.StatusSurvived},
	}}
	unavailableSummary := domain.Summary{Results: []domain.Result{{Status: domain.StatusTimeout}}}

	tests := []struct {
		name           string
		summary        domain.Summary
		arguments      []string
		wantExitCode   int
		wantReport     bool
		wantOutput     string
		wantError      string
		wantRunnerCall int
	}{
		{
			name:           "omitted threshold succeeds",
			summary:        scoredSummary,
			wantExitCode:   0,
			wantReport:     true,
			wantOutput:     "Mutation Testing Results",
			wantRunnerCall: 1,
		},
		{
			name:           "equal threshold succeeds",
			summary:        scoredSummary,
			arguments:      []string{"--min-score", "50"},
			wantExitCode:   0,
			wantReport:     true,
			wantOutput:     "Mutation Testing Results",
			wantRunnerCall: 1,
		},
		{
			name:           "below threshold reports before failure",
			summary:        scoredSummary,
			arguments:      []string{"--min-score", "51"},
			wantExitCode:   1,
			wantReport:     true,
			wantOutput:     "Mutation Testing Results",
			wantError:      "below required minimum",
			wantRunnerCall: 1,
		},
		{
			name:           "unavailable score reports before failure",
			summary:        unavailableSummary,
			arguments:      []string{"--min-score", "0"},
			wantExitCode:   1,
			wantReport:     true,
			wantOutput:     "Mutation score: N/A",
			wantError:      "unavailable",
			wantRunnerCall: 1,
		},
		{
			name:           "invalid threshold fails before execution",
			summary:        scoredSummary,
			arguments:      []string{"--min-score=-1e-324"},
			wantExitCode:   2,
			wantReport:     false,
			wantError:      "finite number from 0 to 100",
			wantRunnerCall: 0,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			project := makeCommandProject(t)
			reportPath := filepath.Join(project, "mutation-report.json")
			arguments := []string{"run", "--project", project, "--source", "source.go", "--report", reportPath}
			arguments = append(arguments, test.arguments...)
			runner := &staticRunner{summary: test.summary}
			var stdout, stderr bytes.Buffer

			gotExitCode := runCommand(arguments, &stdout, &stderr, runner)
			if gotExitCode != test.wantExitCode {
				t.Fatalf("runCommand() exit code = %d, want %d; stderr: %s", gotExitCode, test.wantExitCode, stderr.String())
			}
			if runner.calls != test.wantRunnerCall {
				t.Fatalf("runner calls = %d, want %d", runner.calls, test.wantRunnerCall)
			}
			if test.wantOutput != "" && !strings.Contains(stdout.String(), test.wantOutput) {
				t.Fatalf("stdout = %q, want it to contain %q", stdout.String(), test.wantOutput)
			}
			if test.wantError != "" && !strings.Contains(stderr.String(), test.wantError) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr.String(), test.wantError)
			}

			_, err := os.Stat(reportPath)
			if test.wantReport {
				if err != nil {
					t.Fatalf("report was not written: %v", err)
				}
				if _, err := report.ReadJSON(reportPath); err != nil {
					t.Fatalf("report is unreadable: %v", err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("report exists after validation failure")
			}
		})
	}
}

func TestRunCommandOtherPaths(t *testing.T) {
	summaryPath := filepath.Join(t.TempDir(), "mutation-report.json")
	if err := report.WriteJSON(summaryPath, domain.Summary{Results: []domain.Result{{Status: domain.StatusKilled}}}); err != nil {
		t.Fatalf("write summary report: %v", err)
	}

	tests := []struct {
		name         string
		arguments    []string
		wantExitCode int
		wantOutput   string
		wantError    string
	}{
		{name: "no arguments", wantExitCode: 2, wantError: "usage: mutcheck run"},
		{name: "unknown command", arguments: []string{"unknown"}, wantExitCode: 2, wantError: "usage: mutcheck run"},
		{name: "summary missing report", arguments: []string{"summary"}, wantExitCode: 2, wantError: "--report is required"},
		{name: "summary unreadable report", arguments: []string{"summary", "--report", filepath.Join(t.TempDir(), "missing.json")}, wantExitCode: 1, wantError: "read report"},
		{name: "summary succeeds", arguments: []string{"summary", "--report", summaryPath}, wantExitCode: 0, wantOutput: "## Mutation Testing"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if got := runCommand(test.arguments, &stdout, &stderr, nil); got != test.wantExitCode {
				t.Fatalf("runCommand() exit code = %d, want %d; stderr: %s", got, test.wantExitCode, stderr.String())
			}
			if test.wantOutput != "" && !strings.Contains(stdout.String(), test.wantOutput) {
				t.Fatalf("stdout = %q, want it to contain %q", stdout.String(), test.wantOutput)
			}
			if test.wantError != "" && !strings.Contains(stderr.String(), test.wantError) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr.String(), test.wantError)
			}
		})
	}
}

func TestSupportsColorMatchesReportForFiles(t *testing.T) {
	if got, want := supportsColor(os.Stdout), report.SupportsColor(os.Stdout); got != want {
		t.Fatalf("supportsColor(os.Stdout) = %t, want %t", got, want)
	}
	if supportsColor(&bytes.Buffer{}) {
		t.Fatal("supportsColor() enabled color for a non-file writer")
	}
}

func makeCommandProject(t *testing.T) string {
	t.Helper()
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "go.mod"), []byte("module example.com/test\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(project, "source.go"), []byte("package sample\n"), 0o644); err != nil {
		t.Fatalf("write source.go: %v", err)
	}
	return project
}

func TestEnforceMinimumScore(t *testing.T) {
	passing := domain.Summary{Results: []domain.Result{
		{Status: domain.StatusKilled},
		{Status: domain.StatusKilled},
		{Status: domain.StatusSurvived},
	}}
	if err := enforceMinimumScore(passing, 60); err != nil {
		t.Fatalf("enforceMinimumScore() error = %v, want nil", err)
	}
	if err := enforceMinimumScore(passing, 70); err == nil || !strings.Contains(err.Error(), "below required") {
		t.Fatalf("enforceMinimumScore() error = %v, want below-threshold error", err)
	}

	unavailable := domain.Summary{Results: []domain.Result{{Status: domain.StatusTimeout}}}
	if err := enforceMinimumScore(unavailable, 0); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("enforceMinimumScore() error = %v, want unavailable-score error", err)
	}
}

func TestEnforceMinimumScoreShowsDistinctCloseValues(t *testing.T) {
	summary := domain.Summary{Results: []domain.Result{
		{Status: domain.StatusKilled},
		{Status: domain.StatusSurvived},
		{Status: domain.StatusSurvived},
	}}
	err := enforceMinimumScore(summary, 33.333334)
	if err == nil || !strings.Contains(err.Error(), "33.33333333333333%") || !strings.Contains(err.Error(), "33.333334%") {
		t.Fatalf("enforceMinimumScore() error = %v, want distinct close score and threshold", err)
	}
}
