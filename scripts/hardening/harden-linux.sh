#!/usr/bin/env bash
# harden-linux.sh - a standard hardening baseline for a Linux machine that will run Tenant
# (a master or a fleet child). Run it as root on a fresh, patched machine, before installing
# Tenant. It is idempotent and prints only what it changed; run it again at any time.
#
#   sudo bash harden-linux.sh            # a fleet child: nothing inbound but SSH
#   sudo bash harden-linux.sh 9777 9771  # a master: also the fleet port and the LAN dashboard
#
# Each argument is a TCP port to open inbound. Tested on Ubuntu Server 24.04; written for the
# Debian and Fedora/RHEL families (ufw or firewalld). See
# https://findtime.net/tenant/docs/setup/hardening for what each step does and how to undo it.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "harden-linux.sh: run as root" >&2; exit 1; }
for p in "$@"; do
  case "$p" in '' | *[!0-9]*) echo "harden-linux.sh: '$p' is not a port number" >&2; exit 2 ;; esac
done
n=0
note() { n=$((n + 1)); echo "  changed: $*"; }
skip() { echo "  skipped: $*"; }
# write FILE CONTENT: writes the file only when it differs; returns 0 if it wrote.
write() { [ "$(cat "$1" 2>/dev/null)" = "$2" ] && return 1; mkdir -p "$(dirname "$1")"; printf '%s\n' "$2" >"$1"; }

echo "== SSH: keys only, root by key only, no X11"
# Turning typed passwords off with no key in place locks everyone out of SSH, so a key first.
keys=$(find /root/.ssh /home/*/.ssh -maxdepth 1 -name authorized_keys -size +0 2>/dev/null | head -1 || true)
if ! command -v sshd >/dev/null; then
  skip "no SSH server installed"
elif [ -z "$keys" ]; then
  skip "no account has an SSH key in ~/.ssh/authorized_keys yet; add one, sign in with it, run this again"
else
  f=/etc/ssh/sshd_config.d/00-tenant-hardening.conf # sorts first; for sshd the first value wins
  if write "$f" 'PasswordAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes
PermitRootLogin prohibit-password
PermitEmptyPasswords no
X11Forwarding no
LoginGraceTime 30'; then
    chmod 600 "$f"
    sshd -t || { rm -f "$f"; echo "sshd rejected the settings; removed $f" >&2; exit 1; }
    # An sshd_config without "Include /etc/ssh/sshd_config.d/*.conf" never reads the file.
    # No grep -q: it stops reading early, sshd dies of SIGPIPE, and pipefail calls that a failure.
    sshd -T 2>/dev/null | grep -x 'passwordauthentication no' >/dev/null ||
      { rm -f "$f"; echo "sshd does not read /etc/ssh/sshd_config.d; add the Include line to sshd_config and run again" >&2; exit 1; }
    # try-reload: Ubuntu's socket-activated ssh may not be running, and then there is nothing to reload.
    systemctl try-reload-or-restart ssh 2>/dev/null || systemctl try-reload-or-restart sshd 2>/dev/null || true
    note "sshd: typed-password logins off ($f)"
  fi
fi

echo "== firewall: inbound denied except SSH${1:+ and $*}, drops logged"
if command -v ufw >/dev/null; then
  before=$(ufw status verbose)
  ufw default deny incoming >/dev/null
  ufw default allow outgoing >/dev/null
  if command -v sshd >/dev/null; then ufw allow 22/tcp >/dev/null; fi
  for p in "$@"; do ufw allow "$p/tcp" >/dev/null; done
  ufw logging low >/dev/null
  ufw --force enable >/dev/null
  [ "$before" = "$(ufw status verbose)" ] || note "ufw: on, inbound denied except $(ufw status | awk '/ALLOW/ && !/\(v6\)/ {printf "%s ", $1}')"
elif command -v firewall-cmd >/dev/null; then
  systemctl is-active -q firewalld || { systemctl enable --now firewalld >/dev/null 2>&1; note "firewalld started"; }
  if command -v sshd >/dev/null && ! firewall-cmd -q --query-service=ssh; then
    firewall-cmd -q --permanent --add-service=ssh; note "firewalld: ssh allowed"
  fi
  for p in "$@"; do
    firewall-cmd -q --query-port="$p/tcp" || { firewall-cmd -q --permanent --add-port="$p/tcp"; note "firewalld: $p/tcp allowed"; }
  done
  [ "$(firewall-cmd --get-log-denied)" != off ] || { firewall-cmd -q --set-log-denied=unicast; note "firewalld: drops logged"; }
  firewall-cmd -q --reload
  echo "  open in the default zone: $(firewall-cmd --list-services) $(firewall-cmd --list-ports)"
else
  skip "no ufw or firewalld; install one (apt install ufw) and run again"
fi

echo "== kernel: no redirects or source routing, strict reverse path, no setuid core dumps, restricted ptrace and kernel pointers"
s='net.ipv4.conf.all.rp_filter = 1
net.ipv4.conf.default.rp_filter = 1
net.ipv4.conf.all.accept_redirects = 0
net.ipv4.conf.default.accept_redirects = 0
net.ipv4.conf.all.send_redirects = 0
net.ipv4.conf.default.send_redirects = 0
net.ipv4.conf.all.accept_source_route = 0
net.ipv4.conf.all.log_martians = 1
net.ipv6.conf.all.accept_redirects = 0
net.ipv6.conf.default.accept_redirects = 0
fs.suid_dumpable = 0
kernel.dmesg_restrict = 1
kernel.kptr_restrict = 2'
# Yama: a process may debug only its own children (Ubuntu's default; Debian and Fedora allow any).
[ -e /proc/sys/kernel/yama/ptrace_scope ] && s="$s
kernel.yama.ptrace_scope = 1"
if write /etc/sysctl.d/60-tenant-hardening.conf "$s"; then
  sysctl -q -p /etc/sysctl.d/60-tenant-hardening.conf
  note "sysctl settings in /etc/sysctl.d/60-tenant-hardening.conf"
fi

echo "== services a server does not need"
for u in ModemManager.service apport.service whoopsie.service; do
  if systemctl is-enabled -q "$u" 2>/dev/null || systemctl is-active -q "$u" 2>/dev/null; then
    systemctl disable --now "$u" >/dev/null 2>&1 || true
    note "$u stopped and disabled"
  fi
done

echo "== accounts: private home directories; root has no usable password when an admin can sudo"
for d in /home/*; do
  if [ -d "$d" ] && [ "$(stat -c %a "$d")" != 750 ]; then chmod 750 "$d"; note "$d mode -> 750"; fi
done
admins=$(getent group sudo wheel | cut -d: -f4 | tr ',' ' ' | xargs || true)
if [ "$(passwd -S root | awk '{print $2}')" = L ]; then :
elif [ -z "$admins" ]; then skip "root keeps its password: no one is in the sudo or wheel group to take its place"
else passwd -l root >/dev/null; note "root password locked (sudo users: $admins; root's SSH key still works)"; fi

echo "== password quality: at least 14 characters (needs pam_pwquality)"
for m in /usr/lib*/security/pam_pwquality.so /usr/lib/*/security/pam_pwquality.so /lib*/security/pam_pwquality.so /lib/*/security/pam_pwquality.so; do
  [ -e "$m" ] && break
done
if [ -e "$m" ]; then
  if write /etc/security/pwquality.conf.d/60-tenant-hardening.conf 'minlen = 14'; then note "pwquality: minlen 14"; fi
else skip "pam_pwquality is not installed (apt install libpam-pwquality)"; fi

echo "== audit log: every program run, and changes to accounts, sudo and SSH settings (needs auditd)"
if command -v augenrules >/dev/null; then
  changed=0
  if write /etc/audit/rules.d/60-tenant-hardening.rules '-a always,exit -F arch=b64 -S execve -k exec
-a always,exit -F arch=b32 -S execve -k exec
-w /etc/passwd -p wa -k identity
-w /etc/shadow -p wa -k identity
-w /etc/group -p wa -k identity
-w /etc/sudoers -p wa -k identity
-w /etc/sudoers.d/ -p wa -k identity
-w /etc/ssh/sshd_config -p wa -k sshd
-w /etc/ssh/sshd_config.d/ -p wa -k sshd'; then
    chmod 640 /etc/audit/rules.d/60-tenant-hardening.rules; changed=1; note "audit rules in /etc/audit/rules.d/60-tenant-hardening.rules"
  fi
  # Every program run is chatty: keep 10 files of 50 MB instead of the default 5 of 8 MB.
  a=/etc/audit/auditd.conf
  if ! grep -q '^max_log_file = 50$' "$a" || ! grep -q '^num_logs = 10$' "$a"; then
    sed -i -e 's/^max_log_file = .*/max_log_file = 50/' -e 's/^num_logs = .*/num_logs = 10/' "$a"
    changed=1; note "audit log size -> 10 x 50 MB"
  fi
  systemctl enable -q auditd 2>/dev/null || true
  if [ "$changed" = 1 ]; then
    # A rule that is already loaded (the same one in another file) is an error to auditctl; the rest still load.
    augenrules --load >/dev/null 2>&1 || echo "  note: auditctl refused some rules, perhaps ones another file already has; see: sudo augenrules --check; sudo auditctl -l"
    service auditd restart >/dev/null 2>&1 || systemctl restart auditd # RHEL refuses systemctl restart
  fi
else skip "auditd is not installed (apt install auditd, or dnf install audit)"; fi

echo "== done: $n change(s)."
