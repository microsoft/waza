package scripts

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	rawClockRead   = regexp.MustCompile(`\bDate\s*\.\s*now\s*\(|\bnew\s+(?:(?:globalThis|window)\s*\.\s*)?Date\b(?:\s*\(\s*\))?|\bDate\s*\(`)
	globalPrefix   = regexp.MustCompile(`(?:^|[^\w$.])(?:globalThis|window)\s*\.\s*$`)
	clockStamp     = regexp.MustCompile(`new Date\(\)\.toISOString\(\)`)
	functionPrefix = regexp.MustCompile(`\bfunction\s*\*?\s*[\w$]*\s*$`)
	methodPrefix   = regexp.MustCompile(`(?:^|[\s{},;])(?:async\s+)?([\w$]+)\s*$`)
	arrowSuffix    = regexp.MustCompile(`^\s*=>`)
	blockSuffix    = regexp.MustCompile(`^\s*\{`)

	// Allowlists key each finding by file and trimmed source line, so fixing
	// one finding cannot make room for a new one elsewhere in the same file.
	rawClockAllowlist = map[string]int{ // polling deadline, not a fixture window
		".github/scripts/pr-metadata-carry-forward.cjs: const deadline = Date.now() + Number(env.WAZA_CARRY_FORWARD_WAIT_SECONDS ?? DEFAULT_WAIT_SECONDS) * 1000;":              1,
		".github/scripts/pr-metadata-carry-forward.cjs: requireValue(Date.now() < deadline, `Validation did not finish: ${pending.map((result) => result.check).join(', ')}`);": 1,
	}
)

func scriptSources(t *testing.T) map[string][]byte {
	t.Helper()
	sources := reviewRuleSources(t, "../..", ".cjs", ".mjs")
	for name := range sources {
		if !strings.HasPrefix(name, ".github/scripts/") {
			delete(sources, name)
		}
	}
	return sources
}

// recordFindings keys each finding offset by file and trimmed source line.
func recordFindings(found map[string]int, name, source string, offsets []int) {
	for _, offset := range offsets {
		lineStart := strings.LastIndexByte(source[:offset], '\n') + 1
		lineEnd := strings.IndexByte(source[offset:], '\n')
		if lineEnd < 0 {
			lineEnd = len(source) - offset
		}
		found[name+": "+strings.TrimSpace(source[lineStart:offset+lineEnd])]++
	}
}

func checkFindingAllowlist(t *testing.T, rule string, found, allowlist map[string]int) {
	t.Helper()
	for key, allowed := range allowlist {
		if found[key] != allowed {
			t.Errorf("%s: %q has %d findings but the shrink-only allowlist records %d; update the allowlist only to shrink it", rule, key, found[key], allowed)
		}
	}
	for key, count := range found {
		if _, ok := allowlist[key]; !ok {
			t.Errorf("%s: new finding %q (%d)", rule, key, count)
		}
	}
}

func clockFinding(source string) bool {
	return len(clockReads(source)) > 0
}

// clockReads returns clock-read offsets, exempting toISOString stamps and
// reads inside function parameter lists, where they are injectable defaults.
func clockReads(source string) []int {
	source = clockStamp.ReplaceAllStringFunc(maskJavaScript(source), func(stamp string) string {
		return strings.Repeat(" ", len(stamp))
	})
	spans := parameterSpans(source)
	var reads []int
	for _, read := range rawClockRead.FindAllStringIndex(source, -1) {
		if !isClockRead(source, read) {
			continue
		}
		if !slices.ContainsFunc(spans, func(span [2]int) bool { return span[0] < read[0] && read[1] <= span[1] }) {
			reads = append(reads, read[0])
		}
	}
	return reads
}

// isClockRead rejects new Date(value), which does not read the clock, and
// member calls such as moment.Date() that are not the global Date.
func isClockRead(source string, read []int) bool {
	text, before := source[read[0]:read[1]], strings.TrimRight(source[:read[0]], " \t\r\n")
	if strings.HasPrefix(text, "new") {
		return strings.HasSuffix(text, ")") || !strings.HasPrefix(strings.TrimLeft(source[read[1]:], " \t\r\n"), "(")
	}
	return !strings.HasSuffix(before, ".") || globalPrefix.MatchString(before)
}

// parameterSpans returns balanced parenthesis pairs that delimit function,
// method or arrow-function parameter lists.
func parameterSpans(source string) [][2]int {
	var spans [][2]int
	var opens []int
	for i := 0; i < len(source); i++ {
		switch source[i] {
		case '`':
			i = skipQuoted(source, i)
		case '(':
			opens = append(opens, i)
		case ')':
			if len(opens) == 0 {
				continue
			}
			open := opens[len(opens)-1]
			opens = opens[:len(opens)-1]
			if isParameterList(source[max(0, open-80):open], source[i+1:min(len(source), i+8)]) {
				spans = append(spans, [2]int{open, i})
			}
		}
	}
	return spans
}

// skipQuoted returns the index of the closing quote, ignoring escaped quotes.
func skipQuoted(source string, open int) int {
	for i := open + 1; i < len(source); i++ {
		switch source[i] {
		case '\\':
			i++
		case source[open]:
			return i
		}
	}
	return len(source)
}

// maskJavaScript blanks comments, string text and single-line regex literals
// while preserving offsets. Template ${...} expressions stay visible because
// they can read the clock.
func maskJavaScript(source string) string {
	masked := []byte(source)
	maskCode(source, 0, masked, false)
	return string(masked)
}

// maskCode masks from start and, when closeBrace is set, returns the index of
// the unmatched } that ends a template expression; braces inside strings,
// comments, regex literals and nested templates do not count.
func maskCode(source string, start int, masked []byte, closeBrace bool) int {
	depth := 0
	for i := start; i < len(source); i++ {
		end := i
		switch source[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth < 0 && closeBrace {
				return i
			}
		case '\'', '"':
			end = skipLineQuoted(source, i)
		case '`':
			i = maskTemplate(source, i, masked)
			continue
		case '/':
			end = skipComment(source, i)
			if end == i && regexLiteralStart(source[:i]) {
				end = skipRegex(source, i)
			}
		}
		for j := i + 1; end > i && j < end && j < len(source); j++ {
			if masked[j] != '\n' {
				masked[j] = ' '
			}
		}
		i = end
	}
	return len(source)
}

// maskTemplate blanks template text and scans ${...} expressions as code,
// returning the index of the closing backtick.
func maskTemplate(source string, open int, masked []byte) int {
	for i := open + 1; i < len(source); i++ {
		switch {
		case source[i] == '\\':
			masked[i] = ' '
			if i+1 < len(source) && source[i+1] != '\n' {
				masked[i+1] = ' '
			}
			i++
		case source[i] == '`':
			return i
		case strings.HasPrefix(source[i:], "${"):
			i = maskCode(source, i+2, masked, true)

		case source[i] != '\n':
			masked[i] = ' '
		}
	}
	return len(source)
}

// skipLineQuoted returns the closing quote on the same line, or start when the
// quote is unterminated, so a stray quote cannot mask later code.
func skipLineQuoted(source string, open int) int {
	for i := open + 1; i < len(source); i++ {
		switch source[i] {
		case '\\':
			i++
		case '\n':
			return open
		case source[open]:
			return i
		}
	}
	return open
}

// skipRegex returns the closing slash of a single-line regex literal, or start
// when no literal closes on the same line.
func skipRegex(source string, start int) int {
	inClass := false
	for i := start + 1; i < len(source); i++ {
		switch source[i] {
		case '\\':
			i++
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '\n':
			return start
		case '/':
			if !inClass {
				return i
			}
		}
	}
	return start
}

var regexKeywordPrefix = regexp.MustCompile(`(?:^|[^\w$])(?:return|throw|case|yield|typeof|void|delete|in|of|new|await)$|=>$`)

// regexLiteralStart reports whether a slash after before begins a regex
// literal rather than a division.
func regexLiteralStart(before string) bool {
	trimmed := strings.TrimRight(before, " \t\r\n")
	if trimmed == "" || strings.ContainsRune("(,=:[!&|?{};", rune(trimmed[len(trimmed)-1])) {
		return true
	}
	return regexKeywordPrefix.MatchString(trimmed[max(0, len(trimmed)-12):])
}

// skipComment returns the last index of a comment starting at start, or start
// when the slash does not begin a comment.
func skipComment(source string, start int) int {
	switch {
	case strings.HasPrefix(source[start:], "//"):
		if end := strings.IndexByte(source[start:], '\n'); end >= 0 {
			return start + end
		}
		return len(source)
	case strings.HasPrefix(source[start:], "/*"):
		if end := strings.Index(source[start+2:], "*/"); end >= 0 {
			return start + 2 + end + 1
		}
		return len(source)
	}
	return start
}

func isParameterList(before, after string) bool {
	if functionPrefix.MatchString(before) || arrowSuffix.MatchString(after) {
		return true
	}
	method := methodPrefix.FindStringSubmatch(before)
	return method != nil && blockSuffix.MatchString(after) &&
		!slices.Contains([]string{"if", "for", "while", "switch", "catch", "with", "return", "function"}, method[1])
}
func TestReviewRuleScriptClockReads(t *testing.T) {
	clocks := map[string]int{}
	for name, data := range scriptSources(t) {
		recordFindings(clocks, name, string(data), clockReads(string(data)))
	}
	checkFindingAllowlist(t, "read the clock through an injectable now parameter so fixed-date fixtures cannot expire", clocks, rawClockAllowlist)
}

func TestReviewRuleScriptClockControls(t *testing.T) {
	for _, tc := range []struct {
		match func(string) bool
		line  string
		want  bool
	}{
		{clockFinding, "if (Date.now() - start > WINDOW) return;", true},
		{clockFinding, "const age = new Date() - created;", true},
		{clockFinding, "function publish(runs, now = new Date()) {", false},
		{clockFinding, "observed_at: new Date().toISOString(),", false},
		{clockFinding, "const cutoff = Date.now(), age = cutoff - created;", true},
		{clockFinding, "const publish = (runs, now = Date.now()) => runs.filter((run) => run.at > Date.now());", true},
		{clockFinding, "const publish = (runs, now = Date.now()) => runs;", false},
		{clockFinding, "function f() { const cutoff = Date.now(), age = cutoff - created; }", true},
		{clockFinding, "function f(runs = loadRuns(100), now = new Date()) { return runs; }", false},
		{clockFinding, "function f(now = Number(Date.now())) {}", false},
		{clockFinding, "function f(marker = \")\", now = Date.now()) {}", false},
		{clockFinding, "function f(/* ) */ now = Date.now()) {}", false},
		{clockFinding, "function f(pattern = /\\)/, now = Date.now()) {}", false},
		{clockFinding, "const note = \"use Date.now()\"; // Date.now()", false},
		{clockFinding, "const label = `${Date.now()}`;", true},
		{clockFinding, "const ratio = total / Date.now();", true},
		{clockFinding, "const label = `it's fine`;\nconst now = Date.now();", true},
		{clockFinding, "const url = `https://x//y`;\nconst now = Date.now();", true},
		{clockFinding, "const label = `${`${Date.now()}`}`;", true},
		{clockFinding, "function f() { return /Date.now()/; }", false},
		{clockFinding, "const f = () => /Date.now()/;", false},
		{clockFinding, "const word = \"it's;\nconst now = Date.now();", true},
		{clockFinding, "const half = (a) / 2;\nif (Date.now() > deadline) {}", true},
		{clockFinding, "  publish(runs, now = new Date()) {", false},
		{clockFinding, "if (Date.now() > deadline) {", true},
		{clockFinding, "function publish(\n  runs,\n  now = new Date()\n) {", false},
		{clockFinding, "const publish = (\n  now = Date.now(),\n) => now;", false},
		{clockFinding, "const label = `${\"}\" + Date.now()}`;", true},
		{clockFinding, "const now = new Date;", true},
		{clockFinding, "const now = Date();", true},
		{clockFinding, "const then = new Date(created);", false},
		{clockFinding, "const day = moment.Date();", false},
		{clockFinding, "const now = Date(ignored);", true},
		{clockFinding, "const now = Date . now();", true},
		{clockFinding, "const now = globalThis.Date();", true},
		{clockFinding, "const now = globalThis.Date.now();", true},
		{clockFinding, "const then = new globalThis.Date(created);", false},
		{clockFinding, "const now = new window.Date();", true},
		{clockFinding, "const now = globalThis.Date(created);", true},
		{clockFinding, "const pattern =\r\n  /Date.now()/;", false},
		{clockFinding, "const pattern =\n  /Date.now()/;", false},
		{clockFinding, "function f(now = new Date) {}", false},
		{clockFinding, "const label = `${/* } */ Date.now()}`;", true},
		{clockFinding, "const label = `${ {a: 1}.a } ${Date.now()}`;", true},
	} {
		if got := tc.match(tc.line); got != tc.want {
			t.Errorf("%q: got %v, want %v", tc.line, got, tc.want)
		}
	}
}
