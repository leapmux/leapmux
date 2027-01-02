---
title: "Befehle auf einem anderen Rechner ausführen"
description: "Programme auf einem anderen Rechner ausführen, Ausgabe und Exit-Code erhalten, Dateien kopieren und einen Rechner nutzen, den Sie nur über SSH erreichen."
type: docs
weight: 4
source_blob: 9ded74e9a036227c91f47bb690b9e73f801eca9f
---

Aus einer einzigen Shell können Sie auf jedem Ihrer Rechner ein Programm ausführen. Die Befehle auf dieser Seite benötigen keinen offenen Port und kein Login auf dem anderen Rechner, denn sie nutzen dieselbe verschlüsselte Verbindung wie die App. Ein Rechner, auf dem Agents für Sie laufen, heißt Worker.

Die Beispiele verwenden einen Worker mit dem Namen `build-box`. `leapmux worker list` gibt die Namen Ihrer Worker aus.

## Ein Programm ausführen {#run-a-program}

```sh
leapmux worker exec name:build-box --dir /srv/app -- npm test
```

Sie sehen die Ausgabe, während das Programm läuft. Sobald das Programm beendet ist, endet `leapmux worker exec` mit demselben Exit-Code. Ein Skript schlägt daher fehl, wenn die Tests fehlschlagen.

- Setzen Sie alle Optionen von `leapmux` vor `--`. Alles danach ist das Programm mit seinen Argumenten. Sie können den Worker-Namen weglassen, um den Standard-Worker zu verwenden.
- `--dir` erwartet einen vollständigen Pfad auf dem Worker oder einen Pfad, der mit `~/` beginnt und in Anführungszeichen steht, damit der Worker ihn auflöst (`--dir '~/app'`). Ohne diese Option startet das Programm dort in Ihrem Home-Verzeichnis.
- `--timeout 20m` stoppt das Programm nach 20 Minuten, und der Befehl endet mit Exit-Code 6. Ohne diese Option gibt es kein Zeitlimit. Der Höchstwert beträgt 24 Stunden.
- `--env NAME=value` setzt eine Variable, und `--stdin` sendet Ihre Standardeingabe an das Programm.

LeapMux startet das Programm direkt, ohne Shell. Um `&&`, eine Pipe oder `*` zu verwenden, übergeben Sie `--shell` (oder `--shell=<shell>`) mit einer einzelnen Befehlszeichenkette nach `--`. Wenn der Worker ein Programm wie `npm` nicht findet, starten Sie eine Login-Shell wie `bash -lc` direkt, damit sie das Shell-Profil Ihres Kontos liest:

```sh
leapmux worker exec name:build-box --dir '~/app' --shell -- 'npm ci && npm test'
leapmux worker exec name:build-box --dir /srv/app -- bash -lc 'npm ci && npm test'
```

Außerhalb der Anführungszeichen verarbeitet Ihre eigene Shell die Zeichen `<` und `>`. Dieser Befehl sendet die lokale Datei `data` an den Worker und schreibt das Ergebnis in die Datei `data.gz` auf Ihrem Computer:

```sh
leapmux worker exec name:build-box --stdin -- gzip -c < data > data.gz
```

Das Programm hat kein Terminal und kann Ihnen daher keine Frage stellen. Für ein Programm, das ein Terminal benötigt, öffnen Sie eine Shell mit `leapmux worker shell name:build-box` oder einen [Terminal-Tab](/docs/workspace/terminals/).

### Ein fehlgeschlagenes Programm von einer fehlgeschlagenen Verbindung unterscheiden {#tell-a-failed-program-from-a-failed-connection}

Ein Programm kann mit demselben Exit-Code enden, den `leapmux` für eigene Fehler verwendet. Zum Beispiel bedeutet 7 auch, dass der Worker nicht verfügbar ist. Wenn ein Skript beide Fälle unterscheiden muss, speichern Sie einen Bericht:

```sh
leapmux worker exec name:build-box --status-file ./build-status.json -- make build
```

Die Datei darf vorher nicht vorhanden sein. Nach der Ausführung enthält sie `data` mit dem Exit-Code des Programms oder `error` mit dem Grund, warum LeapMux das Programm nicht ausführen konnte.

Mit `--json` gibt der Befehl Datensätze aus. Die Ausgabe des Programms ist darin mit Base64 codiert, und `.data.exit_code` des letzten Datensatzes enthält den Exit-Code. Der Befehl selbst endet dann bei jedem fehlgeschlagenen Programm mit Exit-Code 1.

## Dateien kopieren {#copy-files}

Zuerst kommt die Quelle, dann das genaue Ziel. Der Pfad auf dem Worker muss ein vollständiger Pfad sein:

```sh
leapmux file put --worker name:build-box ./fixture.bin /srv/test/fixture.bin
leapmux file get --worker name:build-box /srv/test/result.bin ./result.bin
```

| Option | Wirkung |
| --- | --- |
| `-r` | Kopiert einen Ordner. Das Ziel darf nicht vorhanden sein. |
| `--mkdir` | Erstellt die fehlenden übergeordneten Ordner des Ziels. |
| `--overwrite` | Ersetzt eine einzelne vorhandene Datei. Ohne diese Option endet der Befehl mit Exit-Code 5. |
| `--dry-run` | Prüft beide Pfade und kopiert nichts. Um die Größe zu ermitteln, liest der Befehl die gesamte Quelle. |

- Ein Kopiervorgang kann höchstens 2 GiB und 100.000 Dateien und Ordner umfassen. Beide Rechner benötigen freien Speicherplatz für eine temporäre Kopie.
- LeapMux kopiert keine symbolischen Links. Ein Ordner, der einen solchen Link enthält, lässt den Befehl fehlschlagen.
- Geben Sie statt des lokalen Pfads `-` an, um von der Standardeingabe zu lesen oder in die Standardausgabe zu schreiben.
- Ein Kopiervorgang, der länger als einige Sekunden dauert, gibt seinen Fortschritt auf der Standardfehlerausgabe aus. Übergeben Sie `-q`, um diese Ausgabe zu unterdrücken.

Zum Kopieren von Quellcode sind `git push` und `git fetch` oft einfacher.

## Einen Rechner über SSH verwenden {#use-a-machine-over-ssh}

Wenn Sie einen Rechner mit `ssh` erreichen, können Sie ihn in denselben Befehlen verwenden, auch wenn LeapMux dort noch nie gelaufen ist. Ersetzen Sie `gpu-box` durch einen Host aus Ihrer SSH-Konfiguration oder durch `user@host`:

```sh
leapmux worker exec --ssh gpu-box -- nvidia-smi
leapmux file list /srv/app --ssh gpu-box
```

Bei der ersten Verwendung kopiert LeapMux sein Programm auf den Rechner. Die Seite [Einen Rechner über SSH hinzufügen](/docs/machines/ssh-hosts/) erklärt, welche Systeme unterstützt werden.

- Ein Befehl mit der Option `--worker` akzeptiert auch `--worker ssh:gpu-box`.
- Um den Rechner in jedem Befehl zu verwenden, setzen Sie `LEAPMUX_SSH=gpu-box` oder führen Sie `leapmux context use --ssh gpu-box` aus. Ein `--worker` im Befehl hat Vorrang.
- In einem Skript kann SSH Sie nicht fragen, ob Sie einem unbekannten Host-Schlüssel vertrauen. Prüfen Sie den Schlüssel und speichern Sie ihn einmalig: `leapmux ssh trust gpu-box`. Mit `--yes` fragt der Befehl nicht nach.
- Wenn Ihr Hub eine Anmeldung erfordert, kann LeapMux Sie beim ersten Verbinden eines Rechners auffordern, [Ihre Identität nachzuweisen](/docs/security/authentication/#why-leapmux-asks-for-your-password-again). Ein Skript kann diesen Nachweis nicht erbringen. Verbinden Sie den Rechner deshalb einmal, bevor das Skript läuft.

### Wo die SSH-Verbindung beginnt {#where-the-ssh-connection-starts}

| Ihre Situation | Was `ssh` ausführt |
| --- | --- |
| Einer Ihrer Worker kann `ssh` ausführen, zum Beispiel Ihr eigener Computer im Solo-Modus | Dieser Worker. Wenn Sie mehrere haben, wählen Sie einen mit `--via-worker` aus. |
| Sie verwenden einen Hub, aber kein solcher Worker ist online | Der Computer, auf dem Sie den Befehl eingeben, bis der Befehl endet |
| Sie verwenden überhaupt keinen Hub | Der Computer, auf dem Sie den Befehl eingeben, bis der Befehl endet |
| Sie befinden sich in einem Tab in LeapMux | Der Befehl baut keine Verbindung auf. Er kann nur die Rechner verwenden, die bereits verbunden sind. |

Wenn der Computer, auf dem Sie den Befehl eingeben, `ssh` ausführt, baut jeder Befehl die Verbindung neu auf. Damit der Rechner verbunden bleibt, führen Sie `leapmux ssh bridge gpu-box` in einem anderen Terminalfenster aus. Wenn der Rechner den Hub selbst erreichen kann, verbindet ihn `leapmux ssh connect gpu-box` ohne ein geöffnetes Fenster.

### Ohne Hub {#without-a-hub}

Wenn Sie sich nie bei einem Hub angemeldet haben und LeapMux nicht auf Ihrem Computer läuft, funktioniert `--ssh` trotzdem. Der Befehl startet für diese eine Ausführung eine temporäre, private LeapMux-Instanz. Am Ende löscht er alles, was er auf dem anderen Rechner abgelegt hat, außer dem Programm von LeapMux.

Diese Befehle funktionieren in diesem Fall:

- `worker exec`, `worker shell`, `worker ping` und `worker info`
- `file list`, `read`, `search`, `put` und `get`
- `git` und `worktree`, außer Snapshots und deren Prüfungen
- `tunnel`, `usage`, `terminal shells` und `skill list`
- `agent open --wait`, `terminal open --wait`, `agent providers` und `agent sessions`

Andere Befehle wie `tree`, `workspace`, `tab` oder `agent open` ohne `--wait` benötigen eine LeapMux-Instanz, die dauerhaft läuft. Starten Sie diese Instanz zuerst mit `leapmux up`.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **Die Verbindung bricht während `worker exec` ab:** Der Worker stoppt das Programm sofort, und Sie wissen nicht, ob das Programm vollständig ausgeführt wurde. Sehen Sie auf dem Rechner nach, bevor Sie einen Befehl erneut ausführen, der etwas ändert.
- **Ein Programm läuft nach dem Ende des Befehls oder nach `Ctrl+C` weiter:** LeapMux stoppt das Programm und die Programme, die von diesem Programm gestartet wurden. Unter macOS und Linux kann ein Programm weiterlaufen, das sich abkoppelt, zum Beispiel ein Hintergrunddienst. Starten Sie Dienste nicht auf diese Weise.
- **Ein Kopiervorgang endet ohne Ergebnis:** Sehen Sie sich das Ziel an, bevor Sie den Befehl wiederholen.
- **`--ssh` schlägt fehl, weil Ihr Hub nicht antwortet:** Nach einer Anmeldung verwendet der Befehl immer diesen Hub. Um einen einzelnen Befehl [ohne Hub](#without-a-hub) auszuführen, setzen Sie `LEAPMUX_CONTROL_CONFIG_DIR` auf einen neuen, leeren Ordner.
- **SSH kennt den Schlüssel des Rechners nicht, oder der Schlüssel hat sich geändert:** Siehe [Einen Rechner über SSH hinzufügen](/docs/machines/ssh-hosts/).

## Verwandte Seiten {#related}

- [Parallele Arbeit vor dem Merge prüfen](/docs/guides/verify-parallel-work/): Führen Sie Ihre Tests für eine zusammengeführte Änderung auf einem anderen Rechner aus.
- [Einen Dienst auf einem anderen Rechner erreichen](/docs/machines/tunnels/): Verwenden Sie einen Port eines Remote-Rechners.
- [`leapmux worker exec`](/docs/reference/commands/workers-and-events/#leapmux-worker-exec) und [`leapmux file put`](/docs/reference/commands/git-and-files/#leapmux-file-put): alle Optionen.
