# Embedding VMRunner

The core packages can be imported by another Go application. The bundled web
application is one consumer of the same engine.

| Package | Responsibility |
| --- | --- |
| `ctf` | Challenge, session and VM configuration models, publication policy |
| `anticheat` | Session seeds, flag generation and validation, terminal flag scanning and command telemetry |
| `vm` | QEMU process lifecycle, disk overlays and console transport |
| `engine` | Session orchestration, quotas, question switching, solve detection and scoring |
| `storage` | Optional SQLite store for accounts, CTFs, scores and telemetry |
| `internal/handlers`, `internal/service`, `cmd/server` | Bundled authentication, HTTP/WebSocket routes, configuration and web application |

Use the module path `github.com/Soham-Kakkar/vm-runner` in Go imports. See
[`examples/embedded`](../examples/embedded/main.go) for a runnable console
example with no HTTP server or VMRunner account required. From the repository
root, set `VMRUNNER_SECRET` to a private random value in your environment and run:

```sh
go run ./examples/embedded /path/to/prepared.qcow2
```

The image must already contain the guest helper and boot service. Follow the
[image creation guide](ISO_TO_QCOW2.md) if needed. The example launches a session,
relays terminal input and output, and exits when question 1 is solved.

## Using your own backend

Construct `engine.New(store, engine.Config{...})` with:

- An implementation of `engine.Store` for CTFs, questions, session persistence,
  solves and telemetry. The bundled `storage.Open(dataDir)` store is optional.
  `RecordSolve` must award a question at most once per CTF and user.
- A private nonempty `Secret` and a writable `RuntimeDir` for VM overlays and
  injected seeds. With the bundled store, use its `RuntimePath()`.
- An optional `Authorize` callback using your own user identities and policy.
  The default permits authenticated identities to access published, public CTFs
  within their schedules. The bundled server adds creator/admin previews.
- An optional `Scored` callback deciding whether a solve earns points. By
  default only solves in open, public CTFs score, so previews earn nothing.
- Optional `ResourceLimits` and a `LaunchVM` implementation. Defaults use QEMU
  and the bundled resource budgets. A custom launcher receives the runtime
  directory; the session seed is at `seed-share/seed`. Expose only that
  subdirectory read-only to the guest. The bundled QEMU launcher runs QEMU
  under its seccomp sandbox; set `Sandbox` to false on a `vm.QEMUManager`
  before `Start` for QEMU builds without seccomp.
- An optional `FinishedSessionRetention`: how long ended sessions remain
  readable through `GetSession`, ten minutes by default. Each session's runtime
  directory is deleted when its VM exits, and UUID-named directories left in
  `RuntimeDir` by an earlier process are deleted at startup.

After constructing the manager, call `StartSession(questionID, userID)` with
an identity authenticated by your application. Use `RegisterOutput` to consume
console events, `HandleVMInput` to pass terminal input, `SubmitAnswer` for manual
answers, and `SwitchSessionChallenge` to change questions within the same VM.
`UnregisterOutput` detaches a consumer before it closes its channel. Call
`EndSession` when finished and `Close` during application shutdown.

The engine trusts its caller to enforce session ownership before exposing these
methods to clients. Session models contain server-side data, including the flag
and seed; redact protected fields before sending responses to solvers. A single
engine instance owns its live sessions and runtime directory. External storage
implementations must support concurrent calls safely.

For only the dynamic-flag mechanism, import `anticheat` directly. Use
`DeriveSeed`, `RenderFlag`, `ValidateAnswer` and `FlagScanner` without starting
QEMU or importing application storage or authentication. The guest CLI uses the
same flag-generation implementation as the server.
