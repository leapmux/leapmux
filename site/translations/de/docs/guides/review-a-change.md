---
title: "Eine Änderung prüfen und Kommentare senden"
description: "Änderungen eines Agents auf einem Branch lesen, Zeilen kommentieren, alle Kommentare gesammelt senden, dann committen, pushen und einen Pull Request öffnen."
type: docs
weight: 2
source_blob: 9512c5809034fe05c888f48aa9e6c1bc73f7eee9
---

Diese Anleitung zeigt, wie Sie die Arbeit eines Agents wie die eines Kollegen prüfen: Sie lesen den Diff, kommentieren Zeilen, prüfen die Korrektur und pushen das Ergebnis.

{{< video-clip src="review-and-fix" alt="Neben dem Chat erscheint der Diff einer Änderung. Die prüfende Person zieht mit der Maus über die Zeilennummern von drei Zeilen und zitiert die Zeilen mit einer Notiz im Composer des Agents. Der Agent korrigiert den Vergleich, während der Diff der Datei folgt." caption="Der kurze Weg für einen einzelnen Kommentar: Zitieren Sie die Zeilen in Ihrer Nachricht und sehen Sie zu, wie der Diff der Korrektur folgt." >}}

## Bevor Sie beginnen {#before-you-begin}

- Ein Agent hat auf einem Branch eines Git-Repositorys Dateien geändert und seinen Durchgang abgeschlossen. Ob er die Änderung committet hat, spielt keine Rolle.

## Die Änderung in der App prüfen {#review-the-change-in-the-app}

1. Wählen Sie den Tab des Agents aus. Der Abschnitt **Files** auf der rechten Seite zeigt den Ordner dieses Agents. Wenn die rechte Seitenleiste ausgeblendet ist, drücken Sie `⌥⌘]` / `Ctrl+Alt+]`.
2. Wählen Sie **Branch** aus. Die Liste zeigt jede Datei, die vom Basis-Branch abweicht, zum Beispiel von `main`. Dazu zählen die Commits des Branches, die nicht committeten Änderungen und die neuen Dateien.
3. Klicken Sie auf eine Datei. Der Diff öffnet sich in einem Tab. Wenn Sie gleichzeitig den Chat sehen möchten, klicken Sie in der Tab-Leiste auf **Split Vertically**. Klicken Sie mit der rechten Maustaste auf den Datei-Tab, wählen Sie **Move to Tile** und dann die leere Kachel aus.
4. Ziehen Sie mit der Maus über die Zeilennummern der Zeilen, die Sie besprechen möchten – auch über gelöschte und hinzugefügte Zeilen zusammen –, und klicken Sie in der kleinen Symbolleiste auf **Comment**. Schreiben Sie Ihren Kommentar in Markdown in die Inline-Karte, klicken Sie bei Bedarf auf **Attach File** und klicken Sie auf **Add Comment**. Ein Beispiel:

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

   Der Kommentar ist ein Entwurf. Der Agent erhält ihn noch nicht. Sie können auch Text in gerendertem Markdown, in einer HTML-Vorschau, in einem Artefakt, in einer Chat-Nachricht oder in einem Terminal markieren, um dort einen Kommentarentwurf hinzuzufügen.

   Wenn Sie die Zeilen nicht verstehen, klicken Sie auf **Ask in Side Chat…** statt auf **Comment**. **Add as Comment** unter der Antwort beginnt einen Kommentar mit dem Text der Antwort. Siehe [In einem Nebenchat fragen](/docs/agents/chat/#ask-in-a-side-chat).
5. Wenn Sie die ganze Datei gelesen haben, schalten Sie über dem Diff **Mark Viewed** (als angesehen markieren) ein. Die Liste zeigt dann, wie viele Dateien Sie angesehen haben.
6. Wiederholen Sie die Schritte 3 bis 5 für die anderen Dateien.
7. Öffnen Sie **Drafts** in der Titelleiste oder unter einer Datei, um Ihre Entwürfe aus jedem Tab heraus anzusehen, zu bearbeiten oder direkt anzuspringen, wählen Sie den Empfänger im Menü **Target Agent** und klicken Sie auf die Senden-Schaltfläche (zum Beispiel **Send 3 Comments**). Der Agent erhält alle Kommentare in einer einzigen Nachricht, jeweils mit der Stelle, dem zitierten Ausschnitt und den Anhängen. Große Mengen an Kommentaren werden automatisch in geordnete Teile aufgeteilt.
8. Beobachten Sie den Diff. Er folgt der Datei, sodass Sie die Korrektur sehen, sobald der Agent sie speichert.
9. Wenn sich eine Datei ändert, nachdem Sie sie markiert haben, verliert sie in der Liste das Badge **Viewed**. Öffnen Sie die Datei noch einmal und klicken Sie darunter auf **Since Last Review**. Der Diff zeigt dann nur, was sich seit Ihrer Markierung geändert hat.
10. Klicken Sie auf **New Terminal**, öffnen Sie das Terminal im selben Ordner und führen Sie die Prüfung Ihres Projekts aus, zum Beispiel `npm test`.

Wiederholen Sie diese Schritte, bis Sie mit der Änderung einverstanden sind. Wenn Sie Zeilen lieber zusammen mit einer eigenen Nachricht senden möchten, klicken Sie auf **Quote** statt auf **Comment**. Die Seite [Dateien und Diffs](/docs/workspace/files-and-diffs/#send-lines-to-an-agent) erklärt, wie das geht.

Wenn drei oder mehr Workspaces auf Ihre Prüfung warten, zeigt die linke Seitenleiste einen Hinweis, zum Beispiel **127 unreviewed lines in 4 workspaces**. Klicken Sie auf den Hinweis, um die Anzahl der noch nicht geprüften Zeilen in jedem Workspace zu sehen, und wählen Sie einen Workspace, um die Liste seiner geänderten Dateien in **Branch** zu öffnen. Siehe [Sehen, was Sie noch nicht geprüft haben](/docs/workspace/attention/#see-what-you-did-not-review).

## Den Basis-Branch wählen {#choose-the-base-branch}

LeapMux vergleicht den Branch mit dem Commit, an dem er vom Basis-Branch abzweigt. Eine Änderung, die jemand später auf `main` vorgenommen hat, erscheint daher nicht.

Der Basis-Branch ist der Standard-Branch von `origin`. Ohne Remote-Repository ist es `main` oder `master`. Um einen anderen zu wählen, klicken Sie auf den Text über der Liste, zum Beispiel **4 changed since main**, und wählen Sie einen Branch aus. LeapMux merkt sich Ihre Auswahl für diesen Checkout auf diesem Gerät.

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

## Über die Befehlszeile {#from-the-command-line}

Öffnen Sie einen Terminal-Tab von LeapMux im Ordner des Agents. Listen Sie die Dateien des Branches auf und lesen Sie den Diff. `--base` legt den Basis-Branch fest:

```sh
leapmux git review status --base main
leapmux git diff --base main
```

Schreiben Sie einen Kommentar zu den Zeilen 12 bis 14 einer Datei und markieren Sie eine andere Datei als angesehen. In der App und auf der Befehlszeile sind Ihre Kommentare und Markierungen dieselben:

```sh
leapmux git review comment create src/login.js:12-14 "Use a comparison in constant time, and add a test."
leapmux git review mark src/session.js
```

Senden Sie alle Kommentare. Ersetzen Sie `rate-limit` durch den Titel Ihres Agents:

```sh
leapmux git review send title:rate-limit
```

Wenn sich eine Datei ändert, nachdem Sie sie markiert haben, zeigt dieser Befehl nur die spätere Änderung:

```sh
leapmux git review diff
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
- [Befehle für Git](/docs/reference/commands/git-and-files/#leapmux-git-review): alle Optionen von `leapmux git review`.
- [Parallele Arbeit vor dem Merge prüfen](/docs/guides/verify-parallel-work/): Prüfen Sie die Änderungen mehrerer Agents zusammen.
