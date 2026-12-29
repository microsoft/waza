package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/skill"
	"github.com/microsoft/waza/internal/workspace"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

type coverageSkillRow struct {
	Skill    string   `json:"skill"`
	Tasks    int      `json:"tasks"`
	Graders  []string `json:"graders"`
	Coverage string   `json:"coverage"`
}

type coverageReport struct {
	TotalSkills int                `json:"total_skills"`
	Covered     int                `json:"covered"`
	Partial     int                `json:"partial"`
	Uncovered   int                `json:"uncovered"`
	CoveragePct float64            `json:"coverage_pct"`
	Skills      []coverageSkillRow `json:"skills"`
}

const maxGraderYAMLExpansionNodes = 100000

type evalSpecLite struct {
	SchemaVersion string                `yaml:"-"`
	Scenario      string                `yaml:"scenario,omitempty"`
	Skill         string                `yaml:"skill"`
	Config        coverageEvalConfig    `yaml:"config"`
	Inputs        map[string]string     `yaml:"inputs,omitempty"`
	Tasks         []string              `yaml:"tasks"`
	TasksFrom     string                `yaml:"tasks_from,omitempty"`
	Range         [2]int                `yaml:"range,omitempty"`
	Graders       []models.GraderConfig `yaml:"-"`
}

type coverageEvalConfig struct {
	EngineType string `yaml:"executor"`
}

func (s *evalSpecLite) selectionSpec() *models.EvalSpec {
	return &models.EvalSpec{
		SchemaVersion: s.SchemaVersion,
		Scenario:      s.Scenario,
		SkillName:     s.Skill,
		Config: models.Config{
			EngineType: s.Config.EngineType,
		},
		Inputs:    s.Inputs,
		Tasks:     s.Tasks,
		TasksFrom: s.TasksFrom,
		Range:     s.Range,
	}
}

func newCoverageCommand() *cobra.Command {
	var outputFormat string
	var searchPaths []string

	cmd := &cobra.Command{
		Use:   "coverage [root]",
		Short: "Generate an eval coverage grid for discovered skills",
		Long: `Generate an eval coverage grid showing which skills have eval coverage.

By default, this command scans:
  - the root's SKILL.md, skills/, .github/skills and .waza.yaml paths.skills
  - evals/, .waza.yaml paths.evals and skill directories for eval.yaml/eval.yml files

Use --path to add additional directories to scan for eval and skill files.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root := "."
			if len(args) > 0 {
				root = args[0]
			}
			if !slices.Contains([]string{"text", "markdown", "json"}, outputFormat) {
				return withSentinel(errCoverageInvalidOptions, fmt.Errorf("unsupported format %q: must be text, markdown, or json", outputFormat))
			}

			report, err := buildCoverageReport(root, searchPaths)
			if err != nil {
				return err
			}

			switch outputFormat {
			case "text":
				renderCoverageText(cmd.OutOrStdout(), report)
			case "markdown":
				renderCoverageMarkdown(cmd.OutOrStdout(), report)
			case "json":
				if err := renderCoverageJSON(coverageOutputWriter{w: cmd.OutOrStdout()}, report); err != nil {
					return err
				}
			}
			return nil
		},
	}

	cmd.Flags().StringVarP(&outputFormat, "format", "f", "text", "Output format: text, markdown, or json")
	cmd.Flags().StringArrayVar(&searchPaths, "path", nil, "Additional directories to scan for skills/evals (repeatable)")
	return cmd
}

func buildCoverageReport(root string, discoverPaths []string) (*coverageReport, error) {
	scan, err := resolveCoverageRoot(root, discoverPaths)
	if err != nil {
		return nil, err
	}
	absRoot := scan.root

	skillPaths, err := discoverSkillFiles(absRoot, scan.skillPaths)
	if err != nil {
		return nil, err
	}
	if len(skillPaths) == 0 {
		return nil, withSentinel(errCoverageNoSkills, fmt.Errorf("no SKILL.md files found under %s", absRoot))
	}

	evalBySkill := make(map[string][]string)
	tasksBySkill := make(map[string]int)
	gradersBySkill := make(map[string]map[string]struct{})
	var inspectionFailures []string

	evalPaths, err := discoverEvalFiles(absRoot, skillPaths, scan.evalPaths, scan.evalNames)
	if err != nil {
		return nil, err
	}

	for _, evalPath := range evalPaths {
		spec, parseErr := parseEvalSpec(evalPath)
		if parseErr != nil {
			inspectionFailures = append(inspectionFailures, fmt.Sprintf("%s (%v)", evalPath, parseErr))
			continue
		}
		skillName := strings.TrimSpace(spec.Skill)
		if spec.Scenario != "" && skillName == "" {
			continue
		}
		if skillName == "" {
			skillName = inferSkillNameFromEvalPath(evalPath)
		}
		if skillName == "" {
			continue
		}
		evalBySkill[skillName] = append(evalBySkill[skillName], evalPath)
		tasks, selectionErr := orchestration.LoadSelectedTestCasesOffline(
			spec.selectionSpec(),
			filepath.Dir(evalPath),
			time.Unix(0, 0).UTC(),
		)
		if selectionErr != nil {
			inspectionFailures = append(inspectionFailures, fmt.Sprintf("%s (%v)", evalPath, selectionErr))
			continue
		}
		if len(tasks) == 0 {
			continue
		}
		tasksBySkill[skillName] += len(tasks)
		if _, ok := gradersBySkill[skillName]; !ok {
			gradersBySkill[skillName] = make(map[string]struct{})
		}
		addGraderKinds(gradersBySkill[skillName], spec.Graders, tasks)
	}
	if len(inspectionFailures) > 0 {
		sort.Strings(inspectionFailures)
		fmt.Fprintf(os.Stderr, "warning: failed to inspect %d eval file(s): %s\n", len(inspectionFailures), strings.Join(inspectionFailures, "; "))
	}

	skillNames := make([]string, 0, len(skillPaths))
	for name := range skillPaths {
		skillNames = append(skillNames, name)
	}
	sort.Strings(skillNames)

	report := &coverageReport{
		TotalSkills: len(skillNames),
		Skills:      make([]coverageSkillRow, 0, len(skillNames)),
	}

	for _, name := range skillNames {
		graderSet := gradersBySkill[name]
		graders := sortedKeys(graderSet)
		tasks := tasksBySkill[name]
		hasEval := len(evalBySkill[name]) > 0

		coverage := "❌ None"
		switch {
		case !hasEval:
			report.Uncovered++
		case tasks > 0 && len(graders) >= 2:
			// Full: eval spec has tasks and multiple grader types
			coverage = "✅ Full"
			report.Covered++
		default:
			coverage = "⚠️ Partial"
			report.Partial++
		}

		report.Skills = append(report.Skills, coverageSkillRow{
			Skill:    name,
			Tasks:    tasks,
			Graders:  graders,
			Coverage: coverage,
		})
	}

	if report.TotalSkills > 0 {
		report.CoveragePct = float64(report.Covered) * 100 / float64(report.TotalSkills)
	}
	return report, nil
}

func addGraderKinds(kinds map[string]struct{}, evalGraders []models.GraderConfig, tasks []*models.TestCase) {
	add := func(kind models.GraderKind) {
		if name := strings.TrimSpace(string(kind)); name != "" {
			kinds[name] = struct{}{}
		}
	}
	for _, g := range evalGraders {
		add(g.Kind)
	}
	for _, task := range tasks {
		for _, g := range task.Validators {
			add(g.Kind)
		}
	}
}

// coverageScan holds the validated root and the directories each scanner walks.
// --path entries feed both scanners; .waza.yaml paths.skills feeds only skill
// discovery and paths.evals only eval discovery.
type coverageScan struct {
	root       string
	skillPaths []string
	evalPaths  []string
	evalNames  []string
}

// resolveCoverageRoot validates the root directory and resolves the .waza.yaml
// paths.skills and paths.evals directories as `waza check` resolves them.
func resolveCoverageRoot(root string, discoverPaths []string) (coverageScan, error) {
	absRoot, err := workspace.Abs(root)
	if err != nil {
		return coverageScan{}, fmt.Errorf("resolving root path: %w", err)
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return coverageScan{}, coverageRootStatError(fmt.Errorf("invalid root path %q: %w", root, err))
	}
	if !info.IsDir() {
		return coverageScan{}, withSentinel(errCoverageRootNotDir, fmt.Errorf("root path %q is not a directory", root))
	}
	paths, err := loadProjectWorkspaceDetectPaths(absRoot)
	if err != nil {
		return coverageScan{}, err
	}
	scan := coverageScan{root: absRoot, skillPaths: discoverPaths, evalPaths: discoverPaths,
		evalNames: []string{"eval.yaml", "eval.yml"}}
	if paths.evalFile != "" && !slices.Contains(scan.evalNames, paths.evalFile) {
		scan.evalNames = append(scan.evalNames, paths.evalFile)
	}
	if paths.configDir != "" {
		scan.skillPaths = append(slices.Clone(discoverPaths), paths.skillsDir)
		scan.evalPaths = append(slices.Clone(discoverPaths), paths.evalsDir)
	}
	return scan, nil
}

// skipCoverageDir reports whether a walk skips dir. The selected scan root is
// never skipped, so a configured hidden root such as .skills is still scanned.
func skipCoverageDir(scanRoot, dir, name string) bool {
	if dir == scanRoot {
		return false
	}
	return strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor"
}

func discoverSkillFiles(root string, discoverPaths []string) (map[string]string, error) {
	searchRoots := []string{
		filepath.Join(root, "skills"),
		filepath.Join(root, ".github", "skills"),
	}
	for _, p := range discoverPaths {
		searchRoots = append(searchRoots, resolvePath(root, p))
	}

	found := make(map[string]string)
	seenPaths := make(map[string]struct{})

	// A root that is itself a skill directory, as `waza check` detects it.
	if rootSkill := filepath.Join(root, "SKILL.md"); isFile(rootSkill) {
		recordSkillFile(found, seenPaths, rootSkill)
	}

	for _, sr := range searchRoots {
		if !isDir(sr) {
			continue
		}
		err := filepath.WalkDir(sr, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return fmt.Errorf("error walking %s: %w", path, err)
			}
			if d.IsDir() {
				if skipCoverageDir(sr, path, d.Name()) {
					return fs.SkipDir
				}
				return nil
			}
			if d.Name() != "SKILL.md" && !skill.IsAgentFile(d.Name()) {
				return nil
			}
			// SKILL.md takes priority: skip .agent.md if SKILL.md exists in same dir
			if skill.IsAgentFile(d.Name()) {
				skillMDPath := filepath.Join(filepath.Dir(path), "SKILL.md")
				if isFile(skillMDPath) {
					return nil
				}
			}
			recordSkillFile(found, seenPaths, path)
			return nil
		})
		if err != nil {
			return nil, coverageWalkError(fmt.Errorf("walking skill directory %s: %w", sr, err))
		}
	}

	return found, nil
}

func recordSkillFile(found map[string]string, seenPaths map[string]struct{}, path string) {
	absPath, absErr := filepath.Abs(path)
	if absErr != nil {
		absPath = filepath.Clean(path)
	}
	if _, ok := seenPaths[absPath]; ok {
		return
	}
	seenPaths[absPath] = struct{}{}
	var skillName string
	if skill.IsAgentFile(filepath.Base(absPath)) {
		skillName = parseAgentSkillName(absPath)
	} else {
		skillName = parseSkillName(absPath)
	}
	if skillName == "" {
		skillName = filepath.Base(filepath.Dir(absPath))
	}
	if _, exists := found[skillName]; !exists {
		found[skillName] = absPath
	}
}

func discoverEvalFiles(root string, skillPaths map[string]string, discoverPaths, evalNames []string) ([]string, error) {
	searchRoots := []string{filepath.Join(root, "evals")}
	for _, p := range discoverPaths {
		searchRoots = append(searchRoots, resolvePath(root, p))
	}

	candidates := make(map[string]struct{})

	for _, evalRoot := range searchRoots {
		if !isDir(evalRoot) {
			continue
		}
		if err := filepath.WalkDir(evalRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return fmt.Errorf("error walking %s: %w", path, err)
			}
			if d.IsDir() {
				if skipCoverageDir(evalRoot, path, d.Name()) {
					return fs.SkipDir
				}
				return nil
			}
			if slices.Contains(evalNames, d.Name()) {
				absPath, absErr := filepath.Abs(path)
				if absErr != nil {
					absPath = filepath.Clean(path)
				}
				candidates[absPath] = struct{}{}
			}
			return nil
		}); err != nil {
			return nil, coverageWalkError(fmt.Errorf("walking eval directory %s: %w", evalRoot, err))
		}
	}

	for _, skillPath := range skillPaths {
		skillDir := filepath.Dir(skillPath)
		for _, sub := range []string{"", "evals", "tests"} {
			for _, name := range evalNames {
				p := filepath.Join(skillDir, sub, name)
				if !isFile(p) {
					continue
				}
				absPath, absErr := filepath.Abs(p)
				if absErr != nil {
					absPath = filepath.Clean(p)
				}
				candidates[absPath] = struct{}{}
			}
		}
	}

	evalPaths := make([]string, 0, len(candidates))
	for path := range candidates {
		evalPaths = append(evalPaths, path)
	}
	sort.Strings(evalPaths)
	return evalPaths, nil
}

func parseEvalSpec(evalPath string) (*evalSpecLite, error) {
	data, err := os.ReadFile(evalPath)
	if err != nil {
		return nil, err
	}
	version, scenario, err := models.ClassifyEvalSpec(data, evalPath)
	if err != nil {
		return nil, err
	}
	var raw struct {
		evalSpecLite `yaml:",inline"`
		Graders      []yaml.Node `yaml:"graders"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	spec := &raw.evalSpecLite
	spec.SchemaVersion = version
	spec.Scenario = scenario
	spec.Graders = make([]models.GraderConfig, 0, len(raw.Graders))
	expansionBudget := maxGraderYAMLExpansionNodes
	for _, node := range raw.Graders {
		standalone, err := standaloneYAMLNode(&node, make(map[*yaml.Node]bool), 0, &expansionBudget)
		if err != nil {
			return nil, err
		}
		graderData, err := yaml.Marshal(standalone)
		if err != nil {
			return nil, err
		}
		grader, err := models.DecodeGraderConfigOffline(graderData, graders.ValidateConfig)
		if err != nil {
			return nil, err
		}
		spec.Graders = append(spec.Graders, grader)
	}
	return spec, nil
}

func standaloneYAMLNode(node *yaml.Node, active map[*yaml.Node]bool, depth int, budget *int) (*yaml.Node, error) {
	const maxYAMLDepth = 128
	if node == nil {
		return nil, fmt.Errorf("grader YAML alias has no target")
	}
	*budget = *budget - 1
	if *budget < 0 {
		return nil, fmt.Errorf("grader YAML alias expansion exceeds %d nodes", maxGraderYAMLExpansionNodes)
	}
	if depth > maxYAMLDepth {
		return nil, fmt.Errorf("grader YAML alias expansion exceeds %d levels", maxYAMLDepth)
	}
	if active[node] {
		return nil, fmt.Errorf("grader YAML contains a cyclic alias")
	}
	active[node] = true
	defer delete(active, node)

	if node.Kind == yaml.AliasNode {
		return standaloneYAMLNode(node.Alias, active, depth+1, budget)
	}

	cloned := *node
	cloned.Anchor = ""
	cloned.Alias = nil
	cloned.Content = make([]*yaml.Node, len(node.Content))
	for i, child := range node.Content {
		expanded, err := standaloneYAMLNode(child, active, depth+1, budget)
		if err != nil {
			return nil, err
		}
		cloned.Content[i] = expanded
	}
	return &cloned, nil
}

func parseSkillName(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var sk skill.Skill
	if err := sk.UnmarshalTextWithoutTokenCount(data); err != nil {
		return ""
	}
	return strings.TrimSpace(sk.Frontmatter.Name)
}

// parseAgentSkillName reads an .agent.md file and extracts the agent name.
func parseAgentSkillName(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	fm, _, err := skill.ParseAgentFrontmatter(string(data))
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(fm.Name)
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), ".agent.md")
	}
	return name
}

func inferSkillNameFromEvalPath(evalPath string) string {
	parent := filepath.Base(filepath.Dir(evalPath))
	switch parent {
	case "evals", "tests":
		return filepath.Base(filepath.Dir(filepath.Dir(evalPath)))
	default:
		return parent
	}
}

func renderCoverageText(w io.Writer, report *coverageReport) {
	fmt.Fprintln(w, "📊 Eval Coverage Grid")                                                                              //nolint:errcheck // best-effort CLI output; a failed write to the stream is not actionable
	fmt.Fprintf(w, "Coverage: %.1f%% (%d/%d fully covered)\n\n", report.CoveragePct, report.Covered, report.TotalSkills) //nolint:errcheck // best-effort CLI output; a failed write to the stream is not actionable

	// Use placeholders for emoji to avoid tabwriter alignment issues
	var buf strings.Builder
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "Skill\tTasks\tGraders\tCoverage") //nolint:errcheck // tabwriter writes into an in-memory builder; cannot fail
	fmt.Fprintln(tw, "-----\t-----\t-------\t--------") //nolint:errcheck // tabwriter writes into an in-memory builder; cannot fail
	for _, row := range report.Skills {
		graders := "—"
		if len(row.Graders) > 0 {
			graders = strings.Join(row.Graders, ", ")
		}
		coverage := row.Coverage
		coverage = strings.Replace(coverage, "✅", "{CHECK}", 1)
		coverage = strings.Replace(coverage, "⚠️", "{WARN}", 1)
		coverage = strings.Replace(coverage, "❌", "{CROSS}", 1)
		fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n", row.Skill, row.Tasks, graders, coverage) //nolint:errcheck // tabwriter writes into an in-memory builder; cannot fail
	}
	_ = tw.Flush()

	result := buf.String()
	result = strings.ReplaceAll(result, "{CHECK}", "✅")
	result = strings.ReplaceAll(result, "{WARN}", "⚠️")
	result = strings.ReplaceAll(result, "{CROSS}", "❌")
	fmt.Fprint(w, result) //nolint:errcheck // best-effort CLI output; a failed write to the stream is not actionable
}

func renderCoverageMarkdown(w io.Writer, report *coverageReport) {
	fmt.Fprintln(w, "📊 Eval Coverage Grid")                   //nolint:errcheck // best-effort CLI output; a failed write to the stream is not actionable
	fmt.Fprintln(w, "| Skill | Tasks | Graders | Coverage |") //nolint:errcheck // best-effort CLI output; a failed write to the stream is not actionable
	fmt.Fprintln(w, "|-------|-------|---------|----------|") //nolint:errcheck // best-effort CLI output; a failed write to the stream is not actionable
	for _, row := range report.Skills {
		graders := "—"
		if len(row.Graders) > 0 {
			graders = strings.Join(row.Graders, ", ")
		}
		fmt.Fprintf(w, "| %s | %d | %s | %s |\n", row.Skill, row.Tasks, graders, row.Coverage) //nolint:errcheck // best-effort CLI output; a failed write to the stream is not actionable
	}
}

func renderCoverageJSON(w io.Writer, report *coverageReport) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

func sortedKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func resolvePath(root, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(root, p)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
