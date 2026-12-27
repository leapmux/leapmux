---
title: "Die Befehlszeile verwenden"
description: "Steuern Sie Agents, Terminals und Dateien aus einer Shell: Befehl leapmux einrichten, anmelden, Ziel angeben, Ausgabe lesen und Schutzprüfungen verstehen."
type: docs
weight: 1
source_blob: 0096dd35f17d705d463101d0f29fc4d5becf8c2f
---

Mit dem Befehl `leapmux` erledigen Sie in einer Shell, was Sie sonst in der App tun: Er startet Agents, sendet Nachrichten, öffnet Terminals und zeigt, was sie gerade tun. `lmx` ist ein Kurzname dafür.

## Den Befehl einrichten {#get-the-command}

| Wo Sie ihn verwenden möchten | Was zu tun ist |
| --- | --- |
| In einem Tab in LeapMux | Nichts. Der Befehl ist vorhanden und angemeldet. |
| In Ihrem eigenen Terminal, mit LeapMux Desktop unter macOS | Öffnen Sie **Preferences → Developer Tools** und aktivieren Sie **Terminal**. Siehe [Entwicklertools einrichten](/docs/cli/developer-tools/). |
| In Ihrem eigenen Terminal, mit LeapMux Desktop unter Windows oder aus dem `.deb`-Paket | Nichts. Das Installationsprogramm hat den Befehl hinzugefügt. |
| Auf jedem anderen Computer | [Installieren Sie den Befehl `leapmux`](/docs/getting-started/installation/). |

Um zu prüfen, ob Ihre Shell den Befehl findet, führen Sie `leapmux --version` aus.

Das `.AppImage` von LeapMux Desktop enthält den Befehl nicht. Daher fehlt er auch in den Tabs dieser App. Die Seite [LeapMux installieren](/docs/getting-started/installation/) zeigt, was zu tun ist.

## Anmelden {#sign-in}

Sie müssen sich nicht anmelden, wenn Sie einen Tab in LeapMux verwenden oder wenn LeapMux auf demselben Computer läuft: als LeapMux Desktop im Solo-Modus oder mit `leapmux up`.

Bei einem Hub auf einem anderen Rechner melden Sie sich einmal an. Ersetzen Sie die Adresse durch die Adresse Ihres Hubs:

```sh
leapmux auth login --hub https://hub.example.com
```

Ihr Browser öffnet sich und fordert Sie auf, den Befehl zu genehmigen. Auf einem Rechner ohne Browser fügen Sie `--device-code` hinzu. Der Befehl gibt dann eine Adresse und einen Code aus, die Sie auf einem anderen Gerät verwenden können.

- **Gültigkeitsdauer:** Jede Verwendung verlängert die Anmeldung. Sie endet, wenn sie {{< duration refresh-token >}} lang ungenutzt bleibt, und gilt insgesamt höchstens {{< duration absolute-cap >}}.
- **Umfang:** Alles, was Sie selbst tun können, außer der Verwaltung des Hubs und der Einrichtung der Entwicklertools. Um weniger zu erlauben, geben Sie die Berechtigungen einzeln an, zum Beispiel `--scope "file:read git:read"`. Die Seite [App-Autorisierung](/docs/self-hosting/app-authorization/) erklärt alle Berechtigungen.
- **Eine Anmeldung pro Hub:** Eine neue Anmeldung bei demselben Hub beendet die alte. Um beide zu behalten, setzen Sie in jedem Befehl, der die zweite Anmeldung verwendet, die Variable `LEAPMUX_CONTROL_CONFIG_DIR` auf einen neuen Ordner.
- **Mehrere Hubs:** `leapmux auth list` zeigt Ihre Anmeldungen, `leapmux auth use <url>` legt den Standard-Hub fest, und `leapmux auth logout` beendet eine Anmeldung.

Für einen Job, der ohne Sie läuft, verwenden Sie ein Token. Die Seite [Agents aus der CI heraus starten](/docs/guides/run-in-ci/) zeigt, wie das geht.

## Die ersten Befehle ausführen {#run-your-first-commands}

Diese Befehle starten einen Agent, geben ihm eine Aufgabe und schließen ihn wieder. Führen Sie sie in einem Tab in LeapMux aus oder in Ihrem eigenen Terminal auf dem Computer, auf dem LeapMux läuft. Beginnen Sie im Ordner eines Projekts:

1. Zeigen Sie Ihre Workspaces mit ihren Tabs an:

   ```sh
   leapmux tree
   ```

   ```text
   Workspaces
   └─ workspace 9f3kQ2aB  "Shop"
      └─ tile 5c2e0b91
         ├─ 87a19d5f  agent  claude-code  idle  [main]  "Fix the login"
         └─ 4cbb3f34  terminal  ready  [main]  "Dev server"
   ```

   Die acht Zeichen vor einem Tab sind der Anfang seiner ID.

2. Starten Sie einen Agent mit einem Titel:

   ```sh
   leapmux agent open --provider claude --title tests
   ```

   Der Agent erscheint als Tab in der App. In Ihrem eigenen Terminal fügen Sie `--workspace <title>` hinzu, wenn Sie [mehr als einen Workspace](#where-a-new-tab-opens) haben.

3. Senden Sie ihm eine Nachricht und warten Sie auf die Antwort:

   ```sh
   leapmux agent send tests "Which test command does this project use?" --wait
   ```

   Der Befehl gibt die letzte Antwort des Agents aus. Wenn der Agent zuerst Ihre Genehmigung benötigt, endet der Befehl mit dem Exit-Code 6. Antworten Sie dem Agent in der App oder mit [`leapmux agent approve`](/docs/reference/commands/agents/#leapmux-agent-approve).

4. Schließen Sie den Agent. `--worktree keep` lässt Ihre Dateien und Ihren Branch unverändert:

   ```sh
   leapmux agent close tests --worktree keep
   ```

`leapmux <command> --help` erklärt jeden Befehl mit Beispielen, und die [Befehlsreferenz](/docs/reference/commands/) enthält denselben Text.

## Ein Ziel angeben {#choose-a-target}

Ein Argument wie `<agent>`, `<terminal>`, `<workspace>` oder `<worker>` hat eine dieser Formen:

| Form | Beispiel | Auswahl |
| --- | --- | --- |
| ID oder Anfang einer ID | `87a1` | Das Objekt mit dieser ID. Verwenden Sie mindestens 4 Zeichen. |
| Titel oder Name | `tests` | Der Tab, der Workspace oder der Worker mit diesem Titel oder Namen. Groß- und Kleinschreibung spielen keine Rolle. |
| `id:`, `title:` oder `name:` | `name:build-box` | Nur eine ID, der genaue Titel eines Tabs oder eines Workspaces oder der genaue Name eines Workers. Verwenden Sie diese Form in einem Skript. |
| `ssh:<host>` | `ssh:gpu-box` | Ein Rechner [über SSH](/docs/cli/remote-commands/#use-a-machine-over-ssh) |
| `self` | `self` | In einem Tab: der Tab selbst oder seine Kachel, sein Workspace oder sein Worker |
| `parent`, `children` | `children` | Im Tab eines Agents: der Agent, der ihn gestartet hat, oder die Agents, die er gestartet hat |

Wenn ein Titel zu mehreren Tabs passt, ändert der Befehl nichts und listet die Tabs auf. Verwenden Sie dann die ID oder fügen Sie `--workspace <workspace>` hinzu.

### Wo sich ein neuer Tab öffnet {#where-a-new-tab-opens}

Wenn Sie den Befehl in einem Tab ausführen, öffnet sich der neue Agent oder das neue Terminal neben diesem Tab, auf demselben Rechner und im selben Ordner. In Ihrem eigenen Terminal geben Sie im Befehl an, wo der Tab geöffnet werden soll:

```sh
leapmux agent open --provider claude --workspace Shop --worker name:build-box --dir '~/src/shop'
```

- Sie können `--worker` weglassen, wenn nur einer Ihrer Worker online ist, und `--workspace`, wenn Sie nur einen Workspace haben.
- Sie können `--dir` weglassen, wenn Sie die LeapMux-Instanz auf diesem Computer verwenden und kein `--worker` angeben. Der Tab öffnet sich dann im aktuellen Ordner Ihrer Shell.
- Setzen Sie einen Pfad, der mit `~` beginnt, in Anführungszeichen. Sonst ersetzt Ihre Shell `~` durch Ihr lokales Home-Verzeichnis, und das ist auf einem anderen Rechner falsch.
- Die App wechselt zum neuen Tab, wenn Sie den Befehl selbst eingeben. Ein Befehl aus einem Skript oder von einem Agent öffnet den Tab im Hintergrund. Mit `--focus` und `--no-focus` ändern Sie das.

Um nicht in jedem Befehl dieselben Optionen anzugeben, speichern Sie diese mit `leapmux context use --worker build-box --workspace Shop`. `leapmux context show` gibt die gespeicherten Werte aus, und `leapmux context clear` entfernt sie. Ein Befehl in einem Tab verwendet stattdessen den Workspace und den Rechner des Tabs.

## Die Ausgabe lesen {#read-the-output}

| Option | Ausgabe |
| --- | --- |
| Keine | Tabellen und Text für Menschen |
| `-q` | Nur die IDs, eine pro Zeile |
| `--json` | Eine Zeile `{"data": …}` oder, nach einem Fehler, `{"error": …}` |
| `--format ndjson` | JSON ohne das äußere `data`, ein Objekt pro Zeile |
| `--format tsv` | Spalten, durch Tabulatoren getrennt |

Mit `--json` gehen sowohl das Ergebnis als auch der Fehler an die Standardausgabe. Dieses Beispiel gibt die Titel aller Agents aus, die gerade arbeiten:

```sh
leapmux agent list --json | jq -r '.data.agents[] | select(.state == "working") | .title'
```

Ein Skript kann auch den Exit-Code auswerten. Die [CLI-Referenz](/docs/reference/cli-reference/#exit-codes) führt jeden Code auf und beschreibt, was zu tun ist.

## Was ein Befehl verweigert {#what-a-command-refuses}

Fünf Prüfungen schützen Ihre Arbeit vor einem falschen Befehl. Die Fehlermeldung sagt Ihnen, welche Option Sie hinzufügen oder welchen Befehl Sie zuerst ausführen müssen:

| Der Befehl würde | Exit-Code | Trotzdem ausführen |
| --- | --- | --- |
| Den Tab, die Kachel, das Fenster oder den Workspace schließen, in dem er läuft | 5 | `--allow-self` |
| Einen Tab schließen oder neu starten, in dem gerade etwas läuft | 5 | `--allow-busy` |
| Einen angehefteten Tab schließen, allein oder zusammen mit dem übergeordneten Tab, der Kachel oder dem Fenster | 1 | Führen Sie zuerst `leapmux tab unpin <tab>` aus |
| Den letzten Tab eines Worktrees schließen oder den letzten Tab eines Branches mit Änderungen, die es sonst nirgends gibt | 2 | `--worktree keep`, `push` oder `discard` |
| Commits löschen, die es sonst nirgends gibt, oder einen Worktree mit nicht committeten Änderungen löschen | 5, oder 2 bei `--worktree discard` | `--force` |

- `keep` lässt die Dateien und den Branch unverändert. `push` pusht vorher den letzten Commit des Branches. Ihre Änderungen werden nicht committet und bleiben in den Dateien. `discard` löscht den Worktree und seinen Branch. Die Seite [Worktrees schließen und löschen](/docs/workspace/close-and-delete-worktrees/) erklärt die Auswahl.
- `git branch delete`, `worktree remove` und `--worktree discard` geben die Commit-ID aus, die der gelöschte Branch hatte, und den Befehl, der den Branch wiederherstellt.
- Wenn Sie einen Tab schließen, werden auch seine untergeordneten Tabs geschlossen, selbst auf anderen Rechnern. Ein Befehl, der auch untergeordnete Tabs schließt, akzeptiert nur `--worktree keep`.

In einem Tab verwendet ein Befehl, der nur liest, den Tab selbst, wenn Sie kein Ziel angeben. Ein Befehl, der einen Agent, ein Terminal, einen Tab, eine Kachel oder einen Workspace ändert, benötigt immer ein Ziel.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

Führen Sie `leapmux doctor` aus. Der Befehl prüft die lokalen Dienste, den Hub, Ihre Anmeldung und Ihre Worker.

- **„no Hub selected“:** Der Befehl weiß nicht, welchen Hub er verwenden soll. Übergeben Sie `--hub <url>` oder melden Sie sich an. Der Abschnitt [Reihenfolge bei der Auswahl des Hubs](/docs/reference/cli-reference/#hub-resolution-order) führt die Stellen auf, an denen der Befehl sucht. In einem Tab benötigen [einige Befehle](/docs/cli/inside-a-tab/#what-a-tab-cannot-do) Ihre eigene Anmeldung.
- **Der Befehl zeigt nicht die LeapMux-Instanz auf Ihrem eigenen Computer:** Nachdem Sie sich bei einem Hub angemeldet haben, verwendet der Befehl diesen Hub. Um Ihren eigenen Computer zu verwenden, führen Sie den Befehl dort in einem Tab aus oder melden Sie sich mit `leapmux auth logout` vom Hub ab.
- **Der Befehl lehnt den Schlüssel eines Workers ab:** [Prüfen Sie den Schlüssel](/docs/machines/workers/#when-the-key-of-a-machine-changed), bevor Sie ihn akzeptieren.
- **Eine Nachricht, die mit `-` beginnt, wird als unbekannte Option abgelehnt:** Setzen Sie `--` davor, wie in `leapmux agent send tests -- "-v is the verbose flag"`.

## Verwandte Seiten {#related}

- [Entwicklertools einrichten](/docs/cli/developer-tools/): Installieren Sie den Befehl, seine Shell-Vervollständigung und die Skills auf jedem Rechner.
- [Auf Agents, Terminals und Ereignisse warten](/docs/cli/waits-and-events/): der nächste Schritt für ein Skript.
- [Einen Dienst auf einem anderen Rechner erreichen](/docs/machines/tunnels/): Öffnen Sie mit `leapmux tunnel` einen Port eines anderen Rechners.
- [CLI-Referenz](/docs/reference/cli-reference/): Kurznamen, Exit-Codes, Variablen und Dateien.
