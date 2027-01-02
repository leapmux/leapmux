---
title: "CLI-Referenz"
description: "Was für jeden leapmux-Befehl gilt: Kurznamen, globale Optionen, Exit-Codes, die Auswahl des Hubs, Umgebungsvariablen und die Dateien, die er verwendet."
type: docs
weight: 1
source_blob: eb06dcf7f41f56d0bc77cb9f7e49a2f67bee67e5
---

Diese Seite führt die Fakten auf, die für alle `leapmux`-Befehle gelten. Die Argumente und Optionen eines einzelnen Befehls finden Sie in der [Befehlsreferenz](/docs/reference/commands/). Um den Befehl kennenzulernen, beginnen Sie mit der Seite [Die Befehlszeile verwenden](/docs/cli/cli-guide/).

## Befehlsgruppen der obersten Ebene und globale Optionen {#top-level-command-groups-and-global-flags}

`leapmux --help` zeigt dieselben Gruppen:

| Gruppe | Befehle | Referenz |
|---|---|---|
| Daily Work | `tree`, `digest`, `search`, `show`, `workspace`, `section`, `tab`, `agent`, `artifact`, `terminal`, `browser`, `computer`, `events`, `notify`, `notification`, `usage`, `memory`, `role`, `automation` | [Workspaces und Tabs](/docs/reference/commands/workspaces-and-tabs/), [Suche](/docs/reference/commands/search/), [Agents](/docs/reference/commands/agents/), [Artefakte](/docs/reference/commands/artifacts/), [Terminals](/docs/reference/commands/terminals/), [Browser](/docs/reference/commands/browser/), [Computer](/docs/reference/commands/computer/), [Ereignisse](/docs/reference/commands/workers-and-events/), [Nutzung](/docs/reference/commands/usage/), [Gemeinsames Gedächtnis und Rollen](/docs/reference/commands/memory/), [Automatisierungen](/docs/reference/commands/automations/) |
| Files & Git | `file`, `git`, `worktree` | [Git und Dateien](/docs/reference/commands/git-and-files/) |
| Layout & Windows | `tile`, `window`, `layout` | [Layout und Fenster](/docs/reference/commands/layout-and-windows/) |
| Fleet & Auth | `whoami`, `doctor`, `auth`, `context`, `settings`, `worker`, `ssh`, `tunnel`, `setup` | [Anmeldung und Sitzung](/docs/reference/commands/auth-and-session/), [Worker](/docs/reference/commands/workers-and-events/), [Entwicklertools](/docs/reference/commands/devtools/) |
| Admin & Recovery | `admin`, `rpc`, `recover` | [Verwaltung](/docs/reference/commands/admin/), [rpc](/docs/reference/commands/auth-and-session/), [recover](/docs/reference/commands/recover/) |
| Meta | `guide`, `skill`, `version`, `commands`, `completion`, `help` | [Entwicklertools](/docs/reference/commands/devtools/) |
| Local Daemon | `daemon`, `up`, `down` | [Daemon](/docs/reference/commands/daemon/) |

`up` ist die Kurzform von `daemon solo start`, und `down` ist die Kurzform von `daemon solo stop`. `rpc` ruft eine Prozedur des Hubs oder eines Workers auf, für die es keinen eigenen Befehl gibt. Dieser Befehl führt keine der [Schutzprüfungen](/docs/cli/cli-guide/#what-a-command-refuses) der anderen Befehle aus.

Ein Programm kann dieselben Informationen lesen: `leapmux commands [prefix] --json` gibt jeden Befehl mit seinen Argumenten, Optionen und Beispielen aus. `--compact` lässt die Beschreibungen, die Beispiele und die optionalen Befehlszeilenoptionen weg. `leapmux guide` gibt eine Anleitung für Coding-Agents aus.

### Globale Optionen {#global-flags}

| Option | Standardwert | Wirkung |
|---|---|---|
| `--hub <url>` | Siehe [Reihenfolge bei der Auswahl des Hubs](#hub-resolution-order) | Verwendet diesen Hub |
| `--ssh <target>` | Keiner | Verwendet diesen Rechner [über SSH](/docs/cli/remote-commands/): einen gespeicherten Host, einen Host aus `~/.ssh/config`, `user@host[:port]` oder `ssh://…` |
| `--via-worker <worker>` | Vom Befehl gewählt | Wählt den Worker aus, der `ssh` ausführt |
| `--json` | Aus | Gibt für jedes Ergebnis eine Zeile JSON aus |
| `--format <format>` | `text` | `text`, `json`, `ndjson` oder `tsv` |
| `-q`, `--quiet` | Aus | Gibt nur die IDs aus, eine pro Zeile |
| `--fields <names>` | Alle | Gibt nur diese Spalten oder Felder aus. Trennen Sie mehrere Namen durch Kommas. |
| `--no-header` | Aus | Lässt die Kopfzeile einer Tabelle weg |
| `-w`, `--wide` | Aus | Gibt vollständige IDs und lange Werte aus |
| `--color <when>` | `auto` | `auto`, `always` oder `never` |
| `-v`, `--version` | | Gibt die Version des Programms aus. Nur `leapmux` selbst nimmt diese Option an. |

Kombinieren Sie `--quiet` nicht mit `--json` oder `--format`. Einige wenige Befehle lehnen manche dieser Optionen ab. Die [Befehlsreferenz](/docs/reference/commands/) führt sie auf.

`leapmux version` gibt auch die Version des Hubs und des Workers aus.

### Kurznamen {#short-names}

Diese Namen bleiben gleich, ein Skript kann sie also verwenden. Ein Name, den Sie selbst abkürzen, zum Beispiel `works` für `workspace`, kann in einer späteren Version zu zwei Befehlen passen.

| Kurzname | Befehl |
|---|---|
| `lmx` | `leapmux` |
| `ag`, `term`, `br`, `cu` | `agent`, `terminal`, `browser`, `computer` |
| `ws`, `wt`, `wk`, `win` | `workspace`, `worktree`, `worker`, `window` |
| `ev`, `notif`, `tun`, `ctx` | `events`, `notification`, `tunnel`, `context` |
| `pref`, `prefs`, `skills` | `settings`, `settings`, `skill` |
| `overview`, `ps` | `tree` |
| `ls`, `mv`, `cat` | `list`, `move`, `read` |
| `rm` | `close`, `delete` oder `remove`, je nachdem, welchen dieser Befehle die Gruppe hat |
| `new` | `create` |
| `agent req`, `agent msg`, `agent q` | `agent requests`, `agent messages`, `agent queue` |
| `file grep`, `file find` | `file search`, `file glob` |
| `tunnel fwd`, `tunnel nc` | `tunnel forward`, `tunnel connect` |

### Zeitspannen {#durations}

Eine Option wie `--timeout` nimmt `ms`, `s`, `m` und `h` an, zum Beispiel `90s` oder `1h30m`. Die `daemon`-Befehle und die Konfigurationsdateien nehmen auch `d` und `w` an, und dort bedeutet eine Zahl ohne Einheit Sekunden.

## Exit-Codes {#exit-codes}

Jeder Befehl verwendet diese Exit-Codes. Mit `--json` gibt ein fehlgeschlagener Befehl `{"error": …}` auf der Standardausgabe aus, mit den Feldern `code`, `message`, `hints` und `retryable`.

| Exit-Code | `code` im Fehler | Bedeutung | Was zu tun ist |
|---|---|---|---|
| 0 | | Erfolg | Fahren Sie fort. |
| 1 | `invalid_argument`, `conflict`, `internal`, `version_mismatch` | Der Hub, der Worker oder eine Prüfung hat die Anfrage abgelehnt, oder dort ist etwas fehlgeschlagen. | Lesen Sie die Meldung. Sehen Sie sich bei `conflict` den aktuellen Zustand an. Auch eine `--request-id` mit einer anderen Nachricht ergibt `conflict`. |
| 2 | `usage` | Die Befehlszeile ist falsch, oder eine erforderliche Auswahl fehlt. LeapMux hat nichts gesendet. | Korrigieren Sie den Befehl. |
| 3 | `not_logged_in`, `permission_denied` | Keine gültige Anmeldung oder eine fehlende Berechtigung | Melden Sie sich erneut an oder verwenden Sie ein Token mit mehr Berechtigungen. |
| 4 | `not_found`, `ambiguous_target` | Kein Objekt passt, oder mehr als eines. | Verwenden Sie die ID. |
| 5 | `self_target_refused`, `tab_busy_refused` | Der Befehl würde seinen eigenen Tab schließen oder laufende Arbeit stoppen. | Warten Sie oder übergeben Sie die Option, die die Meldung nennt. |
| 5 | `agent_waiting` | Der Agent wartet auf eine Antwort, deshalb wurde Ihre Nachricht nicht gesendet. | Führen Sie `leapmux agent requests` aus. |
| 5 | `browser_refused` | Der Worker hat einen `browser`-Befehl abgelehnt. | Lesen Sie den Grund in der Meldung. |
| 5 | `computer_refused` | Der Worker hat einen `computer`-Befehl abgelehnt. | Lesen Sie den Grund in der Meldung. |
| 5 | `conflict` | `git branch delete` oder `worktree remove`: Das Löschen würde Commits oder nicht committete Änderungen vernichten. | Behalten Sie die Arbeit, oder prüfen Sie sie und übergeben Sie `--force`. |
| 5 | `conflict` | `file put` oder `file get`: Das Ziel existiert. `worker exec`: Die Statusdatei existiert. `worktree preview` oder `verify`: Ein Checkout hat sich geändert, oder `--allow-transfer` fehlt. `worktree overlap --fail-on conflict`: Der Befehl konnte nicht jeden Merge testen. `worktree forget`: Der Lauf kann noch aktiv sein. | Wählen Sie eine andere Datei oder treffen Sie die in der Meldung verlangte Entscheidung. |
| 6 | `timeout`, `not_found`, `conflict` oder kein Fehler | Das Warten endete, bevor die Bedingung erfüllt war. Bei `not_found` wurde der Tab geschlossen, oder jemand hat die Nachricht entfernt. Bei `conflict` hat keine Antwort zum Schema gepasst. | Sehen Sie sich den Agent oder das Terminal an. |
| 7 | `worker_offline`, `unavailable` | Der Hub oder der Worker ist gerade nicht verfügbar. `retryable` ist `true`. | Versuchen Sie es später erneut. |
| 7 | | `worktree overlap`, `verify` oder `cancel`: Das Ergebnis umfasst nicht jeden Checkout oder Rechner. | Sehen Sie sich im Ergebnis an, was abgedeckt ist. |
| 8 | | Nur `daemon <mode> status`: Der Dienst ist gestoppt. | |
| 130 | | Sie haben `Ctrl+C` gedrückt. `leapmux events` endet in diesem Fall mit Exit-Code 0. | |

Zwei Befehle geben andere Codes zurück:

- `worker exec` endet mit dem Code des ausgeführten Programms. Mit `--json` endet der Befehl mit Exit-Code 1, wenn das Programm mit einem Fehler endet.
- `daemon <mode> status` endet mit Exit-Code 0, wenn der Dienst läuft, auch wenn ein Worker gerade keine Verbindung zu seinem Hub hat. Der Befehl endet mit Exit-Code 1, wenn der Dienst fehlgeschlagen ist oder nicht antwortet.

Ein `browser`-Befehl endet auch mit Exit-Code 7, solange der Worker seinen Browser herunterlädt oder wenn der Worker keinen funktionierenden Browser hat.

## Reihenfolge bei der Auswahl des Hubs {#hub-resolution-order}

Ein Befehl verwendet die erste dieser Quellen, die existiert:

| Reihenfolge | Quelle | Hinweise |
|---|---|---|
| 1 | `--hub <url>` | Auch in einem Tab. `browser`, `computer`, `artifact publish`, `artifact revise`, `artifact group publish`, `artifact group revise` mit Dateien oder einem Manifest und `artifact group create` lehnen die Option dort ab, und `admin` läuft in einem Tab nicht. |
| 2 | Der Tab | `LEAPMUX_CONTROL_SOCK` verbindet einen Befehl in einem Tab mit dessen Worker. |
| 3 | `LEAPMUX_HUB` | |
| 4 | Der gespeicherte Hub | Sie speichern ihn mit `leapmux context use --hub <url>` oder `leapmux auth use <url>`. |
| 5 | Die einzige Anmeldung | Wird verwendet, wenn dieser Computer genau eine gespeicherte Anmeldung hat. |
| 6 | LeapMux auf diesem Computer | Wird nur verwendet, wenn keine Anmeldung gespeichert ist. Der Befehl sucht nach einem laufenden `solo`, dann `dev`, dann `hub`. |

Die letzte Quelle ist deaktiviert, wenn `LEAPMUX_CONTROL_CONFIG_DIR` oder `LEAPMUX_CONTROL_STATE_DIR` gesetzt ist.

Wenn nichts zutrifft, schlägt der Befehl mit „no Hub selected“ (kein Hub ausgewählt) fehl. Mit `--ssh` funktionieren viele Befehle dann [ohne einen Hub](/docs/cli/remote-commands/#without-a-hub).

## Reihenfolge bei der Auswahl des Workers {#worker-resolution-order}

Ein Befehl, der auf einem Worker läuft, verwendet den ersten dieser Werte:

1. Das Argument `<worker>`, `--worker` oder `--ssh`
2. `LEAPMUX_SSH`
3. Den Worker des Tabs
4. Den Rechner, den Sie mit `leapmux context use --ssh <host>` oder `leapmux context use --worker <worker>` gespeichert haben
5. Den einzigen Ihrer Worker, der online ist

`file put` und `file get` benötigen immer `--worker` oder `--ssh`. Wenn die Rolle bei `leapmux agent open --role <role>` eine Kontorolle ist, deren Agents alle nur einen einzigen Worker mit exaktem Namen zulassen, und weder `--worker` noch `--ssh` angegeben ist, verwendet der Befehl diesen Worker (Repository-Rollen ändern den ausgewählten Worker nicht). Ohne `--worker` oder `--ssh` fragen `agent search`, `usage` und [Befehle für die Suche nach Artefakten oder Gruppen](/docs/workspace/artifacts/#read-from-another-worker) alle Ihre Worker ab, die online sind.

## Lokale Dienste {#local-services}

`leapmux daemon <mode>` steuert LeapMux auf diesem Computer. Der Modus ist `solo`, `hub`, `worker` oder `dev`. Die Seite [Ausführungsmodi](/docs/self-hosting/run-modes/) vergleicht die Modi, und die Seite [Als Dienst ausführen](/docs/self-hosting/services/) erklärt die Schritte. Die [daemon-Befehle](/docs/reference/commands/daemon/) und die [recover-Befehle](/docs/reference/commands/recover/) haben eigene Seiten mit jeder Option.

| Befehl | Wirkung |
|---|---|
| `daemon <mode> start` | Installiert den Dienst, wenn er nicht existiert, startet ihn und wartet, bis er bereit ist |
| `daemon <mode> stop` | Stoppt den Dienst und wartet, bis er gestoppt ist |
| `daemon <mode> restart` | Stoppt ihn und startet ihn wieder als Dienst |
| `daemon <mode> status` | Gibt den Zustand, die Adresse und den letzten Fehler aus |
| `daemon <mode> logs` | Gibt das Log des letzten Starts aus. `-f` zeigt neue Zeilen fortlaufend an. |
| `daemon <mode> enable` | Installiert den Dienst für den Start bei der Anmeldung oder beim Hochfahren und startet ihn nicht |
| `daemon <mode> disable` | Entfernt den Dienst. Stoppen Sie ihn vorher. |
| `daemon <mode> run` | Führt LeapMux ohne Dienst im Vordergrund aus, für einen Container |
| `daemon worker register` | Registriert diesen Computer als Worker und startet den Worker nicht |
| `daemon worker deregister` | Entfernt die Registrierung des gestoppten Workers auf diesem Computer |
| `daemon worker cross-worker-pins` | Listet Schlüssel anderer Worker auf, die dieser Worker gespeichert hat, oder entfernt sie |
| `daemon worker browser` | Installiert und prüft den Browser für Browser-Tabs |
| `daemon worker computer` | Installiert und prüft das Programm für [Computer-Tabs](/docs/workspace/computer-setup/) und schaltet Computer Use ein oder aus |

### `status --json` {#status---json}

`leapmux daemon <mode> status --json` gibt eine Zeile `{"data": <report>}` aus. Ein Wert, der nicht verfügbar ist, lautet `null`.

| Feld | Wert |
|---|---|
| `instance_id`, `mode` | Text |
| `execution` | `service` oder `foreground` |
| `startup` | `login` oder `boot` |
| `configured` | `true`, wenn der Dienst seinen gespeicherten Einstellungen entspricht |
| `process` | `state`, `pid` und `started_at`. Der Zustand ist `starting`, `running`, `stopping`, `stopped`, `failed` oder `unresponsive`. |
| `readiness` | `starting`, `ready`, `ready_for_setup` oder `failed` |
| `url` | Die Adresse, die Sie in einem Browser öffnen können. `null` bei einem Worker, bei einem gestoppten Dienst und ohne eine TCP-Adresse |
| `registration` | `state`, `worker_id` und `hub_url`. Der Zustand ist `not_applicable`, `unregistered`, `pending`, `registered` oder `invalid`. |
| `worker_key_sha256` | Der [Digest des Schlüssels](/docs/machines/workers/#when-the-key-of-a-machine-changed) des Workers, auch für den Worker der Modi `solo` und `dev` |
| `connection` | `state` und `last_error`. Der Zustand ist `not_applicable`, `pending_setup`, `connecting`, `connected` oder `disconnected`. |
| `attempt` | Der letzte Start: `id`, `started_at`, `ended_at`, `exit_code`, `error` und `log_path` |
| `diagnostics` | Eine Liste von Auszügen aus dem Log, jeder mit `kind`, `title`, `body` und `source` |

### Drei Befehle, die einen Worker abmelden {#three-commands-that-deregister-a-worker}

| Befehl | Welcher Worker | Wo Sie ihn ausführen |
|---|---|---|
| `leapmux daemon worker deregister` | Der Worker dieses Computers | Auf diesem Computer, nachdem Sie den Worker gestoppt haben. Der Befehl löscht auch die gespeicherten Zugangsdaten und behält die Unterhaltungen. |
| `leapmux worker deregister <worker>` | Einer Ihrer Worker | Überall, mit Ihrer eigenen Anmeldung |
| `leapmux admin worker deregister <worker>` | Der Worker eines beliebigen Benutzers | Außerhalb eines Tabs, als Administrator |

## Umgebungsvariablen {#environment-variables}

### Variablen, die Sie für einen Befehl setzen {#variables-that-you-set-for-a-command}

| Variable | Wirkung |
|---|---|
| `LEAPMUX_HUB` | Der Hub, wenn kein `--hub` angegeben ist und der Befehl nicht in einem Tab läuft |
| `LEAPMUX_SSH` | Der SSH-Rechner, wenn weder `--ssh` noch `--worker` angegeben ist |
| `LEAPMUX_CONTROL_CONFIG_DIR` | Das Verzeichnis für [alle Dateien des Befehls](#files-of-the-leapmux-command): die gespeicherten Standardwerte, die Anmeldungen und die Schlüssel |
| `LEAPMUX_CONTROL_STATE_DIR` | Das Verzeichnis nur für die Anmeldungen und die Schlüssel |
| `LEAPMUX_CONTROL_NO_PROMPT` | Mit einem beliebigen Wert stellt der Befehl nie eine Frage und zeigt keine Fortschrittsanimation. Er schlägt fehl, wenn er eine Antwort benötigt. Ein Agent-Tab und `CI=true` haben dieselbe Wirkung. |
| `LEAPMUX_FOCUS_NEW` | `1` zeigt jeden neuen Tab sofort an, und `0` öffnet ihn im Hintergrund. `--focus` und `--no-focus` haben Vorrang. |
| `LEAPMUX_NO_CONTROL_HANDOFF` | Mit einem beliebigen Wert führt `leapmux` in einem Tab jeden Befehl selbst aus. Ohne diese Variable gibt eine andere Version den Befehl an die Version des Tabs weiter. |
| `NO_COLOR`, `CLICOLOR_FORCE` | Schalten Farben aus oder ein, wenn `--color` auf `auto` steht |
| `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR` | Verschieben die [Verzeichnisse von LeapMux](#files-and-directories). Jeder Wert muss ein vollständiger Pfad sein. |
| `LEAPMUX_RUNTIME_DIR` | Das Verzeichnis für Sockets. Setzen Sie einen kurzen Pfad, wenn LeapMux meldet, dass der Pfad eines Sockets zu lang ist. |

**Um ein Skript von Ihrer eigenen Anmeldung zu trennen, setzen Sie nur `LEAPMUX_CONTROL_CONFIG_DIR`, und zwar auf ein neues Verzeichnis.** `LEAPMUX_CONTROL_STATE_DIR` reicht nicht aus: Der Befehl liest dann weiterhin Ihre eigene `context.json`. Wenn Sie dort einen Hub gespeichert haben, verwendet der Befehl diesen Hub und nicht den der neuen Anmeldung.

### Variablen in einem Tab {#variables-in-a-tab}

LeapMux setzt diese Variablen in jedem Agent und in jedem Terminal. Diese Variablen sind nur zum Lesen gedacht. Setzen Sie sie nicht.

| Variable | Gesetzt in | Wert |
|---|---|---|
| `LEAPMUX_DIR` | Alle | [Der Ordner für temporäre Dateien](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir) |
| `LEAPMUX_CONTROL_SOCK` | Alle | Der Socket, mit dem sich `leapmux` verbindet |
| `LEAPMUX_CONTROL_TOKEN` | Alle | Die Zugangsdaten dieses Tabs |
| `LEAPMUX_CONTROL_USER_ID` | Alle | Ihre Benutzer-ID |
| `LEAPMUX_CONTROL_WORKER_ID` | Alle | Der Worker des Tabs |
| `LEAPMUX_CONTROL_CLI` | Alle, außer mit dem `.AppImage` | Der vollständige Pfad des `leapmux`-Programms, das zum Worker passt |
| `LEAPMUX_CONTROL_WORKING_DIR` | Alle | Der Ordner, in dem der Tab gestartet wurde |
| `LEAPMUX_CONTROL_TAB_ID`, `LEAPMUX_CONTROL_TAB_TYPE` | Alle, außer Quake-Terminals | Die ID des Tabs und `agent` oder `terminal` |
| `LEAPMUX_CONTROL_TERMINAL_ID` | Terminals | Die ID des Terminals |
| `LEAPMUX_CONTROL_AGENT_PROVIDER` | Agents | Der Agent, der auch der Standardwert für `--provider` ist |

Ein Tab erhält nie die Werte des Tabs, der ihn geöffnet hat.

### Variablen eines Workers {#variables-of-a-worker}

Ein Worker liest diese Variablen beim Start. Die Seite [Als Dienst ausführen](/docs/self-hosting/services/) zeigt, wie Sie Variablen für einen Dienst setzen.

| Variable | Wirkung |
|---|---|
| `LEAPMUX_DEFAULT_SHELL`, `LEAPMUX_SHELLS` | Wählen die [Shells von Terminal-Tabs](/docs/workspace/terminals/) aus |
| `LEAPMUX_<AGENT>_DEFAULT_MODEL` | Das Modell eines neuen Agents, wenn Sie keines wählen. `<AGENT>` ist `CLAUDE`, `CODEX`, `COPILOT`, `ANTIGRAVITY`, `GROK`, `MUSE`, `DEVIN`, `OPENCODE`, `COMMANDCODE`, `PI`, `OHMYPI`, `HERMES`, `ZCODE`, `QODER` oder `DEEPSEEK_HARNESS`. |
| `LEAPMUX_<AGENT>_DEFAULT_EFFORT` | Der Denkaufwand eines neuen Agents, wenn Sie keinen wählen, für dieselben Agents. Bei Claude Code funktioniert dies nur, wenn Sie auch ein Modell festlegen oder wählen. |
| `LEAPMUX_ZCODE_SCRIPT`, `LEAPMUX_ZCODE_NODE` | Der Pfad von `zcode.cjs` und das Node.js-Programm, das die Datei ausführt, wenn LeapMux ZCode nicht findet |
| `LEAPMUX_WORKTREE_GH_CONFIG_DIR` | Der vollständige Pfad eines Ordners mit einer Anmeldung der GitHub CLI. `leapmux worktree inspect --verbose` liest damit Pull Requests und deren Checks. Der Worker verwendet dafür keine andere GitHub-Anmeldung. |

Das Programm, das `ssh` ausführt, also ein Worker oder der Befehl `leapmux`, liest auch diese Variablen:

| Variable | Wirkung |
|---|---|
| `LEAPMUX_SSH_CONFIG` | Eine andere Datei anstelle von `~/.ssh/config` |
| `LEAPMUX_SSH_KNOWN_HOSTS` | Eine andere Datei für die bekannten Host-Schlüssel |
| `LEAPMUX_SSH_WORKER_BINARY` | Ein `leapmux`-Programm auf diesem Computer, das auf den SSH-Rechner kopiert wird |
| `LEAPMUX_RELEASES_URL` | Die HTTPS-Adresse der Release-Dateien. Der Standardwert ist `https://leapmux.dev/releases`. |
| `LEAPMUX_CHANNEL` | `default`, `stable` oder `prerelease`. Ein Entwicklungs-Build verwendet `prerelease`, und eine veröffentlichte Version verwendet `default`. |

Zu den meisten Optionen eines Hubs oder eines Workers gibt es außerdem eine Variable, die mit `LEAPMUX_HUB_` oder `LEAPMUX_WORKER_` beginnt. Zu einer Option mit einem Punkt im Namen, zum Beispiel `storage.type`, gibt es keine. Die [Konfigurationsreferenz](/docs/self-hosting/configuration-reference/) führt alle Optionen auf. Ein Container liest auch [`LEAPMUX_MODE`](/docs/self-hosting/containers/).

## Dateien und Verzeichnisse {#files-and-directories}

LeapMux speichert seine Dateien für Ihr Betriebssystemkonto unterhalb von fünf Verzeichnissen:

| Verzeichnis | macOS und Linux | Windows | `XDG_*`-Variable |
|---|---|---|---|
| Konfiguration | `~/.config/leapmux` | `%APPDATA%\leapmux` | `$XDG_CONFIG_HOME/leapmux` |
| Daten | `~/.local/share/leapmux` | `%LOCALAPPDATA%\leapmux\data` | `$XDG_DATA_HOME/leapmux` |
| Status | `~/.local/state/leapmux` | `%LOCALAPPDATA%\leapmux\state` | `$XDG_STATE_HOME/leapmux` |
| Cache | `~/.cache/leapmux` | `%LOCALAPPDATA%\leapmux\cache` | `$XDG_CACHE_HOME/leapmux` |
| Laufzeit | `/tmp/leapmux-<uid>` | Ein Verzeichnis im temporären Verzeichnis | `$XDG_RUNTIME_DIR/leapmux` |

### Dateien eines Hubs und eines Workers {#files-of-a-hub-and-a-worker}

`<mode>` ist `solo`, `hub`, `worker` oder `dev`. `<data>` ist das Datenverzeichnis des Modus. In `solo` und `dev` enthalten das Datenverzeichnis und das Statusverzeichnis jeweils ein Verzeichnis `hub` und ein Verzeichnis `worker` mit den Dateien dieser beiden Teile.

| Datei | Inhalt |
|---|---|
| `<config>/<mode>/<mode>.yaml` | Ihre Optionen. LeapMux funktioniert auch ohne diese Datei. |
| `<data>/` | Standardmäßig das Verzeichnis `<mode>` unterhalb des Datenverzeichnisses Ihres Kontos. `--data-dir` wählt ein anderes aus. |
| `<data>/hub.db` | Die Datenbank eines Hubs mit SQLite |
| `<data>/encryption.key` | Die Schlüsseldatei eines Hubs. Halten Sie sie geheim. |
| `<data>/worker.db` | Die Unterhaltungen, die Warteschlangen und die Terminals eines Workers, die Titel aller Ihrer Workspaces und das gemeinsame Gedächtnis |
| `<data>/credentials.json` | Die Registrierung eines Workers mit seinen privaten Schlüsseln. Halten Sie die Datei geheim. |
| `<data>/lifecycle/` | Sperren und der Zustand des laufenden Dienstes. Bearbeiten Sie dieses Verzeichnis nicht. |
| `<state>/<mode>/service.yaml` | Die gespeicherten Einstellungen des Dienstes |
| `<state>/<mode>/logs/` | Die Logs des aktuellen Starts und der zehn Starts davor |
| `<state>/<mode>/pending-registration.json` | Eine nicht abgeschlossene Registrierung mit privaten Schlüsseln. LeapMux löscht die Datei, wenn die Registrierung gelingt oder wenn der Hub die Registrierung ablehnt. |
| `<state>/<mode>/cross-worker-pins.json` | Die Schlüssel anderer Worker, denen dieser Worker vertraut |
| `<state>/worker-directories/` | Einträge, die angeben, wo das Datenverzeichnis jedes Workers auf diesem Computer liegt. `leapmux daemon worker computer` findet damit die Worker. |
| `<data>/hub.db.setup.lock`, `<data>/worker.db.setup.lock` | Leere Dateien. Durch sie erstellt oder aktualisiert immer nur ein Programm gleichzeitig die Datenbank. |
| `<runtime>/…/hub.sock`, `endpoints.json` | Der lokale Socket eines laufenden Dienstes und dessen Adressen |

Wenn Sie ein Datenverzeichnis außerhalb des Datenverzeichnisses Ihres Kontos auswählen, liegt der Status in `<state>/instances/<id>/`. Ein Skript muss den Status mit `status --json` lesen und nicht aus diesen Dateien.

Im Solo-Modus verwendet LeapMux Desktop die Dateien des Modus `solo`, schreibt aber [seine eigenen Logs](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) nach `<state>/desktop/logs/`.

### Dateien des Befehls `leapmux` {#files-of-the-leapmux-command}

| Datei | Inhalt |
|---|---|
| `<config>/control/context.json` | Die Werte, die `leapmux context use` speichert |
| `<config>/control/ssh-hosts.json` | Die SSH-Rechner, mit denen sich der Befehl selbst verbindet |
| `<state>/control/credentials/<hub>.json` | Ihre Anmeldung bei einem Hub. Halten Sie die Datei geheim. |
| `<state>/control/<hub>/pins.json` | Die Schlüssel der Worker, denen der Befehl vertraut |

`LEAPMUX_CONTROL_CONFIG_DIR` ersetzt beide Verzeichnisse, `<config>/control` und `<state>/control`. `LEAPMUX_CONTROL_STATE_DIR` ersetzt nur `<state>/control`, auch wenn Sie beide Variablen setzen.

### Downloads {#downloads}

`<cache>/browser/chrome/` enthält den Browser für Browser-Tabs, und `<cache>/ssh-binaries/` enthält Programme für SSH-Rechner. Sie können beide löschen. LeapMux lädt sie dann erneut herunter.

`<cache>/computer/` enthält das Programm für Computer-Tabs. Wenn Sie es löschen, installieren Sie es mit `leapmux daemon worker computer install` erneut.

Wie Sie eine Sicherung erstellen, erfahren Sie auf der Seite [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/).

## Verwandte Seiten {#related}

- [Befehlsreferenz](/docs/reference/commands/): die Argumente und Optionen jedes Befehls.
- [Konfigurationsreferenz](/docs/self-hosting/configuration-reference/): die Optionen eines Hubs und eines Workers.
- [Auf Agents, Terminals und Ereignisse warten](/docs/cli/waits-and-events/): Verwenden Sie die Exit-Codes in einem Skript.
