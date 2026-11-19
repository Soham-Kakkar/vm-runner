# VM Runner

VM Runner is a Go-based CTF session platform for launching QEMU-backed challenge VMs, validating submissions, and exposing sessions over WebSocket or noVNC.

## 🚀 Key Features

### 💻 Dual Display Modes
- **Serial Terminal:** PTY-based interaction using `xterm.js` over WebSockets. Ideal for CLI-centric challenges with high-speed text interaction.
- **VNC Graphical Mode:** Full graphical support via `noVNC` for GUI-based OSs, featuring absolute mouse synchronization and scaling.

### 🛡️ Submission Validation
- **Static flags:** direct comparison against stored challenge flags.
- **HMAC flags:** per-session deterministic flag generation from the session seed.
- **Dynamic Port Allocation:** Automated port searching for VNC/WS per session for better concurrency.
- **Buffered output:** terminal output is preserved so reconnects can recover the runtime stream.

### ⚡ Performance & Stability
- **Message batching:** WebSocket updates are batched to reduce terminal repaint churn.
- **History buffering:** the backend keeps a rolling output buffer for reconnects.
- **Overlay cleanup:** per-session runtime directories keep VM state isolated.

### 📋 Bidirectional Clipboard
- **Cross-Copy Support:** Integrated support for host-to-guest and guest-to-host clipboard synchronization via `qemu-vdagent` (requires `spice-vdagent` in the guest OS).

## 🏗️ Architecture

- **Backend:** Go (`net/http`, `gorilla/websocket`, `creack/pty`).
- **Frontend:** Vanilla JavaScript with `xterm.js` and `noVNC`.
- **Storage:** JSON-backed CTF/challenge configs under `data/ctfs/`.
- **Virtualization:** QEMU with optional KVM acceleration and per-session overlays.

New questions receive server-generated UUID-based IDs, preserved during edits.

## 🛠️ Getting Started

### Prerequisites
- Go 1.25+
- QEMU installed and in your system PATH.
- `qemu-img` available for qcow2 overlays.

### Installation
1. Clone the repository.
2. Build the server:
   ```bash
   go build -o server ./cmd/server/main.go
   ```
3. Build the VM runner CLI (for inclusion in guest images):
   ```bash
   go build -o vmrunner ./cmd/vmrunner/main.go
   ```
4. Build a challenge qcow2 from an ISO by following `docs/ISO_TO_QCOW2.md`.
5. Define your CTFs in the web maker or in `data/ctfs/*.json`.
6. Create `.env` from `.env.example`, or add the missing settings to your existing
   `.env`. Generate a JWT secret with `openssl rand -hex 32` and paste its output
   as the value of `VMRUNNER_JWT_SECRET`. For local HTTP, use:
   ```dotenv
   VMRUNNER_JWT_SECRET=paste-the-generated-secret-here
   VMRUNNER_COOKIE_SECURE=false
   VMRUNNER_PUBLIC_ORIGIN=http://localhost:8080
   ```
   The server loads `.env` automatically. See `docs/DEPLOY.md` for production
   settings and administrator setup.
7. Start the server:
   ```bash
   ./server
   ```
8. Access the dashboard at `http://localhost:8080`.

### Authentication

Sign in through `/login/`. API requests and terminal/VNC connections use an
HttpOnly JWT cookie that expires after one hour. Username and role headers are
not accepted as credentials. Public registration creates solver accounts only.
Missing authentication configuration returns a recoverable `503`; the server
continues serving health checks and static pages. Failed VM overlay creation
cancels that launch, reports a retryable error, and never opens the base image
as a writable fallback.

### API Overview
- `POST /api/auth/register`
- `POST /api/auth/login`
- `GET /api/auth/me`
- `POST /api/auth/logout`
- `GET /api/ctfs`
- `POST /api/ctfs`
- `PUT /api/ctfs/:id`
- `POST /api/uploads/qcow2`
- `POST /api/ctfs/:id/publish`
- `POST /api/ctfs/:id/disable`
- `POST /api/challenges`
- `POST /api/sessions`
- `GET /api/sessions/:id`
- `POST /api/sessions/:id/stop`
- `POST /api/sessions/:id/submit-answer`
- `WS /ws/session/:id`

## 🛤️ Roadmap

- [ ] **Networking Isolation:** Implement Tap/Bridge networking with firewall rules to isolate guest VMs from each other and the host network.
- [x] **User Authentication:** JWT cookie authentication, hashed passwords, and server-side role checks.
- [ ] **Resource Quotas:** Fine-grained CPU and memory limiting per challenge session.
- [ ] **Advanced Guest Integration:** Automated resolution resizing based on browser viewport dimensions using SPICE guest agents.
