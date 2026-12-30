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

Provider configuration, credentials, agent profiles, and conversation transcripts
live under the app's data directory. Wada's own settings and records live beside
them in SQLite. These files are sensitive: do not attach the whole data directory
to a report. See the README for the exact locations and how to use temporary
data.

Wada runs its backend and embedded PiG agent in-process inside the desktop app;
it exposes no daemon, relay, or remote access service. Messages, attachments and
tool results sent to a model are handled by the chosen provider. Review that
provider's privacy and retention terms. The repository does not supply a shared
provider key or an account. Browser-based provider login and platform
permissions use the selected provider and operating-system facilities.

**Ask before changes** permits reads and searches and asks about edits, shell
commands, web access and unknown tools. **Work independently** allows broader
tool use. These modes are permission policy, not an operating-system sandbox.
Agents work with your account's filesystem access. Use a disposable checkout for
untrusted projects, inspect changes, and avoid granting access to unrelated
sensitive files.

## Maintainer checks

Run `make check`, `make audit`, and `make secrets` before a release. Review
dependency changes and scan the source and publishable Git history for secrets.
A clean scan reports the results of checking against known rules and advisories.
Never commit provider credentials or code-signing/update keys.
