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
	rawListRoute              = regexp.MustCompile("request\\(\\s*['\"`]GET /repos/[^'\"`?]*/([a-z][a-z_-]*)(?:\\?[^'\"`]*)?['\"`]|rest\\.\\w+\\.list\\w*\\(")
	singletonRoutes           = []string{"status", "readme", "license", "protection", "merge", "timing", "logs", "zip", "tarball", "zipball", "compare", "pages", "subscription", "vulnerability-alerts", "automated-security-fixes", "community", "languages"}
	singleBranchRoute         = regexp.MustCompile("/repos/[^/'\"`]+/[^/'\"`]+" + `/(?:branches|commits|releases)/[a-z][a-z_-]*(?:\?[^'"` + "`" + `]*)?['"` + "`" + `]`)
	comparison                = regexp.MustCompile("((?:[\\w$?.]|\\[\\s*['\"`][^'\"`\\]]*['\"`]\\s*\\])+(?:\\(\\))?|['\"`][^'\"`]*['\"`])\\s*[!=]=?=\\s*((?:[\\w$?.]|\\[\\s*['\"`][^'\"`\\]]*['\"`]\\s*\\])+(?:\\(\\))?|['\"`][^'\"`]*['\"`])")
	repositoryOperand         = regexp.MustCompile(`\b(?:full_name|nameWithOwner)\b`)
	computedRepositoryOperand = regexp.MustCompile(`\[\s*['"\x60](?:full_name|nameWithOwner)['"\x60]\s*\]`)
	groupedOperand            = regexp.MustCompile("(?:^|[^\\w$)\\]\\s])\\s*(\\(\\s*(?:[\\w$?.]|\\[\\s*['\"`][^'\"`\\]]*['\"`]\\s*\\])+(?:\\(\\))?\\s*\\))")
	nonIdentityOperand        = regexp.MustCompile(`^(?:null|\d+)$|\.length$`)
	typeofPrefix              = regexp.MustCompile(`\btypeof\s*$`)
	lowercaseRepository       = regexp.MustCompile("^['\"`][a-z0-9-]+/[a-z0-9._-]+['\"`]$")
	repositoryConstant        = regexp.MustCompile("(?m)\\bconst\\s+([A-Z][A-Z0-9_]*)\\s*=\\s*['\"`][a-z0-9-]+/[a-z0-9._-]+['\"`]\\s*;?\\s*$")
	propertyKey               = regexp.MustCompile(`[\w$]+\s*:`)
	colonAfter                = regexp.MustCompile(`^\s*:`)
	// bindingPattern opens a destructured declaration or catch parameter.
	bindingPattern      = regexp.MustCompile(`\b(?:(?:const|let|var)\s*|catch\s*\(\s*)[{\[]`)
	mixedCaseSHAPattern = regexp.MustCompile(`\[[^\]\n]*(?:[A-Z]|\\w)[^\]\n]*\]\{40\}|\\w\{40\}|/(?:\\.|[^/\\\n])*\[[^\]\n]*\]\{40\}(?:\\.|[^/\\\n])*/[dgimsuvy]*i[dgimsuvy]*\b`)
	regExpCall          = regexp.MustCompile(`\bRegExp\s*\(`)
	insensitiveFlags    = regexp.MustCompile("^\\s*['\"`][a-z]*i")

	// waza-planning.cjs: one run's approvals and deliberate 30-release and
	// 60-commit samples. pr-feedback-reflection.cjs fails closed on a case
	// mismatch; release-registry-pr.cjs and waza-watchdog.cjs (#1332) compare
	// with the canonical owner/repo from the workflow context.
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
		".github/scripts/waza-watchdog.cjs: const sameRepo = pull => pull.head?.repo?.full_name === `${REPO.owner}/${REPO.repo}`;":                                 1,
	}
)

func unpaginatedFinding(source string) bool {
	return len(unpaginatedCalls(source)) > 0
}

// unpaginatedCalls returns list-call offsets outside comments. A list call is
// never paginated: github.paginate takes the uncalled route or method, and
// Octokit rejects a callback that makes the call itself (it has no endpoint).
func unpaginatedCalls(source string) []int {
	code := maskJavaScript(source)
	var offsets []int
	for _, match := range rawListRoute.FindAllStringSubmatchIndex(source, -1) {
		if masked(code, source, match[0]) || match[2] >= 0 && (slices.Contains(singletonRoutes, source[match[2]:match[3]]) || singleBranchRoute.MatchString(source[match[0]:match[1]])) {
			continue
		}
		offsets = append(offsets, match[0])
	}
	return offsets
}

// masked reports whether the masker blanked the character at offset, so code
// inside comments is not reported.
func masked(code, source string, offset int) bool {
	return code[offset] != source[offset]
}

// repositoryAccess reports a repository-name property read, by dot access in
// code or by a computed access with a literal key; a bare string literal such
// as key === 'full_name' only names the field.
func repositoryAccess(code, operand string) bool {
	return repositoryOperand.MatchString(code) || computedRepositoryOperand.MatchString(operand)
}

func repositoryNameFinding(source string) bool {
	return len(repositoryComparisons(source)) > 0
}

// repositoryComparisons inspects each comparison's own operands, so
// lowercasing elsewhere on the line cannot exempt a case-sensitive comparison.
func repositoryComparisons(source string) []int {
	source, code := unwrapOperands(source, maskJavaScript(source))
	constants := map[string]bool{}
	for _, match := range repositoryConstant.FindAllStringSubmatchIndex(source, -1) {
		if !masked(code, source, match[0]) {
			name := source[match[2]:match[3]]
			constants[name] = soleBinding(code, name)
		}
	}
	globalUndefined := bindings(code, "undefined", 0)
	lowercaseLiteral := func(operand string) bool {
		return lowercaseRepository.MatchString(operand) || constants[operand]
	}
	var offsets []int
	for _, match := range comparison.FindAllStringSubmatchIndex(source, -1) {
		if masked(code, source, match[0]) {
			continue
		}
		left, right := source[match[2]:match[3]], source[match[4]:match[5]]
		if !repositoryAccess(code[match[2]:match[3]], left) && !repositoryAccess(code[match[4]:match[5]], right) {
			continue
		}
		if lowercaseLiteral(left) || lowercaseLiteral(right) || presenceCheck(code[:match[0]], left, right, globalUndefined) {
			continue
		}
		if !strings.HasSuffix(left, ".toLowerCase()") || !strings.HasSuffix(right, ".toLowerCase()") {
			offsets = append(offsets, match[0])
		}
	}
	return offsets
}

// unwrapOperands blanks grouping parentheses around a simple operand, such as
// (repo.full_name), in both source and its masked code so a comparison sees the
// operand; call parentheses, preceded by a name or closer, are kept.
func unwrapOperands(source, code string) (string, string) {
	src, masked := []byte(source), []byte(code)
	for {
		matches := groupedOperand.FindAllSubmatchIndex(masked, -1)
		if len(matches) == 0 {
			return string(src), string(masked)
		}
		for _, match := range matches {
			for _, i := range []int{match[2], match[3] - 1} {
				src[i], masked[i] = ' ', ' '
			}
		}
	}
}

// presenceCheck reports a presence, type or length guard rather than an
// identity comparison: an operand that is null, a number, a .length read or
// the unshadowed undefined, or a left operand preceded by typeof in code.
func presenceCheck(code, left, right string, globalUndefined bool) bool {
	absent := func(operand string) bool {
		return nonIdentityOperand.MatchString(operand) || globalUndefined && operand == "undefined"
	}
	return absent(left) || absent(right) || typeofPrefix.MatchString(code)
}

// soleBinding reports whether code binds name exactly once with const, let or
// var and never as a parameter, destructured name or catch binding, so a
// shadowing binding cannot inherit the constant's lowercase exemption.
func soleBinding(code, name string) bool {
	return bindings(code, name, 1)
}

// bindings reports whether code declares name with const, let or var exactly
// declarations times, assigns it no more often, and binds it nowhere else: not as a function, class,
// catch, arrow or other parameter, import, or destructured name.
func bindings(code, name string, declarations int) bool {
	quoted := regexp.QuoteMeta(name)
	declared := regexp.MustCompile(`\b(?:const|let|var)\s+` + quoted + `\b`)
	shadowed := regexp.MustCompile(`\b(?:function\*?|class|import)\s+` + quoted + `\b|\bimport\s*(?:[\w$]+\s*,\s*)?(?:\*\s*as\s+` + quoted + `\b|\{(?:[^}]*[,\s])?` + quoted + `\s*[,}]|\{[^}]*\bas\s+` + quoted + `\b)|\bcatch\s*\(\s*` + quoted + `\b|\b` + quoted + `\s*=>`)
	parameter := regexp.MustCompile(`(?:[(,{\[:]|\.\.\.)\s*` + quoted + `\s*(?:[,)}\]]|=[^=>]|$)`)
	// Assignments also catch later declarators such as const a = 0, name = x.
	assigned := regexp.MustCompile(`(?:^|[^\w$.])` + quoted + `\s*=[^=>]`)
	if len(declared.FindAllStringIndex(code, -1)) != declarations || len(assigned.FindAllStringIndex(code, -1)) > declarations || shadowed.MatchString(code) {
		return false
	}
	word := regexp.MustCompile(`\b` + quoted + `\b`)
	for _, pattern := range bindingPattern.FindAllStringIndex(code, -1) {
		if word.MatchString(bindingNames(code[pattern[1]:matchingClose(code, pattern[1]-1)])) {
			return false
		}
	}
	return !slices.ContainsFunc(parameterSpans(code), func(span [2]int) bool {
		return parameter.MatchString(code[span[0]:span[1]])
	})
}

func shaFinding(source string) bool {
	return len(shaPatterns(source)) > 0
}

// insensitiveSHAConstructors returns RegExp(...) offsets whose first argument
// contains a {40} quantifier and whose flags include i. The argument is
// scanned with quoted strings and balanced delimiters at any depth, so an
// unbalanced ) or ; ends the constructor and outer arguments cannot supply flags.
func insensitiveSHAConstructors(source string) []int {
	var offsets []int
	for _, call := range regExpCall.FindAllStringIndex(source, -1) {
		end := argumentEnd(source, call[1])
		if end < len(source) && source[end] == ',' && strings.Contains(source[call[1]:end], "{40}") && insensitiveFlags.MatchString(source[end+1:]) {
			offsets = append(offsets, call[0])
		}
	}
	return offsets
}

// argumentEnd returns the index of the , ) or ; that ends the argument
// starting at start, skipping quoted strings and nested groups.
func argumentEnd(source string, start int) int {
	depth := 0
	for i := start; i < len(source); i++ {
		switch source[i] {
		case '\'', '"', '`':
			i = skipQuoted(source, i)
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth == 0 {
				return i
			}
			depth--
		case ',', ';':
			if depth == 0 {
				return i
			}
		}
	}
	return len(source)
}

// mixedCaseSHA reports a SHA pattern that accepts uppercase hex.
func mixedCaseSHA(source string) bool {
	return mixedCaseSHAPattern.MatchString(source) || len(insensitiveSHAConstructors(source)) > 0
}

// shaPatterns returns mixed-case SHA pattern offsets outside comments. String
// text still counts because it commonly reaches a RegExp constructor.
func shaPatterns(source string) []int {
	code := maskJavaScript(source)
	var offsets []int
	for _, match := range mixedCaseSHAPattern.FindAllStringIndex(source, -1) {
		if !inComment(code, source, match[0]) {
			offsets = append(offsets, match[0])
		}
	}
	for _, offset := range insensitiveSHAConstructors(source) {
		if !inComment(code, source, offset) {
			offsets = append(offsets, offset)
		}
	}
	slices.Sort(offsets)
	return offsets
}

// inComment reports whether offset lies in a blanked run that begins with a
// comment opener and is not closed by a quote or backtick. String and
// template text is closed by its delimiter, so it stays checked even when it
// starts with comment syntax; a comment followed by a string fails closed.
func inComment(code, source string, offset int) bool {
	if !masked(code, source, offset) {
		return false
	}
	visible := func(char rune) bool { return !strings.ContainsRune(" \t\r\n", char) }
	start := strings.LastIndexFunc(code[:offset], visible) + 1
	text := strings.TrimLeft(source[start:offset], " \t\r\n")
	if !strings.HasPrefix(text, "//") && !strings.HasPrefix(text, "/*") {
		return false
	}
	end := strings.IndexFunc(code[offset:], visible)
	return end < 0 || !strings.ContainsRune("'\"`", rune(code[offset+end]))
}

// bindingNames drops property keys and default initializers from a
// destructuring pattern so only the names it binds remain.
func bindingNames(pattern string) string {
	pattern = propertyKey.ReplaceAllString(stripComputedKeys(pattern), " ")
	var names strings.Builder
	depth, skipping := 0, false
	for i := 0; i < len(pattern); i++ {
		switch char := pattern[i]; {
		case strings.IndexByte("([{", char) >= 0:
			depth++
		case strings.IndexByte(")]}", char) >= 0:
			depth--
		case char == ',' && depth <= 0:
			skipping = false
		case char == '=' && !skipping && i+1 < len(pattern) && pattern[i+1] != '=' && pattern[i+1] != '>':
			skipping, depth = true, 0
			continue
		}
		if !skipping {
			names.WriteByte(pattern[i])
		}
	}
	return names.String()
}

// stripComputedKeys blanks balanced [expr]: property keys; array patterns
// are not followed by a colon and are kept.
func stripComputedKeys(pattern string) string {
	keys := []byte(pattern)
	for i := 0; i < len(keys); i++ {
		if keys[i] != '[' {
			continue
		}
		end := matchingClose(pattern, i)
		if end < len(pattern) && colonAfter.MatchString(pattern[end+1:]) {
			for j := i; j <= end; j++ {
				keys[j] = ' '
			}
			i = end
		}
	}
	return string(keys)
}

func TestReviewRuleScriptAPIPatterns(t *testing.T) {
	lists, names := map[string]int{}, map[string]int{}
	for name, data := range scriptSources(t) {
		recordFindings(lists, name, string(data), unpaginatedCalls(string(data)))
		recordFindings(names, name, string(data), repositoryComparisons(string(data)))
		if shaFinding(string(data)) {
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
		{unpaginatedFinding, "await github.request('GET /repos/{owner}/{repo}/branches/main');", false},
		{unpaginatedFinding, "await github.request('GET /repos/{owner}/{repo}/languages');", false},
		{unpaginatedFinding, "await github.request('GET /repos/{owner}/{repo}/releases/latest');", false},
		{unpaginatedFinding, "await github.request('GET /repos/{owner}/{repo}/commits/main');", false},
		{unpaginatedFinding, "await github.request('GET /repos/{owner}/{repo}/releases');", true},
		{unpaginatedFinding, "await github.request('GET /repos/{owner}/{repo}/commits');", true},
		{unpaginatedFinding, "await github.request('GET /repos/acme/releases/issues');", true},
		{unpaginatedFinding, "await github.request(`GET /repos/${repo}/releases/latest`);", true},
		{unpaginatedFinding, "await github.request(`GET /repos/${owner}/releases/issues`);", true},
		{unpaginatedFinding, "await github.request(`GET /repos/${owner}/${repo}/releases/latest`);", false},
		{unpaginatedFinding, "await github.request(`GET /repos/${repo}/milestones?state=all`);", true},
		{unpaginatedFinding, "await github.request('GET /repos/{owner}/{repo}/commits/{ref}/status');", false},
		{unpaginatedFinding, "await github.rest.checks.listForRef({ ref });", true},
		{unpaginatedFinding, "await github.paginate(github.rest.issues.listComments, params);", false},
		{unpaginatedFinding, "await github.request('GET /repos/{owner}/{repo}/pulls/{pull_number}');", false},
		{unpaginatedFinding, "await github.paginate(\n  github.rest.issues.listComments,\n  params);", false},
		{unpaginatedFinding, "await github.request(\n  'GET /repos/{owner}/{repo}/pulls',\n  params);", true},
		{unpaginatedFinding, "Promise.all([github.paginate(github.rest.issues.listForRepo, params), github.rest.pulls.list(params)]);", true},
		{unpaginatedFinding, "await github.paginate(() => github.rest.pulls.list(params));", true},
		{unpaginatedFinding, "await github.paginate(() => { return github.rest.pulls.list(params); });", true},
		{unpaginatedFinding, "github.paginate(() => { return github.rest.issues.list(params); }); github.rest.pulls.list(params);", true},
		{unpaginatedFinding, "github.paginate(github.rest.issues.listForRepo, {labels: await github.rest.issues.listLabelsOnRepo(params)});", true},
		{unpaginatedFinding, "pages(() => github.rest.pulls.list(params));", true},
		{unpaginatedFinding, "github.paginate(wrap(() => github.rest.pulls.list(params)), params);", true},
		{unpaginatedFinding, "github.paginate(async (page) => github.rest.pulls.list(page));", true},
		{unpaginatedFinding, "github.paginate((params = defaults()) =>\n  github.rest.pulls.list(params));", true},
		{unpaginatedFinding, "github.paginate((defaults())(github.rest.pulls.list(params)));", true},
		{unpaginatedFinding, "github.paginate(github.rest.pulls.list(params));", true},
		{unpaginatedFinding, "// await github.request('GET /repos/{owner}/{repo}/pulls', params);", false},
		{unpaginatedFinding, "Promise.all([github.paginate(github.rest.issues.listComments, params), consume(github.rest.pulls.list(params))]);", true},
		{repositoryNameFinding, "// if (repo.full_name !== opts.repo) throw error;", false},
		{repositoryNameFinding, "if (repo.full_name !== opts.repo) throw error;", true},
		{repositoryNameFinding, "if (key === 'full_name') return;", false},
		{repositoryNameFinding, "if (repo.full_name == null) return;", false},
		{repositoryNameFinding, "if (repo.full_name !== undefined) use(repo);", false},
		{repositoryNameFinding, "if (typeof repo.full_name !== 'string') throw error;", false},
		{repositoryNameFinding, "if (repo.full_name.length === 0) throw error;", false},
		{repositoryNameFinding, "if (repo.full_name !== nullRepo) throw error;", true},
		{repositoryNameFinding, "function matches(repo, undefined) {\n  return repo.full_name !== undefined;\n}", true},
		{repositoryNameFinding, "function matches(repo, expected) {\n  const unused = 0, undefined = expected;\n  return repo.full_name === undefined;\n}", true},
		{repositoryNameFinding, "import { expected as undefined } from './config.mjs';\nif (repo.full_name !== undefined) throw error;", true},
		{repositoryNameFinding, "import { undefined } from './config.mjs';\nif (repo.full_name !== undefined) throw error;", true},
		{repositoryNameFinding, "import def, {other,undefined} from './config.mjs';\nif (repo.full_name !== undefined) throw error;", true},
		{repositoryNameFinding, "import { undefined as expected } from './config.mjs';\nif (repo.full_name !== undefined) throw error;", false},
		{repositoryNameFinding, "export { configuredValue as undefined };\nif (repo.full_name !== undefined) use(repo);", false},
		{repositoryNameFinding, "import * as undefined from './config.mjs';\nif (repo.full_name !== undefined) throw error;", true},
		{repositoryNameFinding, "if ((repo.full_name) !== expected) throw new Error('mismatch');", true},
		{repositoryNameFinding, "if ((repo['full_name']) !== expected) throw new Error('mismatch');", true},
		{repositoryNameFinding, "if (expected !== ( repo.full_name )) throw error;", true},
		{repositoryNameFinding, "if ((repo.full_name.toLowerCase()) !== expected.toLowerCase()) throw error;", false},
		{repositoryNameFinding, "if (normalize(repo.full_name) !== expected) throw error;", false},
		{repositoryNameFinding, "import undefined from './config.mjs';\nif (repo.full_name !== undefined) throw error;", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nfunction f() { let other = 0, REPOSITORY = opts.repo; return repo.full_name === REPOSITORY; }", true},
		{repositoryNameFinding, "return (\n  // Compare names, not typeof\n  repo.full_name === expected\n);", true},
		{repositoryNameFinding, "if (repo.full_name !== opts.length) throw error;", false},
		{repositoryNameFinding, "if (key === \"nameWithOwner\") return;", false},
		{repositoryNameFinding, "if (key === `full_name`) return;", false},
		{repositoryNameFinding, "if (repo['full_name'] !== opts.repo) throw error;", true},
		{repositoryNameFinding, "if (repo?.[`nameWithOwner`] === opts.repo) throw error;", true},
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
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nfunction f(REPOSITORY) { return pr.base.repo.full_name === REPOSITORY; }", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nconst f = REPOSITORY => pr.base.repo.full_name === REPOSITORY;", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nfunction f() { const { REPOSITORY } = opts; return pr.base.repo.full_name === REPOSITORY; }", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\ntry {} catch (REPOSITORY) { if (pr.base.repo.full_name === REPOSITORY) return; }", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nfunction f({ repository = REPOSITORY }) { return pr.base.repo.full_name === REPOSITORY; }", false},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nfunction f({ repo: REPOSITORY }) { return pr.base.repo.full_name === REPOSITORY; }", true},
		{repositoryNameFinding, "// const REPOSITORY = 'microsoft/waza';\nif (pr.base.repo.full_name === REPOSITORY) return;", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nfunction f() { function REPOSITORY() {} return repo.full_name === REPOSITORY; }", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nfunction f() { const { other = 0, REPOSITORY } = opts; return pr.base.repo.full_name === REPOSITORY; }", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\ntry {} catch ({ REPOSITORY }) { if (pr.base.repo.full_name === REPOSITORY) return; }", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nconst { data } = await get(REPOSITORY);\nif (pr.base.repo.full_name === REPOSITORY) return;", false},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nconst { repository = REPOSITORY } = opts;\nif (repo.full_name !== REPOSITORY) throw error;", false},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nconst { [keyFor(REPOSITORY, suffix)]: value } = opts;\nif (repo.full_name !== REPOSITORY) throw error;", false},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nfunction f() { const { items: [REPOSITORY, { [key]: value }] } = opts; return repo.full_name === REPOSITORY; }", true},
		{repositoryNameFinding, "const REPOSITORY = 'microsoft/waza';\nconst { [key]: value, nested: { REPOSITORY } } = opts;\nif (repo.full_name !== REPOSITORY) throw error;", true},
		{unpaginatedFinding, "if (ok) /rest.issues.listComments()/.test(text);", false},
		{shaFinding, "// validate with /^[0-9a-fA-F]{40}$/\nconst ok = /^[0-9a-f]{40}$/.test(sha);", false},
		{shaFinding, "/* [A-F0-9]{40} */ const ok = /^[0-9a-f]{40}$/.test(sha);", false},
		{shaFinding, "const ok = /^[0-9a-fA-F]{40}$/.test(sha);", true},
		{shaFinding, "const ok = new RegExp('^[0-9A-Fa-f]{40}$').test(sha);", true},
		{shaFinding, "const ok = new RegExp(`^[0-9a-f]{40}$`, 'i').test(sha);", true},
		{shaFinding, "const pattern = '[0-9A-F]{40}';", true},
		{shaFinding, "const pattern = new RegExp(`^${prefix}[0-9A-F]{40}$`);", true},
		{shaFinding, "const label = 'x' // avoid /^[0-9A-F]{40}$/", false},
		{shaFinding, "const pattern = \"//[A-F]{40}\";", true},
		{shaFinding, "const other = \"/* [A-F0-9]{40} */\";", true},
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
		"new RegExp('^([0-9a-f]{40})$', 'i')": true, "new RegExp(\n  '^([0-9a-f]{40})$',\n  'i',\n)": true, "new RegExp(\"^(?:\\\\(x\\\\))?[0-9a-f]{40}$\", `i`)": true,
		"new RegExp('^([0-9a-f]{40})$', 'g')": false, "new RegExp('^([0-9a-f]{40})$')": false, "new RegExp('(x)', 'i'); const n = '{40}'": false,
		"new RegExp('^[0-9a-f]{40}' + '$', 'i')": true, "new RegExp(prefix + '[0-9a-f]{40}', 'i')": true, "new RegExp('(x)' + '{40}'.length, 'g')": false,
		"assert.match(\n  sha,\n  new RegExp('^[0-9a-f]{40}$'),\n  'invalid SHA'\n);": false, "new RegExp(String(prefix) + '[0-9a-f]{40}', 'i')": true, "new RegExp(String(normalize(prefix())) + '[0-9a-f]{40}', 'i')": true, "new RegExp(\n  String(a(b(c(d(e(prefix)))))) + '[0-9a-f]{40}',\n  'i'\n)": true, "new RegExp(f(a, b) + '[0-9a-f]{40}', 'i')": true,
		"/^[0-9a-f]{40}$/": false, "/^[a-f0-9]{40}$/": false, "/^[0-9a-f]{40}\\/info$/": false, "/^[0-9a-f]{40}\\/x$/i": true,
		"const sha = new RegExp('^[0-9a-f]{40}$'); const path = '/index';": false, "const sha = /^[0-9a-f]{40}$/; const p = '/i';": false, "/^[0-9a-f]{40}$/gi.test(x)": true, "/^[0-9a-f]{40}$/i.test(x)": true, "const sha = /^[0-9a-f]{40}(?:;.*)?$/i;": true, "const sha = /^[0-9a-f]{40}(?:'x')?$/i;": true,
	} {
		if got := mixedCaseSHA(pattern); got != want {
			t.Errorf("mixed-case SHA pattern %s: got %v, want %v", pattern, got, want)
		}
	}
}
