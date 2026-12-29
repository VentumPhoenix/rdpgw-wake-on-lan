# Changelog

Alle wichtigen Änderungen an diesem Projekt. Das Format folgt [Keep a Changelog](https://keepachangelog.com/de/1.1.0/), die Versionen folgen [Semantic Versioning](https://semver.org/lang/de/).

Steht bei einer Version **index.html neu laden**, muss auch die Kopie der `index.html` beim rdpgw erneuert werden.

## [1.0.0] - 2026-12-29

Erste Version mit fertigem Docker-Image. Der Homeserver muss nichts mehr selbst bauen.

### Neu

- **Docker-Image** `ghcr.io/ventumphoenix/rdpgw-wake-on-lan` für `amd64`, `arm64` und `arm/v7`.
- **Aufwecken aus der rdpgw-Weboberfläche:** „Verbinden“ weckt den PC auf, wartet auf Remotedesktop und lädt dann die `.rdp`-Datei. „Nur aufwecken“ geht auch einzeln.
- **Status** an jeder PC-Karte: Online, Aus / Standby, Wird aufgeweckt.
- **Login von rdpgw:** OpenID Connect oder Header-Auth, kein zweites Passwort. Läuft die Anmeldung beim Warten ab, meldet sich die Seite neu an und macht weiter.
- **Ausfallsicher:** Ist der wol-service nicht erreichbar, funktioniert die Seite wie ohne Erweiterung.
- **`install.sh`** richtet den Dienst mit einem Befehl ein und aktualisiert ihn.
- `wol-service -version` zeigt die Version, sie steht auch im Log beim Start.

### Umstieg vom selbst gebauten Image

`install.sh` noch einmal ausführen, `wol.yaml` bleibt erhalten. Die `index.html` hat sich gegenüber dem letzten Stand vor 1.0.0 nicht geändert. Danach kann das alte Image weg:

```sh
docker image rm rdpgw-wol:local
```

[1.0.0]: https://github.com/VentumPhoenix/rdpgw-wake-on-lan/releases/tag/v1.0.0
