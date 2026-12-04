const fs = require('node:fs');
const {
  parseRoster, parseRoutingRules, parseModuleOwnership, triageIssue,
} = require('../../.squad/templates/ralph-triage.js');

// @copilot is not a Squad member; never route to it even if a stale roster lists it.
function isCodingAgent(member) {
  return /^@?copilot$/i.test(member.name) || /coding agent/i.test(member.role);
}

async function triageLabeledIssue({ github, context, core }) {
  const { issue, action, label } = context.payload;
  if (context.eventName !== 'issues' || action !== 'labeled' || label?.name !== 'squad' ||
      !issue || issue.pull_request || issue.state !== 'open' ||
      issue.labels?.some((entry) => (typeof entry === 'string' ? entry : entry.name).startsWith('squad:'))) {
    return;
  }
  const teamFile = fs.existsSync('.squad/team.md') ? '.squad/team.md' : '.ai-team/team.md';
  if (!fs.existsSync(teamFile)) {
    core.warning('No .squad/team.md or .ai-team/team.md found - cannot triage');
    return;
  }
  const content = fs.readFileSync(teamFile, 'utf8');
  const members = parseRoster(content).filter((member) => !isCodingAgent(member));
  const lead = members.find((member) => /lead|architect|coordinator/i.test(member.role));
  if (!lead) {
    core.warning('No Lead, Architect or Coordinator role found in team roster - cannot triage');
    return;
  }
  let assignedMember;
  let triageReason;
  const routingFile = fs.existsSync('.squad/routing.md') ? '.squad/routing.md' : '.ai-team/routing.md';
  const routing = fs.existsSync(routingFile) ? fs.readFileSync(routingFile, 'utf8') : '';
  const result = triageIssue(issue, parseRoutingRules(routing), parseModuleOwnership(routing), members);
  if (!result || result.source === 'lead-fallback') {
    assignedMember = lead;
    triageReason = 'No module or routing match - routed to resolved team lead';
  } else {
    assignedMember = result.agent;
    triageReason = result.reason;
  }
  const target = { owner: context.repo.owner, repo: context.repo.repo, issue_number: issue.number };
  await github.rest.issues.addLabels({ ...target, labels: [assignedMember.label] });
  await github.rest.issues.addLabels({ ...target, labels: ['go:needs-research'] });
  const comment = [
    `### Squad Triage - ${lead.name} (${lead.role})`,
    `**Issue:** #${issue.number} - ${issue.title}`,
    `**Assigned to:** ${assignedMember.name} (${assignedMember.role})`,
    `**Reason:** ${triageReason}`,
    '**Team roster:**',
    ...members.map((member) => `- **${member.name}** (${member.role}) - label: \`${member.label}\``),
    '> To reassign, remove the current `squad:*` label and add the correct one.',
  ].filter(Boolean).join('\n\n');
  await github.rest.issues.createComment({ ...target, body: comment });
  core.info(`Triaged issue #${issue.number} -> ${assignedMember.name} (${assignedMember.label})`);
}

module.exports = { triageLabeledIssue };
