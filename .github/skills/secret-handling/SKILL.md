---
name: secret-handling
description: Never read live .env files or persist credentials in shared state.
domain: security, file-operations, team-collaboration
confidence: high
source: earned
---

# Secret handling

Do not read `.env` or `.env.*` credential files. Use documentation or designated
placeholder templates (`.env.example`, `.env.sample`, `.env.template`) for config
shape; a template filename is not proof its contents are safe to publish.
Ask for non-secret configuration requirements, not connection strings or keys.

Never copy tokens, passwords, private keys, credential-bearing URLs or sensitive
personal data into source, `.squad/` state, logs, prompts, screenshots or reports.
Treat shared state as potentially committed; do not assume Scribe automatically
commits or scans every file.

Before committing, inspect staged paths and content for accidental credentials.
Pattern scanning is only an aid, not proof of absence. If a secret is detected,
stop the commit and report its location and credential category without
repeating the value.

If exposure already occurred, notify the owner and request revocation/rotation.
History cleanup needs an explicitly authorized plan; do not rewrite history,
force-push, or treat deleting the latest copy as revoking the credential.
