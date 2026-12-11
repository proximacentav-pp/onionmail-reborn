#!/bin/bash
set -euo pipefail

NICK="${ONIONMAIL_NICK:-onionmail}"
DISPLAY_NAME="${ONIONMAIL_DISPLAY_NAME:-example}"
SMTP_PORT=20025
POP3_PORT=20110
IMAP_PORT=20143
IMAP_ENABLED=0
IMAP_PASSWORD_MODE=pop3
WEB_PORT=18000
WEB_BIND="${WEB_BIND:-127.0.0.1}"
HTTP_BACKEND_PORT=18001
CTRL_PORT=9010
CTRL_IP=127.0.0.2
SSH_CTRL_ENABLED=0
SSH_CTRL_PORT=9011
SSH_CTRL_USER=om
USE_HOST_TOR="${USE_HOST_TOR:-0}"
TOR_IP="${TOR_IP:-}"
TOR_PORT="${TOR_PORT:-9050}"
ONION_ADDRESS="${ONION_ADDRESS:-}"
CAPTCHA_DISABLE="${CAPTCHA_DISABLE:-no}"
DEFAULT_THEME="${DEFAULT_THEME:-light}"
ABOUT_CREDIT="${ABOUT_CREDIT:-yes}"
WWWROOT="/var/lib/onionmail/wwwroot"
TOR_LOG_TGT="/var/log/onionmail/tor.log"
IS_ROOT=0; [ "$(id -u)" = 0 ] && IS_ROOT=1

log() { echo "[onionmail] $*"; }

tor_error() {
  printf 'STDERR: Tor connection error: %s\n' "$*" >&2
}

random_onion() {
  printf '%s.onion' "$(head -c 35 /dev/urandom | base32 | tr -d '=\n' | tr 'A-Z' 'a-z')"
}

valid_onion() {
  printf '%s' "${1:-}" | grep -Eq '^[a-z2-7]{56}\.onion$|^[a-z2-7]{16}\.onion$'
}

local_onion() {
  local o="${ONION:-${ONION_ADDRESS:-}}"
  if [ -z "$o" ] && [ -f "$SERVERS_CONF" ]; then
    o="$(awk '$1=="Onion"{print $2; exit}' "$SERVERS_CONF" || true)"
  fi
  if [ -z "$o" ]; then
    o="$(random_onion)"
    log "WARNING: no onion address configured; using local placeholder ${o} (not published)" >&2
  fi
  printf '%s' "$o"
}

start_tor_daemon() {
  if [ "$IS_ROOT" = 1 ]; then
    service tor start >/dev/null 2>&1 || su -s /bin/sh debian-tor -c "tor -f /etc/tor/torrc" >/dev/null 2>&1 &
  else
    tor -f "$TORRC" >/dev/null 2>&1 &
  fi
}

stop_tor_daemon() {
  if [ "$IS_ROOT" = 1 ]; then
    service tor stop >/dev/null 2>&1 || true
  else
    # TORRC is only set by tor_init(); in external-Tor mode tor_init never
    # runs, and with `set -u` an unset variable here aborted the whole
    # entrypoint before the local-SOCKS fallback could kick in.
    pkill -f "^tor -f ${TORRC:-}" 2>/dev/null || true
  fi
}

tor_init() {
  if [ "$IS_ROOT" = 1 ]; then
    TORRC="/etc/tor/torrc"
    TOR_DATA_DIR="/var/lib/tor"
    mkdir -p /var/lib/tor /run/tor 2>/dev/null || true
    chown -R debian-tor:debian-tor /var/lib/tor /run/tor 2>/dev/null || true
    chmod 700 /var/lib/tor
  else
    TORRC="/var/lib/onionmail/tor-data/torrc"
    TOR_DATA_DIR="/var/lib/onionmail/tor-data"
    mkdir -p "$TOR_DATA_DIR" 2>/dev/null || true
  fi
  chgrp debian-tor /var/log/onionmail 2>/dev/null || true
  chmod 750 /var/log/onionmail 2>/dev/null || true
  touch "$TOR_LOG"
  chown debian-tor:debian-tor "$TOR_LOG" 2>/dev/null || true
  chmod 640 "$TOR_LOG" 2>/dev/null || true
}

start_local_socks() {
  tor_init
  if [ "$IS_ROOT" = 1 ]; then
    cat > "$TORRC" <<EOF
User debian-tor
EOF
  else
    cat > "$TORRC" <<EOF
EOF
  fi
  cat >> "$TORRC" <<EOF
SocksPort 127.0.0.1:${TOR_PORT}
DataDirectory ${TOR_DATA_DIR}
Log notice file ${TOR_LOG}
EOF
  start_tor_daemon
  local_tor_up=0
  for _ in $(seq 1 30); do
    if timeout 1 bash -c "exec 3<>/dev/tcp/${TOR_IP}/${TOR_PORT}" 2>/dev/null; then
      local_tor_up=1
      break
    fi
    sleep 1
  done
  [ "$local_tor_up" = "1" ]
}

escape_sed() {
  local s="$1"
  s=${s//\\/\\\\}
  s=${s//&/\\&}
  s=${s//|/\\|}
  s=${s//#/\\#}
  printf '%s' "$s"
}

restore_seed() {
  local src="$1" dst="$2"
  mkdir -p "$dst"
  if [ -z "$(ls -A "$dst" 2>/dev/null)" ]; then
    log "initialising $dst"
    cp -a "$src/." "$dst/"
  fi
}

restore_seed /opt/seed/etc-onionmail /etc/onionmail
restore_seed /opt/seed/var-lib-onionmail /var/lib/onionmail
restore_seed /opt/seed/var-onionmail /var/onionmail

mkdir -p /var/log/onionmail 2>/dev/null || true

if [ -f /etc/onionmail/om.json ] && [ -x /usr/local/bin/om ]; then
  while IFS= read -r -d '' key && IFS= read -r -d '' val; do
    case "$key" in
      NICK|CONTROL_ENABLED|CONTROL_PORT|CONTROL_UPSTREAM_IP|CONTROL_SSH_ENABLED|CONTROL_SSH_PORT|CONTROL_SSH_USER|CONTROL_SSH_MODE|DISPLAY_NAME|ONION|LOCALE|TOR_MODE|TOR_IP|TOR_PORT|USE_HOST_TOR|CAPTCHA_DISABLE|DEFAULT_THEME|ABOUT_CREDIT|WEB_BIND|SYSOP_SMTP_PASSWORD|SYSOP_POP3_PASSWORD|IMAP_ENABLED|IMAP_PORT|IMAP_PASSWORD_MODE)
        # Skip empty values so they never wipe the defaults set above.
        if [ -n "$val" ]; then printf -v "$key" '%s' "$val"; fi
        ;;
    esac
  done < <(/usr/local/bin/om __boot-env --raw 2>/dev/null || true)
fi
if [ -z "${CONTROL_PORT:-}" ]; then
  CONTROL_PORT="$(awk 'tolower($1)=="controlport"{print $2; exit}' /etc/onionmail/control.conf 2>/dev/null || true)"
fi
CTRL_PORT="${CONTROL_PORT:-${CTRL_PORT}}"
CTRL_IP="${CONTROL_UPSTREAM_IP:-${CTRL_IP}}"
SSH_CTRL_ENABLED="${CONTROL_SSH_ENABLED:-${SSH_CTRL_ENABLED}}"
SSH_CTRL_PORT="${CONTROL_SSH_PORT:-${SSH_CTRL_PORT}}"
SSH_CTRL_USER="${CONTROL_SSH_USER:-${SSH_CTRL_USER}}"
SKIP_TOR="${SKIP_TOR:-0}"
if [ -z "${TOR_MODE:-}" ]; then
  if [ "$USE_HOST_TOR" = "1" ]; then TOR_MODE=external; else TOR_MODE=internal; fi
fi
export LANG="${LOCALE:-${LANG:-C.UTF-8}}"

# Values from .env / om.json below reach /dev/tcp probes, sed, and su -c
# command lines: validate them instead of letting a malformed stored value
# break or inject into shell commands.
if [ -n "${NICK:-}" ] && ! printf '%s' "$NICK" | grep -Eq '^[a-z][a-z0-9_-]{0,30}$'; then
  log "WARNING: invalid NICK, falling back to 'onionmail'"
  NICK="onionmail"
fi
if [ -n "${TOR_IP:-}" ] && ! printf '%s' "$TOR_IP" | grep -Eq '^[0-9A-Za-z._-]+$'; then
  tor_error "invalid TOR_IP value"
  exit 1
fi
if [ -n "${TOR_PORT:-}" ] && ! printf '%s' "$TOR_PORT" | grep -Eq '^[0-9]+$'; then
  tor_error "invalid TOR_PORT value"
  exit 1
fi
case "${CAPTCHA_DISABLE:-}" in
  ""|yes|no) ;;
  *) log "WARNING: invalid CAPTCHA_DISABLE '${CAPTCHA_DISABLE}', using 'no'"; CAPTCHA_DISABLE=no ;;
esac
case "${DEFAULT_THEME:-}" in
  ""|light|dark) ;;
  *) log "WARNING: invalid DEFAULT_THEME '${DEFAULT_THEME}', using 'light'"; DEFAULT_THEME=light ;;
esac
case "${ABOUT_CREDIT:-}" in
  ""|yes|no) ;;
  *) log "WARNING: invalid ABOUT_CREDIT '${ABOUT_CREDIT}', using 'yes'"; ABOUT_CREDIT=yes ;;
esac
if [ -n "${WEB_BIND:-}" ] && ! printf '%s' "$WEB_BIND" | grep -Eq '^[0-9.]+$'; then
  log "WARNING: invalid WEB_BIND '${WEB_BIND}', using 127.0.0.1"
  WEB_BIND=127.0.0.1
fi

HS_DIR="/var/lib/onionmail/HiddenServiceDir-1-${NICK}"
# Non-root runs may lack write access to the system tor log location.
if [ "$IS_ROOT" = 1 ]; then
  TOR_LOG="$TOR_LOG_TGT"
else
  TOR_LOG="/var/lib/onionmail/tor.log"
  touch "$TOR_LOG_TGT" 2>/dev/null && TOR_LOG="$TOR_LOG_TGT" || true
fi
MAILDIR="/var/onionmail/${NICK}"
SERVERS_CONF="/etc/onionmail/servers.d/1-${NICK}.conf"

# `om setup` renames the server config, maildir and hidden service dir when
# the hidden name (NICK) changes. If the values saved by `om setup` could not
# be read at boot (om __boot-env failed, om.json lost, ...), the stale NICK
# from .env would point to non-existent paths: the container would treat
# itself as unconfigured, regenerate the server (duplicate servers.d entries,
# a new onion address, rotated sysop credentials) and could end up in a
# restart loop. Recover instead: reuse the maildir that actually holds a
# generated server.
if [ ! -f "${MAILDIR}/server.bin" ]; then
  for d in /var/onionmail/*/; do
    [ -d "$d" ] || continue
    alt_maildir="${d%/}"
    [ -f "${alt_maildir}/server.bin" ] || continue
    alt_nick="$(basename "$alt_maildir")"
    if [ "$alt_nick" != "$NICK" ]; then
      log "WARNING: NICK '${NICK}' (from .env) does not match the existing mail server data"
      log "WARNING: reusing NICK '${alt_nick}' (run 'om setup' to rename it properly)"
      NICK="$alt_nick"
      MAILDIR="$alt_maildir"
      SERVERS_CONF="/etc/onionmail/servers.d/1-${NICK}.conf"
      HS_DIR="/var/lib/onionmail/HiddenServiceDir-1-${NICK}"
    fi
    break
  done
fi

if [ "$TOR_MODE" = "external" ]; then
  log "external Tor mode: the container's tor is disabled"
  if [ -z "$TOR_IP" ]; then
    TOR_IP="$(ip route 2>/dev/null | awk '/^default/{print $3; exit}')"
  fi
  ONION="${ONION:-$ONION_ADDRESS}"
  if [ -z "$ONION" ] && [ -f "$SERVERS_CONF" ]; then
    ONION="$(awk '$1=="Onion"{print $2; exit}' "$SERVERS_CONF" || true)"
  fi
  if [ -z "$ONION" ] && [ -s "${HS_DIR}/hostname" ]; then
    ONION="$(cat "${HS_DIR}/hostname")"
  fi
  if [ -z "$ONION" ]; then
    log "WARNING: ONION_ADDRESS is empty; set it in .env to the .onion address published by the host tor"
  fi
  if ! timeout 3 bash -c "exec 3<>/dev/tcp/${TOR_IP}/${TOR_PORT}" 2>/dev/null; then
    tor_error "host tor SOCKS is not reachable on ${TOR_IP}:${TOR_PORT}"
    log "waiting for host tor SOCKS ${TOR_IP}:${TOR_PORT} (up to 90s)"
    for _ in $(seq 1 45); do
      timeout 3 bash -c "exec 3<>/dev/tcp/${TOR_IP}/${TOR_PORT}" 2>/dev/null && break
      sleep 2
    done
    if ! timeout 3 bash -c "exec 3<>/dev/tcp/${TOR_IP}/${TOR_PORT}" 2>/dev/null; then
      TOR_LOCAL_FALLBACK=1
    fi
  fi
  if [ "${TOR_LOCAL_FALLBACK:-0}" != "1" ]; then
    log "using host tor SOCKS at ${TOR_IP}:${TOR_PORT}"
  fi
elif [ "$TOR_MODE" = "internal" ]; then
  tor_init

  log "configuring internal tor (hidden service)"
  # IMAP (beta): publish the IMAP port through the hidden service only
  # when the service is enabled in om.json (om setup tab "10. IMAP").
  IMAP_HS_LINE=""
  if [ "${IMAP_ENABLED:-0}" = "1" ]; then
    IMAP_HS_LINE="HiddenServicePort 143 127.0.0.1:${IMAP_PORT}"
  fi
  if [ -f /etc/onionmail/om.json ] && [ -x /usr/local/bin/om ]; then
    if [ "$IS_ROOT" = 1 ]; then
      /usr/local/bin/om __torrc
    else
      TOR_PORT=19050
      cat > "$TORRC" <<EOF
SocksPort 127.0.0.1:${TOR_PORT}
DataDirectory ${TOR_DATA_DIR}
Log notice file ${TOR_LOG}
HiddenServiceDir ${HS_DIR}
HiddenServiceVersion 3
HiddenServicePort 25 127.0.0.1:${SMTP_PORT}
HiddenServicePort 110 127.0.0.1:${POP3_PORT}
HiddenServicePort 80 127.0.0.1:${WEB_PORT}
${IMAP_HS_LINE}
EOF
    fi
  else
    TOR_PORT=19050
    if [ "$IS_ROOT" = 1 ]; then
      cat > /etc/tor/torrc <<EOF
User debian-tor
EOF
    else
      cat > "$TORRC" <<EOF
EOF
    fi
    cat >> "$TORRC" <<EOF
SocksPort 127.0.0.1:${TOR_PORT}
DataDirectory ${TOR_DATA_DIR}
Log notice file ${TOR_LOG}
HiddenServiceDir ${HS_DIR}
HiddenServiceVersion 3
HiddenServicePort 25 127.0.0.1:${SMTP_PORT}
HiddenServicePort 110 127.0.0.1:${POP3_PORT}
HiddenServicePort 80 127.0.0.1:${WEB_PORT}
${IMAP_HS_LINE}
EOF
  fi

  mkdir -p "$HS_DIR" 2>/dev/null || true
  chown -R debian-tor:debian-tor "$HS_DIR" 2>/dev/null || true
  chmod 700 "$HS_DIR" 2>/dev/null || true
  # HiddenServiceDir must be writable by the user running tor (tor_init's owner
  # in the non-root case is debian-onionmail); chown only for root runs above.

  start_tor_daemon

  log "waiting for the .onion address (first start can take a few minutes)"
  for _ in $(seq 1 180); do
    [ -s "${HS_DIR}/hostname" ] && break
    sleep 2
  done
  if [ ! -s "${HS_DIR}/hostname" ]; then
    tor_error "tor did not publish the hidden service in time"
    SKIP_TOR=1
    ONION="${ONION:-${ONION_ADDRESS:-}}"
  else
    ONION="$(cat "${HS_DIR}/hostname")"
  fi
  TOR_IP="127.0.0.1"

  log "waiting for tor SOCKS ${TOR_IP}:${TOR_PORT}"
  tor_up=0
  for _ in $(seq 1 90); do
    if timeout 2 bash -c "exec 3<>/dev/tcp/${TOR_IP}/${TOR_PORT}" 2>/dev/null; then
      tor_up=1
      break
    fi
    sleep 1
  done
  if [ "$tor_up" != "1" ]; then
    tor_error "tor SOCKS is not reachable on ${TOR_IP}:${TOR_PORT}"
    TOR_LOCAL_FALLBACK=1
  fi
else
  log "tor mode: disabled (skip-tor: localhost only)"
  SKIP_TOR=1
  ONION="$(local_onion)"
  TOR_MODE=local
  TOR_IP=127.0.0.1
  TOR_PORT=19050

  log "starting local tor SOCKS on ${TOR_IP}:${TOR_PORT} (no onion)"
  if ! start_local_socks; then
    tor_error "local tor SOCKS ${TOR_IP}:${TOR_PORT} is not reachable"
  fi
fi

if [ "${TOR_LOCAL_FALLBACK:-0}" = "1" ]; then
  TOR_MODE=local
  TOR_IP=127.0.0.1
  TOR_PORT=19050
  SKIP_TOR=1
  ONION="$(local_onion)"
  stop_tor_daemon
  log "falling back to local SOCKS-only Tor on ${TOR_IP}:${TOR_PORT} (no onion)"
  if ! start_local_socks; then
    tor_error "local tor SOCKS ${TOR_IP}:${TOR_PORT} is not reachable"
  fi
fi

# The upstream server exits when the config contains a placeholder or
# malformed onion address, which made the container restart-loop. Never bake
# a placeholder into the configuration: warn and run front-only until a real
# address is configured.
ONION_UNSET=0
if [ "$TOR_MODE" != "local" ] && ! valid_onion "$ONION"; then
  ONION_UNSET=1
  log "WARNING: no valid .onion address is configured (ONION_ADDRESS='${ONION_ADDRESS:-}')"
  log "WARNING: edit .env on the host (or run 'om setup' inside the container) and set ONION_ADDRESS"
  log "WARNING: to the address published by the host tor, or switch TOR_MODE to internal"
  log "WARNING: the OnionMail server stays disabled; only the web front will run"
fi

# A real address is configured now, but a previous unconfigured start may have
# left the placeholder in the server config: update it in place.
if valid_onion "$ONION" && [ -f "$SERVERS_CONF" ]; then
  conf_onion="$(awk '$1=="Onion"{print $2; exit}' "$SERVERS_CONF" 2>/dev/null || true)"
  if [ -n "$conf_onion" ] && ! valid_onion "$conf_onion"; then
    log "replacing the placeholder onion address in $SERVERS_CONF with $ONION"
    sed -i -E "s/^[[:space:]]*Onion[[:space:]].*/Onion $ONION/" "$SERVERS_CONF"
    sed -i -E "s/^[[:space:]]*ExitRouteDomain[[:space:]].*/ExitRouteDomain $ONION/" "$SERVERS_CONF"
  fi
fi

sed -i "s/^TorIP.*/TorIP ${TOR_IP:-127.0.0.1}/; s/^TorPort.*/TorPort ${TOR_PORT:-1}/" /etc/onionmail/core.conf
# The upstream control service must listen on a private loopback address;
# the front owns 127.0.0.1:<port> and can be disabled there.
sed -i "s|^ControlIP.*|ControlIP\t127.0.0.2|" /etc/onionmail/control.conf
if [ "$SKIP_TOR" = "1" ]; then
  log "onion address: disabled (Tor skipped)"
else
  log "onion address: ${ONION}"
fi

if [ "$ONION_UNSET" = "1" ]; then
  log "WARNING: skipping server generation until a valid ONION_ADDRESS is configured"
elif [ ! -f "${MAILDIR}/server.bin" ]; then
  log "first start: generating the OnionMail server (this can take a while)"

  rm -rf "$MAILDIR"
  mkdir -p "$MAILDIR"
  chown debian-onionmail:debian-onionmail "$MAILDIR" 2>/dev/null || true

  # Fresh master passphrase and root password for this deployment.
  head -c 200 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | cut -c1-84 \
    > /etc/onionmail/bootToken
  chown debian-onionmail:debian-onionmail /etc/onionmail/bootToken 2>/dev/null || true
  chmod 600 /etc/onionmail/bootToken
  BOOT="$(cat /etc/onionmail/bootToken)"
  ROOTPASS="$(head -c 32 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | cut -c1-20)"
  sed -i "s|^RootPass.*|RootPass\t$(escape_sed "$ROOTPASS")|" /etc/onionmail/control.conf

  # Password used for the local control port / server administration.
  if [ -f /etc/onionmail/.service_pass ]; then
    SVCPASS="$(cat /etc/onionmail/.service_pass)"
  else
    SVCPASS="$(head -c 32 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | cut -c1-24)"
    printf '%s' "$SVCPASS" > /etc/onionmail/.service_pass
    chmod 600 /etc/onionmail/.service_pass
  fi

  SYSOP_SMTP_PASS="${SYSOP_SMTP_PASSWORD:-$(head -c 32 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | cut -c1-24)}"
  SYSOP_POP3_PASS="${SYSOP_POP3_PASSWORD:-$(head -c 32 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | cut -c1-24)}"

  mkdir -p /etc/onionmail/servers.d
  sed -e "s#__NICK__#$(escape_sed "$NICK")#g" \
      -e "s#__ONION__#$(escape_sed "$ONION")#g" \
      -e "s#__PAR_PASSWD_SERV__#$(escape_sed "$SVCPASS")#g" \
      -e "s#__SMTP__#${SMTP_PORT}#g" \
      -e "s#__POP3__#${POP3_PORT}#g" \
      -e "s#__SSL_CC__#XX#g" \
      -e "s#__SSL_ORG__#$(escape_sed "$DISPLAY_NAME") OnionMail server#g" \
      -e "s#__SSL_UNI__#Mail#g" \
      -e "s#__SSL_STA__#OnionLand#g" \
      -e "s#__HTTP__#${HTTP_BACKEND_PORT}#g" \
      -e "s#__MSIZE__#256#g" \
      -e "s#__MNUMSG__#256#g" \
      -e "s#__POP3REG__#no#g" \
      -e "s#__NUSRD__#0#g" -e "s#__NUSRH__#0#g" \
      -e "s#__NLISTD__#0#g" -e "s#__NLISTH__#0#g" \
      -e "s#__FRIENDLY__#no#g" \
      -e "s#__ISHTTP__#yes#g" \
      -e "s#__HTTPMANF__#voucher#g" \
      -e "s#__EXITDOM__#$(escape_sed "$ONION")#g" \
      -e "s#__MAILDIR__#$(escape_sed "$MAILDIR")#g" \
      /etc/onionmail/setupkit/servers.conf > "$SERVERS_CONF"

  run_as_om() {
    if [ "$IS_ROOT" = 1 ]; then
      su debian-onionmail -c "$*"
    else
      eval "$*"
    fi
  }

  printf '%s\n%s\n' "$SYSOP_SMTP_PASS" "$SYSOP_POP3_PASS" | \
    run_as_om "/bin/onionmail -f /etc/onionmail/config.conf -ndk -sp -p '${BOOT}' --gen-servers"

  if [ ! -f "${MAILDIR}/server.bin" ]; then
    log "FATAL: server generation failed; see /var/log/onionmail/server-gen.log"
    log "WARNING: staying up in front-only mode instead of exiting (an exit here would restart-loop the container)"
    log "WARNING: fix the configuration ('om setup' or .env) and restart the container"
    ONION_UNSET=1
    KEEP_ALIVE=1
    OM_PID=""
  else
    chmod 600 "${MAILDIR}/sysop.txt" "${MAILDIR}/keyblock.txt" 2>/dev/null || true
    log "server generated"
    log "sysop credentials: ${MAILDIR}/sysop.txt (keep them offline)"
    log "recovery keyblock:  ${MAILDIR}/keyblock.txt (keep it offline)"
  fi
fi

# ---- operator policy: built-in HTTP, voucher registration, limits ----------
if [ -f /etc/onionmail/om.json ] && [ -x /usr/local/bin/om ]; then
  /usr/local/bin/om __apply >/dev/null 2>&1 || true
elif [ -f "$SERVERS_CONF" ]; then
  sed -i \
    -e "s/^\([[:space:]]*MaxMsgSize\)[[:space:]].*/\1\t256M/" \
    -e "s/^\([[:space:]]*MaxMsgXuser\)[[:space:]].*/\1\t256/" \
    -e "s/^\([[:space:]]*MaxSpamEntryXUser\)[[:space:]].*/\1\t196/" \
    -e "s/^\([[:space:]]*MaxMailingListSize\)[[:space:]].*/\1\t4096/" \
    -e "s/^\([[:space:]]*MultiDeliverMaxRCPTTo\)[[:space:]].*/\1\t24/" \
    -e "s/^\([[:space:]]*HasHTTP\)[[:space:]].*/\1\t\tyes/" \
    -e "s/^\([[:space:]]*HTTPPort\)[[:space:]].*/\1\t${HTTP_BACKEND_PORT}/" \
    -e "s/^\([[:space:]]*ManifestWeb\)[[:space:]].*/\1\tvoucher/" \
    "$SERVERS_CONF"
fi

sed -i "s|^HTTPServerName.*|HTTPServerName $(escape_sed "$DISPLAY_NAME") onionmail server|" /etc/onionmail/http.conf
if [ ! -f /etc/onionmail/om.json ]; then
  sed -i "s/^\(AutoDeleteReaded\)[[:space:]].*/\1\tno/" /etc/onionmail/pop3.conf
fi

# Captcha is required for self-service registration.
if [ -f "${WWWROOT}/config.denied.conf" ]; then
  sed -i "s/^\(captcha-disable\)[[:space:]].*/\1\t${CAPTCHA_DISABLE}/" "${WWWROOT}/config.denied.conf"
fi

# Add the webmail entry to the site menu (idempotent).
if [ -f "${WWWROOT}/menu.denied.conf" ] && ! grep -q 'href="/web"' "${WWWROOT}/menu.denied.conf"; then
  sed -i '/href="\/what.html"/i <div><a href="/web">Web</a></div>' "${WWWROOT}/menu.denied.conf"
fi

# Brand the static pages: replace the nickname placeholder, but keep the
# /<!--#NICK#-->.pem and /<!--#NICK#-->.asc URLs so the server can resolve them.
export OM_DISPLAY_NAME="$DISPLAY_NAME"
find "$WWWROOT" -type f -name '*.html' -print0 | while IFS= read -r -d '' f; do
  perl -0pi -e 's{(?<!/)<!--#NICK#-->}{$ENV{OM_DISPLAY_NAME}}g' "$f"
done
unset OM_DISPLAY_NAME

# The upstream Logon page is the sysop/admin panel. It authenticates with the
# POP3 password, not the SMTP password; note it above the form without
# cluttering the password field label.
if [ -f "${WWWROOT}/logon.html" ]; then
  sed -i 's|<tr><td>Password (POP3, not SMTP):</td>|<tr><td>Password:</td>|' "${WWWROOT}/logon.html"
  if ! grep -q 'Admin panel password is the POP3 password' "${WWWROOT}/logon.html"; then
    sed -i 's|<p>Logon to |<div class="minfo">Admin panel password is the POP3 password, not the SMTP password.</div>\n<p>Logon to |' "${WWWROOT}/logon.html"
  fi
fi

# Credit onionmail-reborn on the upstream About page, right after the
# mes3hacklab logo. ABOUT_CREDIT=yes (default) adds the block inside
# OMRB-START/OMRB-END markers; ABOUT_CREDIT=no removes it again, so the
# setting stays reversible on persistent wwwroot volumes.
if [ -f "${WWWROOT}/about.html" ]; then
  if [ "${ABOUT_CREDIT:-yes}" = "yes" ]; then
    if ! grep -q 'OMRB-START' "${WWWROOT}/about.html"; then
      perl -0pi -e 's{(<a href="http://mes3hacklab\.org" target="_blank"><img src="/img/M3HL\.gif" alt="mes3hacklab" align="middle"></a><br>)}{$1\n<!--OMRB-START-->\n<h2>\n    <a href="https://github.com/proximacentav-pp/onionmail-reborn" target="_blank">onionmail-reborn</a>\n    <br>\n    Server using onionmail-reborn\n</h2>\n<!--OMRB-END-->}' "${WWWROOT}/about.html"
    fi
  else
    perl -0pi -e 's{\n?<!--OMRB-START-->.*?<!--OMRB-END-->\n?}{}s' "${WWWROOT}/about.html" 2>/dev/null || true
  fi
fi

chown -R debian-onionmail:debian-onionmail "${WWWROOT}" 2>/dev/null || true

mkdir -p /var/lib/onionmail/webmail/sent
chown -R debian-onionmail:debian-onionmail /var/lib/onionmail/webmail
chmod 700 /var/lib/onionmail/webmail /var/lib/onionmail/webmail/sent

# Key for encrypting cached mailbox credentials in registry.json. It lives in
# the config volume, not in the mail volume, and is readable only by the front.
REGISTRY_KEY="/etc/onionmail/registry.key"
if [ ! -s "$REGISTRY_KEY" ]; then
  # Subshell: keep the restrictive umask local to the key creation instead
  # of silently changing permissions for everything created afterwards.
  ( umask 077 && head -c 32 /dev/urandom > "$REGISTRY_KEY" )
fi
chown debian-onionmail:debian-onionmail "$REGISTRY_KEY" 2>/dev/null || true
chmod 600 "$REGISTRY_KEY"

if [ "$SSH_CTRL_ENABLED" = "1" ]; then
  if [ "$IS_ROOT" != 1 ]; then
    log "ERROR: encrypted control port requires root; run container without restrictions or disable CONTROL_SSH_ENABLED"
  elif [ -f /etc/onionmail/ssh/sshd.conf ] && [ -x /usr/sbin/sshd ]; then
    mkdir -p /run/sshd
    SSHD_CHECK="$(mktemp)"
    if /usr/sbin/sshd -t -f /etc/onionmail/ssh/sshd.conf 2>"$SSHD_CHECK"; then
      rm -f "$SSHD_CHECK"
      /usr/sbin/sshd -f /etc/onionmail/ssh/sshd.conf -E /var/log/onionmail/sshd-control.log
      log "encrypted control port on 127.0.0.1:${SSH_CTRL_PORT} (${SSH_CTRL_USER}@127.0.0.1)"
    else
      log "ERROR: encrypted control port config is invalid: $(cat "$SSHD_CHECK" 2>/dev/null)"
      rm -f "$SSHD_CHECK"
    fi
  else
    log "ERROR: encrypted control port is enabled but sshd/config is missing"
  fi
fi

# Fail fast with an actionable message when the JRE launcher cannot be
# executed. Hardened kernels and container runtimes may deny execve() of
# /usr/bin/java with EPERM (e.g. under "cap_drop: ALL" on CachyOS /
# linux-hardened); without this check the only symptom is a cryptic
# "bad interpreter: Operation not permitted" line and a front-only start.
if ! jre_out="$(/usr/bin/java -version 2>&1 >/dev/null)"; then
  log "WARNING: /usr/bin/java cannot be executed: ${jre_out}"
  log "WARNING: the OnionMail server will not start; allow executing the JRE"
  log "WARNING: (remove 'cap_drop: ALL' or relax the seccomp/apparmor profile)"
fi

log "starting OnionMail server"
OM_PID=""
if [ "$ONION_UNSET" = "1" ]; then
  log "WARNING: OnionMail server is not started (unconfigured .env); the web front will still run"
  KEEP_ALIVE=1
elif [ "$IS_ROOT" = 1 ]; then
  # exec: without it OM_PID is the PID of the su wrapper, and all
  # kill -0 liveness checks below would watch the wrong process.
  su debian-onionmail -c "exec /bin/onionmail -M:server" &
  OM_PID=$!
else
  /bin/onionmail -M:server &
  OM_PID=$!
fi

if [ -z "$OM_PID" ]; then
  log "not waiting for the control port: OnionMail is not running"
elif [ "$SKIP_TOR" = "1" ]; then
  log "skip-tor: not waiting for the control port on ${CTRL_IP}:${CTRL_PORT}"
  if ! kill -0 "$OM_PID" 2>/dev/null; then
    log "WARNING: OnionMail exited during startup; front stays available on localhost"
  fi
else
  log "waiting for the control port on ${CTRL_IP}:${CTRL_PORT}"
  control_up=0
  for _ in $(seq 1 90); do
    if ! kill -0 "$OM_PID" 2>/dev/null; then
      tor_error "OnionMail exited during startup; see /var/log/onionmail/start.log"
      KEEP_ALIVE=1
      break
    fi
    if timeout 2 bash -c "exec 3<>/dev/tcp/${CTRL_IP}/${CTRL_PORT}" 2>/dev/null; then
      control_up=1
      break
    fi
    sleep 1
  done
  if [ "$control_up" != "1" ]; then
    tor_error "control port ${CTRL_IP}:${CTRL_PORT} did not open in time; OnionMail may still be booting"
    KEEP_ALIVE=1
  fi

  # TLS certificate SHA-1, shown to new users so they can pin it.
  FP=""
  for _ in $(seq 1 30); do
    FP="$(timeout 10 openssl s_client -starttls smtp -connect 127.0.0.1:${SMTP_PORT} </dev/null 2>/dev/null \
          | openssl x509 -noout -fingerprint -sha1 2>/dev/null | cut -d= -f2 || true)"
    [ -n "$FP" ] && break
    sleep 1
  done
  [ -n "$FP" ] && printf '%s\n' "$FP" > /var/lib/onionmail/cert.sha1
fi

if [ -z "$OM_PID" ]; then
  log "not waiting for the built-in HTTP server: OnionMail is not running"
elif [ "$SKIP_TOR" = "1" ]; then
  log "skip-tor: not waiting for the built-in HTTP server on 127.0.0.1:${HTTP_BACKEND_PORT}"
else
  log "waiting for the built-in HTTP server on 127.0.0.1:${HTTP_BACKEND_PORT}"
  http_up=0
  for _ in $(seq 1 90); do
    if ! kill -0 "$OM_PID" 2>/dev/null; then
      tor_error "OnionMail exited during startup; see /var/log/onionmail/start.log"
      KEEP_ALIVE=1
      break
    fi
    if timeout 2 bash -c "exec 3<>/dev/tcp/127.0.0.1/${HTTP_BACKEND_PORT}" 2>/dev/null; then
      http_up=1
      break
    fi
    sleep 1
  done
  if [ "$http_up" != "1" ]; then
    tor_error "built-in HTTP server 127.0.0.1:${HTTP_BACKEND_PORT} did not open in time"
    KEEP_ALIVE=1
  fi
fi

log "starting the front on ${WEB_BIND}:${WEB_PORT} (onion port 80)"
NICK_SH=${NICK//\'/\'\\\'\'}
DISPLAY_SH=${DISPLAY_NAME//\'/\'\\\'\'}
# WEB_BIND/WEB_PORT/DEFAULT_THEME are whitelist-validated above, but escape
# them too so a future change cannot break out of the su -c quoting.
WEB_BIND_SH=${WEB_BIND//\'/\'\\\'\'}
WEB_PORT_SH=${WEB_PORT//\'/\'\\\'\'}
THEME_SH=${DEFAULT_THEME//\'/\'\\\'\'}
if [ "$IS_ROOT" = 1 ]; then
  su debian-onionmail -c "env ONIONMAIL_NICK='${NICK_SH}' ONIONMAIL_DISPLAY_NAME='${DISPLAY_SH}' ONIONMAIL_THEME='${THEME_SH}' WEB_BIND='${WEB_BIND_SH}' WEB_PORT='${WEB_PORT_SH}' /usr/local/bin/om-front" &
else
  env ONIONMAIL_NICK="${NICK_SH}" ONIONMAIL_DISPLAY_NAME="${DISPLAY_SH}" ONIONMAIL_THEME="${THEME_SH}" WEB_BIND="${WEB_BIND_SH}" WEB_PORT="${WEB_PORT_SH}" /usr/local/bin/om-front &
fi
FRONT_PID=$!

cleanup() {
  log "shutting down"
  kill "${FRONT_PID:-}" "${OM_PID:-}" 2>/dev/null || true
  if [ "$USE_HOST_TOR" != "1" ]; then
    stop_tor_daemon
  fi
}
trap cleanup TERM INT

if [ "${KEEP_ALIVE:-0}" = "1" ] || [ -z "$OM_PID" ]; then
  log "ready: front only (the mail server is disabled or unreachable; see the warnings above)"
elif [ "$SKIP_TOR" = "1" ]; then
  log "ready: localhost only (Tor skipped)"
else
  log "ready: ${ONION}"
fi

# Stay alive as long as the front is up. If the mail server dies (invalid
# configuration, missing onion address, ...) log a warning and keep serving
# the front instead of exiting, so the container does not restart-loop.
while kill -0 "$FRONT_PID" 2>/dev/null; do
  if [ -n "$OM_PID" ] && ! kill -0 "$OM_PID" 2>/dev/null; then
    log "WARNING: OnionMail server exited; the web front stays available (the container will not restart)"
    log "WARNING: check /var/log/onionmail/start.log, fix the configuration ('om setup') and restart the container"
    OM_PID=""
  fi
  sleep 5
done
wait "$FRONT_PID" 2>/dev/null || true
