package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/AidenBeus/mutcheck/internal/app"
	"github.com/AidenBeus/mutcheck/internal/domain"
	"github.com/AidenBeus/mutcheck/internal/report"
)

var generatedSourceComment = regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.\r?$`)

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
	source := flags.String("source", "", "Go source file or package directory relative to --project (required)")
	packages := flags.String("packages", "./...", "package pattern passed to go test")
	timeout := flags.Duration("timeout", 30*time.Second, "timeout for each go test invocation")
	reportPath := flags.String("report", "", "optional path for a JSON report")
	minimumScoreText := flags.String("min-score", "", "optional minimum mutation score (0-100)")
	var excludes stringList
	flags.Var(&excludes, "exclude", "glob for source files to skip; can be repeated")
	verbose := flags.Bool("verbose", false, "show every mutant instead of survivors only")
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	minimumScore, hasMinimumScore, err := parseMinimumScore(*minimumScoreText)
	if err != nil {
		fmt.Fprintln(stderr, "mutcheck:", err)
		return 2
	}

	config, err := buildConfig(*project, *source, *packages, *timeout, excludes)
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
	fmt.Fprintln(writer, "usage: mutcheck run --source <file.go|directory> [--project <dir>] [--packages <pattern>] [--timeout <duration>] [--report <file>] [--min-score <0-100>] [--exclude <glob>] [--verbose]")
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

type stringList []string

func (values *stringList) String() string {
	return strings.Join(*values, ",")
}

func (values *stringList) Set(value string) error {
	pattern, err := normalizeExcludePattern(value)
	if err != nil {
		return err
	}
	*values = append(*values, pattern)
	return nil
}

func buildConfig(project, source, packages string, timeout time.Duration, excludes []string) (app.Config, error) {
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
	if err != nil || relative == ".." || (len(relative) >= 3 && relative[:3] == ".."+string(filepath.Separator)) {
		return app.Config{}, errors.New("--source must be inside --project")
	}
	if packages == "" {
		return app.Config{}, errors.New("--packages cannot be empty")
	}
	normalizedExcludes, err := normalizeExcludePatterns(excludes)
	if err != nil {
		return app.Config{}, err
	}
	buildSettings, err := configuredBuildSettings(root, timeout)
	if err != nil {
		return app.Config{}, err
	}
	sourcePaths, err := discoverSourcePaths(root, relative, normalizedExcludes, timeout, buildSettings)
	if err != nil {
		return app.Config{}, err
	}
	return app.Config{ProjectRoot: root, SourcePath: relative, SourcePaths: sourcePaths, PackagePattern: packages, Timeout: timeout}, nil
}

func discoverSourcePaths(root, selection string, excludes []string, timeout time.Duration, buildSettings buildSelection) ([]string, error) {
	selectedPath := filepath.Join(root, selection)
	if err := rejectSymlinkComponents(root, selection); err != nil {
		return nil, err
	}
	info, err := os.Lstat(selectedPath)
	if err != nil {
		return nil, errors.New("--source must be an existing file or directory")
	}
	if !info.IsDir() {
		if filepath.Ext(selection) != ".go" || filepath.Base(selection) == "" {
			return nil, errors.New("--source must name a .go file or directory")
		}
		return []string{selection}, nil
	}

	entries, err := os.ReadDir(selectedPath)
	if err != nil {
		return nil, fmt.Errorf("read source directory: %w", err)
	}
	activeFiles, err := listedGoFiles(selectedPath, timeout, buildSettings)
	if err != nil {
		return nil, err
	}
	sourcePaths := make([]string, 0)
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() || strings.HasPrefix(entry.Name(), ".") || strings.HasPrefix(entry.Name(), "_") || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		relative := filepath.Join(selection, entry.Name())
		if selection == "." {
			relative = entry.Name()
		}
		if excludedSource(relative, excludes) {
			continue
		}
		if !activeFiles[entry.Name()] {
			continue
		}
		generated, err := isGeneratedSource(filepath.Join(root, relative))
		if err != nil {
			return nil, err
		}
		if !generated {
			sourcePaths = append(sourcePaths, relative)
		}
	}
	if len(sourcePaths) == 0 {
		return nil, errors.New("--source directory contains no eligible non-test Go files")
	}
	return sourcePaths, nil
}

func excludedSource(relative string, patterns []string) bool {
	slashRelative := filepath.ToSlash(relative)
	base := path.Base(slashRelative)
	for _, pattern := range patterns {
		if matched, _ := path.Match(pattern, slashRelative); matched {
			return true
		}
		if matched, _ := path.Match(pattern, base); matched {
			return true
		}
	}
	return false
}

func normalizeExcludePatterns(patterns []string) ([]string, error) {
	normalized := make([]string, 0, len(patterns))
	for _, pattern := range patterns {
		value, err := normalizeExcludePattern(pattern)
		if err != nil {
			return nil, err
		}
		normalized = append(normalized, value)
	}
	return normalized, nil
}

func normalizeExcludePattern(pattern string) (string, error) {
	pattern = strings.ReplaceAll(pattern, "\\", "/")
	for strings.HasPrefix(pattern, "./") {
		pattern = strings.TrimPrefix(pattern, "./")
	}
	if pattern == "" || pattern == "." {
		return "", errors.New("--exclude cannot be empty")
	}
	if pattern == ".." || strings.HasPrefix(pattern, "../") {
		return "", errors.New("--exclude must stay inside --project")
	}
	if _, err := path.Match(pattern, ""); err != nil {
		return "", fmt.Errorf("invalid --exclude glob: %w", err)
	}
	return pattern, nil
}

func rejectSymlinkComponents(root, selection string) error {
	current := root
	components := strings.Split(filepath.Clean(selection), string(filepath.Separator))
	for index, component := range components {
		if component == "." {
			continue
		}
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if err != nil {
			return errors.New("--source must be an existing file or directory")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("--source must not traverse symlinks")
		}
		if index < len(components)-1 && !info.IsDir() {
			return errors.New("--source must traverse real directories")
		}
		if index == len(components)-1 && !info.IsDir() && !info.Mode().IsRegular() {
			return errors.New("--source must name a regular Go file or directory")
		}
	}
	return nil
}

type listedPackage struct {
	GoFiles  []string
	CgoFiles []string
}

type buildSelection struct {
	Tags       []string
	Race, MSan bool
	ASan       bool
}

func configuredBuildSettings(projectRoot string, timeout time.Duration) (buildSelection, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := exec.CommandContext(ctx, "go", "env", "-json", "GOFLAGS")
	command.Dir = projectRoot
	output, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return buildSelection{}, fmt.Errorf("read Go build settings: %w", ctx.Err())
		}
		return buildSelection{}, fmt.Errorf("read Go build settings: %w", err)
	}
	var values struct {
		GOFLAGS string
	}
	if err := json.Unmarshal(output, &values); err != nil {
		return buildSelection{}, fmt.Errorf("read Go build settings: %w", err)
	}
	settings, err := buildSettingsFromGoFlags(values.GOFLAGS)
	if err != nil {
		return buildSelection{}, fmt.Errorf("parse Go build settings: %w", err)
	}
	return settings, nil
}

func listedGoFiles(directory string, timeout time.Duration, buildSettings buildSelection) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	arguments := []string{"list", "-json"}
	if len(buildSettings.Tags) != 0 {
		arguments = append(arguments, "-tags="+strings.Join(buildSettings.Tags, ","))
	}
	if buildSettings.Race {
		arguments = append(arguments, "-race")
	}
	if buildSettings.MSan {
		arguments = append(arguments, "-msan")
	}
	if buildSettings.ASan {
		arguments = append(arguments, "-asan")
	}
	arguments = append(arguments, ".")
	command := exec.CommandContext(ctx, "go", arguments...)
	command.Dir = directory
	command.Env = environmentWithoutGoFlags(buildSettings)
	output, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("select Go source files: %w", ctx.Err())
		}
		message := ""
		var exitError *exec.ExitError
		if errors.As(err, &exitError) {
			message = strings.TrimSpace(string(exitError.Stderr))
		}
		if message != "" {
			return nil, fmt.Errorf("select Go source files with go list: %s", message)
		}
		return nil, fmt.Errorf("select Go source files with go list: %w", err)
	}
	var packageFiles listedPackage
	if err := json.Unmarshal(output, &packageFiles); err != nil {
		return nil, fmt.Errorf("read Go source selection: %w", err)
	}
	activeFiles := make(map[string]bool, len(packageFiles.GoFiles)+len(packageFiles.CgoFiles))
	for _, file := range packageFiles.GoFiles {
		activeFiles[file] = true
	}
	for _, file := range packageFiles.CgoFiles {
		activeFiles[file] = true
	}
	return activeFiles, nil
}

func environmentWithoutGoFlags(buildSettings buildSelection) []string {
	environment := make([]string, 0, len(os.Environ()))
	for _, value := range os.Environ() {
		name, _, _ := strings.Cut(value, "=")
		if !strings.EqualFold(name, "GOFLAGS") {
			environment = append(environment, value)
		}
	}
	// A non-empty value shadows GOENV's persisted GOFLAGS; an empty value does not.
	environment = append(environment, "GOFLAGS=-tags="+strings.Join(buildSettings.Tags, ","))
	return environment
}

func buildSettingsFromGoFlags(goFlags string) (buildSelection, error) {
	flags, err := splitQuotedGoFlags(goFlags)
	if err != nil {
		return buildSelection{}, err
	}
	settings := buildSelection{}
	for _, flag := range flags {
		if !validGoFlagSyntax(flag) {
			return buildSelection{}, fmt.Errorf("invalid GOFLAGS entry %q", flag)
		}
		value, found := strings.CutPrefix(flag, "-tags=")
		if !found {
			value, found = strings.CutPrefix(flag, "--tags=")
		}
		if !found {
			if flag == "-tags" || flag == "--tags" {
				return buildSelection{}, errors.New("-tags requires =value in GOFLAGS")
			}
			if name, enabled, found, err := toolTagFlag(flag); found {
				if err != nil {
					return buildSelection{}, err
				}
				switch name {
				case "race":
					settings.Race = enabled
				case "msan":
					settings.MSan = enabled
				case "asan":
					settings.ASan = enabled
				}
			}
			continue
		}
		settings.Tags, err = splitBuildTags(value)
		if err != nil {
			return buildSelection{}, err
		}
	}
	return settings, nil
}

func toolTagFlag(flag string) (name string, enabled bool, found bool, err error) {
	for _, candidate := range []string{"race", "msan", "asan"} {
		for _, prefix := range []string{"-" + candidate, "--" + candidate} {
			if flag == prefix {
				return candidate, true, true, nil
			}
			if value, ok := strings.CutPrefix(flag, prefix+"="); ok {
				enabled, err := strconv.ParseBool(value)
				return candidate, enabled, true, err
			}
		}
	}
	return "", false, false, nil
}

func validGoFlagSyntax(flag string) bool {
	return strings.HasPrefix(flag, "-") && flag != "-" && flag != "--" && !strings.HasPrefix(flag, "---") && !strings.HasPrefix(flag, "-=") && !strings.HasPrefix(flag, "--=")
}

func splitBuildTags(value string) ([]string, error) {
	if strings.Contains(value, " ") || strings.Contains(value, "'") {
		return splitQuotedGoFlags(value)
	}
	tags := make([]string, 0)
	for _, tag := range strings.Split(value, ",") {
		if tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags, nil
}

func splitQuotedGoFlags(value string) ([]string, error) {
	fields := make([]string, 0)
	for len(value) > 0 {
		for len(value) > 0 && isGoFlagSpace(value[0]) {
			value = value[1:]
		}
		if len(value) == 0 {
			break
		}
		if value[0] == '\'' || value[0] == '"' {
			quote := value[0]
			end := 1
			for end < len(value) && value[end] != quote {
				end++
			}
			if end == len(value) {
				return nil, fmt.Errorf("unterminated %c string", quote)
			}
			fields = append(fields, value[1:end])
			value = value[end+1:]
			continue
		}
		end := 0
		for end < len(value) && !isGoFlagSpace(value[end]) {
			end++
		}
		fields = append(fields, value[:end])
		value = value[end:]
	}
	return fields, nil
}

func isGoFlagSpace(character byte) bool {
	return character == ' ' || character == '\t' || character == '\n' || character == '\r'
}

func isGeneratedSource(sourcePath string) (bool, error) {
	contents, err := os.ReadFile(sourcePath)
	if err != nil {
		return false, fmt.Errorf("read source file: %w", err)
	}
	return generatedSourceComment.Match(contents), nil
}
