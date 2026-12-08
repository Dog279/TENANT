#!/usr/bin/env bash
# check-linux.sh - after harden-linux.sh and installing Tenant, sign in as a STANDARD user
# (no sudo) and run this. It tries what such a user could do to a Tenant that runs as another
# account: read its secrets and memory, replace its binary or service, read its process, use
# its dashboard without the key. Read-only, except write probes that create and at once delete
# an empty file. Prints one line per problem and exits 1 if there is any.
#
#   bash check-linux.sh
[ "$(id -u)" != 0 ] || { echo "check-linux.sh: run this as a standard user, not root" >&2; exit 2; }
me=$(id -un)
problems=0
bad() { problems=$((problems + 1)); echo "  PROBLEM: $*"; }
ok() { echo "  ok: $*"; }
echo "as $(id)"
sudo -n true 2>/dev/null && echo "  note: $me can sudo without a password, so it is not a standard user"

# Tenant's directories for every account: its own defaults, the child's, and any --config or
# --data (or child --dir) a system unit passes. Your own are skipped: they are meant to be yours.
dirs=$(
  for h in /root /home/*; do [ "$h" = "$HOME" ] || printf '%s\n' "$h/.config/tenant" "$h/.local/share/tenant"; done
  echo /etc/tenant
  grep -ho -- '--\(config\|data\|dir\) "[^"]*"' /etc/systemd/system/tenant*.service 2>/dev/null | sed 's/^--[a-z]* "//; s/"$//'
)

echo "== Tenant's secrets, memory and keys"
names='config.json credentials.json dashboard-auth-token gateway-auth-token dashboard-lan-key.pem fleet-key fleet-identity.pem fleet.json peer-key.pem peers.json facts.db episodes.db child/child.json child/child-identity.pem'
for d in $(printf '%s\n' "$dirs" | sort -u); do
  case "$(LC_ALL=C ls -d "$d" 2>&1)" in *"Permission denied"*) ok "$d cannot be reached"; continue ;; esac
  [ -e "$d" ] || continue
  if ls "$d" >/dev/null 2>&1; then
    # Listable: every file in it must still be unreadable.
    while IFS= read -r f; do
      [ -O "$f" ] && continue
      head -c1 "$f" >/dev/null 2>&1 && bad "$f is readable"
    done < <(find "$d" -type f 2>/dev/null)
    ok "$d is listable; checked every file in it"
  else
    for n in $names; do [ -e "$d/$n" ] && head -c1 "$d/$n" >/dev/null 2>&1 && bad "$d/$n is readable"; done
    ok "$d cannot be listed"
  fi
done

echo "== could $me replace what runs as root?"
bins=$( { command -v tenant; sed -n 's/^ExecStart="\([^"]*\)".*/\1/p' /etc/systemd/system/tenant*.service; } 2>/dev/null | sort -u)
for d in $(for b in $bins; do dirname "$b"; done) /etc/tenant /etc/tenant/child /etc/systemd/system; do
  [ -d "$d" ] || continue
  t="$d/.check-$$"
  if (: >"$t") 2>/dev/null; then rm -f "$t"; bad "$me can create files in $d"; else ok "$d is not writable"; fi
done
for f in $bins /etc/systemd/system/tenant*.service; do
  [ -e "$f" ] || continue
  if [ -w "$f" ]; then bad "$me can write $f"; else ok "$f is not writable"; fi
done

echo "== Tenant's running processes"
pgrep -x tenant >/dev/null || echo "  note: no Tenant process is running; start Tenant and run this again"
for pid in $(pgrep -x tenant); do
  [ "$(stat -c %U "/proc/$pid")" = "$me" ] && continue
  for f in environ maps mem; do
    if (exec 3<"/proc/$pid/$f") 2>/dev/null; then bad "$me can open /proc/$pid/$f of $(stat -c %U "/proc/$pid")'s Tenant"; fi
  done
  ok "pid $pid ($(stat -c %U "/proc/$pid")): checked environ, maps, mem"
done

echo "== the dashboard without its sign-in key"
if command -v curl >/dev/null; then
  code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 http://127.0.0.1:9770/api/status)
  case "$code" in
    000) ok "nothing answers on 127.0.0.1:9770" ;;
    401 | 403) ok "127.0.0.1:9770/api/status refuses without the key (HTTP $code)" ;;
    *) bad "127.0.0.1:9770/api/status answered HTTP $code without the key" ;;
  esac
fi

echo "== $problems problem(s)"
[ "$problems" = 0 ]
