'use strict';

const DECLARATION = /^(?: {0,3}|[ \t]*(?:>[ \t]*)*[-*+][ \t]+)Fixes[ \t]+#([0-9]+)[ \t]*$/i;
const VERB = '(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)';
// GitHub's pull request commits endpoint returns at most this many commits.
const MAX_LISTED_COMMITS = 250;
const INDENTED_CODE = /^(?: {4}|[ ]{0,3}\t)/;

function fenceDelimiter(line) {
  const unquoted = line.replace(/^(?:[ \t]*>[ \t]?)+/, '');
  return /^(?: {0,3}|[ \t]*[-*+][ \t]+)(`{3,}|~{3,})(.*)$/.exec(unquoted);
}

function unquote(line) {
  const prefix = /^(?:[ ]{0,3}>[ \t]?)*/.exec(line)[0];
  return { depth: prefix.split('>').length - 1, content: line.slice(prefix.length) };
}

function scanBody(body) {
  const literalOpeners = new Set();
  for (;;) {
    const scanned = scanOnce(body, literalOpeners);
    if (!scanned.unclosed) return scanned;
    // An unclosed <!-- is treated as literal text so it cannot hide the rest of the body.
    literalOpeners.add(scanned.unclosed);
  }
}

function scanOnce(body, literalOpeners) {
  const declared = new Set();
  let fence;
  let inlineCode;
  let comment = false;
  let openedAt;
  let previousBlank = true;
  let previousDepth = 0;
  let indentedCode = false;
  const lines = (body ?? '').replace(/\r\n?/g, '\n').split('\n').map((line, index, input) => {
    const { depth, content } = unquote(line);
    // A change in blockquote depth starts a new block, like a blank line.
    const afterBlank = previousBlank || depth !== previousDepth;
    const blank = !content.trim();
    previousBlank = blank;
    previousDepth = depth;
    const delimiter = fenceDelimiter(line);
    if (fence) {
      if (delimiter && delimiter[1][0] === fence[0] &&
          delimiter[1].length >= fence.length && !delimiter[2].trim()) fence = undefined;
      return line;
    }
    if (!comment && !inlineCode && !blank && INDENTED_CODE.test(content) && (afterBlank || indentedCode)) {
      indentedCode = true;
      return line;
    }
    if (!blank) indentedCode = false;
    if (!comment && !inlineCode && delimiter && !(delimiter[1][0] === '`' && delimiter[2].includes('`'))) {
      fence = delimiter[1];
      return line;
    }
    let visible = '';
    let offset = 0;
    const insideCode = Boolean(inlineCode);
    // Literal comment markers in Markdown code are not HTML comments.
    for (const token of line.matchAll(/<!--|-->|`+/g)) {
      if (!comment) visible += line.slice(offset, token.index);
      offset = token.index + token[0].length;
      if (comment) {
        if (token[0] === '-->') comment = false;
      } else if (inlineCode) {
        visible += token[0];
        if (token[0] === inlineCode) inlineCode = undefined;
      } else if (token[0] === '<!--') {
        const key = `${index}:${token.index}`;
        if (literalOpeners.has(key)) {
          visible += token[0];
        } else {
          visible += ' ';
          comment = true;
          openedAt = key;
        }
      } else {
        if (token[0][0] === '`') {
          const closer = new RegExp('(?<!`)' + token[0] + '(?!`)');
          if (closer.test(line.slice(offset))) {
            inlineCode = token[0];
          } else {
            for (let next = index + 1; next < input.length && input[next].trim() && !fenceDelimiter(input[next]); next++) {
              if (closer.test(input[next])) {
                inlineCode = token[0];
                break;
              }
            }
          }
        }
        visible += token[0];
      }
    }
    if (!comment) visible += line.slice(offset);
    const declaration = !insideCode && DECLARATION.exec(visible);
    if (declaration) declared.add(issueNumber(declaration[1]));
    return visible;
  });
  return { text: lines.join('\n'), declared, unclosed: comment ? openedAt : undefined };
}

function undeclaredClosures({ body, commits, repository }) {
  const { text, declared } = scanBody(body);
  const repo = repository.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const target = `(?:#|${repo}#|https://github\\.com/${repo}/issues/)([0-9]+)\\b`;
  const keyword = new RegExp(`(?<![\\w-])${VERB}\\s*:?\\s+${target}`, 'gi');
  return [
    { source: 'PR body', text },
    ...commits.map(({ sha, commit }) => ({ source: `commit ${sha}`, text: commit.message })),
  ].flatMap(entry => Array.from(entry.text.matchAll(keyword), ([match, digits]) => ({
    source: entry.source, match, issue: issueNumber(digits),
  })).filter(({ issue }) => !declared.has(issue)));
}

function issueNumber(digits) {
  return digits.replace(/^0+(?=\d)/, '');
}

async function readPR(github, params) {
  const { data } = await github.rest.pulls.get(params);
  if (!data || !(data.body === null || typeof data.body === 'string') ||
      !Number.isSafeInteger(data.commits) || data.commits < 1 || !data.head?.sha || !data.base?.sha) {
    throw new Error('GitHub did not return complete live PR metadata.');
  }
  return data;
}

async function check({ github, context, core }) {
  const { owner, repo } = context.repo;
  const number = context.payload.pull_request?.number;
  if (!number) throw new Error('Closing-keyword check requires a pull_request event.');
  const params = { owner, repo, pull_number: number };
  const live = await readPR(github, params);
  if (live.commits > MAX_LISTED_COMMITS) {
    throw new Error(`PR #${number} has ${live.commits} commits; GitHub lists at most ${MAX_LISTED_COMMITS}, ` +
      'so commit messages cannot be fully checked. Squash or split the branch.');
  }
  const commits = await github.paginate(github.rest.pulls.listCommits, { ...params, per_page: 100 });
  if (commits.length !== live.commits ||
      commits.some(({ sha, commit }) => !sha || typeof commit?.message !== 'string') ||
      new Set(commits.map(({ sha }) => sha)).size !== live.commits ||
      !commits.some(({ sha }) => sha === live.head.sha)) {
    throw new Error(`GitHub did not return a complete commit list for PR #${number} at ${live.head.sha}.`);
  }
  const latest = await readPR(github, params);
  if (latest.head.sha !== live.head.sha || latest.base.sha !== live.base.sha ||
      latest.body !== live.body || latest.commits !== live.commits) {
    throw new Error(`PR #${number} changed during the closing-keyword check; rerun it on the latest PR.`);
  }
  const violations = undeclaredClosures({ body: live.body, commits, repository: `${owner}/${repo}` });
  if (violations.length) {
    core.setFailed(violations.map(({ issue, match, source }) =>
      `Undeclared issue #${issue} in ${source}: ${JSON.stringify(match)}. ` +
      `Use a standalone Fixes #${issue} line only if this PR completes the issue; otherwise reword the reference.`
    ).join('\n'));
  } else {
    core.notice('Every issue named by a closing keyword is declared in the live PR body.');
  }
  return violations;
}

module.exports = { check, undeclaredClosures };
