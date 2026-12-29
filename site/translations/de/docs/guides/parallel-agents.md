---
title: "Agents parallel ausführen"
description: "Teilen Sie eine Aufgabe auf zwei Agents mit eigenen Git-Worktrees auf, beantworten Sie Fragen, prüfen und mergen Sie beide Ergebnisse und räumen Sie auf."
type: docs
weight: 1
source_blob: 8ba5ffbf09d83589914692b9dff54338cafb7c75
---

In dieser Anleitung teilen Sie eine Aufgabe auf zwei Agents auf, die gleichzeitig arbeiten. Jeder Agent erhält einen eigenen Git-Worktree, also einen separaten Ordner mit eigenem Branch. Dadurch überschreiben sich die Agents nicht gegenseitig ihre Dateien.

Das Beispiel ergänzt die Anmeldung eines Webdienstes um ein Ratenlimit. Claude Code schreibt den Code, und Codex schreibt die Dokumentation.

## Bevor Sie beginnen {#before-you-begin}

- Ein Git-Repository mit mindestens einem Commit auf dem Rechner, auf dem Ihre Agents laufen.
- Zwei Agents, die in LeapMux funktionieren. Sie können auch denselben Agent zweimal starten.
- Zwei Aufgaben, die unterschiedliche Dateien ändern. Wenn Agents dieselben Zeilen ändern, entsteht beim Mergen ein Konflikt.

## In der App {#in-the-app}

1. Klicken Sie in der Tab-Leiste auf **New Agent**, oder drücken Sie `⌘N` / `Ctrl+N`, und wählen Sie den Ordner Ihres Repositorys aus.
2. Klicken Sie auf die Schaltfläche mit dem Branch, zum Beispiel `main · Use Current State`, und wählen Sie **Create New Worktree** aus.
3. Geben Sie `rate-limit` als **Branch name** ein und prüfen Sie, ob der **Base branch** `main` ist.
4. Wählen Sie unter dem Nachrichtenfeld Claude Code aus und aktivieren Sie **Keep Draft**.
5. Geben Sie die erste Aufgabe ein und klicken Sie auf **Send**:

   ```text
   Add a rate limit to the login endpoint. Change only src/ and test/. Install the dependencies first. Run npm test, and do not commit.
   ```

   Der Agent startet im Hintergrund, und der Launcher bleibt geöffnet.
6. Geben Sie `rate-limit-docs` als **Branch name** ein, wählen Sie Codex aus, geben Sie die zweite Aufgabe ein und klicken Sie auf **Send**:

   ```text
   Describe the rate limit of the login endpoint in docs/login.md: at most 10 attempts in 5 minutes. Change only docs/, and do not commit.
   ```

Die linke Seitenleiste zeigt jetzt eine Zeile für jeden Branch mit dem Tab seines Agents. Sie können an etwas anderem arbeiten. Drücken Sie `⇧⌘A` / `Ctrl+Shift+A`, um zum nächsten Tab zu wechseln, der Ihre Aufmerksamkeit erfordert, und beantworten Sie dort die Frage oder die Genehmigungsanfrage.

Wenn beide Agents fertig sind, schließen Sie die Arbeit ab:

1. Prüfen Sie jeden Branch. Die Seite [Eine Änderung prüfen und Kommentare senden](/docs/guides/review-a-change/) zeigt, wie das geht.
2. Bitten Sie jeden Agent, seine Arbeit zu committen.
3. Öffnen Sie einen Terminal-Tab im Haupt-Checkout und mergen Sie die Branches. Ersetzen Sie `npm test` durch die Prüfung Ihres Projekts:

   ```sh
   git switch main
   git merge rate-limit
   git merge rate-limit-docs
   npm test
   ```

4. Schließen Sie den Tab jedes Agents und wählen Sie im Dialog **Delete Worktree** aus. Damit löschen Sie auch den Branch, den Sie nach dem Merge nicht mehr benötigen.

## Mit einem Koordinator {#with-one-coordinator}

Ein einzelner Agent kann diese Schritte für Sie ausführen. [Installieren Sie die Agent Skills](/docs/cli/agent-skills/), starten Sie einen Agent im Repository und senden Sie diese Nachricht:

```text
/leapmux-delegate Split this work over two agents, each in its own worktree from main:
1. Add a rate limit to the login endpoint in src/, with tests.
2. Describe the rate limit in docs/login.md.
Check that npm test passes on the combined result. Tell me what is ready to merge.
```

Die neuen Agents erscheinen als untergeordnete Tabs unter dem Koordinator. Er beantwortet ihre Routinefragen, prüft ihre Änderungen und fragt Sie, bevor er etwas Riskantes tut. Wenn Sie eine [Rolle](/docs/workspace/shared-memory/#give-an-agent-a-role) mit mehreren Agents definiert haben, können Sie diese Rolle auch verwenden, um mehrere Agents verschiedene Ansätze vergleichen zu lassen:

```text
/leapmux-council --role Architect Compare Redis and in-memory storage for the login rate limit.
```

{{< video-clip src="agent-team" alt="Ein Agent teilt seine Kachel in ein Raster und startet drei Agents als untergeordnete Tabs, jeden in einem eigenen Git-Worktree. Die untergeordneten Tabs erscheinen in der Seitenleiste unter ihm. Jeder dieser Agents bearbeitet eine Datei, und der erste Agent meldet ihre Ergebnisse." caption="Ein Agent startet drei andere, wartet auf sie und meldet die Ergebnisse." >}}

## Über die Befehlszeile {#from-the-command-line}

Öffnen Sie einen Terminal-Tab von LeapMux im Haupt-Checkout auf dem Branch `main`. Die Befehle verwenden dann diesen Rechner und dieses Repository.

Starten Sie beide Agents und speichern Sie deren IDs in Variablen:

```sh
A=$(leapmux agent open --provider claude --worktree rate-limit --base main -q \
  --message "Add a rate limit to the login endpoint in src/, with tests. Install the dependencies first, run npm test, and commit.")
B=$(leapmux agent open --provider codex --worktree rate-limit-docs --base main -q \
  --message "Describe the rate limit of the login endpoint in docs/login.md, and commit.")
```

Jeder Agent startet mit Ihren [Startstandards](/docs/agents/permissions/#launch-defaults) (standardmäßig **Smart**-Berechtigungen), was die Zahl der Rückfragen verringert. Die Seite [Berechtigungen und Genehmigungen](/docs/agents/permissions/) erklärt dies.

Warten Sie, bis jeder Agent fertig ist oder eine Antwort benötigt:

```sh
leapmux agent wait "$A" "$B" --timeout 30m
leapmux agent requests "$A" "$B"
```

Wenn der zweite Befehl eine Anfrage zeigt, beantworten Sie diese im Tab des Agents oder mit `leapmux agent approve "$A"`. Führen Sie dann beide Befehle noch einmal aus.

Lesen Sie beide Änderungen, mergen Sie sie und führen Sie Ihre Prüfung aus:

```sh
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit -q)"
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit-docs -q)"
git merge rate-limit
git merge rate-limit-docs
npm test
```

Schließen Sie die Tabs und entfernen Sie die Worktrees mit ihren Branches. `worktree remove` weigert sich, Commits zu löschen, die nirgendwo sonst existieren, zum Beispiel die eines Branches, den Sie weder gemergt noch gepusht haben:

```sh
leapmux agent close "$A" "$B" --worktree keep
leapmux worktree remove branch:rate-limit
leapmux worktree remove branch:rate-limit-docs
```

## Nächste Schritte {#next-steps}

- [Parallele Arbeit vor dem Merge prüfen](/docs/guides/verify-parallel-work/): Testen Sie das kombinierte Ergebnis, bevor Sie `main` ändern.
- [Eine zweite Meinung einholen](/docs/guides/second-opinion-review/): Lassen Sie einen anderen Agent das Ergebnis prüfen.
- [Worktrees schließen und löschen](/docs/workspace/close-and-delete-worktrees/): Behalten oder löschen Sie die Arbeit und finden Sie alte Worktrees.
