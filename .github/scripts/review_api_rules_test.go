package scripts

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	// Raw routes count as list calls when they end in a literal collection
	// segment; singletonRoutes names the literal segments that return one object.
	rawListRoute        = regexp.MustCompile("request\\(\\s*['\"`]GET /repos/[^'\"`?]*/([a-z][a-z_-]*)(?:\\?[^'\"`]*)?['\"`]|rest\\.\\w+\\.list\\w*\\(")
	singletonRoutes     = []string{"status", "readme", "license", "protection", "merge", "timing", "logs", "zip", "tarball", "zipball", "compare", "pages", "subscription", "vulnerability-alerts", "automated-security-fixes", "community"}
	paginatedCall       = regexp.MustCompile(`\b(?:paginate|pages|paged)\(`)
	comparison          = regexp.MustCompile("([\\w$?.]+(?:\\(\\))?|['\"`][^'\"`]*['\"`])\\s*[!=]=?=\\s*([\\w$?.]+(?:\\(\\))?|['\"`][^'\"`]*['\"`])")
	repositoryOperand   = regexp.MustCompile(`\b(?:full_name|nameWithOwner)\b`)
	lowercaseRepository = regexp.MustCompile("^['\"`][a-z0-9-]+/[a-z0-9._-]+['\"`]$")
	repositoryConstant  = regexp.MustCompile("(?m)\\bconst\\s+([A-Z][A-Z0-9_]*)\\s*=\\s*['\"`][a-z0-9-]+/[a-z0-9._-]+['\"`]\\s*;?\\s*$")
	mixedCaseSHAPattern = regexp.MustCompile(`\[[^\]\n]*(?:[A-Z]|\\w)[^\]\n]*\]\{40\}|\\w\{40\}|\[[^\]\n]*\]\{40\}[^/\n]*/[a-z]*i|RegExp\([^)\n]*\{40\}[^)\n]*,\s*['"` + "`" + `][a-z]*i`)

	// waza-planning.cjs: one run's approvals and deliberate 30-release and
	// 60-commit samples. pr-feedback-reflection.cjs fails closed on a case
	// mismatch; release-registry-pr.cjs compares with canonical GITHUB_REPOSITORY.
	unpaginatedListAllowlist = map[string]int{
		".github/scripts/waza-planning.cjs: const approvals = await github.request('GET /repos/{owner}/{repo}/actions/runs/{run_id}/approvals',":                       1,
		".github/scripts/waza-planning.cjs: const releases = (await github.request('GET /repos/{owner}/{repo}/releases', { ...REPO, per_page: 30 })).data;":            1,
		".github/scripts/waza-planning.cjs: const commits = (await github.request('GET /repos/{owner}/{repo}/commits', { ...REPO, sha: 'main', per_page: 60 })).data;": 1,
	}
	repositoryNameAllowlist = map[string]int{
		".github/scripts/pr-feedback-reflection.cjs: requireValue(record(pr) && pr.number === issue.number && pr.base?.repo?.full_name === repository,":            1,
		".github/scripts/pr-feedback-reflection.cjs: requireValue(record(pr) && pr.number === item.number && pr.base?.repo?.full_name === repository &&":           1,
		".github/scripts/pr-feedback-reflection.cjs: requireValue(details.baseRepository?.nameWithOwner === repository, `PR ${number} base repository mismatch`);": 1,
		".github/scripts/release-registry-pr.cjs: pr.head?.repo?.full_name !== identity.repository || pr.base?.ref !== 'main' ||":                                  1,
		".github/scripts/release-registry-pr.cjs: pr.base?.repo?.full_name !== identity.repository ||":                                                             1,
	}
)

func unpaginatedFinding(source string) bool {
	return len(unpaginatedCalls(source)) > 0
}

// unpaginatedCalls returns list-call offsets. Only a pagination call still
// open at the list call exempts it, so a paginated sibling cannot cover it.
// Nesting is counted on masked code so delimiters in strings do not count.
func unpaginatedCalls(source string) []int {
	code := maskJavaScript(source)
	var offsets []int
	for _, match := range rawListRoute.FindAllStringSubmatchIndex(source, -1) {
		if masked(code, source, match[0]) || match[2] >= 0 && slices.Contains(singletonRoutes, source[match[2]:match[3]]) {
			continue
		}
		start := strings.LastIndexAny(code[:match[0]], ";{}") + 1
		if !slices.ContainsFunc(paginatedCall.FindAllStringIndex(code[start:match[0]], -1), func(call []int) bool {
			return stillOpen(code[start+call[1] : match[0]])
		}) {
			offsets = append(offsets, match[0])
		}
	}
	return offsets
}

// masked reports whether the masker blanked the character at offset, so code
// inside comments is not reported.
func masked(code, source string, offset int) bool {
	return code[offset] != source[offset]
}

// stillOpen reports whether a call opened before between has not closed by
// its end; depth is tracked in order, so a later sibling call cannot reopen it.
func stillOpen(between string) bool {
	depth := 1
	for _, char := range between {
		switch char {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return false
			}
		}
	}
	return true
}

func repositoryNameFinding(source string) bool {
	return len(repositoryComparisons(source)) > 0
}

// repositoryComparisons inspects each comparison's own operands, so
// lowercasing elsewhere on the line cannot exempt a case-sensitive comparison.
func repositoryComparisons(source string) []int {
	constants := map[string]bool{}
	for _, match := range repositoryConstant.FindAllStringSubmatch(source, -1) {
		binding := regexp.MustCompile(`\b(?:const|let|var)\s+` + match[1] + `\b`)
		constants[match[1]] = len(binding.FindAllStringIndex(source, -1)) == 1
	}
	lowercaseLiteral := func(operand string) bool {
		return lowercaseRepository.MatchString(operand) || constants[operand]
	}
	code := maskJavaScript(source)
	var offsets []int
	for _, match := range comparison.FindAllStringSubmatchIndex(source, -1) {
		if masked(code, source, match[0]) {
			continue
		}
		left, right := source[match[2]:match[3]], source[match[4]:match[5]]
		if !repositoryOperand.MatchString(left) && !repositoryOperand.MatchString(right) {
			continue
		}
		if lowercaseLiteral(left) || lowercaseLiteral(right) {
			continue
		}
		if !strings.HasSuffix(left, ".toLowerCase()") || !strings.HasSuffix(right, ".toLowerCase()") {
			offsets = append(offsets, match[0])
		}
	}
	return offsets
}

func TestReviewRuleScriptAPIPatterns(t *testing.T) {
	lists, names := map[string]int{}, map[string]int{}
	for name, data := range scriptSources(t) {
		recordFindings(lists, name, string(data), unpaginatedCalls(string(data)))
		recordFindings(names, name, string(data), repositoryComparisons(string(data)))
		if mixedCaseSHAPattern.Match(data) {
			t.Errorf("%s validates SHAs with a pattern that accepts uppercase hex; lowercase the input with toLowerCase() and validate with a lowercase-only pattern before comparing with GitHub SHAs", name)
		}
	}
	checkFindingAllowlist(t, "page GitHub list endpoints to exhaustion before reporting completeness", lists, unpaginatedListAllowlist)
	checkFindingAllowlist(t, "compare repository full names case-insensitively", names, repositoryNameAllowlist)
}

func TestReviewRuleScriptAPIPatternControls(t *testing.T) {
	for _, tc := range []struct {
		match func(string) bool
		line  string
		want  bool
	}{
		{unpaginatedFinding, "await github.request('GET /repos/{owner}/{repo}/pulls', { state: 'open' });", true},
		{unpaginatedFinding, "await github.request('GET /repos/{owner}/{repo}/branches', params);", true},
		{unpaginatedFinding, "await github.request(`GET /repos/${repo}/milestones?state=all`);", true},
		{unpaginatedFinding, "await github.request('GET /repos/{owner}/{repo}/commits/{ref}/status');", false},
		{unpaginatedFinding, "await github.rest.checks.listForRef({ ref });", true},
		{unpaginatedFinding, "await github.paginate(github.rest.issues.listComments, params);", false},
		{unpaginatedFinding, "await github.request('GET /repos/{owner}/{repo}/pulls/{pull_number}');", false},
		{unpaginatedFinding, "await github.paginate(\n  github.rest.issues.listComments,\n  params);", false},
		{unpaginatedFinding, "await github.request(\n  'GET /repos/{owner}/{repo}/pulls',\n  params);", true},
		{unpaginatedFinding, "Promise.all([github.paginate(github.rest.issues.listForRepo, params), github.rest.pulls.list(params)]);", true},
		{unpaginatedFinding, "await github.paginate(() => github.rest.pulls.list(params));", false},
		{unpaginatedFinding, "// await github.request('GET /repos/{owner}/{repo}/pulls', params);", false},
		{unpaginatedFinding, "Promise.all([github.paginate(github.rest.issues.listComments, params), consume(github.rest.pulls.list(params))]);", true},
		{repositoryNameFinding, "// if (repo.full_name !== opts.repo) throw error;", false},
		{repositoryNameFinding, "if (repo.full_name !== opts.repo) throw error;", true},
		{repositoryNameFinding, "if (repo.full_name != opts.repo) throw error;", true},
		{repositoryNameFinding, "if (opts.repo == repo.full_name) throw error;", true},
		{repositoryNameFinding, "if (run.repository?.full_name !== \"microsoft/waza\") return;", false},
		{repositoryNameFinding, ".filter((pr) => sameRepo(pr.head?.repo?.full_name, opts.repo) && pr.head?.ref === baseRef);", false},
		{repositoryNameFinding, "if (opts.repo === pr.base?.repo?.full_name) return;", true},
		{repositoryNameFinding, "if (repo.full_name !== opts.repo.toLowerCase()) throw error;", true},
		{repositoryNameFinding, "if (repo.full_name.toLowerCase() !== opts.repo) throw error;", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nif (pr.base?.repo?.full_name !== REPOSITORY) return;", false},
		{repositoryNameFinding, "const REPOSITORY = 'Microsoft/Waza';\nif (pr.base?.repo?.full_name !== REPOSITORY) return;", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza'.toUpperCase();\nif (pr.base?.repo?.full_name !== REPOSITORY) return;", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza' + suffix;\nif (pr.base?.repo?.full_name !== REPOSITORY) return;", true},
		{repositoryNameFinding, "if (repo.full_name !== opts.repo && foo.full_name.toLowerCase() && bar.toLowerCase()) return;", true},
		{repositoryNameFinding, "if (repo.full_name.toLowerCase() !== opts.repo.toLowerCase()) throw error;", false},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nfunction f() { const REPOSITORY = opts.repo; return pr.base.repo.full_name === REPOSITORY; }", true},
		{unpaginatedFinding, "Promise.all([\n  github.paginate(github.rest.issues.listForRepo, params,\n    response => response.data.filter(item => item.title.includes('('))),\n  github.rest.pulls.list(params),\n]);", true},
	} {
		if got := tc.match(tc.line); got != tc.want {
			t.Errorf("%q: got %v, want %v", tc.line, got, tc.want)
		}
	}
	for pattern, want := range map[string]bool{
		"/^[0-9a-fA-F]{40}$/": true, "/^[0-9A-Fa-f]{40}$/": true, "/^[a-f0-9]{40}$/i": true,
		"/^[0-9a-f]{40}$/i": true, "/^[A-Z0-9a-z]{40}$/": true, "/^\\w{40}$/": true,
		"new RegExp('^[0-9a-f]{40}$', 'i')": true, "new RegExp('^[0-9a-f]{40}$', 'g')": false,
		"new RegExp('^[0-9a-f]{40}$', 'im')": true, "new RegExp('^[0-9a-f]{40}$', 'gi')": true, "new RegExp('^[0-9a-f]{40}$', 'iu')": true,
		"/^[0-9a-f]{40}$/": false, "/^[a-f0-9]{40}$/": false,
	} {
		if got := mixedCaseSHAPattern.MatchString(pattern); got != want {
			t.Errorf("mixed-case SHA pattern %s: got %v, want %v", pattern, got, want)
		}
	}
}
