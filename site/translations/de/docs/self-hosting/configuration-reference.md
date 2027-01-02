---
title: "Konfigurationsreferenz"
description: "Alle Schlüssel, Befehlszeilenoptionen und Umgebungsvariablen von Hub und Worker, alle Hub-Einstellungen mit Grenzwerten und die Health-Endpunkte."
type: docs
weight: 14
llms_full: false
source_blob: c829045244fe8a781921801c3a42c64c51cfb353
---

Diese Seite führt jede Option des LeapMux-Hubs und des Workers mit ihrem Standardwert und ihren Grenzwerten auf. Die Seite [Konfiguration](/docs/self-hosting/configuration/) erklärt, wo Sie eine Option festlegen und welcher Wert gilt.

Ein Skript kann dieselben Tabellen als JSON aus [`/config-reference.json`](/config-reference.json) lesen.

{{< table-filter placeholder="Nach Schlüssel oder Option filtern..." >}}

## So lesen Sie die Tabellen {#how-to-read-the-tables}

- **Konfigurationsschlüssel:** Der Schlüssel in der YAML-Konfigurationsdatei. Ein Schlüssel mit einem Punkt ist verschachtelt: `storage.type` ist also `type` unterhalb von `storage`.
- **Befehlszeilenoption:** Die Option von [`leapmux daemon <mode> start`](/docs/reference/commands/daemon/).
- **Umgebungsvariable:** Der Schlüssel in Großbuchstaben mit einem Präfix. Für `hub`, `solo` und `dev` lautet das Präfix `LEAPMUX_HUB_`, aus `log_level` wird also `LEAPMUX_HUB_LOG_LEVEL`. Für einen Worker lautet das Präfix `LEAPMUX_WORKER_`. Für einen Schlüssel mit einem Punkt gibt es keine Umgebungsvariable. `LEAPMUX_HUB_LISTEN` nimmt mehrere Adressen an, die durch Kommas getrennt sind.

### Zeitspannen {#durations}

Ein Schlüssel wie `agent_startup_timeout` nimmt eine Zahl mit einer Einheit an: `30s`, `1h30m` oder `2d12h`. Die Einheiten sind `ns`, `us`, `ms`, `s`, `m`, `h`, `d` und `w`. Eine Zahl ohne Einheit gilt als Angabe in Sekunden.

Die Einstellungen in der Datenbank des Hubs, zum Beispiel `timeouts`, erwarten eine Zahl ohne Einheit, in Sekunden.

## Hub-Konfiguration {#hub-configuration}

Die Modi `hub`, `solo` und `dev` lesen diese Optionen.

### Serveroptionen {#server-options}

| Konfigurationsschlüssel | Befehlszeilenoption | Standardwert | Bedeutung |
| --- | --- | --- | --- |
| `listen` | `--listen` (wiederholbar) | `:4327`, oder `127.0.0.1:4327` in `solo` | Die Adressen, auf denen der Hub Verbindungen annimmt. Siehe [Listen-Adressen](/docs/self-hosting/configuration/#listen-addresses). |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/<mode>` | Das Verzeichnis für die Datenbank, die Schlüssel und die Sperrdateien. |
| `encryption_key_path` | `--encryption-key-path` (nur `hub`) | `{data_dir}/encryption.key` | Die Datei mit den Verschlüsselungsschlüsseln und dem Token-Pepper. Verwenden Sie einen absoluten Pfad. |
| `log_level` | `--log-level` | `info` | `debug`, `info`, `warn` oder `error`. |
| `dev_frontend` | `--dev-frontend` | *(leer)* | Die URL eines Entwicklungsservers für das Frontend. Nur für die Entwicklung von LeapMux selbst. |

- **Relative Pfade:** Ein relativer Pfad in `data_dir` bezieht sich auf das Verzeichnis der Konfigurationsdatei. LeapMux verwendet `encryption_key_path` und `storage.sqlite.path` genau so, wie Sie sie schreiben. LeapMux ersetzt `~` dort nicht. Schreiben Sie deshalb immer einen absoluten Pfad.
- **`solo` und `dev`:** Der Hub verwendet `<data_dir>/hub/`, und sein Worker verwendet `<data_dir>/worker/`. Die Datenbank ist daher `<data_dir>/hub/hub.db`, und die Schlüsseldatei ist `<data_dir>/hub/encryption.key`.
- **`encryption_key_path` in `solo` und `dev`:** Legen Sie den Wert in der Konfigurationsdatei oder mit `LEAPMUX_HUB_ENCRYPTION_KEY_PATH` fest.

### Der Worker von `solo` und `dev` {#the-worker-of-solo-and-dev}

In `solo` und `dev` führt der Hub einen Worker im selben Prozess aus. Dieser Worker hat keine eigene Konfigurationsdatei. Seine Optionen stehen in `solo.yaml` oder `dev.yaml`, sind Befehlszeilenoptionen von `leapmux daemon solo start` oder haben das Präfix `LEAPMUX_HUB_`.

Die Spalte „In solo und dev“ der [Tabellen zum Worker](#worker-configuration) zeigt, welche Optionen dieser Worker annimmt. Der Modus `hub` führt keinen Worker aus. Er lehnt diese Befehlszeilenoptionen ab und ignoriert diese Schlüssel in `hub.yaml`.

### Hub-Einstellungen {#hub-settings}

Diese Einstellungen liegen in der Datenbank des Hubs. Ändern Sie sie unter **Preferences → Administration** oder mit [`leapmux admin settings`](/docs/self-hosting/admin-cli/):

```bash
leapmux admin settings set session_duration_seconds 86400
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

Eine Einstellung mit Feldern nimmt ein JSON-Dokument an. Jedes Feld, das Sie weglassen, behält seinen Wert.

Jede Änderung wird sofort wirksam, außer einer Änderung von `max_message_size_bytes` oder `queue_budget`. Diese beiden werden nach einem Neustart des Hubs wirksam. Der Befehl `leapmux` nennt die beiden Gruppen `hot` und `restart`.

| Schlüssel der Einstellung | Wert | Standardwert | Regeln |
| --- | --- | --- | --- |
| `public_url` | String | *(leer)* | Die Adresse, die Personen öffnen, zum Beispiel `https://hub.example.com`. Nur Schema, Host und Port, ohne Pfad und ohne Schrägstrich am Ende. |
| `secure_cookies` | Boolean | `false` | Verwendet `__Host-`-Cookies für jede Adresse. Ein Browser akzeptiert sie nur über HTTPS. |
| `trusted_proxy_ranges` | Liste von Strings | `[]` | Höchstens 32 Einträge. Siehe [Vertrauenswürdige Reverse-Proxys](/docs/self-hosting/configuration/#trusted-reverse-proxies). |
| `trusted_proxy_header` | String | `x-forwarded` | `x-forwarded` oder `forwarded`. Siehe [Wie der Hub die Header liest](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers). |
| `extra_listen_addresses` | `{"addresses": [...]}` | *(leer)* | Nur in `solo`. Höchstens 8 Adressen mit einem Port, zum Beispiel `192.168.1.20:4327`, oder `*:4327` für alle Schnittstellen. Keine Hostnamen. |
| `signup_enabled` | Boolean | `false`, aber `true` in `dev` | Erlaubt jedem, der den Hub erreicht, ein Konto zu erstellen. |
| `session_duration_seconds` | Integer | `604800` (7 Tage) | Eine Anmeldung endet nach dieser Zeit ohne Nutzung. Von `300` bis `315360000` (10 Jahre). |
| `open_app_registration` | Boolean | `false` | Erlaubt jedem Aufrufer, eine OAuth-App zu registrieren. Siehe [App-Autorisierung](/docs/self-hosting/app-authorization/). |

- **Wenn der Hub beginnt, für eine Adresse `__Host-`-Cookies zu verwenden,** müssen sich alle Personen, die sich dort vorher angemeldet haben, erneut anmelden. Diese Änderungen können das auslösen:
  - Sie setzen `public_url` auf eine Adresse mit `https://`. Dies gilt für diese Adresse.
  - Sie aktivieren `secure_cookies`. Dies gilt für jede Adresse.
  - Sie fügen einen Eintrag zu `trusted_proxy_ranges` hinzu. Dies gilt für alle, die LeapMux über diesen Proxy verwenden, falls der Proxy `https` meldet.
- **Wenn Sie eine dieser Änderungen rückgängig machen,** bleiben alle angemeldet.
- **Ohne `public_url`:** Der Hub bildet seine Links aus der ersten TCP-Adresse in `listen`. Bei `:4327`, `0.0.0.0:4327` und `[::]:4327` ist der Host `localhost`. Das Schema ist `https`, wenn `secure_cookies` auf `true` steht oder wenn ein vertrauenswürdiger Proxy für die Anfrage `https` meldet. Eine Ausnahme sind die Adressen, die ein `leapmux`-Befehl für eine Anmeldung, eine [erhöhte Berechtigung](/docs/security/authentication/#elevation-on-the-command-line) oder einen neuen Worker ausgibt: In ihnen steht der Host, über den der Befehl den Hub erreicht hat.
- **In `solo`:** Die Einstellungen `signup_enabled`, `smtp`, `mail_limits`, `captcha.*`, `rate_limit.captcha`, `rate_limit.elevation`, `rate_limit.email_change` und `rate_limit.worker_approval` gibt es nicht, weil es nur ein Konto und keine E-Mails gibt.

### E-Mail-Einstellungen {#email-settings}

| Schlüssel der Einstellung | Feld | Standardwert | Regeln |
| --- | --- | --- | --- |
| `smtp` | `host` | *(leer)* | Der Name des Mailservers. |
| `smtp` | `port` | `587` | Von `1` bis `65535`. |
| `smtp` | `from_address` | *(leer)* | Der Absender jeder E-Mail. |
| `smtp` | `username` | *(leer)* | |
| `smtp` | `password` | *(leer)* | Ein Secret. |
| `smtp` | `tls_mode` | `starttls` | `starttls`, `implicit` (Port 465) oder `none`. |
| `mail_limits` | `failure_cooldown_seconds` | `10` | Von `0` bis `60`. So lange wartet das Konto nach einer fehlgeschlagenen E-Mail auf die nächste. |
| `mail_limits` | `recipient_max` | `10` | Von `0` bis `1000` E-Mails an eine Adresse im Zeitraum. `0` bedeutet kein Limit. |
| `mail_limits` | `recipient_window_seconds` | `3600` | Von `60` bis `86400`. |

- **Der E-Mail-Versand ist aktiviert, wenn sowohl `host` als auch `from_address` einen Wert haben.** Ab diesem Zeitpunkt muss jeder Benutzer, der kein Administrator ist, eine E-Mail-Adresse bestätigen. Das gilt auch für Benutzer, die sich vorher registriert haben.
- **Legen Sie das Passwort mit `set-secret` fest:** `leapmux admin settings set-secret smtp '{"password": "<password>"}'`. Der Hub verschlüsselt ein Secret, und kein Befehl zeigt es wieder an.
- **`tls_mode: none` mit einem Benutzernamen** funktioniert nur für einen Mailserver auf `localhost`. Für jeden anderen Server lehnt der Hub diese Kombination ab, weil das Passwort sonst unverschlüsselt über das Netzwerk übertragen würde.
- **`recipient_max`** zählt `alice+a@example.com` und `alice+b@example.com` als eine Adresse.

### Limits und Timeouts {#limits-and-timeouts}

| Schlüssel der Einstellung | Feld | Standardwert | Regeln |
| --- | --- | --- | --- |
| `timeouts` | `api_seconds` | `10` | Von `1` bis `86400`. Die längste Zeit für eine API-Anfrage. |
| `timeouts` | `agent_startup_seconds` | `300` | Von `1` bis `86400`. Die längste Zeit für den Start eines Agents. |
| `limits` | `max_connections_per_user` | `32` | `0` für kein Limit, sonst mindestens `4`. Der Hub zählt die Verbindungen für Video getrennt und mit demselben Limit. |
| `limits` | `max_workers_per_user` | `64` | `0` für kein Limit. |
| `max_message_size_bytes` | | `16777216` (16 MiB) | Von `65511` bis `67108864` (64 MiB). Wird nach einem Neustart wirksam. |
| `queue_budget` | `relay_bytes` | `0` | `0` für automatisch, sonst von 4 MiB bis 8 GiB. Wird nach einem Neustart wirksam. |
| `queue_budget` | `worker_bytes` | `0` | `0` für automatisch, sonst von 4 MiB bis 8 GiB. Wird nach einem Neustart wirksam. |
| `queue_budget` | `userevents_bytes` | `0` | `0` für automatisch, sonst von etwa 32 MiB bis 8 GiB. Wird nach einem Neustart wirksam. |

`agent_startup_seconds` gilt nur für den Worker von `solo` und `dev`, und zwar ab dem nächsten Start dieses Workers. Ein eigenständiger Worker verwendet seine eigene Option `agent_startup_timeout`.

Der Abschnitt [Limits pro Benutzer](/docs/self-hosting/configuration/#limits-for-each-user) erklärt, was als Verbindung zählt.

### Arbeitsspeicher für langsame Verbindungen {#memory-for-slow-connections}

Der Hub hält Daten im Arbeitsspeicher, während ein Client sie langsam liest. Jede Art von Verbindung hat eine eigene Menge Arbeitsspeicher, damit eine Art keine andere blockieren kann. Die Einstellung `queue_budget` ändert drei dieser Mengen. Wenn ein Feld den Wert `0` hat, ist seine Menge ein Anteil des Arbeitsspeichers, den der Hub verwenden kann:

| Feld | Verbindungen | Anteil bei `0` | Wenn der Arbeitsspeicher voll ist |
| --- | --- | --- | --- |
| `relay_bytes` | Web-App und Desktop-App | 9,375 % | Der Hub schließt den Kanal mit den meisten wartenden Daten. Der Client öffnet ihn wieder. |
| `worker_bytes` | Worker | 6,25 % | Der Hub schließt den Kanal mit den meisten wartenden Daten. Der Client öffnet ihn wieder. |
| `userevents_bytes` | Live-Aktualisierungen von Workspaces und Tabs | 6,25 % | Der Hub schließt die Verbindung, die die Aktualisierung nicht aufnehmen kann. Der Client verbindet sich erneut und erhält den vollständigen Zustand. |
| Kein Feld | Video von Browser-Tabs und Computer-Tabs, an die Web-App und die Desktop-App | 3,125 % und mindestens 32 MiB | Der Hub schließt den Kanal mit den meisten wartenden Daten. Der Client öffnet ihn wieder. |
| Kein Feld | Anfragen für dieses Video, an Worker | Immer 4 MiB | Der Hub schließt den Kanal mit den meisten wartenden Daten. Der Client öffnet ihn wieder. |

Zusammen betragen diese Mengen etwa 25 % des Arbeitsspeichers. Bei weniger als 1 GiB Arbeitsspeicher machen sie einen größeren Teil aus, weil jede Art von Verbindung eine Mindestmenge benötigt. Der Hub verwendet diesen Arbeitsspeicher nur, solange Daten warten. Jeder Anteil beträgt höchstens 8 GiB. Als verfügbaren Arbeitsspeicher nimmt der Hub den Wert der Variablen `GOMEMLIMIT`. Wenn sie nicht gesetzt ist, nimmt er das Limit seines Containers und andernfalls den Arbeitsspeicher des Rechners. Er schreibt die Mengen bei jedem Start in sein Log.

Ändern Sie einen Wert nur, wenn das [Log des Hubs](/docs/self-hosting/services/#check-status-and-logs) Ihnen einen Grund dafür gibt:

- **Viele Zeilen mit `"reason":"pool_pressure"`:** Es gibt zu viele Verbindungen für den Arbeitsspeicher. Das Feld `endpoint` nennt die Art der Verbindung. Erhöhen Sie `relay_bytes` bei `"endpoint":"channel"` und `worker_bytes` bei `"endpoint":"worker"`. Keine Einstellung ändert die Menge für `channel-media` und `worker-media`. Geben Sie dem Hub für `channel-media` mehr als 1 GiB Arbeitsspeicher. Die Menge für `worker-media` beträgt immer 4 MiB.
- **Viele Zeilen mit `userevents: shared queue memory is full` oder `"limit":"bytes"`:** Der Arbeitsspeicher für Live-Aktualisierungen ist zu klein. Erhöhen Sie `userevents_bytes`.
- **Viele Zeilen mit `"reason":"over_budget"` oder `"limit":"frames"`:** Ein Client liest langsamer, als seine Daten eintreffen, zum Beispiel während ein Terminal eine große Datei ausgibt. Mehr Arbeitsspeicher hilft dann nicht lange.

```bash
leapmux admin settings set queue_budget '{"relay_bytes": 1073741824}'
leapmux daemon hub restart
```

Bei einem Konto mit sehr vielen Workspaces und Tabs kann der Zustand zu groß sein, um ihn zu senden. Das Limit beträgt 16 MiB, und keine Einstellung ändert es. Der Hub lehnt die Verbindung dann ab. Schließen Sie Tabs und löschen Sie Workspaces dieses Kontos.

### Ratenlimits {#rate-limits}

Ändern Sie ein Ratenlimit mit `leapmux admin rate-limit set <operation>`, zum Beispiel `leapmux admin rate-limit set elevation --max-attempts 5 --window 900`.

| Schlüssel der Einstellung | Was gezählt wird | Gezählt pro | Standardwert |
| --- | --- | --- | --- |
| `rate_limit.login_anonymous` | Anmeldungen mit einem falschen Passwort | Client-Adresse | 10 in 15 Minuten |
| `rate_limit.captcha` | Captchas, die reCAPTCHA v3 oder Turnstile ablehnt | Client-Adresse | 20 in 15 Minuten |
| `rate_limit.elevation` | Fehlgeschlagene Versuche, vor einer sicherheitsrelevanten Änderung die eigene Identität nachzuweisen | Benutzer | 5 in 15 Minuten |
| `rate_limit.email_change` | Anfragen, die eine E-Mail an eine neue Adresse senden | Benutzer | 6 in 15 Minuten |
| `rate_limit.oauth_anonymous` | Anfragen an die OAuth-Endpunkte ohne Anmeldung | Client-Adresse | 600 in 10 Minuten |
| `rate_limit.solo_password_setup` | Versuche, das erste Passwort festzulegen (nur `solo`) | Client-Adresse | 10 in 15 Minuten |
| `rate_limit.worker_registration` | Rechner, die einen Code für die Registrierung als Worker anfordern | Client-Adresse | 30 in 10 Minuten |
| `rate_limit.worker_approval` | Falsche Codes in **Register Worker** | Benutzer | 10 in 15 Minuten |

Jede dieser Einstellungen hat die Felder `enabled` (`true` oder `false`), `max_attempts` (von `1` bis `1000`) und `window_seconds` (von `60` bis `86400`). Ein richtiges Passwort entfernt nur die falschen Passwörter desselben Benutzernamens aus dem Zähler von `rate_limit.login_anonymous`.

Hinter einem Proxy haben alle Benutzer die Adresse des Proxys, bis Sie `trusted_proxy_ranges` festlegen. Bis dahin teilen sie sich ein Limit.

### Captcha-Einstellungen {#captcha-settings}

Ein Captcha schützt die Anmeldung, die Registrierung und die Wiederherstellung eines Kontos vor Skripten. Ändern Sie es mit [`leapmux admin captcha`](/docs/self-hosting/admin-cli/) oder unter **Preferences → Administration**.

| Schlüssel der Einstellung | Feld | Standardwert | Regeln |
| --- | --- | --- | --- |
| `captcha.enabled` | | `true` | |
| `captcha.selected` | | `altcha` | `altcha`, `recaptcha_v3` oder `turnstile`. |
| `captcha.altcha` | `algorithm` | `PBKDF2/SHA-256` | `PBKDF2/SHA-256`, `PBKDF2/SHA-384`, `PBKDF2/SHA-512`, `SHA-256`, `SHA-384`, `SHA-512`, `SCRYPT` oder `ARGON2ID`. |
| `captcha.altcha` | `cost` | `10000` | Höchstens `1000000`. Die Grenzwerte hängen vom Algorithmus ab. |
| `captcha.altcha` | `memory_cost` | `0` | Nur für `SCRYPT` und `ARGON2ID`. |
| `captcha.altcha` | `parallelism` | `0` | Höchstens `8`. Nur für `SCRYPT` und `ARGON2ID`. |
| `captcha.altcha` | `challenge_expiry_seconds` | `1200` | Von `60` bis `86400`. |
| `captcha.altcha` | `hmac_key` | *(leer)* | Ein Secret. Der Hub erstellt diesen Schlüssel selbst und signiert damit jedes Captcha. Legen Sie ihn deshalb nicht fest. |
| `captcha.recaptcha_v3` | `site_key` | *(leer)* | |
| `captcha.recaptcha_v3` | `secret_key` | *(leer)* | Ein Secret. |
| `captcha.recaptcha_v3` | `min_score` | `0.5` | Größer als `0` und höchstens `1`. |
| `captcha.turnstile` | `site_key` | *(leer)* | |
| `captcha.turnstile` | `secret_key` | *(leer)* | Ein Secret. |

- **ALTCHA** ist Teil von LeapMux und kontaktiert keinen anderen Server. Es benötigt eine Seite mit HTTPS. Der Hub verwendet es deshalb nur, wenn `public_url` eine HTTPS-Adresse ist, die andere Rechner erreichen können, oder wenn `public_url` leer ist und `secure_cookies` auf `true` steht. In jedem anderen Fall akzeptiert der Hub eine Anmeldung ohne Captcha und schreibt eine Warnung in sein Log.
- **reCAPTCHA v3 und Turnstile** benötigen einen Site-Key und ein Secret, bevor Sie sie auswählen können. Der Hub fragt bei jedem Versuch Google oder Cloudflare. Wenn der ausgewählte Dienst innerhalb von 15 Minuten 20 Captchas von einer Adresse ablehnt, lehnt der Hub bis zum Ende der 15 Minuten jeden weiteren Versuch von dieser Adresse ab, auch einen richtigen. Den Dienst fragt er dabei nicht. Ein Skript kann Ihr Kontingent dort also nicht aufbrauchen. `rate_limit.captcha` ändert dieses Limit.

## Worker-Konfiguration {#worker-configuration}

Die ersten drei Spalten gelten für einen eigenständigen Worker (`leapmux daemon worker`). Die Spalte „In solo und dev“ gibt an, ob der [Worker von `solo` und `dev`](#the-worker-of-solo-and-dev) dieselbe Option annimmt oder was Sie stattdessen verwenden.

Die Adresse des Hubs ist keine Option. `leapmux daemon worker register` speichert sie. Siehe [Adressen für `--hub`](/docs/self-hosting/managing-workers/#addresses-for---hub).

### Worker-Optionen {#worker-options}

| Konfigurationsschlüssel | Befehlszeilenoption | Standardwert | In solo und dev | Bedeutung |
| --- | --- | --- | --- | --- |
| `name` | `--name` | Der Hostname | Nein | Der Name in der Liste **Workers**, bis der Worker einen gespeicherten Namen hat. |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/worker` | Serveroption | Das Verzeichnis für die Zugangsdaten, die Datenbank und die Sperrdateien. |
| `log_level` | `--log-level` | `info` | Serveroption | `debug`, `info`, `warn` oder `error`. |
| `use_login_shell` | `--use-login-shell` | `true` | Ja | Startet jeden Agent in Ihrer Login-Shell, damit er die Umgebung dieser Shell erhält. |
| `ssh_enabled` | `--ssh-enabled` | `true` | Immer aktiviert | Erlaubt Benutzern, sich [über diesen Worker per SSH](/docs/self-hosting/managing-workers/#control-ssh-connections) mit anderen Rechnern zu verbinden. |
| `accept_worker_calls` | `--accept-worker-calls` | `true` | Ja | Erlaubt den Agents und Terminals auf Ihren anderen Workern, diesen Worker zu verwenden. Siehe [Zugriffe von Ihren anderen Workern ablehnen](/docs/self-hosting/managing-workers/#refuse-your-other-workers). |
| `encryption_mode` | `--encryption-mode` | `post-quantum` | Ja | Der Modus der [Ende-zu-Ende-Verschlüsselung](/docs/security/cryptography/). Es gibt nur einen Modus. |

`register --name` und das Umbenennen in der App speichern einen Namen. Danach ignoriert der Worker `name`, `--name` und `LEAPMUX_WORKER_NAME`.

### Optionen für den Modellkatalog {#model-catalog-options}

Der Modellkatalog enthält die Preise und die Kontextfenster der Modelle. LeapMux [schätzt damit die Kosten](/docs/agents/usage/#understand-the-cost) und zeigt, wie voll ein Kontext ist.

| Konfigurationsschlüssel | Befehlszeilenoption | Standardwert | In solo und dev | Bedeutung |
| --- | --- | --- | --- | --- |
| `model_catalog_refresh` | `--model-catalog-refresh` | `true` | Ja | Lädt einmal am Tag den neuesten Katalog herunter. Mit `false` verwendet der Worker den Katalog, der mit seiner Version von LeapMux geliefert wurde. |
| `model_catalog_url` | `--model-catalog-url` | `https://leapmux.dev/models/model-catalog.json.gz` | Ja | Die Adresse des Katalogs, zum Beispiel die einer Kopie auf Ihrem eigenen Server. |

### Browseroptionen {#browser-options}

Diese Optionen steuern den Browser der Browser-Tabs. Die Seite [Browser auf einem Worker](/docs/self-hosting/worker-browser/) erklärt sie.

| Konfigurationsschlüssel | Befehlszeilenoption | Standardwert | In solo und dev | Bedeutung |
| --- | --- | --- | --- | --- |
| `browser_enabled` | `--browser-enabled` | `true` | Ja | Erlaubt Browser-Tabs auf diesem Worker. |
| `browser_executable` | `--browser-executable` | *(leer)* | Ja | Der Browser, den der Worker ausführt. Ohne einen Wert führt der Worker seine eigene Kopie von Chrome for Testing aus. |
| `browser_download` | `--browser-download` | `true` | Ja | Lädt Chrome for Testing herunter, wenn der Worker noch keine Kopie davon hat. |
| `browser_idle_timeout` | `--browser-idle-timeout` | `15m` | Ja, aber nicht `0` | Stoppt den Browser, wenn so lange niemand einen Browser-Tab verwendet. `0` steht für den Standardwert. |
| `browser_max_sessions` | `--browser-max-sessions` | `16` | Ja | Die höchste Anzahl von Browser-Tabs. Ein Tab zählt von seiner ersten Verwendung nach einem Start des Workers bis zum Schließen, auch wenn sein Browser gestoppt ist. `0` steht für 16. |
| `browser_no_sandbox` | `--browser-no-sandbox` | `false` | Ja | Führt den Browser ohne seine Sandbox aus. Eine schädliche Seite kann dann Befehle unter dem Konto des Workers ausführen. |
| `browser_window` | `--browser-window` | `auto` | Ja | Bietet für jede Seite ein Fenster auf dem Bildschirm eines Macs an: `auto`, `on` oder `off`. `auto` bedeutet `on` in `solo` und `dev` und `off` für einen eigenständigen Worker. |

### Optionen für Timeouts und Limits {#timeout-and-limit-options}

| Konfigurationsschlüssel | Befehlszeilenoption | Standardwert | In solo und dev | Bedeutung |
| --- | --- | --- | --- | --- |
| `agent_startup_timeout` | `--agent-startup-timeout` | `5m` | Hub-Einstellung `timeouts` | Die längste Zeit für den Start eines Agents. `0` steht für den Standardwert. |
| `api_timeout` | `--api-timeout` | `10s` | Hub-Einstellung `timeouts` | Die längste Wartezeit auf die Antwort eines Agents auf eine einzelne Anfrage. `0` steht für den Standardwert. |
| `agent_startup_concurrency` | `--agent-startup-concurrency` | `0` | Ja | Wie viele Agents nach einem Neustart des Workers gleichzeitig starten. `0` steht für 4 oder die Anzahl der CPUs, wenn diese niedriger ist. |
| `max_message_size` | `--max-message-size` | `0` | Hub-Einstellung `max_message_size_bytes` | Die größte Nachricht in Bytes, von `65511` bis `67108864`. `0` steht für 16 MiB. Es gilt der niedrigere Wert von Hub und Worker. |
| `max_incomplete_chunked` | `--max-incomplete-chunked` | `0` | Ja | Wie viele große Nachrichten ein Kanal gleichzeitig in Teilen empfangen kann. `0` steht für 4. LeapMux sendet immer nur eine auf einmal, Sie müssen den Wert also nicht ändern. |

### SQLite-Optionen des Workers {#worker-sqlite-options}

Ein Worker speichert die Unterhaltungen und die Ausgabe der Terminals in `<data_dir>/worker.db`. In `solo` und `dev` verwenden der Hub und sein Worker beide die Optionen `storage.sqlite.*`.

| Konfigurationsschlüssel | Befehlszeilenoption | Standardwert | In solo und dev | Bedeutung |
| --- | --- | --- | --- | --- |
| `db_max_conns` | `--db-max-conns` | `4` | `storage.sqlite.max_conns` | Die höchste Anzahl offener Datenbankverbindungen. |
| `db_cache_size` | `--db-cache-size` | `0` | `storage.sqlite.cache_size` | Der Seiten-Cache von SQLite. Ein positiver Wert ist eine Anzahl von Seiten. Ein negativer Wert ist in KiB angegeben, `-65536` sind also 64 MiB. `0` steht für den Standardwert von SQLite. |
| `db_mmap_size` | `--db-mmap-size` | `0` | `storage.sqlite.mmap_size` | Die Größe von Memory-Mapped I/O in SQLite, in Bytes. `0` deaktiviert diese Funktion. |

## Datenbank-Backends {#storage-backends}

Mit diesen Optionen wählen Sie die Datenbank des Hubs aus und optimieren sie. Der Abschnitt [Eine Datenbank wählen](/docs/self-hosting/configuration/#choose-a-database) vergleicht die Backends.

- **In `hub`:** Zu jedem Schlüssel gibt es eine Befehlszeilenoption. Ersetzen Sie jeden Punkt und jeden Unterstrich durch einen Bindestrich: `storage.postgres.max_conns` wird zu `--storage-postgres-max-conns`.
- **In `solo` und `dev`:** Es gibt nur `--storage-sqlite-max-conns`, `--storage-sqlite-cache-size` und `--storage-sqlite-mmap-size`. Legen Sie jeden anderen Schlüssel in der Konfigurationsdatei fest.
- **Umgebungsvariablen:** Keine. LeapMux ignoriert eine Variable wie `LEAPMUX_HUB_STORAGE_TYPE`.

### Backend {#backend}

| Konfigurationsschlüssel | Befehlszeilenoption | Standardwert | Bedeutung |
| --- | --- | --- | --- |
| `storage.type` | `--storage-type` | `sqlite` | `sqlite`, `postgres`, `mysql`, `cockroachdb`, `yugabytedb` oder `tidb`. |

### SQLite (Standard) {#sqlite-default}

| Konfigurationsschlüssel | Befehlszeilenoption | Standardwert | Bedeutung |
| --- | --- | --- | --- |
| `storage.sqlite.path` | `--storage-sqlite-path` | `{data_dir}/hub.db` | Die Datenbankdatei. Verwenden Sie einen absoluten Pfad. |
| `storage.sqlite.max_conns` | `--storage-sqlite-max-conns` | `4` | Die höchste Anzahl offener Verbindungen. |
| `storage.sqlite.cache_size` | `--storage-sqlite-cache-size` | `0` | Der Seiten-Cache. Ein positiver Wert ist eine Anzahl von Seiten, und ein negativer Wert ist in KiB angegeben. `0` steht für den Standardwert von SQLite, etwa 2 MiB. |
| `storage.sqlite.mmap_size` | `--storage-sqlite-mmap-size` | `0` | Die Größe von Memory-Mapped I/O, in Bytes. `0` deaktiviert diese Funktion. |

Während der Hub läuft, gehören auch die Dateien `hub.db-wal` und `hub.db-shm` im selben Verzeichnis zur Datenbank. Lesen Sie die Seite [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/), bevor Sie eine Datenbank kopieren.

### PostgreSQL, CockroachDB und YugabyteDB {#postgresql-cockroachdb-and-yugabytedb}

In den Schlüsseln und den Befehlszeilenoptionen steht `<name>` für `postgres`, `cockroachdb` oder `yugabytedb`.

| Konfigurationsschlüssel (`storage.<name>.*`) | Standardwert | Bedeutung |
| --- | --- | --- |
| `dsn` | *(erforderlich)* | Die Adresse der Datenbank, zum Beispiel `postgres://user:pass@host:5432/db?sslmode=require`. |
| `max_conns` | `25` | Die höchste Anzahl offener Verbindungen. |
| `min_conns` | `5` | Die Anzahl der Verbindungen, die ohne Nutzung offen bleiben. |
| `conn_max_lifetime` | `1h` | Die längste Lebensdauer einer Verbindung. |
| `max_conn_idle_time` | `5m` | Die längste Zeit, die eine Verbindung ohne Nutzung offen bleibt. |
| `health_check_period` | `30s` | Die Zeit zwischen zwei Prüfungen der Verbindungen. |

Bei den drei Zeitspannen steht `0` für den Standardwert des Datenbanktreibers.

### MySQL und TiDB {#mysql-and-tidb}

In den Schlüsseln und den Befehlszeilenoptionen steht `<name>` für `mysql` oder `tidb`.

| Konfigurationsschlüssel (`storage.<name>.*`) | Standardwert | Bedeutung |
| --- | --- | --- |
| `dsn` | *(erforderlich)* | Die Adresse der Datenbank, zum Beispiel `leapmux:secret@tcp(db.internal:3306)/leapmux?tls=true`. |
| `max_conns` | `25` | Die höchste Anzahl offener Verbindungen. |
| `max_idle_conns` | `5` | Die höchste Anzahl von Verbindungen, die ohne Nutzung offen bleiben. |
| `conn_max_lifetime` | `1h` | Die längste Lebensdauer einer Verbindung. |
| `conn_max_idle_time` | `5m` | Die längste Zeit, die eine Verbindung ohne Nutzung offen bleibt. |

Bei den beiden Zeitspannen steht `0` für den Standardwert des Datenbanktreibers. LeapMux legt `parseTime` und die Zeitzone UTC selbst fest. Lassen Sie beides deshalb in der Adresse weg.

**TiDB** ignoriert `CHECK`-Constraints und Fremdschlüssel, bis die globalen Variablen `tidb_enable_check_constraint` und `tidb_enable_foreign_key` auf `ON` stehen. Der Hub aktiviert beide beim Verbinden. Dafür ist die Berechtigung `SYSTEM_VARIABLES_ADMIN` erforderlich. Ohne diese Berechtigung startet der Hub, schreibt aber den Fehler `TiDB does not enforce part of the schema` in sein Log. Legen Sie in diesem Fall beide Variablen selbst auf dem Server fest.

## Health-Endpunkte {#health-endpoints}

Der Hub beantwortet `GET`- und `HEAD`-Anfragen an diese Pfade ohne Anmeldung.

| Pfad | Antwort | Verwendung |
| --- | --- | --- |
| `/livez` | `200`, solange der Prozess läuft, auch während eines Starts und während des Herunterfahrens. | Eine Liveness-Probe |
| `/readyz` | `200`, wenn der Hub Benutzer bedienen kann. `503` während eines Starts, während des Herunterfahrens und wenn die Datenbank nicht innerhalb von 2 Sekunden antwortet. | Eine Readiness-Probe, ein Load-Balancer oder eine Prüfung der Verfügbarkeit |
| `/version` | Die Version und der Build des Hubs als JSON. | Eine Prüfung nach einer Aktualisierung |

Mit den [Proxy-Beispielen](/docs/self-hosting/reverse-proxy/) sind auch diese Pfade aus dem Internet erreichbar. Die Pfade zeigen nur den Zustand und die Version des Hubs.

## Verwandte Seiten {#related}

- [Konfiguration](/docs/self-hosting/configuration/): welcher Wert gilt und wie Sie Adressen, eine Datenbank und Limits wählen.
- [Einen laufenden Hub verwalten](/docs/self-hosting/admin-cli/): die Befehle, mit denen Sie die Hub-Einstellungen ändern.
- [CLI-Referenz](/docs/reference/cli-reference/): die Variablen des Befehls `leapmux` und die Speicherorte aller Dateien.
