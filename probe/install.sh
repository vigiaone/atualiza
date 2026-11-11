#!/bin/sh
# install.sh — installs the atualiza SSH probe on this host (Debian, Ubuntu, Proxmox VE...).
#
#   sudo sh install.sh 'ssh-ed25519 AAAA... atualiza'   install or update (the bot's public key)
#   sudo sh install.sh --uninstall                      remove everything it installed
#
# Run it from the directory with atualiza-probe (the repository's probe/). It makes:
#   - user "atualiza": no password, a login only for the bot's key;
#   - /usr/local/sbin/atualiza-probe (root, 0755): lists containers, read-only;
#   - /etc/sudoers.d/atualiza: that user may run that one script as root, nothing else;
#   - ~atualiza/.ssh/authorized_keys: the key with the probe as its only command
#     (command=...,restrict: no shell, no tunnels, no forwarding).
# Nothing runs in between: the probe runs only when atualiza connects during a round.
# At the end it runs the probe once and prints the line for atualiza's known_hosts.
set -eu
export LC_ALL=C PATH=/usr/sbin:/usr/bin:/sbin:/bin

PROBE=/usr/local/sbin/atualiza-probe
SUDOERS=/etc/sudoers.d/atualiza
HOME_DIR=/var/lib/atualiza-probe

die() { echo "install.sh: $*" >&2; exit 1; }
[ "$(id -u)" = 0 ] || die "run as root (sudo sh install.sh ...)"
[ $# -eq 1 ] || die "usage: sudo sh install.sh 'ssh-ed25519 AAAA... atualiza' | --uninstall"

if [ "$1" = "--uninstall" ]; then
	rm -f "$SUDOERS" "$PROBE"
	if id atualiza >/dev/null 2>&1; then
		pkill -u atualiza 2>/dev/null || true # a session still open
		sleep 1
		userdel atualiza
		rm -rf "$HOME_DIR"
	fi
	echo "atualiza probe removed (remove this host from atualiza's targets and known_hosts too)"
	exit 0
fi

KEY=$1
# one public key, nothing that could add options or a second line
case $KEY in
*[\"\'\\]*) die "the key has quotes or backslashes" ;;
ssh-ed25519\ * | ecdsa-sha2-nistp*\ * | ssh-rsa\ *) ;;
*) die "not an SSH public key (ssh-ed25519 AAAA... atualiza)" ;;
esac
[ "$(printf '%s' "$KEY" | wc -l)" -eq 0 ] || die "one key, one line"

DIR=$(cd "$(dirname "$0")" && pwd)
[ -f "$DIR/atualiza-probe" ] || die "atualiza-probe not found next to install.sh"
for c in bash flock sudo visudo useradd sshd; do
	command -v "$c" >/dev/null 2>&1 || die "missing: $c (install it first)"
done
command -v docker >/dev/null 2>&1 || command -v pct >/dev/null 2>&1 ||
	echo "note: no docker or pct here: the probe will report nothing until there is"

id atualiza >/dev/null 2>&1 ||
	useradd --system --create-home --home-dir "$HOME_DIR" --shell /bin/sh atualiza
passwd -l atualiza >/dev/null 2>&1 || true

install -m 0755 -o root -g root "$DIR/atualiza-probe" "$PROBE"

tmp=$(mktemp)
echo 'atualiza ALL=(root) NOPASSWD: /usr/local/sbin/atualiza-probe' >"$tmp"
chmod 0440 "$tmp"
visudo -cqf "$tmp" || { rm -f "$tmp"; die "sudoers check failed"; }
mv "$tmp" "$SUDOERS"

h=$(getent passwd atualiza | cut -d: -f6)
install -d -m 0700 -o atualiza -g atualiza "$h/.ssh"
printf 'command="sudo -n %s",restrict %s\n' "$PROBE" "$KEY" >"$h/.ssh/authorized_keys"
chown atualiza:atualiza "$h/.ssh/authorized_keys"
chmod 0600 "$h/.ssh/authorized_keys"

echo "== probe installed; a test run (what atualiza will see):"
su -s /bin/sh atualiza -c "sudo -n $PROBE" | head -5 || true

port=$(sshd -T 2>/dev/null | awk '$1 == "port" { print $2; exit }')
port=${port:-22}
name=$(hostname -f 2>/dev/null || hostname)
echo
echo "== add to atualiza's targets file (change the address if atualiza reaches this host by another):"
echo "$(hostname -s)   $name:$port   atualiza"
echo "== and to atualiza's known_hosts (check it against this host's key, never take it from the network blindly):"
if [ -f /etc/ssh/ssh_host_ed25519_key.pub ]; then
	echo "[$name]:$port $(cut -d' ' -f1,2 /etc/ssh/ssh_host_ed25519_key.pub)"
else
	echo "(no ed25519 host key: use ssh-keyscan -p $port $name and compare it with ssh-keygen -lf on this host)"
fi
