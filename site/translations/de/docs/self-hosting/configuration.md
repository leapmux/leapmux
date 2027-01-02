---
title: "Konfiguration"
description: "Legen Sie die Optionen eines LeapMux-Hubs oder -Workers fest, sehen Sie, welcher Wert gilt, und wählen Sie Adressen, Proxys, Datenbank und Limits."
type: docs
weight: 5
source_blob: 8ca55e31618f440387447d85ec989b11df88478f
---

Diese Anleitung zeigt, wo Sie eine Option eines Hubs oder eines Workers festlegen und welcher Wert gilt, wenn Sie sie zweimal festlegen. Danach hilft sie Ihnen, die Adressen, die Datenbank und die Limits eines Hubs zu wählen. Die [Konfigurationsreferenz](/docs/self-hosting/configuration-reference/) führt jede Option auf.

Wenn Sie LeapMux nur auf einem einzelnen Computer verwenden, benötigen Sie keine Konfiguration.

## Zwei Orte für Optionen {#two-places-for-options}

| | Startoptionen | Hub-Einstellungen |
| --- | --- | --- |
| Beispiele | Listen-Adressen, Datenverzeichnis, Datenbank, alle Optionen eines Workers | Öffentliche Adresse, Registrierung, E-Mail, vertrauenswürdige Proxys, Limits |
| Wo sie liegen | Konfigurationsdatei, Umgebungsvariablen und Befehlszeilenoptionen | Die Datenbank des Hubs |
| Wie Sie sie ändern | Datei bearbeiten und neu starten | **Preferences → Administration** oder `leapmux admin settings` |
| Wann eine Änderung wirksam wird | Nach dem Neustart | Sofort, mit [zwei Ausnahmen](/docs/self-hosting/configuration-reference/#hub-settings) |

## Eine Startoption festlegen {#set-a-startup-option}

1. Erstellen oder öffnen Sie die Konfigurationsdatei des Modus. Der Modus ist `hub`, `worker`, `solo` oder `dev`:

   ```text
   ~/.config/leapmux/<mode>/<mode>.yaml
   ```

2. Fügen Sie die Option hinzu, zum Beispiel in `~/.config/leapmux/hub/hub.yaml`:

   ```yaml
   log_level: debug
   ```

3. Starten Sie LeapMux neu. Bei `worker`, `solo` und `dev` beendet ein Neustart die laufenden Agents und Shells. Prüfen Sie deshalb vorher, ob etwas Wichtiges läuft.

   ```bash
   leapmux daemon hub restart
   ```

4. Prüfen Sie das Ergebnis. In der Zeile `Readiness` steht `ready`.

   ```bash
   leapmux daemon hub status
   ```

LeapMux gibt keine Meldung aus, wenn es einen Schlüssel nicht kennt. Prüfen Sie zuerst die Schreibweise, wenn eine Option keine Wirkung hat.

Unter Windows liegt die Datei unter `%APPDATA%\leapmux\<mode>\<mode>.yaml`. Die [CLI-Referenz](/docs/reference/cli-reference/) führt den Speicherort jeder Datei auf.

### Eine andere Datei oder ein anderes Datenverzeichnis verwenden {#use-another-file-or-another-data-directory}

Geben Sie `--config <path>` an, um eine Datei an einem anderen Ort zu verwenden. Das Datenverzeichnis zieht nicht mit der Datei um. Legen Sie es mit `data_dir` in der Datei oder mit `--data-dir` fest.

Das Datenverzeichnis identifiziert die Instanz. Geben Sie bei jedem späteren Befehl wie `status`, `logs` und `restart` dasselbe `--config` oder `--data-dir` an. Führen Sie diese Befehle auch unter demselben Betriebssystemkonto aus. Mit `sudo` ist das Standardverzeichnis das von `root`, sodass der Befehl eine andere Instanz oder gar keine findet.

`leapmux recover` verwendet eine Konfigurationsdatei nur, wenn Sie sie mit `--config` angeben. Wenn Ihre Datei das Datenverzeichnis, die Datenbank oder den Ort der Schlüsseldatei ändert, geben Sie `--config` an, auch für die Standarddatei. Den Grund erklärt der Abschnitt [Den Hub auswählen](/docs/self-hosting/recover/#select-the-hub).

## Welcher Wert gilt {#which-value-wins}

Wenn Sie eine Option an mehreren Stellen festlegen, verwendet LeapMux den ersten dieser Werte:

1. Die Befehlszeilenoption, zum Beispiel `--log-level debug`
2. Die Umgebungsvariable, zum Beispiel `LEAPMUX_HUB_LOG_LEVEL=debug`
3. Die Konfigurationsdatei
4. Der Standardwert

Zwei Regeln überraschen viele Administratoren:

- **Ein Hintergrunddienst merkt sich seine Befehlszeilenoptionen.** Wenn Sie `leapmux daemon hub start` oder `restart` eine Option übergeben, speichert LeapMux sie. Die Option hat dann bei jedem späteren Start Vorrang vor der Konfigurationsdatei. Verwenden Sie für einen Dienst bevorzugt die Konfigurationsdatei. Wie Sie gespeicherte Optionen ändern, zeigt die Seite [Als Dienst ausführen](/docs/self-hosting/services/).
- **Ein Hintergrunddienst sieht die Variablen Ihrer Shell nicht.** Übergeben Sie ihm mit `--environment-file` eine Datei. Siehe [Als Dienst ausführen](/docs/self-hosting/services/).

## Beispiel: ein Hub mit PostgreSQL {#example-a-hub-with-postgresql}

Dieser Hub nimmt nur Verbindungen von seinem eigenen Rechner an, weil ihm ein [Reverse-Proxy](/docs/self-hosting/reverse-proxy/) mit HTTPS vorgeschaltet ist. Führen Sie die Befehle mit dem Konto aus, unter dem der Hub läuft.

1. Erstellen Sie die Konfigurationsdatei und erlauben Sie nur diesem Konto, sie zu lesen, weil sie ein Passwort enthalten wird:

   ```bash
   mkdir -p ~/.config/leapmux/hub
   touch ~/.config/leapmux/hub/hub.yaml
   chmod 600 ~/.config/leapmux/hub/hub.yaml
   ```

2. Öffnen Sie die Datei in einem Editor und fügen Sie diese Zeilen hinzu. Ersetzen Sie das Passwort und den Host der Datenbank. Wenn das Passwort ein Sonderzeichen enthält, schreiben Sie es wie in einer URL, zum Beispiel `%40` für `@`.

   ```yaml
   listen:
     - "127.0.0.1:4327"
   storage:
     type: postgres
     postgres:
       dsn: "postgres://leapmux:<password>@db.internal:5432/leapmux?sslmode=require"
   ```

3. Erstellen Sie den Administrator. Ohne `--config` erstellt dieser Befehl das Konto in einer neuen SQLite-Datenbank und nicht in PostgreSQL:

   ```bash
   leapmux recover create-admin alice --config ~/.config/leapmux/hub/hub.yaml
   ```

4. Starten Sie den Hub. Er liest die Standarddatei ohne weitere Option:

   ```bash
   leapmux daemon hub start --startup=boot
   ```

Der Hub bewahrt seine Schlüsseldatei `encryption.key` weiterhin im Datenverzeichnis auf diesem Rechner auf. [Sichern Sie die Datei](/docs/self-hosting/upgrade-backup-remove/) zusammen mit der Datenbank.

Die [Checkliste für den Produktivbetrieb](/docs/self-hosting/production-checklist/) führt die weiteren Schritte für ein Team auf. Für Docker siehe [In einem Container ausführen](/docs/self-hosting/containers/).

## Beispiel: ein Worker auf einem kleinen Rechner {#example-a-worker-on-a-small-machine}

```yaml
# ~/.config/leapmux/worker/worker.yaml
agent_startup_concurrency: 1
browser_enabled: false
```

Nach einem Neustart startet dieser Worker seine Agents nacheinander, damit sie nicht alle gleichzeitig den Arbeitsspeicher füllen. Er öffnet keine Browser-Tabs. Die Adresse des Hubs steht nicht in dieser Datei, weil [die Registrierung](/docs/machines/outbound-worker/) sie speichert.

## Listen-Adressen {#listen-addresses}

`listen` ist die Liste der Adressen, auf denen der Hub Verbindungen annimmt. Ein Eintrag ist eine TCP-Adresse oder ein lokaler Socket für Programme auf demselben Rechner.

```yaml
listen:
  - "127.0.0.1:4327"
  - "unix:/home/leapmux/hub.sock"
```

| Modus | Standardadresse | Wer sich anmelden muss |
| --- | --- | --- |
| `hub`, `dev` | `:4327`, also jedes Netzwerk des Rechners | Alle Personen |
| `solo` | `127.0.0.1:4327`, also nur dieser Computer | Alle Personen in einem Webbrowser, nachdem Sie ein Passwort festgelegt haben |

- **Ihre Liste ersetzt den Standard.** Mit `listen: ["127.0.0.1:8080"]` nimmt der Hub auf Port 4327 keine Verbindungen an.
- **Der Hub hat immer einen lokalen Socket.** Wenn Ihre Liste keinen enthält, fügt LeapMux seinen Standard-Socket hinzu. Eine Liste, die nur einen Socket enthält, deaktiviert TCP.
- **Der lokale Socket von `solo` erfordert keine Anmeldung,** aber nur das Betriebssystemkonto, unter dem LeapMux läuft, kann ihn verwenden. Bei `hub` und `dev` muss sich ein Programm auch dort anmelden.
- **Wenn Sie einen anderen Socket wählen,** findet der Befehl `leapmux` ihn nicht von selbst. Geben Sie `--hub unix:/home/leapmux/hub.sock` an. Das Verzeichnis des Sockets muss vorhanden sein. Unter Windows ist ein Socket eine Named Pipe: `npipe:<name>`.
- **Wenn LeapMux „the default local socket of the Hub … is … bytes“ meldet,** ist der Pfad des Sockets zu lang für das System. Setzen Sie die Variable `LEAPMUX_RUNTIME_DIR` auf ein Verzeichnis mit einem kürzeren Pfad.

Um die verwendeten Adressen zu sehen, führen Sie `leapmux admin network status` aus.

Im Modus `solo` können Sie Adressen in der App ohne Neustart hinzufügen. Siehe [Ein Smartphone oder einen anderen Computer verwenden](/docs/machines/phone-and-other-devices/).

## Vertrauenswürdige Reverse-Proxys {#trusted-reverse-proxies}

Hinter einem Reverse-Proxy kommt jede Verbindung vom Proxy. Der Proxy teilt dem Hub die tatsächliche Adresse des Benutzers in einem Header mit. Einen solchen Header kann jeder Client senden. Der Hub ignoriert ihn deshalb, bis Sie angeben, welchen Proxys er vertrauen soll.

Wenn Ihr Proxy den Header `Forwarded` und nicht `X-Forwarded-For` schreibt, [wählen Sie diesen Header aus](#how-the-hub-reads-the-headers), bevor Sie den Proxy hinzufügen. Andernfalls liest der Hub einen Header `X-Forwarded-For`, den der Client geschrieben hat, und ein Client kann seine Adresse selbst bestimmen.

Fügen Sie die Adresse des Proxys unter **Preferences → Administration → Network Access → Trusted reverse proxies** oder mit einem Befehl hinzu:

```bash
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

Der Hub verwendet dann die tatsächliche Adresse für seine Ratenlimits und in der Liste der Sitzungen. Außerdem weiß er, dass der Benutzer über HTTPS verbunden ist, und setzt sichere Cookies. Alle Personen, deren Anmeldung noch kein sicheres Cookie hat, müssen sich dann erneut anmelden. Legen Sie also zuerst die öffentliche Adresse fest, in [der Reihenfolge der Proxy-Seite](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies).

Sie können einen Eintrag in diesen Formen schreiben:

| Form | Beispiel |
| --- | --- |
| Eine einzelne Adresse | `192.0.2.10`, `2001:db8::10` |
| Ein Netzwerk | `192.168.0.0/24`, `2001:db8::/64` |
| Ein Bereich | `192.168.0.1-192.168.0.100` oder kürzer `192.168.0.1-100` |
| Ein Anbieter | `cloudflare`, `cloudfront` |

Die Liste hat höchstens 32 Einträge, und zwei Einträge dürfen sich nicht überschneiden.

{{< callout type="warning" >}}
Mit `cloudflare` und `cloudfront` vertrauen Sie jedem Kunden dieses Anbieters, nicht nur Ihrem eigenen Konto. Erlauben Sie Verbindungen zu Ihrem Server nur von Ihrer eigenen CDN-Distribution oder aktivieren Sie beim Anbieter authentifizierte Anfragen an den Ursprungsserver.
{{< /callout >}}

Die Adressbereiche der beiden Anbieter sind Teil von LeapMux. LeapMux lädt keine neuen herunter. Fügen Sie eine fehlende Adresse deshalb selbst hinzu.

### Wie der Hub die Header liest {#how-the-hub-reads-the-headers}

- Der Hub liest nur den Header, den `trusted_proxy_header` auswählt. Der Standard ist `X-Forwarded-For` zusammen mit `X-Forwarded-Proto`. Diese Header schreiben die meisten Proxys.
- Wenn Ihr Proxy stattdessen `Forwarded` schreibt, wählen Sie diesen Header unter **Preferences → Administration → Network Access → Header of the trusted proxies** oder mit `leapmux admin settings set trusted_proxy_header forwarded` aus. Tun Sie dies, bevor Sie die Adresse des Proxys hinzufügen. Ihr Proxy muss diesen Header ersetzen. Andernfalls kann ein Client seine Adresse selbst bestimmen.
- Der Hub liest die Liste der Adressen von rechts nach links und nimmt die erste Adresse, der Sie nicht vertrauen.
- Wenn der Header fehlerhaft ist oder wenn Sie jeder Adresse darin vertrauen, kennt der Hub die Adresse des Benutzers nicht. Er versucht es nie mit dem anderen Header.

## Eine Datenbank wählen {#choose-a-database}

`storage.type` legt die Datenbank des Hubs fest. LeapMux erstellt und aktualisiert die Tabellen, wenn der Hub startet. Kein Befehl überträgt die Daten von einem Typ zu einem anderen. Treffen Sie die Wahl deshalb, bevor Sie Personen einladen.

| `storage.type` | Wann dies die richtige Wahl ist |
| --- | --- |
| `sqlite` (Standard) | Sie betreiben den Hub auf einem einzelnen Server. Es ist kein weiteres Programm erforderlich. |
| `postgres` | Sie möchten eine externe Datenbank, zum Beispiel mit verwalteten Sicherungen. Dies ist die beste Wahl für ein Team. |
| `mysql` | Ihr Team betreibt bereits MySQL. |
| `cockroachdb`, `yugabytedb`, `tidb` | Ihr Team betreibt diese Datenbank bereits. TiDB erfordert [zusätzliche Vorbereitungen](/docs/self-hosting/configuration-reference/#mysql-and-tidb). |

Die [Konfigurationsreferenz](/docs/self-hosting/configuration-reference/#storage-backends) zeigt die Form jeder Datenbankadresse.

{{< callout type="warning" >}}
**Betreiben Sie nur einen Hub pro Datenbank.** Ein zweiter Hub verweigert den Start, auch mit PostgreSQL. Eine externe Datenbank bietet Ihnen bessere Sicherungen, aber keinen zweiten Hub für mehr Last.
{{< /callout >}}

Warten Sie [nach einem Absturz](/docs/self-hosting/services/#after-a-crash) 30 Sekunden, bevor Sie den Hub wieder starten. Die Modi `solo` und `dev` warten von selbst.

## Limits pro Benutzer {#limits-for-each-user}

Die Einstellung `limits` schützt den Hub vor einem Benutzer, der zu viel öffnet. Die meisten Teams erreichen die Standardwerte nie.

- **`max_connections_per_user`** ist `32`. Ein offenes Fenster der Web-App verwendet zwei Verbindungen, unabhängig von der Anzahl der Worker. Der Standardwert reicht also für 16 Fenster. Auch laufende `leapmux`-Befehle und Tunnel zählen mit. Ein Fenster, das einen Browser-Tab oder einen Computer-Tab zeigt, öffnet eine weitere Verbindung für das Video. Der Hub zählt diese Verbindungen getrennt und mit demselben Limit. Wenn ein Benutzer ein Limit erreicht, lehnt der Hub die nächste Verbindung dieser Art ab und behält die offenen.
- **`max_workers_per_user`** ist `64`. Ein Rechner, mit dem sich LeapMux über SSH verbindet, zählt ebenfalls. Ein Benutzer, der das Limit erreicht hat, kann keinen weiteren Rechner hinzufügen.

Dieser Befehl erlaubt 64 Verbindungen. `0` deaktiviert ein Limit.

```bash
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

Der Hub begrenzt auch den Arbeitsspeicher, den langsame Verbindungen belegen können. Er wählt den Wert selbst. Wann Sie ihn ändern sollten, erklärt der Abschnitt [Arbeitsspeicher für langsame Verbindungen](/docs/self-hosting/configuration-reference/#memory-for-slow-connections).

## Verwandte Seiten {#related}

- [Konfigurationsreferenz](/docs/self-hosting/configuration-reference/): alle Schlüssel, Befehlszeilenoptionen und Einstellungen.
- [Reverse-Proxy](/docs/self-hosting/reverse-proxy/): HTTPS vor dem Hub, mit getesteten Dateien.
- [Als Dienst ausführen](/docs/self-hosting/services/): einen Hintergrunddienst starten, stoppen und ändern.
- [Vertrauensmodell](/docs/security/trust-model/): was der Hub sehen kann.
