---
title: "Entwicklertools einrichten"
description: "Installieren, reparieren und entfernen Sie den Befehl leapmux, seine Shell-Vervollständigung und die Agent Skills auf jedem Rechner, per App oder leapmux setup."
type: docs
weight: 2
source_blob: 71c3f7a05cdbe486f0cac1f7ef42de999b75a724
---

Die Entwicklertools sind der Befehl `leapmux` für Ihr eigenes Terminal und die Agent Skills für Ihre Agents. Diese Seite zeigt, wie Sie die Tools installieren, reparieren und entfernen. LeapMux installiert sie für Ihr Konto auf einem Rechner:

| Schalter | Was installiert wird | Ort |
| --- | --- | --- |
| **Terminal** | `leapmux`, `lmx` und die Vervollständigung für Bash, Zsh, Fish, PowerShell, Nushell und Elvish | `~/.local/bin`. Unter Windows: `%LOCALAPPDATA%\leapmux\data\bin` |
| **Coding agents** | Die [Agent Skills](/docs/cli/agent-skills/) | `~/.agents/skills` und die Ordner der Agents, die LeapMux findet, zum Beispiel `~/.claude/skills` |

Unter macOS und Linux installiert LeapMux beide Befehle als symbolische Links. `lmx` verweist auf `leapmux` im selben Ordner. Wenn LeapMux Desktop und ein Worker unter demselben Betriebssystemkonto laufen, nutzen sie beide Links gemeinsam. Verwenden beide denselben Build, führt Ihre Shell weiterhin dieselbe Kopie von `leapmux` aus, unabhängig davon, welches Programm Sie starten.

## In der App installieren {#install-them-in-the-app}

LeapMux prüft jeden Rechner, sobald er eine Verbindung herstellt. Standardmäßig erscheint ein Banner, wenn mindestens einer der beiden Schalter deaktiviert ist oder die Tools repariert werden müssen. Das gilt auch, wenn Dateien fehlen oder veraltet sind. LeapMux überspringt Rechner, die offline oder nicht erreichbar sind.

Wählen Sie **Review…**, um den betroffenen Rechner unter **Preferences → Developer Tools** anzuzeigen. Wenn LeapMux Desktop **Set Up** anbietet, können Sie damit die fehlenden Tools auf diesem Computer in einem Schritt aktivieren. Sie können die [Erinnerungen an die Einrichtung deaktivieren](/docs/preferences/settings/#developer-tools), ohne die Tools zu ändern.

1. Öffnen Sie **Preferences → Developer Tools**. Die Liste zeigt Ihre Worker, also die Rechner, auf denen Agents für Sie laufen. LeapMux Desktop zeigt außerdem den Computer, den Sie gerade verwenden.
2. Aktivieren Sie **Terminal**, **Coding agents** oder beide Schalter für einen Rechner. Bei mehreren Rechnern erledigen Sie das mit **Turn On Terminal for All** und **Turn On Coding Agents for All** für alle Rechner.
3. Öffnen Sie auf diesem Rechner ein neues Terminalfenster und führen Sie `leapmux --version` aus.

{{< screenshot src="preferences-devtools" alt="Die Seite Developer Tools mit einer Zeile für einen Linux-Rechner und einer Zeile für einen Windows-Rechner. Jede Zeile hat die Schalter Terminal und Coding agents, und die Windows-Zeile zeigt 1 issue und die Schaltfläche Fix (1)." caption="Jeder Rechner hat eine eigene Zeile. Die Schaltfläche Fix erscheint, wenn ein Schalter aktiviert ist und etwas repariert werden muss." >}}

- **Reparieren:** **Fix** repariert einen Schalter, und **Fix All** repariert alles. Eine Zahl auf der Schaltfläche gibt an, wie viele Dateien LeapMux ersetzt. LeapMux speichert zuvor eine Kopie jeder dieser Dateien, und **Changes** listet die Kopien auf.
- **Aktualisieren:** LeapMux Desktop und jeder Worker aktualisieren beim Start jeweils ihre eigenen Tools. Wenn **Coding agents** aktiviert ist, aktualisieren sie die von LeapMux verwalteten Skills. Kopien, die Sie bearbeitet haben, bleiben erhalten. Wenn Sie später einen weiteren Agent installieren, klicken Sie auf **Fix**, um die Skills zum Ordner dieses Agents hinzuzufügen.
- **Entfernen:** Deaktivieren Sie einen Schalter. LeapMux entfernt seine Dateien und behält diejenigen, die Sie geändert haben.
- **Shell-Start:** LeapMux fügt der Startdatei Ihrer Shell eine Zeile hinzu. Um diese Startzeile zu sehen, öffnen Sie in der Liste den Eintrag eines Rechners und wählen Sie **Show Startup Line** aus. Wenn Sie die Startzeile löschen, fügt LeapMux sie nur dann wieder hinzu, wenn Sie **Add It Back** auswählen. Für Fish fügt LeapMux stattdessen Dateien hinzu.

## Aus einer Shell installieren {#install-them-from-a-shell}

`leapmux setup` tut dasselbe auf dem Computer, auf dem Sie den Befehl ausführen. Der Befehl zeigt seinen Plan und fragt Sie, bevor er etwas ändert:

```sh
leapmux setup
```

- Fügen Sie `terminal` oder `agents` hinzu, um nur eines von beiden einzurichten, und `--off`, um sie zu entfernen.
- `--dry-run` zeigt nur den Plan, und `--yes` überspringt die Frage.
- `--force` ersetzt auch Dateien, die Sie geändert haben. Der Befehl speichert zuvor Kopien.
- `leapmux setup status` zeigt, was aktiviert ist und was repariert werden muss.

Um andere Worker einzurichten, verwenden Sie die Schalter in der App. `leapmux setup --worker name:build-box` erledigt das aus einer Shell, benötigt aber eine separate Anmeldung mit `--scope "worker:setup"`. Diese Anmeldung ersetzt Ihre normale. Melden Sie sich danach also erneut ohne `--scope` an.

Die [Befehlsreferenz](/docs/reference/commands/devtools/) führt alle Optionen auf. Um die Vervollständigung selbst zu laden, verwenden Sie das Skript, das `leapmux completion <shell>` ausgibt.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **Unter Windows meldet der Schalter Terminal ein anderes Programm `leapmux`:** LeapMux ersetzt kein Programm, das es nicht selbst installiert hat. Verschieben Sie dieses Programm an einen anderen Ort und aktivieren Sie den Schalter erneut.
- **Ihre Shell findet `leapmux` nicht:** Öffnen Sie ein neues Terminalfenster. Wenn das nicht hilft, führen Sie `leapmux setup status` in einem Terminal-Tab in LeapMux aus.

## Verwandte Seiten {#related}

- [Die Befehlszeile verwenden](/docs/cli/cli-guide/): Melden Sie sich an und führen Sie Ihre ersten Befehle aus.
- [Agent Skills](/docs/cli/agent-skills/): was Ihre Agents mit den Skills tun können.
