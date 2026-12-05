# Create a CTF Image from an ISO

This guide installs Alpine into a fresh qcow2, embeds VMRunner, and checks the
result through the web interface. Run host commands from the repository root.
You need Go, QEMU (`qemu-system-x86_64` and `qemu-img`), and a VNC client.

## 1. Build the guest helper (host)

Build a static binary for the x86-64 Linux guest:

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
  go build -o guest-share/vmrunner ./cmd/vmrunner
```

The provisioning share must contain `vmrunner`, `place_flags.sh`,
`provision_alpine.sh`, and `vmrunner.openrc`.

## 2. Install Alpine (host, then guest)

Use VNC for the installer; selecting a serial QEMU display alone does not make
an ISO's boot menu or kernel use the serial console.

```sh
scripts/install-iso-qcow2.sh \
  --iso images/alpine.iso \
  --disk build/alpine.qcow2 \
  --size 4G --memory 1024 --cpus 2 \
  --display vnc --net user
```

Connect to `127.0.0.1:5909` and log in as `root` in the live installer. For the
repository's Alpine 3.23 ISO, enable networking and its package repository:

```sh
ip link set eth0 up
udhcpc -i eth0 -q -n -t 3 -T 2
printf '%s\n' 'https://dl-cdn.alpinelinux.org/alpine/v3.23/main' > /etc/apk/repositories
apk update
```

Match the repository version if using another Alpine release. Networking is
needed when the ISO lacks installation packages such as the bootloader.

Check the disks with `lsblk`. The following command **erases `/dev/vda` inside
the guest**; it must be the fresh virtual disk:

```sh
ERASE_DISKS=/dev/vda KERNELOPTS='quiet console=ttyS0,115200' \
  setup-disk -m sys -s 0 /dev/vda
poweroff
```

Wait for QEMU to exit. This installs the OS on disk rather than leaving changes
only in the live environment.

## 3. Embed VMRunner (host, then installed guest)

Boot the installed disk with the provisioning share:

```sh
scripts/install-iso-qcow2.sh \
  --disk build/alpine.qcow2 --mode boot \
  --display vnc --share guest-share --net user
```

Log in as root in the installed OS, then run:

```sh
mkdir -p /mnt/share
modprobe 9pnet_virtio
mount -t 9p -o trans=virtio,version=9p2000.L share /mnt/share
sh /mnt/share/provision_alpine.sh
```

The script creates the `ctf` account (password `ctf`), a restricted `vmrunner`
service account, serial login, and an enabled OpenRC service. It installs the
helper and flag script as `vmrunner:vmrunner` with mode `0500`, and prepares
`/home/ctf` as `vmrunner:ctf` with mode `2750`.

Verify the installation:

```sh
id ctf
id vmrunner
ls -l /usr/local/bin/vmrunner /usr/local/bin/place_flags.sh
rc-update show | grep vmrunner
```

## 4. Configure and check the challenge (guest)

Edit `/usr/local/bin/place_flags.sh` as root to define your challenge files.
The shipped script writes:

| Question number | File | HMAC template |
| --- | --- | --- |
| 1 | `/home/ctf/nope.txt` | `flag{txt+<hmac>_txt}` |
| 2 | `/home/ctf/yep.jpg` | `flag{lol--<hmac>_img}` |

Use these exact question numbers and templates in the maker UI. Question numbers
are the helper's flag-generation inputs; API question IDs are generated separately.
The demo `.jpg` contains flag text; replace it with a real challenge asset if needed.

Test generation with a temporary seed:

```sh
install -d -o vmrunner -g vmrunner -m 0750 /run/vmrunner
printf '%s\n' '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef' > /run/vmrunner/seed
chown vmrunner:vmrunner /run/vmrunner/seed
chmod 0400 /run/vmrunner/seed
su -s /bin/sh -c /usr/local/bin/place_flags.sh vmrunner
su -s /bin/sh -c 'cat /home/ctf/nope.txt; test ! -r /run/vmrunner/seed && test ! -r /usr/local/bin/vmrunner' ctf
```

The flag must be readable and the final permission checks must exit successfully.
Remove the test outputs before shutting down:

```sh
rm -f /home/ctf/nope.txt /home/ctf/yep.jpg
rm -rf /run/vmrunner
passwd -l root
sync
poweroff
```

Finish any root-only configuration before locking root. Wait for QEMU to exit
before inspecting or uploading the disk:

```sh
qemu-img info build/alpine.qcow2
qemu-img check build/alpine.qcow2
```

## 5. Upload and verify (web interface)

1. Start the server with `go run ./cmd/server`, using the repository's `.env`
   configuration described in [DEPLOY.md](DEPLOY.md).
2. Register an account, open `/maker/`, and upload `build/alpine.qcow2`.
   Any account can create and solve CTFs.
3. Add matching HMAC questions, choose terminal mode, and make the CTF public
   and published. Its schedule must allow solver access.
4. Launch a session and log into the guest as `ctf` / `ctf`. Confirm the
   `placing VMRunner flags` boot step succeeds, then inspect the challenge files.
5. From the guest console, check that these commands succeed:
   ```sh
   test ! -r /mnt/vmrunner/seed
   test ! -r /run/vmrunner/seed
   test ! -r /usr/local/bin/vmrunner
   ```
6. Check that a wrong answer is rejected and the generated flag is accepted.
   Reading the complete flag in the terminal may trigger automatic scoring;
   use `od -An -tx1 /home/ctf/nope.txt` and decode it outside the console to test
   manual submission specifically.
7. Stop the session, log out, and solve with a second account. Confirm the new
   session produces a different flag and the owner can view both scores.

At runtime, the service mounts the `vmrunner` 9p share, copies the seed into
private storage, unmounts the share, and generates flags as the restricted user.
The provisioning share uses a separate tag, `share`. A manual fake-seed test
checks the generator; the full service needs the server's runtime share.

## Other guests and troubleshooting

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
