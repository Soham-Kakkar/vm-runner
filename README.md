<h1 align="center">VM Runner</h1>

<p align="center">A self-hosted platform for running virtual machine CTF challenges in the browser.</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.25.7%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.25.7 or later">
  <img src="https://img.shields.io/badge/JavaScript-Vanilla-F7DF1E?logo=javascript&logoColor=black" alt="Vanilla JavaScript">
  <img src="https://img.shields.io/badge/Virtualization-QEMU-FF6600?logo=qemu&logoColor=white" alt="QEMU virtualization">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-GPLv3-blue?logo=gnu&logoColor=white" alt="GPLv3 license"></a>
</p>

<p align="center">
  <a href="#features">Features</a> ·
  <a href="#getting-started">Getting started</a> ·
  <a href="docs/DEPLOY.md">Deployment</a> ·
  <a href="#roadmap">Roadmap</a>
</p>

VM Runner lets builders publish CTFs backed by reusable disk images. Solvers launch
individual QEMU sessions, interact through a serial terminal or graphical desktop,
and submit answers without leaving the browser. Each session uses its own disk
overlay and seed; static flags and session-specific HMAC flags are validated on
the server.

## Features

- **Browser consoles:** serial access through xterm.js and WebSockets, or graphical
  access through noVNC. QEMU monitor access is disabled. Graphical guests can
  support clipboard integration through `spice-vdagent`.
- **CTF authoring:** upload qcow2 images, configure questions, and manage publication
  status and visibility through the web maker. Questions receive UUID-based IDs
  that remain stable during edits.
- **Authentication:** bcrypt password hashes, HttpOnly JWT cookies, role checks,
  and ownership checks for VM connections. Every account can create and solve CTFs.
- **Controlled availability:** solver access requires a public, published CTF within
  its configured schedule. Creators and administrators can preview unavailable CTFs.
- **Answer privacy:** solver API responses omit stored flags, including challenges
  nested in session responses. Creators retain access for editing.
- **Image isolation:** standalone qcow2 validation and a read-only seed share
  separate from VM logs, overlays and session metadata.
- **Resource budgets:** configurable per-user and global session limits, aggregate
  guest RAM and vCPU budgets, and per-VM resource and duration ceilings.
- **Request limits:** per-IP limits for API requests, authentication, and VM launches,
  with configurable trusted proxies.

## Getting started

### Requirements

- A Linux host with KVM available and permission to access `/dev/kvm`.
- Go 1.25.7 or later.
- `qemu-system-x86_64` and `qemu-img` on `PATH`.
- A prepared qcow2 challenge image. See [building an image](docs/ISO_TO_QCOW2.md).

### Build and configure

Build the server and guest helper from the repository root:

```sh
go build -o bin/server ./cmd/server
go build -o bin/vmrunner ./cmd/vmrunner
```

Create `.env` from [`.env.example`](.env.example). Generate secrets and set these values:

```dotenv
VMRUNNER_SECRET=paste-a-generated-secret
VMRUNNER_JWT_SECRET=paste-another-generated-secret
VMRUNNER_DATA_DIR=./data
VMRUNNER_COOKIE_SECURE=false
VMRUNNER_PUBLIC_ORIGIN=http://localhost:8080
```

The server loads `.env` automatically. Run it from the repository root so the
`web/` directory is available:

```sh
./bin/server
```

Open `http://localhost:8080` for the landing page. Sign in to access `/dashboard/`.
For HTTPS, cookie settings, trusted proxies, and administrator setup, see the
[deployment notes](docs/DEPLOY.md).

### Create a challenge

1. Register an account. Creating and solving CTFs use the same account; no role
   change is required.
2. Prepare a guest image with the challenge files and, for HMAC flags, the guest
   helper and initialization service.
3. Open `/maker/`, upload the image, and configure the questions and validators.
4. Publish the CTF with public visibility when it is ready for solvers.

Guest setup and flag placement are covered in the
[image preparation guide](docs/ISO_TO_QCOW2.md) and
[guest helper instructions](docs/DEPLOY.md#build-the-guest-helper).

## Availability and session behavior

Solver access requires `status: "published"` and `visibility: "public"`.
Optional `start_time` and `end_time` fields use RFC 3339 timestamps: the start is
inclusive and the end is exclusive. Missing bounds impose no time restriction.
Schedules can be supplied when creating a CTF through the API or in its JSON file.
An end time must be later than the start time when both are set.

These rules apply to discovery, launches, session reuse, question switching,
console access, and answer validation, including automatic flag detection.
Existing solver VMs are checked every second and stopped when their CTF becomes
unavailable. Creators and administrators retain preview access. Session owners
can still stop a VM after access is withdrawn.

By default, each user can run one VM. The server allows four VMs with a shared
budget of 4096 MiB of guest RAM and four vCPUs. Each VM is limited to 2048 MiB,
two vCPUs, and 1800 seconds. Launching VMs count toward these budgets. Configure
limits with the `VMRUNNER_MAX_*` values in `.env`.

Guests currently run with networking disabled. Budgets and rate limits apply to
a single server process. When a VM exits, its disk overlay, seed and log are
deleted; ended sessions stay readable for ten minutes. Runtime directories left
by a crashed server are removed at the next start.

Each image upload is limited to 8 GiB and each account to 16 GiB of stored
images. When an account is over its limit, uploads that no CTF uses and that are
more than a day old are deleted to make room. Configure both limits with
`VMRUNNER_MAX_UPLOAD_MB` and `VMRUNNER_MAX_USER_UPLOAD_MB`.

## Security model

VM Runner runs disk images supplied by any registered account, so it treats
every guest as hostile.

- **Isolation from the host.** Guests have no network, no QEMU monitor, and a
  single read-only share that holds only the session seed. Uploaded qcow2 images
  are rejected if they reference backing files or external data files. QEMU runs
  under its seccomp sandbox, which blocks starting processes, changing
  privileges and other unneeded system calls, and is killed if the server exits.
- **Not isolated yet.** QEMU runs as the same system user as the server, without
  cgroup limits. A QEMU escape would reach the server's data directory and
  secrets. Run the server as a dedicated, unprivileged user.
- **Flags inside the guest.** A player who gets root in the guest can read the
  session seed and compute every dynamic flag for that session. Lock the guest's
  bootloader and remove administrative access before publishing, as described in
  the [image preparation guide](docs/ISO_TO_QCOW2.md#3-customize-and-finalize-guest).
  Dynamic flags still differ between sessions, so a leaked flag only works in the
  session it came from.
- **Network limits.** Requests have read and write deadlines, uploads must keep
  making progress, and console sockets limit message sizes and drop clients that
  stop responding.

## API overview

Authenticated endpoints use the session cookie. Any signed-in account can create
CTFs and upload images. Editing, publishing, question management, and telemetry
require CTF ownership. Regular accounts can select their own uploaded images;
administrators can also configure server-managed images.

| Resource | Endpoints |
| --- | --- |
| Authentication | `POST /api/auth/register`, `POST /api/auth/login`, `POST /api/auth/logout`, `GET /api/auth/me` |
| CTFs | `GET /api/ctfs`, `POST /api/ctfs`, `GET /api/ctfs/:id`, `PUT /api/ctfs/:id` |
| Publication | `POST /api/ctfs/:id/publish`, `POST /api/ctfs/:id/disable` |
| Images | `POST /api/uploads/qcow2` |
| Questions | `GET /api/challenges`, `POST /api/challenges` |
| Sessions | `POST /api/sessions`, `GET /api/sessions/current`, `GET /api/sessions/:id` |
| Session actions | `POST /api/sessions/:id/stop`, `POST /api/sessions/:id/submit-answer` |
| Consoles | `WS /ws/session/:id`, `WS /vnc/session/:id` |
| Health | `GET /api/health` |

## Project structure

```text
cmd/server/          HTTP server and configuration loading
cmd/vmrunner/        Guest-side HMAC flag helper
internal/handlers/   HTTP, authentication, rate limits, and WebSocket handlers
internal/service/    VM sessions, resource quotas, and answer validation
internal/storage/    SQLite-backed CTFs, users, telemetry, and scores
internal/vm/         QEMU process and overlay management
web/                 Landing page, dashboard, maker, and solver interface
docs/                Deployment and guest image preparation
```

## Development

Run the test suite with the race detector and check the code with `go vet`:

```sh
go test -race ./...
go vet ./...
```

## Embedding

The reusable Go packages expose CTF models, dynamic flag generation, session
management, QEMU execution and anti-cheat telemetry. Applications can supply
their own authentication, storage and UI. See the [embedding guide](docs/EMBEDDING.md)
and [console example](examples/embedded/main.go).

## Roadmap

- [x] JWT authentication, password hashing, and ownership checks.
- [x] Per-user and global VM resource budgets.
- [x] Publication status and schedule enforcement, with builder previews.
- [x] Atomic file persistence and serialized score updates.
- [x] Cleanup of ended-session overlays and console history.
- [x] Request deadlines, WebSocket message limits, and upload storage quotas.
- [x] QEMU seccomp sandbox.
- [ ] Optional guest networking through tap/bridge interfaces and firewall rules.
- [ ] Automatic graphical guest resizing based on the browser viewport.

## License

[GNU General Public License, version 3](LICENSE).
