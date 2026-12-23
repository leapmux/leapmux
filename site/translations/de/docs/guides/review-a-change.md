---
title: "Eine Änderung prüfen und Kommentare senden"
description: "Lesen Sie den Diff eines Agents, kommentieren Sie einzelne Zeilen, verfolgen Sie die Korrektur, committen und pushen Sie und öffnen Sie einen Pull Request."
type: docs
weight: 2
source_blob: 497e5cbb1a2b6c5c911d25ef0b6b19363ae03e10
---

Diese Anleitung zeigt, wie Sie die Arbeit eines Agents wie die eines Kollegen prüfen: Sie lesen den Diff, kommentieren Zeilen, prüfen die Korrektur und pushen das Ergebnis.

{{< video-clip src="review-and-fix" alt="Neben dem Chat erscheint der Diff einer Änderung. Die prüfende Person zieht mit der Maus über die Zeilennummern von drei Zeilen und zitiert die Zeilen mit einer Notiz im Composer des Agents. Der Agent korrigiert den Vergleich, während der Diff der Datei folgt." caption="Ziehen Sie mit der Maus über die Zeilennummern, zitieren Sie die Zeilen mit einer Notiz und sehen Sie zu, wie der Diff der Korrektur folgt." >}}

## Bevor Sie beginnen {#before-you-begin}

- Ein Agent hat Dateien in einem Git-Repository geändert und seinen Durchgang abgeschlossen.
- Die Änderung ist nicht committet. LeapMux vergleicht die Dateien mit dem letzten Commit, daher zeigt eine committete Änderung keinen Diff. Diesen Fall beschreibt der Abschnitt [Der Agent hat bereits committet](#the-agent-already-committed).

## Die Änderung in der App prüfen {#review-the-change-in-the-app}

1. Wählen Sie den Tab des Agents aus. Der Abschnitt **Files** auf der rechten Seite zeigt den Ordner dieses Agents. Wenn die rechte Seitenleiste ausgeblendet ist, drücken Sie `⇧⌘]` / `Ctrl+Shift+]`.
2. Wählen Sie **Changed** aus. Die Liste zeigt jede geänderte und jede neue Datei.
3. Klicken Sie auf eine Datei. Der Diff öffnet sich in einem Tab. Wenn Sie gleichzeitig den Chat sehen möchten, klicken Sie in der Tab-Leiste auf **Split Vertically** und ziehen Sie den Tab der Datei auf die Tab-Leiste der neuen Kachel.
4. Ziehen Sie mit der Maus über die Zeilennummern der Zeilen, die Sie besprechen möchten, und klicken Sie auf **Quote**. Der Pfad, die Zeilennummern und der Code werden in den Composer eingefügt, das Nachrichtenfeld des Agents.
5. Schreiben Sie Ihren Kommentar unter die zitierten Zeilen, zum Beispiel:

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

6. Wiederholen Sie die Schritte 3 bis 5 für andere Zeilen. Klicken Sie dann auf **Send**.
7. Beobachten Sie den Diff. Er folgt der Datei, sodass Sie die Korrektur sehen, sobald der Agent sie speichert.
8. Klicken Sie auf **New Terminal**, öffnen Sie das Terminal im selben Ordner und führen Sie die Prüfung Ihres Projekts aus, zum Beispiel `npm test`.

Wiederholen Sie diese Schritte, bis Sie mit der Änderung einverstanden sind.

## Committen, pushen und einen Pull Request öffnen {#commit-push-and-open-a-pull-request}

Bitten Sie den Agent darum. Er kennt die Änderung und kann daher die Commit-Nachricht schreiben:

```text
Commit this change with a short message that says why. Then push the branch.
```

LeapMux hat keinen Befehl für einen Pull Request. Bitten Sie den Agent, einen zu öffnen, oder führen Sie das Tool Ihres Git-Hosting-Dienstes in einem Terminal-Tab aus. Ein Beispiel mit der GitHub CLI:

```sh
gh pr create --fill
```

Wenn Sie den letzten Tab eines Worktrees schließen, fragt LeapMux, was mit dem Ordner und dem Branch geschehen soll. Die Seite [Worktrees schließen und löschen](/docs/workspace/close-and-delete-worktrees/) erklärt jede Auswahlmöglichkeit.

## Der Agent hat bereits committet {#the-agent-already-committed}

Die Liste **Changed** ist dann leer. Öffnen Sie einen Terminal-Tab im Ordner des Agents und vergleichen Sie den Branch mit `main`:

```sh
leapmux git diff --base main
```

Die Ausgabe enthält auch die nicht committeten Änderungen. Senden Sie Ihre Kommentare mit dem Pfad und der Zeilennummer. Wenn Sie die nächste Änderung in der Liste **Changed** sehen möchten, weisen Sie den Agent an, nicht zu committen, bevor Sie die Änderung geprüft haben.

## Über die Befehlszeile {#from-the-command-line}

Öffnen Sie einen Terminal-Tab von LeapMux im Ordner des Agents. Lesen Sie den Diff und listen Sie Ihre Agents auf:

```sh
leapmux git diff --base main
leapmux agent list
```

Senden Sie einen Kommentar. Ersetzen Sie `rate-limit` durch den Titel Ihres Agents. `--wait` gibt die Antwort aus, wenn der Agent fertig ist:

```sh
leapmux agent send title:rate-limit "In src/login.js, use a comparison in constant time, and add a test." --wait
```

Prüfen Sie das Ergebnis, committen Sie es und pushen Sie den Branch:

```sh
npm test
leapmux git commit --all --message "Compare the token in constant time"
leapmux git push
```

## Nächste Schritte {#next-steps}

- [Eine zweite Meinung einholen](/docs/guides/second-opinion-review/): Lassen Sie einen anderen Agent die Änderung prüfen, bevor Sie sie selbst prüfen.
- [Dateien und Diffs](/docs/workspace/files-and-diffs/): gestagte Änderungen, die geteilte Ansicht und andere Dateitypen.
- [Parallele Arbeit vor dem Merge prüfen](/docs/guides/verify-parallel-work/): Prüfen Sie die Änderungen mehrerer Agents zusammen.
