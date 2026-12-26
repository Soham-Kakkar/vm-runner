# Create a CTF Image from an ISO

Install any suitable x86-64 Linux ISO into a qcow2, then embed VMRunner.
Automated provisioning supports systemd guests with standard Linux account tools
and Alpine/OpenRC. Other init systems can use the same helper with a custom boot
service. The guest needs virtio 9p support for dynamic flags. The qcow2 is the
installed virtual disk, which you upload to VMRunner once it is ready. VMRunner
starts each solver session from that image with a separate writable overlay.

## 1. Install the OS (host)

On a Linux host, install Go (see the [requirements](../README.md#requirements)),
QEMU and a VNC client, and ensure you have KVM access. Run all host commands
from the repository root. Download an x86-64 Linux installer ISO, then replace
`images/your-os.iso` below with its actual path. Choose a new output disk path
and a size appropriate for your OS.

```sh
scripts/install-iso-qcow2.sh \
  --iso images/your-os.iso --disk build/challenge.qcow2 \
  --size 8G --memory 2048 --cpus 2 --display vnc --net user
```

Connect to `127.0.0.1:5909`, install the OS onto the virtual disk using its own
installer, creating an administrator login for provisioning. Use the virtual
virtio disk (usually `/dev/vda`) and a BIOS-compatible installation. Shut down
the guest and wait for QEMU to exit. Use `--display serial` for ISOs with serial
console support. See `--help` for other options. The disk persists between boots;
use a new filename if starting over.

## 2. Embed VMRunner (host, then guest)

Build the static helper and boot the installed disk with the provisioning share:

```sh
scripts/prepare-guest-share.sh
scripts/install-iso-qcow2.sh \
  --disk build/challenge.qcow2 --mode boot \
  --display vnc --share guest-share --net user
```

Reconnect VNC to `127.0.0.1:5909`, log in with the administrator account created
during installation, and become root (for example, `sudo -i`). Run these
commands **inside the guest**:

```sh
mkdir -p /mnt/share
modprobe 9pnet_virtio
mount -t 9p -o trans=virtio,version=9p2000.L share /mnt/share
sh /mnt/share/provision.sh
```

The script creates the restricted service account and `ctf` login (`ctf` / `ctf`),
installs the helper and flag script with private permissions, enables the boot
service and serial getty, and tests flag generation with a temporary seed.
Alpine may require network access for provisioning packages. If 9p mounting
fails, check that the guest kernel supports virtio 9p and that the VM was started
with `--share guest-share`.

## 3. Customize and finalize (guest)

For a first test, use the supplied flag script. To customize it, edit
`guest-share/place_flags.sh` on the host before provisioning, then rerun
`sh /mnt/share/provision.sh` in the guest to install and test it. The script
receives a session seed and generates dynamic flags using the question number
and template. Honor `SEED_PATH` and `FLAG_ROOT` when writing custom scripts.
The default questions are:

| Question number | File | HMAC template |
| --- | --- | --- |
| 1 | `nope.txt` | `flag{txt+<hmac>_txt}` |
| 2 | `yep.jpg` | `flag{lol--<hmac>_img}` |

Files appear under `/var/lib/vmrunner/challenges` on systemd or `/home/ctf` on
Alpine. Match the numbers and templates in the maker UI. The demo `.jpg` contains
flag text; provide your own assets as needed.

For terminal mode, add `console=ttyS0,115200` to the installed kernel's boot
arguments using your distribution's bootloader configuration (for example,
`/etc/default/grub` followed by `update-grub` on Debian/Ubuntu). The provisioning
script enables the serial login service. If your challenge needs a desktop,
configure graphical login and select VNC mode in the maker instead.

Before finalizing, ensure `ctf` has no sudo or other administrative privileges,
lock root and any temporary administrator logins, and keep challenge assets
readable by the users that need them.

Lock the bootloader as well. Solvers see the console from power-on, and an
editable boot menu lets them start a root shell (for example with
`init=/bin/sh`), read the session seed and compute every flag. With GRUB, set
`GRUB_TIMEOUT=0`, `GRUB_TIMEOUT_STYLE=hidden` and `GRUB_DISABLE_RECOVERY=true`
in `/etc/default/grub`, protect menu editing with a GRUB superuser password, and
check that the default entry still boots without one (on Debian and Ubuntu, mark
it `--unrestricted`). Regenerate the configuration, then reboot once to confirm
the guest starts unattended. Other bootloaders have equivalent settings. Unmount the provisioning share and shut
down from inside the guest with `poweroff`. Wait for QEMU to exit, then check the
disk on the host. Upload standalone qcow2 images only (no backing files or
external data files).

```sh
qemu-img check build/challenge.qcow2
```

## Upload and verify

1. Follow the [server configuration](../README.md#build-and-configure) to create
   `.env` with both secrets. Start the server with `go run ./cmd/server` from
   the repository root and open `http://localhost:8080`.
2. Register an account, open `/maker/`, enter a CTF name, and select
   `build/challenge.qcow2` under Base QCOW2 Upload.
3. Choose Terminal (Serial) or VNC, then use Add Question. For each example
   above, enter its number, a name, instructions telling solvers where to find
   the file, HMAC (Dynamic) validation, and the exact Flag Format from the table.
   Set Visibility to Public, Status to Published, and click Save CTF.
4. Open the CTF from the dashboard, start a session, and log into the guest as
   `ctf` / `ctf`. Check that the challenge files exist. The boot service needs
   an actual VMRunner session to receive its seed.
5. From the guest console, run these checks (each should print `OK`):
   ```sh
   test ! -r /mnt/vmrunner/seed && echo OK
   test ! -r /run/vmrunner/seed && echo OK
   test ! -r /usr/local/bin/vmrunner && echo OK
   ```
6. Check that a wrong answer is rejected and the generated flag is accepted.
   Reading the complete flag in the terminal may trigger automatic scoring;
   to test manual submission, display the flag as hex with `od -An -tx1 nope.txt`
   from its directory, then decode the hex outside the guest console (for example,
   with `xxd -r -p` on the host).
7. Stop the session, log out, and solve with a second account. Confirm the new
   session produces a different flag and the owner can view both scores.

At runtime, the service mounts the read-only `vmrunner` 9p seed share, copies the seed into
private storage, unmounts the share, and generates flags as the restricted user.
The provisioning share uses a separate tag, `share`. A manual fake-seed test
checks the generator; the full service needs the server's runtime share.

## Other options and troubleshooting

For Ubuntu/systemd, `scripts/build-demo-qcow2.sh` builds an embedded cloud image
using `virt-customize`; it requires Go, QEMU, wget, and libguestfs tools. For a
manual installation, use `guest-share/vmrunner.service`, equivalent account and
file permissions, and an enabled serial getty. Its flag directory is
`/var/lib/vmrunner/challenges`. The fresh-image browser test covered Alpine/OpenRC;
Ubuntu/systemd has not received that same runtime validation.

If files are missing, inspect the boot output, verify the helper and script are
installed and executable by `vmrunner`, and check that the output directory is
writable by that user. If answers fail, compare question numbers and templates
exactly. Existing images need the updated guest service installed to receive the
seed-share fix; updating the repository alone does not patch a qcow2.
