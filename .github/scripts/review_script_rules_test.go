package scripts

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	rawClockRead = regexp.MustCompile(`\bDate\s*\.\s*now\s*\(|\bnew\s+(?:(?:globalThis|window)\s*\.\s*)?Date\b(?:\s*\(\s*\))?|\bDate\s*\(`)
	globalPrefix = regexp.MustCompile(`(?:^|[^\w$.])(?:globalThis|window)\s*\.\s*$`)
	clockStamp   = regexp.MustCompile(`new\s+(?:(?:globalThis|window)\s*\.\s*)?Date\s*\(\s*\)\s*\.\s*toISOString\s*\(\s*\)`)
	nowBinding   = regexp.MustCompile(`(?:^|[^\w$.])now\s*=`)
	callbackBody = regexp.MustCompile(`=>|\bfunction\b`)
	// initializerComparison rejects defaults whose clock read is an operand.
	initializerComparison = regexp.MustCompile(`^=|[!=]=|[<>]`)
	trailingComparison    = regexp.MustCompile(`[!=]=|[<>]`)
	functionPrefix        = regexp.MustCompile(`\bfunction\s*\*?\s*[\w$]*\s*$`)
	methodPrefix          = regexp.MustCompile(`(?:^|[\s{},;])(?:async\s+)?([\w$]+)\s*$`)
	arrowSuffix           = regexp.MustCompile(`^[ \t]*=>`) // no line break may precede =>
	blockSuffix           = regexp.MustCompile(`^\s*\{`)

	// Allowlists key each finding by file and trimmed source line, so fixing
	// one finding cannot make room for a new one elsewhere in the same file.
	// pr-metadata-carry-forward.cjs: a polling deadline, not a fixture window.
	// waza-watchdog.cjs (#1332): writeDigest is the entry point that creates the
	// clock it injects into every helper.
	rawClockAllowlist = map[string]int{
		".github/scripts/pr-metadata-carry-forward.cjs: const deadline = Date.now() + Number(env.WAZA_CARRY_FORWARD_WAIT_SECONDS ?? DEFAULT_WAIT_SECONDS) * 1000;":              1,
		".github/scripts/pr-metadata-carry-forward.cjs: requireValue(Date.now() < deadline, `Validation did not finish: ${pending.map((result) => result.check).join(', ')}`);": 1,
		".github/scripts/waza-watchdog.cjs: const now = new Date();": 1,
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
// direct now defaults in function parameter lists.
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
		if !slices.ContainsFunc(spans, func(span [2]int) bool { return injectableClockDefault(source, span, read) }) {
			reads = append(reads, read[0])
		}
	}
	return reads
}

// injectableClockDefault reports whether read is the default initializer of
// a now parameter, including a destructured { now = ... } binding.
func injectableClockDefault(source string, span [2]int, read []int) bool {
	if span[0] >= read[0] || read[1] > span[1] {
		return false
	}
	params := source[span[0]+1 : read[0]]
	bindings := nowBinding.FindAllStringIndex(params, -1)
	if len(bindings) == 0 {
		return false
	}
	binding := bindings[len(bindings)-1]
	name := binding[0] + strings.LastIndex(params[binding[0]:binding[1]], "now")
	initializer := params[binding[1]:]
	return bindingPosition(params[:name]) && defaultInitializer(initializer) &&
		!comparedAfter(source[afterCall(source, read):span[1]], nesting(initializer))
}

// bindingPosition reports whether a name following prefix declares a
// parameter or destructured binding rather than an assignment nested in
// another initializer: no ( is open and the previous token starts an element.
func bindingPosition(prefix string) bool {
	depth := 0
	for _, char := range prefix {
		switch char {
		case '(':
			depth++
		case ')':
			depth--
		}
	}
	trimmed := strings.TrimRight(prefix, " \t\r\n")
	return depth == 0 && (trimmed == "" || strings.ContainsAny(trimmed[len(trimmed)-1:], ",{[:"))
}

// defaultInitializer reports whether value, the text between a binding's =
// and a clock read, is still that binding's initializer: not a comparison or
// arrow, no callback still open at the read, and no separator or closer at the
// initializer's level.
func defaultInitializer(value string) bool {
	if comparedClock(value) || callbackBody.MatchString(prefixAfter(value, ",")) {
		return false
	}
	depth := 0
	for _, char := range value {
		switch char {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth--; depth < 0 {
				return false
			}
		case ',':
			if depth == 0 {
				return false
			}
		}
	}
	return true
}

// afterCall returns the offset after a clock read, including the argument
// list when the match ends at its opening parenthesis.
func afterCall(source string, read []int) int {
	if source[read[1]-1] != '(' {
		return read[1]
	}
	return min(len(source), matchingClose(source, read[1]-1)+1)
}

// matchingClose returns the index of the bracket closing the one at open, or
// the end of code when it is unbalanced.
func matchingClose(code string, open int) int {
	depth := 0
	for i := open; i < len(code); i++ {
		switch code[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return len(code)
}

// nesting returns the bracket depth at the end of text.
func nesting(text string) int {
	depth := 0
	for _, char := range text {
		switch char {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		}
	}
	return depth
}

// comparedAfter reports a comparison operator following the clock read within
// the initializer, starting at the read's bracket depth inside it. Groups
// opened after the read are skipped, since their comparisons are not operands
// of the read. The scan ends where the initializer does, or at a separator or
// conditional at the initializer's own level; ?? and ?. continue the operand.
func comparedAfter(rest string, depth int) bool {
	var kept strings.Builder
	containing, skip := depth, -1
	for i := 0; i < len(rest); i++ {
		char := rest[i]
		if char == '?' && i+1 < len(rest) && strings.IndexByte("?.", rest[i+1]) >= 0 {
			i++
			continue
		}
		depth += bracketDelta(char)
		if containing = min(containing, depth); skip >= 0 && depth < skip {
			skip = -1
		}
		if depth < 0 || depth == 0 && strings.IndexByte(",:?", char) >= 0 {
			break
		}
		// A comma or ternary : in a group containing the read starts a sibling
		// argument or branch, which is not an operand of the read.
		if (char == ',' || char == ':') && depth <= containing {
			skip = depth
		}
		if skip < 0 && depth <= containing {
			kept.WriteByte(char)
		}
	}
	return trailingComparison.MatchString(strings.ReplaceAll(kept.String(), "=>", "  "))
}

func bracketDelta(char byte) int {
	switch char {
	case '(', '[', '{':
		return 1
	case ')', ']', '}':
		return -1
	}
	return 0
}

// comparedClock reports a comparison that the clock read is an operand of;
// a comparison followed by ? only selects a conditional branch.
func comparedClock(value string) bool {
	value = operandPrefix(value)
	comparisons := initializerComparison.FindAllStringIndex(value, -1)
	if len(comparisons) == 0 {
		return false
	}
	return !ternaryPredicate(value[comparisons[len(comparisons)-1][1]:])
}

// operandPrefix keeps only the text before a clock read that can be an operand
// of it: groups closed before the read and earlier sibling arguments or
// ternary branches (after , or : at the same level) are dropped.
func operandPrefix(value string) string {
	return prefixAfter(value, ",:")
}

// prefixAfter keeps the text before a read that is still open at it: groups
// closed before the read are reduced to their brackets, and each level keeps
// only the text after its last separator. A ternary : does not end an
// enclosing arrow body, so callback detection separates only at commas.
func prefixAfter(value, separators string) string {
	levels := [][]byte{nil}
	for i := 0; i < len(value); i++ {
		char := value[i]
		top := len(levels) - 1
		switch char {
		case '(', '[', '{':
			levels[top] = append(levels[top], char)
			levels = append(levels, nil)
		case ')', ']', '}':
			if top > 0 {
				levels, top = levels[:top], top-1
			}
			levels[top] = append(levels[top], char)
		default:
			if strings.IndexByte(separators, char) >= 0 {
				levels[top] = levels[top][:0]
			} else {
				levels[top] = append(levels[top], char)
			}
		}
	}
	return string(bytes.Join(levels, nil))
}

// ternaryPredicate reports a conditional ? outside any group opened after
// the comparison, excluding the ?? and ?. operators.
func ternaryPredicate(rest string) bool {
	depth := 0
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '?':
			if i+1 < len(rest) && (rest[i+1] == '?' || rest[i+1] == '.') {
				i++
			} else if depth <= 0 {
				return true
			}
		}
	}
	return false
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
			if isParameterList(source[max(0, open-80):open], source[i+1:]) {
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
			if end > i {
				maskComment(masked, i, end)
			} else if regexLiteralStart(masked[:i]) {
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

func maskComment(masked []byte, start, end int) {
	for j := start; j <= end && j < len(masked); j++ {
		if masked[j] != '\n' && masked[j] != '\r' {
			masked[j] = ' '
		}
	}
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
			if i+1 < len(source) && source[i] == '\r' && source[i+1] == '\n' {
				i++
			}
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

var (
	operatorKeyword = regexp.MustCompile(`(?:^|[^\w$])(?:return|throw|case|yield|typeof|void|delete|in|of|new|await)$`)
	controlKeyword  = regexp.MustCompile(`(?:^|[^\w$.])(?:if|while|for|with)$`)
)

// regexLiteralStart reports whether a slash after the already-masked before
// begins a regex literal rather than a division. After ) or } it inspects the
// matching opener: a control-statement condition or a block ends a statement,
// while a call, grouping or object literal ends an expression.
func regexLiteralStart(before []byte) bool {
	trimmed := bytes.TrimRight(before, " \t\r\n")
	if len(trimmed) == 0 {
		return true
	}
	switch last := trimmed[len(trimmed)-1]; {
	case last == ')':
		open := matchingOpen(trimmed, '(', ')')
		return open >= 0 && controlKeyword.Match(bytes.TrimRight(trimmed[:open], " \t\r\n"))
	case last == '}':
		open := matchingOpen(trimmed, '{', '}')
		return open < 0 || !expressionStart(trimmed[:open])
	case bytes.IndexByte([]byte("(,=:[!&|?{;"), last) >= 0, bytes.HasSuffix(trimmed, []byte("=>")):
		return true
	}
	return operatorKeyword.Match(trimmed[max(0, len(trimmed)-12):])
}

// expressionStart reports whether a { after before opens an object literal.
func expressionStart(before []byte) bool {
	trimmed := bytes.TrimRight(before, " \t\r\n")
	if len(trimmed) == 0 || bytes.HasSuffix(trimmed, []byte("=>")) {
		return false
	}
	return bytes.IndexByte([]byte("(,=:[!&|?"), trimmed[len(trimmed)-1]) >= 0 || operatorKeyword.Match(trimmed[max(0, len(trimmed)-12):])
}

// matchingOpen returns the index of the opener matching the closer that ends
// text, or -1 when it is unbalanced.
func matchingOpen(text []byte, open, closer byte) int {
	depth := 0
	for i := len(text) - 1; i >= 0; i-- {
		switch text[i] {
		case closer:
			depth++
		case open:
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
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
	return method != nil && blockSuffix.MatchString(after[:min(len(after), 7)]) &&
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
		{clockFinding, "function f(recent = runs.filter(run => run.at > Date.now() - WINDOW)) {}", true},
		{clockFinding, "function f(now = (() => Date.now())()) {}", true},
		{clockFinding, "function f(now = Math.max(...runs.map(run => run.at), Date.now())) {}", false},
		{clockFinding, "function f(now = Math.max(Date.now(), ...runs.map(run => run.at))) {}", false},
		{clockFinding, "function f(now = Math.max(...runs.map(function (run) { return run.at; }), Date.now())) {}", false},
		{clockFinding, "function f(now = Math.max(...runs.map(run => Date.now()))) {}", true},
		{clockFinding, "function f(now = runs.map(run => (run.at, Date.now()))) {}", true},
		{clockFinding, "function f(now = () => live ? 0 : Date.now()) {}", true},
		{clockFinding, "function f(now = live ? 0 : Date.now()) {}", false},
		{clockFinding, "const stamp = new globalThis.Date ( \n ) . toISOString ( );", false},
		{clockFinding, "const stamp = new window.Date().toISOString();", false},
		{clockFinding, "const then = new Date /* timestamp */ (created);", false},
		{clockFinding, "const now = new Date /* clock */ ();", true},
		{clockFinding, "const x = 'continued\\\ntext'; const now = Date.now();", true},
		{clockFinding, "const x = 'continued\\\r\ntext'; const now = Date.now();", true},
		{clockFinding, "const x = 'continued\\\nDate.now()';", false},
		{clockFinding, "const x = 'continued\\\r\nDate.now()';", false},
		{clockFinding, "function f({ now = Date.now() } = {}) { return now; }", false},
		{clockFinding, "function f({ clock: now = new Date() }) {}", false},
		{clockFinding, "function f(now = 1, later = Date.now()) {}", true},
		{clockFinding, "function f({ now = 1, later = Date.now() }) {}", true},
		{clockFinding, "function f(snow = Date.now()) {}", true},
		{clockFinding, "function f(now = 0, later = (now = Date.now())) {}", true},
		{clockFinding, "function f(now = clock === Date.now()) {}", true},
		{clockFinding, "function f(now = Date.now() === clock) {}", true},
		{clockFinding, "function f(now = Date.now() + (offset > 0 ? offset : 0)) {}", false},
		{clockFinding, "function f(now = Date.now() + [offset > 0][0]) {}", false},
		{clockFinding, "function f(now = Date.now() + pick({ late: offset > 0 })) {}", false},
		{clockFinding, "function f(now = Date.now() + (offset) > deadline) {}", true},
		{clockFinding, "function f(now = (Date.now() + offset) > deadline) {}", true},
		{clockFinding, "function f(now = Date.now() > deadline) {}", true},
		{clockFinding, "function f({ now = Date.now() !== 0 }) {}", true},
		{clockFinding, "function f(now = (Date.now()) === clock) {}", true},
		{clockFinding, "function f(now = Number(Date.now()) === clock) {}", true},
		{clockFinding, "function f(\n  now = Math.max(Date.now(), minimum > 0 ? minimum : 0)\n) {}", false},
		{clockFinding, "function f(now = Math.max(Date.now(), minimum) > deadline) {}", true},
		{clockFinding, "function f(now = Math.max(Number(minimum > 0), Date.now())) {}", false},
		{clockFinding, "function f(now = Math.max(Date.now(), Number(minimum > 0))) {}", false},
		{clockFinding, "function f(now = minimum > 0 ? Date.now() : 0) {}", false},
		{clockFinding, "function f(now = deadline < Math.max(minimum, Date.now())) {}", true},
		{clockFinding, "function f(now = Number(minimum) < Date.now()) {}", true},
		{clockFinding, "function f(now = [Date.now(), a > b][0]) {}", false},
		{clockFinding, "function f(now = (live ? Date.now() : (cached > 0 ? cached : 0))) {}", false},
		{clockFinding, "function f(now = (live ? Date.now() : 0)) {}", false},
		{clockFinding, "function f(now = (live ? Date.now() : 0) === clock) {}", true},
		{clockFinding, "let now;\nconsume(now = Date.now()) // record the start time\n{ use(now); }", true},
		{clockFinding, "function f(now = Date.now() ?? fallback) {}", false},
		{clockFinding, "function f(now = Date.now(), later = now > 1) {}", false},
		{clockFinding, "function f(now = live ? Date.now() : 0) {}", false},
		{clockFinding, "const f = (now = Date.now()) /* injected clock */ => now;", false},
		{clockFinding, "function f(now = mode === 'live' ? Date.now() : 0) {}", false},
		{clockFinding, "function f(now = (a ? 1 : 0) === Date.now()) {}", true},
		{clockFinding, "function f(now = expected === (value ?? Date.now())) {}", true},
		{clockFinding, "function f(now = expected === (useClock ? Date.now() : 0)) {}", true},
		{clockFinding, "function f(now = (mode === 'live') ? Date.now() : 0) {}", false},
		{clockFinding, "function f({ now = Date.now() }) {}", false},
		{clockFinding, "if (ok) /Date.now()/.test(text);", false},
		{clockFinding, "if (ok) { run(); } /Date.now()/.test(text);", false},
		{clockFinding, "const ratio = { valueOf: () => 1 } / Date.now() / scale;", true},
		{clockFinding, "const ratio = (a + b) / Date.now() / scale;", true},
		{clockFinding, "const ratio = total(a) / Date.now() / scale;", true},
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
