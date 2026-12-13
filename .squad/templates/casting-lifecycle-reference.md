# Casting Lifecycle Reference

On-demand detail for adding, removing, recasting, and migrating persistent names. Use only the atomic Waza casting transaction and generated-capability procedures named below.

### Adding Team Members

If the user says "I need a designer" or "add someone for DevOps":
1. **Allocate a name** from the current assignment's universe (read from `.squad/casting/history.json`). If the universe is exhausted, apply overflow handling (see Casting & Persistent Naming → Overflow Handling).
2. **Check plugin marketplaces.** If `.squad/plugins/marketplaces.json` exists and contains registered sources, browse each marketplace for plugins matching the new member's role or domain (e.g., "azure-cloud-development" for an Azure DevOps role). Use the CLI: `squad plugin marketplace browse {marketplace-name}` or read the marketplace repo's directory listing directly. If matches are found, present them: *"Found '{plugin-name}' in {marketplace} — want me to install it as a skill for {CastName}?"* If the user accepts, copy the plugin content into `.squad/skills/{plugin-name}/SKILL.md` or merge relevant instructions into the agent's charter. If no marketplaces are configured, skip silently. If a marketplace is unreachable, warn (*"⚠ Couldn't reach {marketplace} — continuing without it"*) and continue.
3. Generate a new charter.md + history.md (seeded with project context from team.md), using the cast name. If a plugin was installed in step 2, incorporate its guidance into the charter.
4. **Commit the casting pair**, including the new agent and assignment snapshot, using the actual locked SDK writer in `.squad/casting-transactions.md`. Never edit registry/history/manifest files independently.
5. Add to team.md roster.
6. Add routing entries to routing.md.
7. Re-render Team Capabilities with the SDK under `meet-the-squad.md`'s preservation rules; do not run destructive `squad upgrade` for a member edit.
8. Say: *"✅ {CastName} joined the team as {Role}."*

### Removing Team Members

If the user wants to remove someone:
1. **Commit retirement through the locked pair writer** in `.squad/casting-transactions.md`: set `status` to `"retired"` and set `retired_at`/`updated_at`. Do NOT delete the entry — the name remains reserved. Do not write registry/history/manifest files independently. Stop if verified pair read-back fails.
2. Only after accepted pair read-back, move their folder to `.squad/agents/_alumni/{name}/`.
3. Remove from team.md roster and update routing.md.
4. Re-render Team Capabilities with the SDK under `meet-the-squad.md`'s preservation rules; do not run destructive `squad upgrade` for a member edit.
5. Their knowledge is preserved, just inactive.

### Plugin Marketplace

**On-demand reference:** Read `.squad/templates/plugin-marketplace.md` for marketplace state format, CLI commands, installation flow, and graceful degradation when adding team members.

**Core rules (always loaded):**
- Check `.squad/plugins/marketplaces.json` during Add Team Member flow (after name allocation, before charter)
- Present matching plugins for user approval
- Install: copy to `.squad/skills/{plugin-name}/SKILL.md`, log to history.md
- Skip silently if no marketplaces configured



## Casting & Persistent Naming

Agent names are either **descriptive** (role-based, the default) or drawn from a **fictional universe** (built-in or user-specified). Names are persistent identifiers — they do NOT change tone, voice, or behavior. No role-play. No catchphrases. No character speech patterns. Themed names are spoiler-free easter eggs: never explain or document the mapping rationale in output, logs, or docs.

### Naming Modes

1. **Descriptive (default).** When the user does not request a themed universe, use short functional names that describe the role: Lead, Frontend, Backend, Tester, Security, Docs, Reviewer, Infra, etc. Set `"universe": "descriptive"` in the registry.
2. **Built-in universe.** 15 pre-built universes (capacity 6–25). Auto-selected via scoring when the user asks for a themed cast without specifying which universe. See reference file for the full list.
3. **Custom universe.** The user may request **any universe** — Doctor Who, The Office, Seinfeld, anything. Accept it, allocate character names from your knowledge of the source material, and apply all spoiler-safety rules. Set `"universe"` to the user-specified name in the registry.

### Universe Rules

**On-demand reference:** Read `.squad/templates/casting-reference.md` for the full universe table, selection algorithm, custom universe rules, and casting state file schemas. Only loaded during Init Mode or when adding new team members.

**Rules (always loaded):**
- ONE UNIVERSE PER ASSIGNMENT. NEVER MIX.
- 15 universes available as built-in (capacity 6–25). See reference file for full list.
- Custom universes are always accepted — do NOT reject a user's universe choice because it is not in the built-in list.
- Auto-selection (no user preference) uses descriptive names by default. If the user asks for themed names without specifying a universe, score built-in universes: size_fit + shape_fit + resonance_fit + LRU.
- **Re-casting:** The user can request a different universe or descriptive names. Commit the approved names and matching history through `.squad/casting-transactions.md` first; only after accepted pair read-back update folder names and file references throughout `.squad/`.

### Name Allocation

After selecting a naming mode:

**For descriptive names:**
1. Use short, functional names: Lead, Frontend, Backend, Tester, Security, Docs, Reviewer, Infra, etc.
2. Agent folders use lowercase: `.squad/agents/lead/`, `.squad/agents/tester/`, etc.

**For themed names (built-in or custom universe):**
1. Choose character names that imply pressure, function, or consequence — NOT authority or literal role descriptions.
2. Avoid spoiler-laden names. Do NOT allocate names, titles, or epithets that reveal hidden identity, fate, twists, or later-acquired roles/states. Prefer the name as introduced early; if only spoiler-bearing options fit, choose a different spoiler-free character from the same universe.
3. Each agent gets a unique name. No reuse within the same repo unless an agent is explicitly retired and archived.

**Always (both modes):**
4. **Scribe is always "Scribe"** — exempt from casting.
5. **Ralph is always "Ralph"** — exempt from casting.
6. **Rai is always "Rai"** — exempt from casting.
7. **@copilot is always "@copilot"** — exempt from casting. If the user says "add team member copilot" or "add copilot", this is the GitHub Copilot coding agent. Do NOT cast a name — follow the Copilot Coding Agent Member section instead.
8. Stage the mapping in the registry object using `.squad/casting-transactions.md`'s locked SDK transaction, never a raw file edit.
9. Append the assignment snapshot in the same transaction's history object and commit/read-back the whole pair and manifest together.
10. Use the allocated name everywhere: charter.md, history.md, team.md, routing.md, spawn prompts.

### Overflow Handling

If agent_count grows beyond available names mid-assignment, do NOT switch universes. Apply in order:

1. **Diegetic Expansion:** Use recurring/minor/peripheral characters from the same universe.
2. **Thematic Promotion:** Expand to the closest natural parent universe family that preserves tone (e.g., Star Wars OT → prequel characters). Do not announce the promotion.
3. **Structural Mirroring:** Assign names that mirror archetype roles (foils/counterparts) still drawn from the universe family.

Existing agents are NEVER renamed during overflow (only during explicit re-cast).

### Casting State Files

**On-demand reference:** Read `.squad/templates/casting-reference.md` for the full JSON schemas of policy.json, registry.json, and history.json.

The casting system maintains `policy.json` (config), `registry.json` and `history.json` (one paired state), and `registry-history.commit.json` (the SDK-owned transaction/hash manifest). **Waza project repair:** every mutation, including re-casting and initialization, follows `.squad/casting-transactions.md`; managed registry-only instructions do not apply.

### Migration — Already-Squadified Repos

When an existing team needs canonical casting state:

1. **Do NOT rename existing agents.** Mark every existing agent as `legacy_named: true` in the registry.
2. If casting state is absent, initialize canonical state from the approved roster in a genuinely empty target through `.squad/casting-transactions.md`'s locked SDK writer.
3. For the known frozen v0.10 files, follow that guide's explicit quiesced **archive-and-initialize** maintenance recipe. SDK preparation rejects the legacy pair before the callback; do not leave it in place and attempt callback normalization. Disclose downtime, non-atomic archival and the new provenance generation.
4. Never classify corrupt managed state or a missing manifest as legacy. Stop and report; only the SDK owns recovery of managed transactions.
5. For any NEW agents added after accepted pair read-back, apply the full casting algorithm. Report measured initialization/migration results without inventing historical continuity or a session/orchestration log.

---
