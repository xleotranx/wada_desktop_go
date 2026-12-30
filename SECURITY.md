# Security policy

Wada is development software. Security fixes target the current `main` branch;
there is no supported stable release series yet.

## Report a vulnerability

Use GitHub's **Security → Report a vulnerability** option when available. If
private reporting is unavailable, open an issue asking for a private reporting
channel without including exploit details, credentials, private source code,
conversation content or personal data. Do not post a vulnerability's technical
details publicly before coordinating with the maintainer. No response-time or
bug-bounty commitment is offered.

## Local data and provider access

Provider configuration, credentials, agent profiles, conversation transcripts,
workspace records, logs, and the terminal worker's local IPC secret live under
the app's data directory in SQLite databases, JSON files such as `agents.json`
and `terminal-worker/worker.json`, and PiG's `pig/` store. These files are
sensitive: do not attach the whole data directory to a report. See the README for
the exact locations and how to use temporary data.

Wada runs its backend and embedded PiG agent in-process inside the desktop app; a
detached terminal-worker subprocess keeps PTY terminals alive across restarts. It
has no separate daemon, CLI, web client, relay, SSH transport, MCP support, or
remote access service. Local preview port forwards listen only on `127.0.0.1`,
and the terminal worker uses authenticated local IPC. Messages, attachments, and
tool results sent to a model are handled by the chosen provider. Review that
provider's privacy and retention terms. The repository does not supply a shared
provider key or an account. Provider authentication uses the selected provider's
API-key flow or an OAuth/device-code flow that opens URLs in the system browser;
microphone, speech-recognition, and notification permissions use
operating-system facilities.

**Ask before changes** permits reads and searches and asks about file edits,
shell commands, web access, and unknown tools. **Work independently** skips those
individual approvals except where a child's tool policy or a disabled tool
restricts them. These modes are permission policy, not an operating-system
sandbox. Agents work with your account's filesystem access. Use a disposable
checkout for untrusted projects, inspect changes, and avoid granting access to
unrelated sensitive files.

## Maintainer checks

Run `make check`, `make audit`, and `make secrets` before a release. Review
dependency changes and scan the source and publishable Git history for secrets.
A clean scan reports the results of checking against known rules and advisories.
Never commit provider credentials or code-signing/update keys.
