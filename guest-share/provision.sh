#!/bin/sh
# Run as root inside a freshly installed Linux guest: installs the flag helper,
# its boot service and the vmrunner user. On Alpine it hands off to
# provision_alpine.sh.
set -eu
share=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)

if [ "$(id -u)" != 0 ]; then
    echo 'Run as root inside the installed guest.' >&2
    exit 1
fi
for file in vmrunner place_flags.sh; do
    [ -f "$share/$file" ] || { echo "Missing $share/$file" >&2; exit 1; }
done

if [ -d /run/systemd/system ]; then
    groupadd -f ctf
    groupadd -f -r vmrunner
    if ! id ctf >/dev/null 2>&1; then
        useradd -m -s /bin/sh -g ctf ctf
    fi
    if ! id vmrunner >/dev/null 2>&1; then
        useradd -r -g vmrunner -s /sbin/nologin vmrunner
    fi
    usermod -aG ctf vmrunner
    printf '%s\n' 'ctf:ctf' | chpasswd
    install -o vmrunner -g vmrunner -m 0500 "$share/vmrunner" /usr/local/bin/vmrunner
    install -o vmrunner -g vmrunner -m 0500 "$share/place_flags.sh" /usr/local/bin/place_flags.sh
    install -d -o vmrunner -g ctf -m 2750 /var/lib/vmrunner/challenges
    install -m 0644 "$share/vmrunner.service" /etc/systemd/system/vmrunner.service
    systemctl daemon-reload
    systemctl enable vmrunner.service serial-getty@ttyS0.service
elif command -v apk >/dev/null && command -v rc-update >/dev/null; then
    SHARE_DIR="$share" sh "$share/provision_alpine.sh"
else
    echo 'Unsupported automatic provisioning. Install the helper and configure your init service manually.' >&2
    exit 1
fi

# Test the generator without writing flags into the real challenge directory.
check=$(mktemp -d /tmp/vmrunner-check.XXXXXX)
trap 'rm -rf "$check"' EXIT
chown vmrunner:ctf "$check"
chmod 0750 "$check"
install -d -o vmrunner -g ctf -m 2750 "$check/flags"
printf '%s\n' '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef' > "$check/seed"
chown vmrunner:vmrunner "$check/seed"
chmod 0400 "$check/seed"
su -s /bin/sh -c "SEED_PATH='$check/seed' FLAG_ROOT='$check/flags' /usr/local/bin/place_flags.sh" vmrunner
su -s /bin/sh -c "test ! -r '$check/seed' && test ! -r /usr/local/bin/vmrunner && test ! -r /usr/local/bin/place_flags.sh" ctf
printf '%s\n' 'Provisioning and generator checks passed.' 'Finish challenge customization and remove privileged solver access before uploading.'
