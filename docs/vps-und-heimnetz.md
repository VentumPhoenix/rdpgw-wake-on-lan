# Beispiel: rdpgw auf einem VPS, PC zu Hause

Diese Anleitung beschreibt den Aufbau mit zwei Servern: rdpgw und Reverse Proxy laufen auf einem VPS im Internet, der PC steht zu Hause, ein VPN (hier NetBird) verbindet beides. Als Proxy dient NPMplus mit [npmplus-docker-sync](https://github.com/VentumPhoenix/npmplus-docker-sync), als Login Authentik. Mit einem anderen VPN, Proxy oder OIDC-Provider ändern sich nur die jeweiligen Einträge.

Laufen rdpgw und wol-service auf demselben Server, reicht die [Schnellinstallation](../README.md#schnellinstallation).

## Aufbau

Der wol-service muss im selben LAN stehen wie der PC, denn Magic Packets sind Broadcasts und kommen nicht durch ein VPN.

```
Browser ──443──► VPS
                  ├─ NPMplus ─ /      ──► rdpgw (Container)
                  └─ NPMplus ─ /wol/  ──VPN──► Homeserver: wol-service :8081

Homeserver ──LAN: Magic Packet──────► PC
Homeserver ──LAN: TCP-Check :3389───► PC
Homeserver ──Internet: Login-Check──► https://rdp.example.com/api/v1/user
rdpgw ───────VPN: RDP :3389─────────► PC
```

Die Beispiele verwenden diese Werte:

| Was | Beispielwert |
|---|---|
| Domain von rdpgw | `rdp.example.com` |
| Name des PCs in rdpgw | `Gaming-PC:3389` |
| PC: LAN-IP / VPN-IP | `192.168.1.50` / `100.64.0.50` |
| Homeserver: LAN-IP / VPN-IP | `192.168.1.10` / `100.64.0.10` |

## 1. Homeserver: wol-service

```sh
curl -fsSL https://raw.githubusercontent.com/VentumPhoenix/rdpgw-wake-on-lan/main/install.sh | bash
```

Danach muss `~/rdpgw-wake-on-lan/deploy/wol.yaml` so aussehen:

```yaml
listen: ":8081"
base_path: /wol

auth:
  mode: rdpgw
  check_url: https://rdp.example.com/api/v1/user

hosts:
  - name: Gaming-PC
    rdp_host: "Gaming-PC:3389"        # exakt wie in RDPGW_SERVER__HOSTS
    mac: "AA:BB:CC:DD:EE:FF"          # LAN-Adapter, nicht der VPN-Adapter
    broadcast: 192.168.1.255
    probe: "192.168.1.50:3389"        # LAN-IP des PCs
    boot_timeout: 120s
    ready_delay: 20s
```

- **`check_url`** zeigt auf die öffentliche Domain, weil der rdpgw-Container keinen Port auf dem Homeserver hat.
- **`probe`** ist hier nötig. Der Name `Gaming-PC` steht oft nur in den `extra_hosts` von rdpgw, der Homeserver kennt ihn nicht. Die LAN-IP ist außerdem unabhängig von den Zugriffsregeln des VPNs. Gib dem PC im Router eine feste IP.
- **`ready_delay`** überbrückt die Zeit, bis der VPN-Client auf dem PC verbunden ist. Der Homeserver sieht den PC im LAN schon vorher, rdpgw erreicht ihn aber erst über das VPN.

Nach jeder Änderung an der Datei:

```sh
docker compose -f ~/rdpgw-wake-on-lan/deploy/docker-compose.yml restart wol
```

**Prüfen:**

```sh
# PC an: muss "offen" ausgeben
timeout 3 bash -c '</dev/tcp/192.168.1.50/3389' && echo offen || echo zu

# muss 302 ausgeben (Weiterleitung zum Login)
curl -s -o /dev/null -w '%{http_code}\n' https://rdp.example.com/api/v1/user
```

## 2. VPN: Zugriff erlauben

Der VPS muss den Homeserver auf TCP-Port `8081` erreichen. In NetBird braucht es dafür eine Regel unter *Access Control*.

Verwende als Ziel die **VPN-IP des Homeservers**. Die LAN-IP geht nur, wenn ein anderer VPN-Teilnehmer das Heimnetz weiterleitet, und fällt mit ihm aus.

**Prüfen, auf dem VPS:** Die Antwort muss `ok` sein.

```sh
curl -m 5 http://100.64.0.10:8081/wol/healthz
```

## 3. VPS: index.html ablegen

```sh
mkdir -p /opt/rdpgw
curl -fsSL https://raw.githubusercontent.com/VentumPhoenix/rdpgw-wake-on-lan/main/rdpgw-templates/index.html -o /opt/rdpgw/index.html
chmod 644 /opt/rdpgw/index.html
```

**Prüfen, bevor rdpgw neu startet:** Die Ausgabe muss `1` sein. rdpgw läuft nicht als root. Kann es die Datei nicht lesen, zeigt es eine Notfallseite ohne PCs.

```sh
docker run --rm --entrypoint grep -v /opt/rdpgw/index.html:/tmp/index.html:ro bolkedebruin/rdpgw:latest -c /wol/ui/ /tmp/index.html
```

## 4. VPS: rdpgw-Compose ergänzen

Nur die Zeilen, die für Wake-on-LAN wichtig sind:

```yaml
services:
  app:
    image: bolkedebruin/rdpgw:latest
    environment:
      RDPGW_SERVER__HOST_SELECTION: unsigned
      RDPGW_SERVER__HOSTS: "Gaming-PC:3389"
    volumes:
      - /opt/rdpgw/index.html:/opt/rdpgw/templates/index.html:ro
    extra_hosts:
      - "Gaming-PC:100.64.0.50"   # VPN-IP des PCs
    labels:
      npm.proxy.domains: rdp.example.com
      npm.proxy.port: "443"
      npm.proxy.scheme: "https"
      # Wake-on-LAN: /wol/ geht an den Homeserver
      npm.proxy.location.0.path: "/wol/"
      npm.proxy.location.0.forward_scheme: "http"
      npm.proxy.location.0.forward_host: "100.64.0.10"   # VPN-IP des Homeservers
      npm.proxy.location.0.forward_port: "8081"
```

> **Kein Volume auf `/opt/rdpgw` legen.** In diesem Ordner liegt das rdpgw-Programm selbst. Ein Volume hält dort die Version vom ersten Start fest, und neue Images haben keine Wirkung mehr.

```sh
docker compose up -d
docker compose logs app | grep -i template   # muss "Loaded HTML template" zeigen
curl -m 5 https://rdp.example.com/wol/healthz   # muss "ok" zeigen
```

Steht im Log `fallback`, kommentiere die Zeile mit der `index.html` aus und führe `docker compose up -d` erneut aus. Dann läuft rdpgw wieder wie vorher.

## 5. Testen

Lade die Seite neu. Beim laufenden PC steht „Online“. Teste danach das Aufwecken wie unter [PC vorbereiten und testen](../README.md#pc-vorbereiten-und-testen) beschrieben.

**Lass den PC an, wenn du unterwegs bist, bis das Aufwecken zu Hause einmal geklappt hat.**

## Wenn du nicht mehr an den PC kommst

Dieser Link lädt die `.rdp`-Datei direkt, auch wenn die Weboberfläche nicht funktioniert:

```
https://rdp.example.com/connect?host=Gaming-PC:3389
```

Fällt nur der wol-service oder das VPN zum Homeserver aus, zeigt die Seite die PCs weiterhin an, dann ohne Status. „Verbinden“ funktioniert wie ohne Wake-on-LAN.

## Aktualisieren

Beide Server auf denselben Stand bringen:

1. **Homeserver:** den Befehl aus Schritt 1 noch einmal ausführen. `wol.yaml` bleibt erhalten.
2. **VPS:** die `index.html` wie in Schritt 3 neu laden, dann `docker compose restart app`.
