# Guest Example Artifacts

The reference guest-side setup for VMRunner-backed CTFs lives in `guest-share/`
at the repository root.
For the full ISO-to-working-CTF procedure, read `docs/ISO_TO_QCOW2.md` from the
repository root.

Files:

- `vmrunner.service`: systemd unit that runs the flag placement bootstrap.
- `vmrunner.openrc`: OpenRC unit for Alpine-style guests.
- `place_flags.sh`: reads the injected seed, generates expected flags, and prepares challenge files inside the guest.

Expected runtime layout inside the guest:

- `vmrunner` installed at `/usr/local/bin/vmrunner`
- `place_flags.sh` installed at `/usr/local/bin/place_flags.sh`
- server seed exposed by QEMU as the `vmrunner` 9p mount tag
- seed source temporarily mounted at `/mnt/vmrunner/seed` during bootstrap;
  the service unmounts the share after copying it
- private seed copy at `/run/vmrunner/seed`, owned by `vmrunner`
- flag output directory owned by `vmrunner:ctf` at `/var/lib/vmrunner/challenges`
- optional base image asset at `/opt/ctf/abc_base.jpg` (readable by `vmrunner`)

The solve page exposes the VM console. It does not separately display files
from the qcow2. The `ctf` user must inspect the files from inside the VM.

Suggested guest permissions:

```sh
adduser -D -H -s /sbin/nologin vmrunner
addgroup ctf
adduser ctf ctf
adduser vmrunner ctf
install -o vmrunner -g vmrunner -m 0500 vmrunner /usr/local/bin/vmrunner
install -o vmrunner -g vmrunner -m 0500 place_flags.sh /usr/local/bin/place_flags.sh
install -d -o vmrunner -g ctf -m 2750 /var/lib/vmrunner/challenges
```

If a challenge script writes into `/home/ctf` instead, make that directory
writable by the service user and group-readable by the student:

```sh
install -d -o ctf -g ctf -m 2775 /home/ctf
adduser vmrunner ctf 2>/dev/null || usermod -aG ctf vmrunner
```

The service examples mount the QEMU 9p tag automatically:

```sh
mkdir -p /mnt/vmrunner
mount -t 9p -o trans=virtio,version=9p2000.L vmrunner /mnt/vmrunner
```

To try the script manually inside a guest or container:

```sh
export VMRUNNER_BIN=./vmrunner
export SEED_PATH=/tmp/vmrunner-seed
export FLAG_ROOT=/tmp/vmrunner-challenges
sh ./place_flags.sh
```

Generated demo outputs:

- `abc.txt`: `flag{<hmac>_txt}` starts at character 80 by default.
- `abc.jpg`: `FLAG:flag{<hmac>_img}` is appended so `strings abc.jpg` can find it.

The flag templates in `place_flags.sh` must exactly match the maker UI. If the
guest writes `flag{txt+<hmac>_txt}` but the web question expects
`flag{text+<hmac>_txt}`, submissions will fail.
