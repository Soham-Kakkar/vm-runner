<h1 align="center">VMRunner</h1>

<p align="center">A self-hosted CTF platform where every player gets their own virtual machine in the browser.</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.25.7%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.25.7 or later">
  <img src="https://img.shields.io/badge/Virtualization-QEMU%2FKVM-FF6600?logo=qemu&logoColor=white" alt="QEMU and KVM">
  <img src="https://img.shields.io/badge/Storage-SQLite-003B57?logo=sqlite&logoColor=white" alt="SQLite storage">
  <img src="https://img.shields.io/badge/JavaScript-Vanilla-F7DF1E?logo=javascript&logoColor=black" alt="Vanilla JavaScript">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-GPLv3-blue?logo=gnu&logoColor=white" alt="GPLv3 license"></a>
</p>

<p align="center">
  <a href="#features">Features</a> ·
  <a href="#anti-cheat-per-session-flags">Anti-cheat</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="docs/DEPLOY.md">Deployment</a> ·
  <a href="docs/EMBEDDING.md">Embedding</a>
</p>


VMRunner runs CTF challenges as full virtual machines. Builders upload a qcow2
disk image, write their questions and publish. Players launch a private VM from
the browser and work in a serial terminal or a graphical desktop. There's no
client or VPN to set up, and no shared machine for players to trip over each
other on. Opt-in per-session flags give every player their own answers, so
flags can't be passed around.

It is a single Go binary with a SQLite file, and runs on any Linux host with KVM.

## Features

**Built-in anti-cheat**
- **Flags can't be shared.** Turn on per-session flags for a question and each
  player's flag is derived with HMAC from their own session, so a flag posted
  in a chat or a write-up fails for everyone else. The server stores none of
  them; it recomputes them to check answers.
  [How it works](#anti-cheat-per-session-flags).
- **Answers leave a trail.** Every answer is logged with the last command typed
  before it, so answers that came out of nowhere stand out.
- **Guessing doesn't pay.** Wrong answers are rate-limited per player.

**For players**
- **A fresh machine every time.** Each session is a private VM from any Linux,
  BSD or appliance image, on a copy-on-write disk. Break anything; the base
  image is never touched.
- **Just a browser.** A serial console (xterm.js) or a graphical desktop
  (noVNC), with clipboard support for graphical guests.
- **No reboots between questions.** Switch to another question of the same CTF
  in the same VM.
- **Solved the moment you see it.** When your flag appears in the console, it's detected and scored right away; no copy-pasting into a form.

**For builders**
- **Build in the browser.** The web maker handles images, questions, static or
  per-session flags, visibility and schedules, with previews before publishing.
- **Fair scoring.** Each question scores once per player.

**For operators**
- **Easy to host.** One Go binary and one SQLite file.
- **Assumes hostile guests.** No guest network, no QEMU monitor, QEMU under
  seccomp, and checks that reject unsafe uploaded images.
- **Predictable load.** Caps on VMs, RAM, vCPUs and session length, per user and
  server-wide, plus per-IP request limits and upload quotas.
- **Embeddable.** The engine is a set of Go packages you can
  [embed](docs/EMBEDDING.md) in your own app, with your own auth, storage and UI.

## Anti-cheat: per-session flags

Each question has either a static flag, the same for everyone, or a
per-session flag. Per-session flags are opt-in, question by question.

A per-session flag is a template that you write, such as
`flag{weak_sudo_rules_<hmac>}`. The text is yours; VMRunner fills in only the
`<hmac>` part, and differently for every session:

```mermaid
sequenceDiagram
    participant S as Server
    participant G as Player's VM
    participant P as Player
    S->>S: session seed = HMAC(server secret, session ID)
    S->>G: hands over the seed on a read-only share at boot
    G->>G: guest helper fills in the HMAC part and writes the flag into the challenge
    P->>G: solves the challenge, finds the flag
    P->>S: submits flag{weak_sudo_rules_3fa9c}
    S->>S: recomputes the expected flag for this session and compares
```

Alice might find `flag{weak_sudo_rules_3fa9c}` while Bob finds
`flag{weak_sudo_rules_b1e07}` for the same question. The server never stores
either: it recomputes them from its secret when an answer arrives. A small guest
helper ([`cmd/vmrunner`](cmd/vmrunner)) and a boot service do the in-guest part;
see the [image guide](docs/ISO_TO_QCOW2.md). Static flags need neither.

## Quick start

A running server takes one build, two secrets and one command.

**You need:** a Linux host with KVM (`/dev/kvm` accessible to your user), Go
1.25.7+, and `qemu-system-x86_64` and `qemu-img` on `PATH`.

```sh
go build -o bin/server ./cmd/server
cp .env.example .env    # then set the two secrets, e.g. with: openssl rand -hex 32
./bin/server            # run from the repo root so web/ is found
```

For a local run over plain HTTP, also set these in `.env`:

```dotenv
VMRUNNER_COOKIE_SECURE=false
VMRUNNER_PUBLIC_ORIGIN=http://localhost:8080
```

Open `http://localhost:8080`, register, and go to **Maker** to create a CTF.
HTTPS, proxies, admin setup and the demo CTF are covered in the
[deployment notes](docs/DEPLOY.md).

### Make your first challenge

1. **Build an image:** install an OS into a qcow2 disk and add your challenge.
   For per-session flags, install the guest helper and its boot service. The
   [image guide](docs/ISO_TO_QCOW2.md) walks through it.
2. **Create the CTF:** in `/maker/`, upload the image and add questions.
3. **Publish:** set it to published and public, optionally with a start and end
   time.


## Security model

Any registered account can upload a disk image, so VMRunner treats every guest
as hostile.

- **Isolation from the host.** Guests have no network, no QEMU monitor, and a
  single read-only share that holds only the session seed. Uploaded images that
  point at other files on the host are rejected. QEMU runs under its seccomp
  sandbox, which blocks starting processes, changing privileges and other
  unneeded system calls, and it is killed if the server exits.
  QEMU runs as the same host user as the server, so run the server as a
  dedicated, unprivileged user.
- **Flags inside the guest.** A player who gets root in the guest can read the
  session seed and compute every flag for that session. Lock the guest's
  bootloader and remove admin access before publishing, as the
  [image guide](docs/ISO_TO_QCOW2.md#3-customize-and-finalize-guest) shows.
  Those flags still only work in that player's own session.
- **Network limits.** Requests have read and write deadlines, uploads must keep
  making progress, and console sockets cap message sizes and drop clients that
  stop responding.

## Defaults and limits

| | Default | Setting |
| --- | --- | --- |
| VMs per user | 1 | `VMRUNNER_MAX_SESSIONS_PER_USER` |
| VMs per server | 4, sharing 4096 MiB RAM and 4 vCPUs | `VMRUNNER_MAX_SESSIONS`, `VMRUNNER_MAX_TOTAL_MEMORY_MB`, `VMRUNNER_MAX_TOTAL_CPUS` |
| Per VM | 2048 MiB, 2 vCPUs, 30 minutes | `VMRUNNER_MAX_VM_MEMORY_MB`, `VMRUNNER_MAX_VM_CPUS`, `VMRUNNER_MAX_SESSION_SECONDS` |
| Image uploads | 8 GiB per file, 16 GiB per account | `VMRUNNER_MAX_UPLOAD_MB`, `VMRUNNER_MAX_USER_UPLOAD_MB` |
| Requests per IP | 120/min; sign-in 10/min; VM launches 6/min | `VMRUNNER_*_RATE_LIMIT_*` |
| Wrong answers per user | 10/min | `VMRUNNER_ANSWER_RATE_LIMIT_*` |

Players can only reach a CTF that is **published**, **public** and within its
schedule. This is checked for every launch, console connection and answer.
Running VMs are stopped within a second when their CTF closes. Builders can
always preview their own CTFs.

When a VM exits, its disk, seed and logs are deleted. If an account is over its
upload quota, images that no CTF uses and that are over a day old are cleared to
make room. Limits are kept per server process.

## API

Authenticated endpoints use the session cookie. Editing, publishing, questions,
telemetry and scores require owning the CTF.

| Resource | Endpoints |
| --- | --- |
| Accounts | `POST /api/auth/register`, `POST /api/auth/login`, `POST /api/auth/logout`, `GET /api/auth/me` |
| CTFs | `GET /api/ctfs`, `POST /api/ctfs`, `GET /api/ctfs/:id`, `PUT /api/ctfs/:id` |
| Publishing | `POST /api/ctfs/:id/publish`, `POST /api/ctfs/:id/disable` |
| Insights | `GET /api/ctfs/:id/telemetry`, `GET /api/ctfs/:id/scores` |
| Images | `POST /api/uploads/qcow2` |
| Questions | `GET /api/challenges`, `POST /api/challenges` |
| Sessions | `POST /api/sessions`, `GET /api/sessions/current`, `GET /api/sessions/:id` |
| Session actions | `POST /api/sessions/:id/stop`, `POST /api/sessions/:id/submit-answer` |
| Consoles | `WS /ws/session/:id`, `WS /vnc/session/:id` |
| Health | `GET /api/health` |

## Project structure

```text
cmd/server/         The web app's server
cmd/vmrunner/       Guest helper that writes per-session flags
engine/             Sessions: launching, consoles, answers, scoring, quotas
ctf/                Shared types and access rules
anticheat/          Per-session flags, flag detection, command telemetry
vm/                 QEMU processes, disk overlays, console ports
storage/            SQLite store and uploaded images
internal/handlers/  HTTP API, accounts, rate limits, WebSockets
web/                Landing page, dashboard, maker and player UI
guest-share/        Files to install inside challenge images
docs/               Deployment, image building and embedding guides
```

## License

[GNU General Public License, version 3](LICENSE).
