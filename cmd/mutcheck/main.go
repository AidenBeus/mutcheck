package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/AidenBeus/mutcheck/internal/app"
	"github.com/AidenBeus/mutcheck/internal/domain"
	"github.com/AidenBeus/mutcheck/internal/report"
)

func main() {
	os.Exit(runCommand(os.Args[1:], os.Stdout, os.Stderr, app.New()))
}

type mutationRunner interface {
	Run(context.Context, app.Config) (domain.Summary, error)
}

func runCommand(arguments []string, stdout, stderr io.Writer, runner mutationRunner) int {
	if len(arguments) == 0 {
		printUsage(stderr)
		return 2
	}
	if arguments[0] == "summary" {
		return runSummaryCommand(arguments[1:], stdout, stderr)
	}
	if arguments[0] != "run" {
		printUsage(stderr)
		return 2
	}
	return runMutationCommand(arguments[1:], stdout, stderr, runner)
}

func runMutationCommand(arguments []string, stdout, stderr io.Writer, runner mutationRunner) int {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	project := flags.String("project", ".", "Go module root")
	source := flags.String("source", "", "Go source file relative to --project (required)")
	packages := flags.String("packages", "./...", "package pattern passed to go test")
	timeout := flags.Duration("timeout", 30*time.Second, "timeout for each go test invocation")
	reportPath := flags.String("report", "", "optional path for a JSON report")
	minimumScoreText := flags.String("min-score", "", "optional minimum mutation score (0-100)")
	verbose := flags.Bool("verbose", false, "show every mutant instead of survivors only")
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	minimumScore, hasMinimumScore, err := parseMinimumScore(*minimumScoreText)
	if err != nil {
		fmt.Fprintln(stderr, "mutcheck:", err)
		return 2
	}

	config, err := buildConfig(*project, *source, *packages, *timeout)
	if err != nil {
		fmt.Fprintln(stderr, "mutcheck:", err)
		return 2
	}

	summary, err := runner.Run(context.Background(), config)
	if err != nil {
		fmt.Fprintln(stderr, "mutcheck:", err)
		return 1
	}

	report.PrintTerminal(stdout, summary, report.Options{Verbose: *verbose, Color: supportsColor(stdout)})
	if *reportPath != "" {
		if err := report.WriteJSON(*reportPath, summary); err != nil {
			fmt.Fprintln(stderr, "mutcheck: write report:", err)
			return 1
		}
		fmt.Fprintln(stdout, "JSON report:", *reportPath)
	}
	if hasMinimumScore {
		if err := enforceMinimumScore(summary, minimumScore); err != nil {
			fmt.Fprintln(stderr, "mutcheck:", err)
			return 1
		}
	}
	return 0
}

func runSummaryCommand(arguments []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("summary", flag.ContinueOnError)
	flags.SetOutput(stderr)
	reportPath := flags.String("report", "", "path to a mutcheck JSON report (required)")
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	if *reportPath == "" {
		fmt.Fprintln(stderr, "mutcheck: --report is required")
		return 2
	}
	summary, err := report.ReadJSON(*reportPath)
	if err != nil {
		fmt.Fprintln(stderr, "mutcheck: read report:", err)
		return 1
	}
	report.WriteGitHubSummary(stdout, summary)
	return 0
}

func printUsage(writer io.Writer) {
	fmt.Fprintln(writer, "usage: mutcheck run --source <file.go> [--project <dir>] [--packages <pattern>] [--timeout <duration>] [--report <file>] [--min-score <0-100>] [--verbose]")
	fmt.Fprintln(writer, "       mutcheck summary --report <mutation-report.json>")
}

func supportsColor(writer io.Writer) bool {
	file, ok := writer.(*os.File)
	return ok && report.SupportsColor(file)
}

func parseMinimumScore(value string) (score float64, configured bool, err error) {
	if value == "" {
		return 0, false, nil
	}
	score, err = strconv.ParseFloat(value, 64)
	if err != nil || strings.HasPrefix(value, "-") || math.IsNaN(score) || math.IsInf(score, 0) || score < 0 || score > 100 {
		return 0, false, errors.New("--min-score must be a finite number from 0 to 100")
	}
	return score, true, nil
}

func enforceMinimumScore(summary domain.Summary, minimum float64) error {
	score, available := summary.Score()
	if !available {
		return errors.New("mutation score is unavailable; cannot satisfy --min-score")
	}
	if score < minimum {
		return fmt.Errorf("mutation score %s%% (%d killed, %d survived) is below required minimum %s%%", formatScore(score), summary.Count(domain.StatusKilled), summary.Count(domain.StatusSurvived), formatScore(minimum))
	}
	return nil
}

func formatScore(score float64) string {
	return strconv.FormatFloat(score, 'f', -1, 64)
}

func buildConfig(project, source, packages string, timeout time.Duration) (app.Config, error) {
	if source == "" {
		return app.Config{}, errors.New("--source is required")
	}
	if timeout <= 0 {
		return app.Config{}, errors.New("--timeout must be greater than zero")
	}
	root, err := filepath.Abs(project)
	if err != nil {
		return app.Config{}, fmt.Errorf("resolve project path: %w", err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return app.Config{}, errors.New("--project must be an existing directory")
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return app.Config{}, errors.New("--project must contain a go.mod file")
	}
	var relative string
	if filepath.IsAbs(source) {
		relative, err = filepath.Rel(root, source)
	} else {
		relative = filepath.Clean(source)
	}
	if err != nil || relative == "." || relative == ".." || (len(relative) >= 3 && relative[:3] == ".."+string(filepath.Separator)) {
		return app.Config{}, errors.New("--source must be inside --project")
	}
	if filepath.Ext(relative) != ".go" || filepath.Base(relative) == "" {
		return app.Config{}, errors.New("--source must name a .go file")
	}
	if _, err := os.Stat(filepath.Join(root, relative)); err != nil {
		return app.Config{}, errors.New("--source must be an existing file")
	}
	if packages == "" {
		return app.Config{}, errors.New("--packages cannot be empty")
	}
	return app.Config{ProjectRoot: root, SourcePath: relative, PackagePattern: packages, Timeout: timeout}, nil
}
