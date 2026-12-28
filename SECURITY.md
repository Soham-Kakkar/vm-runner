# Security

VMRunner runs code from anyone who can upload an image, so security reports are
very welcome.

## How to report

**Report privately** anything that lets someone:

- escape a VM or reach the host;
- reach another player's session, VM, flags or data;
- get around sign-in, ownership checks or the publish and schedule rules;
- get an unsafe image past the upload checks;
- take the server down despite its limits.

Use [GitHub's private reporting](https://github.com/Soham-Kakkar/vm-runner/security/advisories/new).
These could hurt servers already in use, so please keep the details private
until a fix is out. The fix itself is made in the open.

**Open a public issue** for hardening ideas and low-impact problems, such as a
limit that could be tighter or a missing check that can't be exploited on its
own.

If you're not sure which it is, report it privately.

## What to expect

This is a small project, so replies may take a few days. You'll hear back
within a week, and you'll be credited in the fix unless you'd rather not be.

Only the latest commit on `main` gets fixes, since there are no releases yet.

## Known and accepted

These are documented trade-offs, not vulnerabilities:

- A player with root inside their guest can read their own session seed and
  compute that session's flags. Lock root and the bootloader in your images;
  see the [image guide](docs/ISO_TO_QCOW2.md#3-customize-and-finalize-guest).
- QEMU runs as the same host user as the server. Run the server as a dedicated,
  unprivileged user.
- Flags are only as secret as `VMRUNNER_SECRET`. A server left on the
  placeholder value from `.env.example` has predictable flags.
- Limits are kept per server process and don't apply across several servers.
