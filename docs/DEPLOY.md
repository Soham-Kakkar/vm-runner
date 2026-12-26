# VMRunner Deployment Notes

## Authentication

Add to `.env` (loaded automatically):

```dotenv
VMRUNNER_JWT_SECRET=paste-output-of-openssl-rand-hex-32
VMRUNNER_COOKIE_SECURE=true
VMRUNNER_PUBLIC_ORIGIN=https://ctf.example.com
```

For local HTTP, set cookie security to `false` and origin to `http://localhost:8080`.
Every account can create and solve CTFs; no maker role is required.
For optional administrator access, register, then run:

```sh
sqlite3 data/vmrunner.db "UPDATE users SET role = 'admin' WHERE username = 'your-name'"
```

Administrators can manage any CTF and session. Accounts, CTFs, scores and
telemetry live in that one database file in the data directory.

## Request limits

Per IP: API requests and console handshakes default to 120/minute (burst 30),
login/registration share 10/minute (burst 5), and VM launch requests use 6/minute
(burst 2). Excess requests return `429` with `Retry-After`; health checks and
static files are exempt. Each user also gets 10 wrong answers/minute (burst 5);
correct answers are not counted. Rates refill continuously, rather than resetting each
minute. Configure the `*_RATE_LIMIT_*` settings in `.env.example` through `.env`.
Limits are in memory per server process and reset on restart.

Behind a reverse proxy, set `VMRUNNER_TRUSTED_PROXIES` to its CIDRs (for example,
`127.0.0.1/32,::1/128` for a local proxy). Only those peers may supply client IPs
through `X-Forwarded-For`; otherwise the direct peer IP is used.

## VM quotas

Defaults: one VM per user, four globally, 4096 MiB total guest RAM and four
total vCPUs. Each VM is capped at 2048 MiB, two vCPUs, and 1800 seconds.
Set `VMRUNNER_MAX_*` values from `.env.example` in `.env` to adjust them.
Oversized VMs return `400`, user limits `409`, and full capacity `503` with
`Retry-After`. Duration is capped automatically; changing questions keeps the
original deadline. Launching VMs count, and capacity is freed after exit.
These are per-process admission budgets for configured guest resources;
host overhead, cgroups enforcement, and multi-server coordination are separate.

## Upload limits

Each qcow2 upload may be up to 8 GiB, and each account may store up to 16 GiB
of uploaded images. Set `VMRUNNER_MAX_UPLOAD_MB` and `VMRUNNER_MAX_USER_UPLOAD_MB`
to change them. Oversized uploads and full quotas return `413`; a second upload
from the same account while one is running returns `409`. When an upload would
exceed the account limit, that account's uploads that are not used by any CTF
and are more than 24 hours old are deleted first. Uploads are written directly
to the data directory, so make sure it has room for the quotas you allow.

## Connection limits

Request headers must arrive within 10 seconds and idle keep-alive connections
close after 2 minutes. Other requests have 30 seconds to send their body and a
minute to receive the response. Uploads have no total time limit but are cut off
after a minute without data. Terminal sockets accept messages up to 256 KiB and
VNC sockets up to 1 MiB; both close if the browser stops answering pings for a
minute. A reverse proxy in front of the server should allow long-lived WebSocket
connections and large request bodies on `/api/uploads/qcow2`.

## QEMU sandbox

QEMU starts with `-sandbox on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny`,
which needs a QEMU built with seccomp support (standard in distribution packages).
If VMs fail to start with an error about `-sandbox`, install a build with
seccomp or, knowing that guests are then less contained, set
`VMRUNNER_QEMU_SANDBOX=off`. QEMU is killed if the server process exits. Run the
server itself as a dedicated unprivileged user that can access `/dev/kvm` and
the data directory.

## VM launch failures

If `qemu-img` cannot create an overlay, the requested launch is cancelled.
The API returns HTTP 503 with a retry/contact-administrator message. Detailed
command diagnostics are logged on the server; failed session runtime files are
removed.

## Build The Guest Helper

Build the helper binary from this repo and install it into each challenge image:

```sh
go build -o bin/vmrunner ./cmd/vmrunner
```

Inside the guest image, install:

```sh
install -o vmrunner -g vmrunner -m 0500 bin/vmrunner /usr/local/bin/vmrunner
install -o vmrunner -g vmrunner -m 0500 guest-share/place_flags.sh /usr/local/bin/place_flags.sh
```

Use `guest-share/vmrunner.service` for systemd guests or
`guest-share/vmrunner.openrc` for Alpine/OpenRC guests. The service detaches the
read-only seed share after copying the seed so regular solver accounts cannot
read the original seed. Reinstall the service in existing images to apply this
behavior.

## Maker Flow

Install your chosen ISO with `scripts/install-iso-qcow2.sh`, prepare the guest
helper with `scripts/prepare-guest-share.sh`, and run `guest-share/provision.sh`
inside the installed guest. See [image creation](ISO_TO_QCOW2.md) for the complete
procedure. Upload the resulting disk and configure matching questions in the maker.

At runtime, the server writes `data/runtime/<session>/seed-share/seed` and
exposes only `seed-share/` as the read-only `vmrunner` 9p mount. Session logs,
metadata and disk overlays stay outside the share. The guest service copies the
seed to `/run/vmrunner/seed`, detaches the share, and generates challenge files
as the restricted `vmrunner` user.

The regular solver account cannot read the private seed. Guest root can remount
the share and read it, so this design assumes the solver does not control guest
root.

The generated challenge files are group-readable by the `ctf` group. The
generator binary, loader script, and seed remain owned by `vmrunner:vmrunner`
with no access for the student user.

The guest must support virtio 9p. The included service examples load
`9pnet_virtio` when available and mount the QEMU tag with:

```sh
mount -t 9p -o trans=virtio,version=9p2000.L vmrunner /mnt/vmrunner
```

The web maker uploads a standalone qcow2 through `POST /api/uploads/qcow2`.
Images with backing files or external data files are rejected at upload and
before VM launch. The server stores accepted images in the data directory and
returns the image path used in the CTF. The web maker does not author challenge
files. Those files and
question setup live inside the qcow2. Maker-created CTF IDs are generated by
the server as `slug(title)-<6 character nanoID>`. CPU, memory, architecture,
image format, and timeout are normalized by the server for maker-created CTFs.

The validation format entered in the maker UI must exactly match the guest
script. For example, `flag{text+<hmac>_txt}` and
`flag{txt+<hmac>_txt}` are different flags.

## Demo QCOW2 Builder

For a quick local end-to-end image, use the builder script instead of manually
installing an OS from an ISO:

```sh
scripts/build-demo-qcow2.sh
```

Then create a CTF in the maker, upload the built image, and add the questions
from `examples/ctf/demo-ctf.json`.

The script downloads an Ubuntu cloud qcow2, builds the guest `vmrunner` helper,
injects the helper plus `place_flags.sh` and `vmrunner.service`, enables serial
login, and writes `data/ctfs/demo-ctf/base.qcow2`.

On Ubuntu systems where `/boot/vmlinuz-*` and `/boot/initrd.img-*` are not
readable by normal users, the script uses `sudo` for the `virt-customize` step.

## Preflight

After mounting or unpacking a guest image root, run:

```sh
scripts/preflight.sh /path/to/mounted-root
```

The preflight checks for the `vmrunner` user, helper binary, protected loader
script, and either the systemd or OpenRC service.
