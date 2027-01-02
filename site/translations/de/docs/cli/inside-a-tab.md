---
title: "Befehle in einem Tab"
description: "Was ein Tab in LeapMux einem Agent oder Skript bietet: den Befehl leapmux, eine Anmeldung und einen Ordner für temporäre Dateien. Und was er nicht kann."
type: docs
weight: 5
source_blob: 7bea4ba49a2ef9b5cec2aeef4dbc30c0a80d141b
---

Ein Agent oder ein Skript in einem Tab in LeapMux kann den Befehl `leapmux` ohne jede Einrichtung verwenden. Diese Seite erklärt, was ein Tab einem Befehl bereitstellt, was er verweigert und wie ein Skript Sie über seine Arbeit informiert.

## Was ein Tab einem Befehl bereitstellt {#what-a-tab-gives-to-a-command}

- **Der Befehl:** `leapmux` und `lmx` sind im `PATH`, und zwar in der Version, die zum Rechner passt. Nur das `.AppImage` von LeapMux Desktop enthält sie nicht.
- **Eine Anmeldung:** Der Worker verwendet für alle seine Tabs dieselben Zugangsdaten für Ihr Konto. Diese Zugangsdaten gelten für alle Ihre Workspaces und Rechner und nicht nur für diesen Tab. Die Zugangsdaten werden ungültig, wenn auf dem Worker der letzte Agent oder das letzte Terminal geschlossen wird.
- **Standardwerte:** `self` ist der Tab selbst. Ein neuer Agent oder ein neues Terminal öffnet sich daneben, auf demselben Rechner und im selben Ordner.
- **Ein Ordner für temporäre Dateien:** [`LEAPMUX_DIR`](#keep-scratch-files-in-leapmux_dir) enthält seinen Pfad.

Um zu sehen, als welcher Tab ein Befehl handelt, führen Sie Folgendes aus:

```sh
leapmux whoami
```

LeapMux übergibt diese Informationen in Umgebungsvariablen, zum Beispiel `LEAPMUX_CONTROL_TAB_ID`. Die [CLI-Referenz](/docs/reference/cli-reference/#variables-in-a-tab) führt sie auf. Setzen Sie diese Variablen nicht selbst.

Ein [Quake-Terminal](/docs/workspace/terminals/#quake-terminal) gehört zu einem Ordner und nicht zu einem Tab. Dort steht `self` für das Terminal oder den Rechner. Ein Befehl für einen Tab oder einen Agent benötigt ein Ziel.

## Was ein Tab nicht kann {#what-a-tab-cannot-do}

Die Zugangsdaten der Tabs erlauben weniger als Ihre eigene Anmeldung:

- **Verwaltung:** `leapmux admin` läuft in einem Tab nicht.
- **Workspaces:** Ein Tab kann keinen gewöhnlichen Workspace erstellen, umbenennen, archivieren oder löschen. Das Erstellen, Bearbeiten oder Löschen einer [Automatisierung](/docs/automations/) erstellt, benennt um oder löscht ihren eigenen Workspace über den Worker.
- **Ihr Konto:** `leapmux settings`, `leapmux auth`, `leapmux worker rename`, `leapmux worker deregister`, `leapmux worker key` und `leapmux worker email-instructions` verwenden die Zugangsdaten der Tabs nicht. Dort, wo LeapMux im Solo-Modus läuft, funktionieren diese Befehle. Auf einem anderen Rechner müssen Sie zuerst `leapmux auth login` ausführen. Danach können auch die Agents auf dem Rechner diese Anmeldung verwenden.
- **Ein anderer Hub:** `leapmux browser` und jeder Befehl, der ein Artefakt veröffentlicht, lehnen `--hub` ab, weil sie für diesen Tab handeln. Das sind `leapmux artifact publish`, `leapmux artifact revise`, `leapmux artifact group publish`, `leapmux artifact group revise` mit Dateien oder einem Manifest und `leapmux artifact group create`. Andere Befehle mit `--hub` verwenden Ihre eigene Anmeldung.
- **SSH-Rechner:** Nur `leapmux ssh list` und `leapmux ssh get` funktionieren. Ein Befehl mit `--ssh` kann die Rechner verwenden, die bereits verbunden sind.
- **Eigene Berechtigungen:** Ein Agent kann seine eigenen Fragen und Genehmigungsanfragen nicht beantworten. Er kann sein eigenes Modell und seinen Denkaufwand ändern, aber nicht seine Berechtigungen. Er kann sich selbst keinen Slash-Befehl senden, außer `/clear` und `/compact`. Auch ein Terminal, ein Agent oder eine Automatisierung, die er geöffnet oder geändert hat, kann nichts davon für ihn tun. Ein Agent kann all das für einen anderen Agent tun, sofern dieser ihn nicht geöffnet hat.
- **Die Regeln des gemeinsamen Gedächtnisses:** Ein Agent kann das [gemeinsame Gedächtnis](/docs/workspace/shared-memory/) lesen und Einträge, Rollen, Anweisungen, Einstellungen des Gedächtnisses und Startstandards ändern. Weitreichende Änderungen an Einträgen sowie jede Änderung an Rollen, Anweisungen, Einstellungen des Gedächtnisses oder Startstandards gelten sofort und erstellen eine Prüfkarte in [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/), auch wenn das gemeinsame Gedächtnis deaktiviert ist. Ein Agent kann eine Prüfkarte weder schließen noch zurückstellen, keine Fragen zu geänderten Remotes oder Dateiübereinstimmungen beantworten, keine Repositorys verknüpfen und keine Notizen importieren.
- **Der Tab selbst:** Nur mit `--allow-self` kann ein Tab sich selbst schließen oder neu starten.

Die Seite [Vertrauensmodell](/docs/security/trust-model/) erklärt, was mit diesen Zugangsdaten erreichbar ist.

## Temporäre Dateien in LEAPMUX_DIR ablegen {#keep-scratch-files-in-leapmux_dir}

In jedem Agent und jedem Terminal enthält die Variable `LEAPMUX_DIR` den Pfad des Ordners `.leapmux` auf der obersten Ebene des Repositorys. Außerhalb eines Repositorys liegt der Ordner im Arbeitsverzeichnis. Jeder Worktree hat einen eigenen.

Schreiben Sie eine Datei in den Unterordner `tmp` und übergeben Sie den Pfad an einen Befehl:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/brief.md" <<'TEXT'
Read the code in src/auth, and list each risk that you find.
TEXT
leapmux agent open --provider claude --file "$LEAPMUX_DIR/tmp/brief.md"
```

- **Schreiben Sie `${LEAPMUX_DIR:?}` mit `:?`:** Dann bricht der Befehl ab, wenn die Variable leer ist. Ohne diese Prüfung wird aus `"$LEAPMUX_DIR/tmp"` der Ordner `/tmp`, den sich alle Programme auf dem Rechner teilen.
- **Geben Sie einem anderen Agent den vollständigen Pfad und nicht die Variable:** Ein Agent in einem anderen Worktree hat ein anderes `LEAPMUX_DIR`. Das Argument von `--file` ist unproblematisch, weil Ihre eigene Shell die Datei liest.
- **Außerhalb von LeapMux:** Setzen Sie die Variable selbst im Ordner des Repositorys:

  ```sh
  export LEAPMUX_DIR="$(git rev-parse --show-toplevel)/.leapmux"
  ```

Diese Ordner verwendet LeapMux selbst:

| Ordner | Inhalt | Von Git ignoriert |
| --- | --- | --- |
| `plans` | Eine Kopie jedes Plans eines Agents | Ja |
| `uploads` | Anhänge, die LeapMux für einen Agent speichert | Ja |
| `ledgers` | Notizen, die Agents während einer langen Aufgabe führen | Ja |
| `tmp` | Temporäre Dateien | Ja |
| `conf` | Einstellungen eines Teams, die in Git committet werden, zum Beispiel `roles.yaml` für [Repository-Rollen](/docs/workspace/shared-memory/#share-roles-in-a-repository) | Nein |

LeapMux trägt die ersten vier in `.git/info/exclude` ein. Diese Liste ignorierter Dateien gibt es nur in Ihrer Kopie des Repositorys. Ihre `.gitignore` ändert sich nicht.

## Untergeordnete Tabs öffnen {#open-child-tabs}

Ein untergeordneter Tab erscheint in der Seitenleiste unter seinem übergeordneten Tab und schließt sich mit ihm. Ein Agent, der weitere Agents als Helfer startet, nutzt das, damit Sie sehen, welche Tabs zusammengehören:

```sh
leapmux agent open --provider codex --child --no-focus --message "Review the last commit"
```

- Ohne `--child` hat ein neuer Tab keinen übergeordneten Tab. Das gilt auch für einen Tab, den ein Agent öffnet.
- `--parent <tab>` wählt einen anderen übergeordneten Tab aus. Die Option funktioniert auch in einer Shell außerhalb von LeapMux. Nur ein Agent oder ein Terminal kann ein übergeordneter Tab sein.
- Ein Tab, den Sie mit `--child` oder `--parent` öffnen, startet mit `--attention delegated`. Seine Meldungen erscheinen dann nicht in den Benachrichtigungen des Benutzers, solange der übergeordnete Tab diesen Tab überwacht. Übergeben Sie `--attention normal`, um den Benutzer direkt zu benachrichtigen, oder `--attention muted`, um alle Benachrichtigungen dieses Tabs stummzuschalten.
- `leapmux tab set-parent <tab> <parent>` verschiebt einen geöffneten Tab unter einen anderen, und `leapmux tab set-parent <tab> --top-level` löst ihn wieder heraus und setzt einen delegierten Tab zurück auf `normal`. Beide Tabs müssen im selben Workspace sein.
- `leapmux tab set-attention <tab> <normal|delegated|muted>` ändert den Benachrichtigungsmodus eines geöffneten Tabs.

Ein untergeordneter Tab kann einen anderen Ordner, einen anderen Worktree oder einen anderen Rechner verwenden.

## Den Benutzer informieren {#tell-the-user-what-happens}

Geben Sie jedem Skript mit `--key` einen eigenen Schlüssel. Der Tab zeigt den neuesten Eintrag an. Wenn Sie den Status für denselben Schlüssel erneut setzen, ersetzen Sie den gesamten Eintrag. Wenn Sie den Eintrag für diesen Schlüssel löschen und noch andere Einträge vorhanden sind, zeigt der Tab den neuesten davon an.

In diesem Beispiel meldet das Skript seinen Fortschritt, zeigt einen Fehler an und löscht seinen eigenen Eintrag.

```sh
leapmux tab status set self "Running tests" --key tests --progress 40
leapmux tab status set self "Tests failed" --key tests --tone error
leapmux tab status clear self --key tests
```

Für den Stil (tone) gibt es die Werte `neutral`, `success`, `warning` und `error`. Wenn Sie `--progress` weglassen, entfernt LeapMux die Prozentangabe aus dem Eintrag. Ein Eintrag bleibt erhalten, bis Sie ihn ersetzen oder löschen, der Tab geschlossen wird oder der zugehörige Worker stoppt.

Um [Meilensteine in eigenen Skills anzuzeigen](/docs/cli/agent-skills/#show-milestones-in-your-own-skills), geben Sie Ihrem Agent mit `leapmux guide tab-status` die integrierte Anleitung.

Senden Sie eine Benachrichtigung an jedes geöffnete Fenster von LeapMux. Wenn das Fenster ausgeblendet ist, erhalten Sie zusätzlich eine Desktop-Benachrichtigung, sofern Sie **Desktop notifications** aktiviert haben:

```sh
npm test; leapmux notify "Tests are done" --body "Exit code $?"
```

Wenn LeapMux weiß, welcher Agent- oder Terminal-Tab die Benachrichtigung gesendet hat, klicken Sie auf die Schaltfläche in der Benachrichtigung, um diesen Tab zu öffnen. Mit `--tab <tab>` oder `--workspace <workspace>` können Sie stattdessen ein anderes Ziel öffnen.

Mit `leapmux tab reveal <tab>` holen Sie einen Tab in jedem geöffneten Fenster in den Vordergrund.

Um dem Benutzer einen Bericht oder eine Datei zu geben, veröffentlichen Sie ein [Artefakt](/docs/workspace/artifacts/).

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **Die Shell findet `leapmux` nicht:** Auf dem Rechner läuft das `.AppImage`, oder Ihr Shell-Profil hat den `PATH` ersetzt. Führen Sie im zweiten Fall `"$LEAPMUX_CONTROL_CLI"` aus. Diese Variable enthält den vollständigen Pfad des Befehls.
- **Ein anderes `leapmux` wird zuerst ausgeführt:** Das ist kein Problem. Wenn Ihr Profil eine andere Version an die erste Stelle im `PATH` setzt, gibt dieses Programm den Befehl an die Version des Tabs weiter. Um das zu verhindern, setzen Sie `LEAPMUX_NO_CONTROL_HANDOFF=1`.
- **„no Hub selected“:** Der Befehl benötigt [Ihre eigene Anmeldung](#what-a-tab-cannot-do).
- **„not allowed for delegation tokens“:** Die Zugangsdaten der Tabs erlauben diesen Befehl nicht. Führen Sie ihn in einer Shell außerhalb von LeapMux oder in der App aus.

## Verwandte Seiten {#related}

- [Auf Agents, Terminals und Ereignisse warten](/docs/cli/waits-and-events/): Lassen Sie ein Skript oder einen Agent auf andere Agents warten.
- [Den Browser einem Agent überlassen](/docs/cli/agent-browser/): Öffnen und prüfen Sie eine Seite von einem Tab aus.
- [Einen Tab öffnen](/docs/workspace/open-a-tab/#open-a-child-tab): übergeordnete und untergeordnete Tabs in der App.
