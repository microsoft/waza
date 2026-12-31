package graders

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/microsoft/waza/internal/models"
)

// toolConstraintGrader validates which tools an agent should/shouldn't use
type toolConstraintGrader struct {
	name           string
	expectTools    []models.ToolSpecParameters
	rejectTools    []models.ToolSpecParameters
	compiledExpect []compiledToolSpec
	compiledReject []compiledToolSpec

	// allowOnly implements the policy allow-list. When non-nil, every
	// observed tool call must match at least one entry; violations are
	// reported as failures. A non-nil empty slice denies all tool calls.
	allowOnly         *[]models.ToolSpecParameters
	compiledAllowOnly *[]compiledToolSpec
}

type compiledToolSpec struct {
	raw            models.ToolSpecParameters
	tool           *regexp.Regexp
	commandPattern *regexp.Regexp
	skillPattern   *regexp.Regexp
	pathPattern    *regexp.Regexp
}

type compiledToolConstraintFields struct {
	expect    []compiledToolSpec
	reject    []compiledToolSpec
	allowOnly *[]compiledToolSpec
}

// validateToolSpecs ensures each spec has a valid tool regex and optional args regex.
func validateToolSpecs(specs []models.ToolSpecParameters, fieldName string) ([]models.ToolSpecParameters, error) {
	fields := make([]compiledToolSpec, len(specs))
	for i, spec := range specs {
		compiled, err := compileToolSpecFields(spec, fieldName, i, false)
		if err != nil {
			return nil, err
		}
		fields[i] = compiled
	}
	compiled, err := compileToolArgMatchersWithLoader(fields, fieldName, nil)
	if err != nil {
		return nil, err
	}
	normalized := make([]models.ToolSpecParameters, len(compiled))
	for i := range compiled {
		normalized[i] = compiled[i].raw
	}
	return normalized, nil
}

func compileToolArgMatchersWithLoader(specs []compiledToolSpec, fieldName string, loader jsonschema.URLLoader) ([]compiledToolSpec, error) {
	normalized := make([]compiledToolSpec, len(specs))
	for i, compiled := range specs {
		spec := compiled.raw
		// Cache compiled matchers only in the grader-owned map.
		spec.Args = maps.Clone(spec.Args)
		for argName, m := range spec.Args {
			if err := m.CompileWithLoader(loader); err != nil {
				return nil, fmt.Errorf("config.%s[%d].args[%s]: %w", fieldName, i, argName, err)
			}
			spec.Args[argName] = m
		}
		compiled.raw = spec
		normalized[i] = compiled
	}
	return normalized, nil
}

func compileToolSpecFields(spec models.ToolSpecParameters, fieldName string, index int, literalTool bool) (compiledToolSpec, error) {
	spec.Tool = strings.TrimSpace(spec.Tool)
	compiled := compiledToolSpec{raw: spec}
	if spec.Tool == "" {
		return compiledToolSpec{}, fmt.Errorf("config.%s[%d].tool: required non-empty string", fieldName, index)
	}
	var err error
	if !literalTool {
		compiled.tool, err = regexp.Compile("(?i)" + spec.Tool)
		if err != nil {
			return compiledToolSpec{}, fmt.Errorf("config.%s[%d].tool: invalid regex: %w", fieldName, index, err)
		}
	}
	for _, field := range []struct {
		name    string
		pattern string
		target  **regexp.Regexp
	}{
		{"command_pattern", spec.CommandPattern, &compiled.commandPattern},
		{"skill_pattern", spec.SkillPattern, &compiled.skillPattern},
		{"path_pattern", spec.PathPattern, &compiled.pathPattern},
	} {
		if field.pattern == "" {
			continue
		}
		*field.target, err = regexp.Compile("(?i)" + field.pattern)
		if err != nil {
			return compiledToolSpec{}, fmt.Errorf("config.%s[%d].%s: invalid regex: %w", fieldName, index, field.name, err)
		}
	}
	return compiled, nil
}

func validateToolConstraintFields(name string, params models.ToolConstraintGraderParameters) (compiledToolConstraintFields, error) {
	if len(params.ExpectTools) == 0 && len(params.RejectTools) == 0 && params.AllowOnly == nil {
		return compiledToolConstraintFields{}, fmt.Errorf("tool_constraint grader '%s' must have at least one constraint configured", name)
	}
	type fieldGroup struct {
		field   string
		specs   []models.ToolSpecParameters
		literal bool
		target  *[]compiledToolSpec
	}
	fields := compiledToolConstraintFields{
		expect: make([]compiledToolSpec, len(params.ExpectTools)),
		reject: make([]compiledToolSpec, len(params.RejectTools)),
	}
	groups := []fieldGroup{
		{"expect_tools", params.ExpectTools, false, &fields.expect},
		{"reject_tools", params.RejectTools, false, &fields.reject},
	}
	if params.AllowOnly != nil {
		allowOnly := make([]compiledToolSpec, len(*params.AllowOnly))
		fields.allowOnly = &allowOnly
		groups = append(groups, fieldGroup{"allow_only", *params.AllowOnly, true, fields.allowOnly})
	}
	for _, group := range groups {
		for i, spec := range group.specs {
			compiled, err := compileToolSpecFields(spec, group.field, i, group.literal)
			if err != nil {
				return compiledToolConstraintFields{}, fmt.Errorf("tool_constraint grader '%s': %w", name, err)
			}
			(*group.target)[i] = compiled
		}
	}
	return fields, nil
}

// NewToolConstraintGrader creates a toolConstraintGrader from decoded parameters.
func NewToolConstraintGrader(name string, params models.ToolConstraintGraderParameters) (*toolConstraintGrader, error) {
	return newToolConstraintGraderWithLoader(name, params, nil)
}

func newToolConstraintGraderWithLoader(name string, params models.ToolConstraintGraderParameters, loader jsonschema.URLLoader) (*toolConstraintGrader, error) {
	fields, err := validateToolConstraintFields(name, params)
	if err != nil {
		return nil, err
	}

	compiledExpect, err := compileToolArgMatchersWithLoader(fields.expect, "expect_tools", loader)
	if err != nil {
		return nil, fmt.Errorf("tool_constraint grader '%s': %w", name, err)
	}
	compiledReject, err := compileToolArgMatchersWithLoader(fields.reject, "reject_tools", loader)
	if err != nil {
		return nil, fmt.Errorf("tool_constraint grader '%s': %w", name, err)
	}

	expectSpecs := rawToolSpecs(compiledExpect)
	rejectSpecs := rawToolSpecs(compiledReject)
	var allowOnly *[]models.ToolSpecParameters
	var compiledAllowOnly *[]compiledToolSpec
	if fields.allowOnly != nil {
		allowSpecs, err := compileToolArgMatchersWithLoader(*fields.allowOnly, "allow_only", loader)
		if err != nil {
			return nil, fmt.Errorf("tool_constraint grader '%s': %w", name, err)
		}
		rawAllowSpecs := rawToolSpecs(allowSpecs)
		allowOnly = &rawAllowSpecs
		compiledAllowOnly = &allowSpecs
	}

	return &toolConstraintGrader{
		name:              name,
		expectTools:       expectSpecs,
		rejectTools:       rejectSpecs,
		compiledExpect:    compiledExpect,
		compiledReject:    compiledReject,
		allowOnly:         allowOnly,
		compiledAllowOnly: compiledAllowOnly,
	}, nil
}

func rawToolSpecs(compiled []compiledToolSpec) []models.ToolSpecParameters {
	specs := make([]models.ToolSpecParameters, len(compiled))
	for i := range compiled {
		specs[i] = compiled[i].raw
	}
	return specs
}

func (tc *toolConstraintGrader) Name() string            { return tc.name }
func (tc *toolConstraintGrader) Kind() models.GraderKind { return models.GraderKindToolConstraint }

func (tc *toolConstraintGrader) Grade(ctx context.Context, gradingContext *Context) (*models.GraderResults, error) {
	return measureTime(func() (*models.GraderResults, error) {
		session := gradingContext.Session
		if session == nil {
			return &models.GraderResults{
				Name:     tc.name,
				Type:     models.GraderKindToolConstraint,
				Score:    0.0,
				Passed:   false,
				Feedback: "No session digest available for tool constraint grading",
			}, nil
		}
		// Saved digests omit tool-specific argument keys. Prefer the canonical
		// event for a call only when its identity can be established safely.
		var matches constraintArgumentMatcher
		if tc.usesArgumentConstraints() {
			if gradingContext.SavedToolArguments {
				matches.exact = make([]bool, len(session.ToolCalls))
			}
			calls, err := matches.resolveCalls(session.ToolCalls, gradingContext.ToolEvents, tc.argumentEvidenceForCall)
			if err != nil {
				return nil, fmt.Errorf("tool_constraint grader %q: %w", tc.name, err)
			}
			resolved := *session
			resolved.ToolCalls = calls
			session = &resolved
		}

		var failures []string

		failures = append(failures, tc.checkExpectTools(session, &matches)...)
		failures = append(failures, tc.checkRejectTools(session, &matches)...)

		constraintFailures := len(failures)
		allowFailures, allowChecks, allowFailedChecks := tc.checkAllowOnly(session, &matches)
		failures = append(failures, allowFailures...)
		if matches.err != nil {
			return nil, fmt.Errorf("tool_constraint grader %q: %w", tc.name, matches.err)
		}

		totalChecks := tc.countTotalChecks() + allowChecks
		passedChecks := totalChecks - constraintFailures - allowFailedChecks

		score := 1.0
		if totalChecks > 0 {
			score = float64(passedChecks) / float64(totalChecks)
		}

		feedback := "All tool constraint checks passed"
		if len(failures) > 0 {
			feedback = strings.Join(failures, "; ")
		}

		details := map[string]any{
			"expect_tools": describeToolSpecs(tc.compiledExpect),
			"reject_tools": describeToolSpecs(tc.compiledReject),
			"failures":     failures,
			"tools_used":   session.ToolsUsed,
		}
		if tc.allowOnly != nil {
			details["allow_only"] = describeToolSpecs(*tc.compiledAllowOnly)
			details["allow_only_declared"] = true
			details["allow_only_violations"] = matches.allowOnlyViolationNames(*tc.compiledAllowOnly, session.ToolCalls)
		}
		if session.Usage != nil {
			details["tokens_total"] = session.Usage.InputTokens + session.Usage.OutputTokens
			details["total_turns"] = session.Usage.Turns
		}
		return &models.GraderResults{
			Name:     tc.name,
			Type:     models.GraderKindToolConstraint,
			Score:    score,
			Passed:   len(failures) == 0,
			Feedback: feedback,
			Details:  details,
		}, nil
	})
}

type constraintArgumentMatcher struct {
	exact []bool
	err   error
}

func (m *constraintArgumentMatcher) matches(spec compiledToolSpec, call models.ToolCall, index int, allowOnly bool) bool {
	checkPattern := func(pattern *regexp.Regexp, text string) bool {
		return pattern == nil || pattern.MatchString(text)
	}
	if allowOnly {
		if !models.MatchesToolCallName(spec.raw.Tool, call.Name) {
			return false
		}
	} else if !checkPattern(spec.tool, call.Name) {
		return false
	}
	if !checkPattern(spec.commandPattern, call.Arguments.Command) ||
		!checkPattern(spec.pathPattern, call.Arguments.Path) ||
		!checkPattern(spec.skillPattern, call.Arguments.Skill) {
		return false
	}
	return m.matchesArgs(spec, call, index)
}

func (m *constraintArgumentMatcher) matchesArgs(spec compiledToolSpec, call models.ToolCall, index int) bool {
	if len(spec.raw.Args) == 0 {
		return true
	}
	args, err := normalizeToolCallArgs(call)
	if err != nil {
		return false
	}
	if m.exact == nil || !m.exact[index] {
		return len(evaluateArgMatchers(spec.raw.Args, args)) == 0
	}
	// An undecidable argument matters only when no other argument already rejects the call.
	var undecided error
	keys := slices.Sorted(maps.Keys(spec.raw.Args))
	for _, key := range keys {
		value, present := args[key]
		if !present {
			return false
		}
		matcher := spec.raw.Args[key]
		if !hasNumericArgument(value) {
			if ok, _ := matcher.Match(value); !ok {
				return false
			}
			continue
		}
		passed, err := matcher.MatchExactNumber(value)
		if err != nil {
			if undecided == nil {
				undecided = fmt.Errorf("call %q argument %q: %w", call.ID, key, err)
			}
			continue
		}
		if !passed {
			return false
		}
	}
	if undecided != nil {
		if m.err == nil {
			m.err = undecided
		}
		return false
	}
	return true
}

// anyMatch reports whether match accepts any index in [0, n). A definitive
// match discards errors from alternatives tried during this search.
func (m *constraintArgumentMatcher) anyMatch(n int, match func(int) bool) bool {
	prior := m.err
	for i := range n {
		if match(i) {
			m.err = prior
			return true
		}
	}
	return false
}

// describeToolSpec returns a human-readable label for a ToolSpec.
func describeToolSpec(spec models.ToolSpecParameters) string {
	var qualifiers []string

	if spec.CommandPattern != "" {
		qualifiers = append(qualifiers, fmt.Sprintf("command_pattern: %s", spec.CommandPattern))
	}
	if spec.SkillPattern != "" {
		qualifiers = append(qualifiers, fmt.Sprintf("skill_pattern: %s", spec.SkillPattern))
	}
	if spec.PathPattern != "" {
		qualifiers = append(qualifiers, fmt.Sprintf("path_pattern: %s", spec.PathPattern))
	}
	if len(spec.Args) > 0 {
		keys := make([]string, 0, len(spec.Args))
		for k := range spec.Args {
			keys = append(keys, k)
		}
		sortStrings(keys)
		qualifiers = append(qualifiers, fmt.Sprintf("args: [%s]", strings.Join(keys, ", ")))
	}

	if len(qualifiers) == 0 {
		return spec.Tool
	}

	return fmt.Sprintf("%s (%s)", spec.Tool, strings.Join(qualifiers, ", "))
}

// describeToolSpecs returns human-readable labels for a slice of ToolSpecs.
func describeToolSpecs(specs []compiledToolSpec) []string {
	out := make([]string, len(specs))
	for i, s := range specs {
		out[i] = describeToolSpec(s.raw)
	}
	return out
}

func (tc *toolConstraintGrader) checkExpectTools(session *models.SessionDigest, matches *constraintArgumentMatcher) []string {
	if len(tc.expectTools) == 0 {
		return nil
	}

	var failures []string
	for _, spec := range tc.compiledExpect {
		found := matches.anyMatch(len(session.ToolCalls), func(i int) bool {
			return matches.matches(spec, session.ToolCalls[i], i, false)
		})

		if !found {
			failures = append(failures, fmt.Sprintf("Expected tool not used: %s", describeToolSpec(spec.raw)))
		}
	}
	return failures
}

func (tc *toolConstraintGrader) checkRejectTools(session *models.SessionDigest, matches *constraintArgumentMatcher) []string {
	if len(tc.rejectTools) == 0 {
		return nil
	}

	var failures []string
	for _, spec := range tc.compiledReject {
		found := matches.anyMatch(len(session.ToolCalls), func(i int) bool {
			return matches.matches(spec, session.ToolCalls[i], i, false)
		})

		if found {
			failures = append(failures, fmt.Sprintf("Rejected tool was used: %s", describeToolSpec(spec.raw)))
		}
	}
	return failures
}

// checkAllowOnly enforces the allow-list policy over every observed tool
// call. Each observed call that fails to match any allow-list entry counts
// as one failed check; each observed call that matches counts as one passed
// check. When there are no observed calls, checkAllowOnly still records one
// passing "policy" check so an agent with an empty session isn't rewarded
// with a divide-by-zero score of 1.0 while other constraints could still be
// failing. When AllowOnly is nil, no checks are added.
func (tc *toolConstraintGrader) checkAllowOnly(
	session *models.SessionDigest, matches *constraintArgumentMatcher,
) (failures []string, totalChecks, failedChecks int) {
	if tc.allowOnly == nil {
		return nil, 0, 0
	}

	calls := session.ToolCalls
	if len(calls) == 0 {
		// Nothing to check — one vacuous pass so the policy is represented
		// in the check count even for zero-tool sessions.
		return nil, 1, 0
	}

	allowed := describeToolSpecs(*tc.compiledAllowOnly)

	violationCounts := map[string]int{}
	violationOrder := []string{}
	for i, call := range calls {
		if matches.allowOnlyMatches(*tc.compiledAllowOnly, call, i) {
			continue
		}
		name := call.Name
		if name == "" {
			name = "<unnamed>"
		}
		if _, seen := violationCounts[name]; !seen {
			violationOrder = append(violationOrder, name)
		}
		violationCounts[name]++
		failedChecks++
	}

	for _, name := range violationOrder {
		count := violationCounts[name]
		msg := fmt.Sprintf("Undeclared tool used: %s (not in allow_only: [%s])",
			name, strings.Join(allowed, ", "))
		if count > 1 {
			msg = fmt.Sprintf("Undeclared tool used: %s (%d calls; not in allow_only: [%s])",
				name, count, strings.Join(allowed, ", "))
		}
		failures = append(failures, msg)
	}

	return failures, len(calls), failedChecks
}

// allowOnlyMatches reports whether at least one allow-list entry matches
// the observed call.
func (m *constraintArgumentMatcher) allowOnlyMatches(specs []compiledToolSpec, call models.ToolCall, index int) bool {
	return m.anyMatch(len(specs), func(i int) bool {
		return m.matches(specs[i], call, index, true)
	})
}

// allowOnlyViolationNames returns the deduplicated list of tool names in the
// session that failed the allow-only policy. Preserves observation order for
// deterministic reporting.
func (m *constraintArgumentMatcher) allowOnlyViolationNames(specs []compiledToolSpec, calls []models.ToolCall) []string {
	seen := map[string]struct{}{}
	var out []string
	for i, call := range calls {
		if m.allowOnlyMatches(specs, call, i) {
			continue
		}
		name := call.Name
		if name == "" {
			name = "<unnamed>"
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

func (tc *toolConstraintGrader) countTotalChecks() int {
	total := len(tc.expectTools) + len(tc.rejectTools)
	return total
}
