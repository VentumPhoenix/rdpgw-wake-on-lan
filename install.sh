#!/usr/bin/env bash
# Installiert oder aktualisiert den wol-service auf dem Homeserver:
#
#   curl -fsSL https://raw.githubusercontent.com/VentumPhoenix/rdpgw-wake-on-lan/main/install.sh | bash
#
# Zielordner ändern (Standard ~/rdpgw-wake-on-lan):
#
#   curl -fsSL … | WOL_DIR=/opt/rdpgw-wake-on-lan bash
#
# Eine vorhandene deploy/wol.yaml bleibt unverändert. An rdpgw und am Reverse
# Proxy ändert das Skript nichts; es zeigt am Ende, was dort einzutragen ist.
set -euo pipefail

REPO_URL="${WOL_REPO:-https://github.com/VentumPhoenix/rdpgw-wake-on-lan.git}"
DIR="${WOL_DIR:-$HOME/rdpgw-wake-on-lan}"
DOCKER=(docker)
MAC_GUESS=""
BROADCAST_GUESS=""

info() { printf '\n==> %s\n' "$*"; }
warn() { printf 'Achtung: %s\n' "$*" >&2; }
die() { printf 'Fehler: %s\n' "$*" >&2; exit 1; }

compose() { "${DOCKER[@]}" compose -f "$DIR/deploy/docker-compose.yml" "$@"; }

check_requirements() {
  [ "$(uname -s)" = Linux ] || die "Das Skript läuft nur auf Linux (der Dienst braucht network_mode: host)."
  command -v git >/dev/null || die "git fehlt. Debian/Ubuntu: sudo apt install git"
  command -v docker >/dev/null || die "Docker fehlt. Anleitung: https://docs.docker.com/engine/install/"
  if ! docker info >/dev/null 2>&1; then
    if [ "$(id -u)" -ne 0 ] && command -v sudo >/dev/null && sudo docker info >/dev/null 2>&1; then
      DOCKER=(sudo docker)
    else
      die "Docker läuft nicht oder dieser Benutzer darf es nicht benutzen."
    fi
  fi
  "${DOCKER[@]}" compose version >/dev/null 2>&1 || die "Das Plugin 'docker compose' fehlt: https://docs.docker.com/compose/install/linux/"
}

fetch_repo() {
  if [ -d "$DIR/.git" ]; then
    info "Aktualisiere $DIR"
    git -C "$DIR" pull --ff-only --quiet || die "Aktualisieren fehlgeschlagen. Eigene Änderungen in $DIR? Siehe: git -C $DIR status"
  elif [ -e "$DIR" ] && [ -n "$(ls -A "$DIR")" ]; then
    die "$DIR existiert schon und ist kein Git-Checkout. Anderen Ordner mit WOL_DIR=… angeben."
  else
    info "Lade das Projekt nach $DIR"
    git clone --quiet --depth 1 "$REPO_URL" "$DIR"
  fi
  # rdpgw läuft nicht als root. Kann es die Datei nicht lesen (umask 077),
  # zeigt es eine Notfallseite ohne PCs.
  chmod 644 "$DIR/rdpgw-templates/index.html"
}

# ask VARIABLE FRAGE STANDARD REGEX: fragt am Terminal, bis die Antwort passt.
ask() {
  local var=$1 prompt=$2 default=$3 pattern=$4 answer
  while true; do
    printf '%s%s: ' "$prompt" "${default:+ [$default]}"
    IFS= read -r answer <&3 || die "Eingabe abgebrochen, es wurde keine Konfiguration geschrieben."
    answer=${answer:-$default}
    if [[ $answer =~ $pattern ]]; then
      printf -v "$var" '%s' "$answer"
      return
    fi
    printf '  Das passt nicht zum erwarteten Format, bitte noch einmal.\n'
  done
}

# Schlägt MAC und Broadcast vor. Beides geht nur, wenn der PC im selben LAN
# hängt, die MAC nur, wenn er gerade an ist.
detect_lan() {
  local host=$1 ip route dev
  command -v ip >/dev/null || return 0
  ip=$(getent ahostsv4 "$host" 2>/dev/null | awk 'NR == 1 { print $1 }') || true
  [ -n "$ip" ] || return 0
  # Ein Verbindungsversuch füllt die ARP-Tabelle, auch wenn er scheitert.
  timeout 2 bash -c "exec 4<>/dev/tcp/$ip/3389" 2>/dev/null || true
  route=$(ip -4 route get "$ip" 2>/dev/null | head -n 1) || true
  case "$route" in
    "" | *" via "*) return 0 ;;
  esac
  dev=$(sed -n 's/.* dev \([^ ]*\).*/\1/p' <<<"$route")
  BROADCAST_GUESS=$(ip -4 -o addr show dev "$dev" 2>/dev/null | sed -n 's/.* brd \([0-9.]*\).*/\1/p' | head -n 1) || true
  MAC_GUESS=$(ip neigh show "$ip" 2>/dev/null | grep -oiE '([0-9a-f]{2}:){5}[0-9a-f]{2}' | head -n 1) || true
}

write_config() {
  local target="$DIR/deploy/wol.yaml" tmp
  local name rdp_host mac broadcast login url domain header proxies auth code
  local lan_host port="" probe=""
  if [ -e "$target" ]; then
    info "Behalte die vorhandene Konfiguration $target"
    return
  fi
  # Bei "curl … | bash" ist stdin das Skript selbst, daher /dev/tty.
  (: </dev/tty) 2>/dev/null || die "Kein Terminal für die Fragen. Lege $target von Hand an (Vorlage: wol.yaml.example) und starte das Skript erneut."
  exec 3</dev/tty

  local host_re='^[A-Za-z0-9._-]+(:[0-9]{1,5})?$'
  local ipv4_re='^([0-9]{1,3}\.){3}[0-9]{1,3}$'

  info "Konfiguration (Enter übernimmt den Wert in Klammern)"
  ask name "Anzeigename des PCs" "Gaming-PC" '^[^"\]+$'
  ask rdp_host "Adresse des PCs, exakt wie in rdpgw server.hosts (z. B. 192.168.1.50:3389)" "" "$host_re"
  lan_host=${rdp_host%%:*}
  if ! getent ahostsv4 "$lan_host" >/dev/null 2>&1; then
    # Zum Beispiel ein Name, der nur in extra_hosts von rdpgw steht.
    printf '  Dieser Server kennt den Namen "%s" nicht und braucht für den Online-Check die IP.\n' "$lan_host"
    ask lan_host "IP-Adresse des PCs, von diesem Server aus erreichbar" "" "$ipv4_re"
    [[ $rdp_host != *:* ]] || port=${rdp_host##*:}
    probe="
    probe: \"$lan_host:${port:-3389}\""
  fi
  detect_lan "$lan_host"
  ask mac "MAC-Adresse des PCs (z. B. AA:BB:CC:DD:EE:FF)" "$MAC_GUESS" '^([0-9A-Fa-f]{2}[:-]){5}[0-9A-Fa-f]{2}$'
  ask broadcast "Broadcast-Adresse des LANs (z. B. 192.168.1.255)" "$BROADCAST_GUESS" "$ipv4_re"

  printf '\nWie läuft die Anmeldung an rdpgw?\n'
  printf '  1) OpenID Connect (Authentication: openid)\n'
  printf '  2) Header vom Reverse Proxy, Forward-Auth (Authentication: header)\n'
  ask login "Auswahl" "1" '^[12]$'
  if [ "$login" = 1 ]; then
    printf '  Hat der rdpgw-Container keinen veröffentlichten Port, nimm die öffentliche Adresse, z. B. https://rdp.example.com\n'
    ask url "Adresse von rdpgw, von diesem Server aus gesehen" "http://127.0.0.1:9000" '^https?://[A-Za-z0-9._-]+(:[0-9]{1,5})?/?$'
    url="${url%/}/api/v1/user"
    auth="  mode: rdpgw
  check_url: $url"
    if [[ $url == https://* ]]; then
      domain=${url#https://}
      domain=${domain%%[:/]*}
      [[ ! $domain =~ $ipv4_re ]] || domain=""
      ask domain "Öffentlicher Name im Zertifikat (z. B. rdp.example.com)" "$domain" '^[A-Za-z0-9.-]+$'
      auth+="
  tls_server_name: \"$domain\""
    fi
    if command -v curl >/dev/null; then
      code=$(curl -ks -o /dev/null -m 5 -w '%{http_code}' "$url") || true
      [ "$code" != 000 ] || warn "Unter $url antwortet gerade nichts. Ohne diese Verbindung lehnt der Dienst jeden Login ab."
    fi
  else
    ask header "Name des Headers mit dem Benutzer" "X-Forwarded-User" '^[A-Za-z0-9-]+$'
    ask proxies "IP oder Netz des Reverse Proxys" "172.16.0.0/12" '^([0-9]{1,3}\.){3}[0-9]{1,3}(/[0-9]{1,2})?$'
    auth="  mode: header
  user_header: $header
  trusted_proxies: [\"$proxies\"]"
  fi
  exec 3<&-

  tmp=$(mktemp "$target.XXXXXX")
  cat >"$tmp" <<EOF
# Erzeugt von install.sh. Alle Optionen: wol.yaml.example
listen: ":8081"
base_path: /wol

auth:
$auth

hosts:
  - name: "$name"
    rdp_host: "$rdp_host"
    mac: "$mac"
    broadcast: "$broadcast"$probe
EOF
  chmod 644 "$tmp" # der Container-Benutzer muss sie lesen können
  mv "$tmp" "$target"
  info "Konfiguration gespeichert: $target"
}

start_service() {
  info "Lade und starte den wol-service"
  # Nur "wol": der Dienst rdpgw in der Vorlage ist ein Beispiel.
  compose pull wol
  compose up -d --force-recreate wol
  for _ in $(seq 15); do
    if compose exec -T wol /wol-service -healthcheck >/dev/null 2>&1; then
      return
    fi
    sleep 1
  done
  compose logs --tail 20 wol >&2 || true
  die "Der wol-service antwortet nicht, siehe Log oben. Konfiguration: $DIR/deploy/wol.yaml"
}

print_next_steps() {
  local rdp_host id file=""
  rdp_host=$(sed -n 's/^ *\(- \)\{0,1\}rdp_host: *"\{0,1\}\([^" #]*\).*/\2/p' "$DIR/deploy/wol.yaml" | head -n 1)
  id=$("${DOCKER[@]}" ps --format '{{.ID}} {{.Image}}' | awk '$2 ~ /\/rdpgw(:|@|$)/ { print $1; exit }') || true
  if [ -n "$id" ]; then
    file=$("${DOCKER[@]}" inspect -f '{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$id") || true
  fi

  info "Der wol-service läuft (Version $(compose exec -T wol /wol-service -version)). Bei einer neuen Installation fehlen noch:"
  cat <<EOF

1. Aufwecken testen (PC vorher ausschalten):
     ${DOCKER[*]} compose -f $DIR/deploy/docker-compose.yml run --rm wol -wake $rdp_host

2. rdpgw anpassen${file:+ ($file)}:
     volumes:
       - $DIR/rdpgw-templates/index.html:/opt/rdpgw/templates/index.html:ro
   und in rdpgw.yaml unter Server:
     HostSelection: unsigned
   Danach: docker compose up -d --force-recreate rdpgw

3. Reverse Proxy: /wol/* unverändert an Port 8081 dieses Servers weiterleiten.
   Beispiele: https://github.com/VentumPhoenix/rdpgw-wake-on-lan#reverse-proxy
   Test: https://<deine-domain>/wol/healthz antwortet mit "ok"

EOF
}

# Alles in main, damit ein abgebrochener Download nichts halb ausführt.
main() {
  check_requirements
  fetch_repo
  write_config
  start_service
  print_next_steps
}

main "$@"
