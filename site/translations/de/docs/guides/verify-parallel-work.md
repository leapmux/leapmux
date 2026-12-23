---
title: "Parallele Arbeit vor dem Merge prüfen"
description: "Testen Sie die kombinierten Änderungen mehrerer Branches in einer temporären Kopie, auch auf einem anderen Rechner. Branches und Worktrees bleiben unverändert."
type: docs
weight: 5
source_blob: b58a69184afe2197801383e747b6496c17a9bf29
---

Zwei Branches können jeweils ihre Tests bestehen und zusammen trotzdem scheitern. Ein Beispiel: Ein Agent benennt eine Funktion um, und der andere Agent fügt einen neuen Aufruf mit dem alten Namen hinzu. Git mergt beide Änderungen ohne Konflikt, und die Tests schlagen auf `main` fehl.

Diese Anleitung zeigt, wie Sie zuerst das kombinierte Ergebnis testen. LeapMux mergt die Branches in einer separaten Kopie und führt dort Ihre Tests aus. Ihre Branches, Ihre Worktrees und `main` ändert es nicht.

Die Beispiele verwenden die Branches `rate-limit` und `rate-limit-docs` aus der Anleitung [Agents parallel ausführen](/docs/guides/parallel-agents/).

## Bevor Sie beginnen {#before-you-begin}

- Zwei oder mehr Worktrees desselben Repositorys. Auf jedem Branch ist die Arbeit committet.
- Ein Befehl, der Ihr Projekt in einer frischen Kopie testet. Die Beispiele verwenden `npm ci && npm test`.
- Ein Repository ohne Submodule. Diese Prüfung unterstützt keine Submodule.

## Einen Agent beauftragen {#ask-an-agent}

Die App hat keine Schaltfläche für diese Prüfung. Am schnellsten geht es, wenn Sie einen Agent beauftragen, der im Repository arbeitet. Ändern Sie die Namen und den Befehl:

```text
Check whether the branches rate-limit and rate-limit-docs work together on top of main. Use leapmux worktree overlap, preview, and verify, and run "npm ci && npm test" on the combined result. Do not merge anything. Tell me what fails and which branch causes it.
```

Wenn Sie [`/leapmux-delegate`](/docs/cli/agent-skills/) verwenden, führt Ihr Agent diese Prüfung von selbst aus, bevor Sie mergen.

## Selbst prüfen {#check-it-yourself}

Öffnen Sie einen Terminal-Tab von LeapMux im Haupt-Checkout. Die Befehle verwenden dann diesen Rechner und dieses Repository.

1. Suchen Sie nach Dateien, die beide Branches geändert haben, und nach Merge-Konflikten:

   ```sh
   leapmux worktree overlap --base main --check-merge branch:rate-limit branch:rate-limit-docs
   ```

   Der Befehl listet die Dateien auf, die beide Branches geändert haben. Die Zeile mit beiden Worktrees beginnt mit `clean` oder mit `conflict`. Bitten Sie nach einem Konflikt einen der Agents, den anderen Branch in seinen eigenen Branch zu mergen, und beginnen Sie von vorn.

2. Kombinieren Sie die Branches und speichern Sie das Ergebnis als Snapshot. Ein Snapshot enthält die gemergten Dateien, aber keinen Branch und keinen Verlauf. Die Reihenfolge der Branches ist die Reihenfolge des Merges:

   ```sh
   SNAP=$(leapmux worktree preview --base main branch:rate-limit branch:rate-limit-docs -q)
   ```

   Wenn ein Worktree nicht committete Änderungen hat, stoppt der Befehl. Bitten Sie den Agent, sie zu committen. Sie können auch `--committed` hinzufügen, um sie auszulassen, oder `--working`, um sie einzubeziehen. `--working` bezieht eine neue Datei nur dann ein, wenn Sie `--include-untracked <path>` hinzufügen.

3. Führen Sie Ihre Tests auf dem Snapshot aus:

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --require-current -- sh -c 'npm ci && npm test'
   ```

   LeapMux schreibt die Dateien in einen temporären Ordner, führt dort den Befehl aus und löscht den Ordner. Der Befehl gibt `passed` aus und endet mit Exit-Code 0, oder er gibt `failed` mit dem Ende der Testausgabe aus und endet mit Exit-Code 1. Mit `--require-current` endet er mit Exit-Code 5, wenn sich ein Branch seit Schritt 2 geändert hat.

Der temporäre Ordner enthält nur die Dateien, die Git verfolgt. Er hat kein `node_modules` und keine `.env`, daher muss Ihr Befehl alles erzeugen, was er benötigt. Der Ordner ist keine Sandbox: Der Befehl läuft mit Ihren Rechten.

Wenn die Tests erfolgreich sind, mergen Sie die Branches wie gewohnt und führen Sie die Tests auf `main` noch einmal aus. Das ist wichtig, wenn `main` in der Zwischenzeit neue Commits erhalten hat oder wenn ein Test den Git-Verlauf liest.

## Auf einem anderen Rechner prüfen {#check-it-on-another-machine}

Das ist nützlich, wenn Sie auf einem Mac arbeiten und unter Linux testen möchten oder wenn Ihr Computer zu langsam ist. Der andere Rechner muss einer Ihrer [Worker](/docs/machines/workers/) sein. Er benötigt keine Kopie des Repositorys.

1. Sehen Sie nach, was LeapMux senden würde, und prüfen Sie, ob der Rechner bereit ist. Dabei wird noch nichts gesendet:

   ```sh
   leapmux worktree status "$SNAP" --files
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --dry-run -- sh -c 'npm ci && npm test'
   ```

   Der erste Befehl listet jede Datei auf. Suchen Sie nach Secrets, die jemand versehentlich committet hat.

2. Senden Sie den Snapshot und führen Sie die Tests dort aus:

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --allow-transfer -- sh -c 'npm ci && npm test'
   ```

Wiederholen Sie `--on`, um mehrere Rechner gleichzeitig zu verwenden. Die Tests starten, wenn alle Rechner bereit sind.

`Ctrl+C` beendet nur die Ausgabe, und die Tests laufen weiter. Am Anfang gibt der Befehl die ID des Laufs aus. Mit ihr können Sie das Ergebnis später ansehen oder die Tests stoppen:

```sh
leapmux worktree status <run> --follow
leapmux worktree cancel <run>
```

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **`cleanup unconfirmed` im Ergebnis:** LeapMux konnte nicht prüfen, ob das Programm beendet und der temporäre Ordner gelöscht ist. Sehen Sie auf diesem Rechner nach, bevor Sie den Befehl erneut ausführen.
- **Die Verbindung bricht ab, während Sie einen Lauf starten:** Verwenden Sie `leapmux worktree status <run>`. Wenn der Befehl `unknown` zeigt, kann LeapMux nicht feststellen, ob die Tests gestartet sind. Brechen Sie den Lauf ab und starten Sie einen neuen.
- **Der Start dauert zu lange:** Jeder Rechner muss innerhalb von 15 Minuten bereit sein, einschließlich der Übertragung. Eine Übertragung von 1 GiB über eine Verbindung mit einer Verzögerung von 30 ms dauert bereits länger. Die maximale Größe beträgt 2 GiB.
- **Der Snapshot ist nicht mehr vorhanden:** LeapMux löscht einen Snapshot nach 24 Stunden. Erstellen Sie einen neuen.
- **Dateien von Git LFS fehlen:** Der temporäre Ordner enthält nur die kleinen Zeigerdateien.

## Nächste Schritte {#next-steps}

- [Eine Änderung prüfen und Kommentare senden](/docs/guides/review-a-change/): Lesen Sie die Änderung jedes Agents, bevor Sie mergen.
- [Agents aus der CI heraus starten](/docs/guides/run-in-ci/): Testen Sie jeden Push, ohne einen Befehl einzugeben.
- [`leapmux worktree verify`](/docs/reference/commands/git-and-files/#leapmux-worktree-verify): alle Optionen und die Ausgabe für Skripte.
