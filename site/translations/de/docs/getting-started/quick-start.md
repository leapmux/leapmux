---
title: "Schnellstart"
description: "Installieren Sie LeapMux, starten Sie in etwa fünf Minuten zwei Coding-Agents in eigenen Worktrees, prüfen Sie eine Änderung und schließen Sie die Arbeit ab."
type: docs
weight: 2
source_blob: 28be10180eb182b6663e308e8285a739b4351072
---

In etwa fünf Minuten installieren Sie LeapMux und führen zwei Coding-Agents nebeneinander in einem Repository aus. Danach prüfen Sie eine Änderung und schließen die Arbeit ab. Jeder Agent arbeitet in einem eigenen Ordner und auf einem eigenen Branch, sodass die beiden Agents ihre Dateien nicht gegenseitig überschreiben.

## Bevor Sie beginnen {#before-you-begin}

Sie benötigen:

- **Einen unterstützten Computer:** einen Mac mit Apple Silicon, einen Windows-PC (x64) oder einen Linux-Computer (x64 oder ARM64).
- **Einen Coding-Agent, der in Ihrem Terminal funktioniert:** Öffnen Sie ein neues Terminalfenster und führen Sie den Befehl Ihres Agents aus, zum Beispiel `claude --version` oder `codex --version`. Melden Sie sich dort bei dem Agent an, denn LeapMux verwendet diese Anmeldung und Ihr Abonnement. Verwenden Sie unter Windows PowerShell für diese Prüfung. LeapMux findet keinen Agent, den Sie nur in WSL installiert haben. Siehe [Unterstützte Agents](/agents/).
- **Ein Git-Repository:** Es liegt auf diesem Computer und enthält mindestens einen Commit.

## Zwei Agents ausführen {#run-two-agents}

{{% steps %}}

### LeapMux installieren und öffnen {#install-and-open-leapmux}

Folgen Sie den Schritten im Tab für Ihr Betriebssystem. Wenn Sie statt der Desktop-App einen Webbrowser verwenden möchten, wählen Sie den letzten Tab.

LeapMux Desktop öffnet sich mit einem Startbildschirm. Lassen Sie dort **Solo** ausgewählt. Solo führt alles auf diesem Computer aus und benötigt kein Konto.

{{< screenshot src="launcher-view" alt="Der erste Bildschirm von LeapMux mit den Karten Solo und Distributed und der Schaltfläche Connect. Solo ist ausgewählt." caption="Der Startbildschirm von LeapMux Desktop." >}}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [Laden Sie LeapMux für macOS herunter](/download/#macos), öffnen Sie die `.dmg`-Datei und ziehen Sie **LeapMux Desktop** in den Ordner „Programme“ (Applications). Wenn Sie Homebrew verwenden, führen Sie stattdessen diesen Befehl aus:

   {{< install-command kind="homebrew-desktop" >}}

2. Öffnen Sie **LeapMux Desktop**. Beim ersten Mal zeigt der Startbildschirm auch die Karte **Full Disk Access required**. LeapMux benötigt diese Berechtigung, um die Ordner in Ihrem Home-Verzeichnis zu lesen.
3. Klicken Sie auf **Open System Settings** und aktivieren Sie **LeapMux Desktop** in der Liste. LeapMux startet danach von selbst neu.
4. Klicken Sie auf **Connect**.
{{< /tab >}}

{{< tab name="Windows" >}}
1. [Laden Sie LeapMux für Windows herunter](/download/#windows) und führen Sie die `.msi`-Datei aus. Dafür sind keine Administratorrechte nötig.
2. Das Installationsprogramm ist nicht signiert. Wenn Windows vor einem unbekannten Herausgeber warnt, können Sie [die Datei prüfen](/docs/getting-started/installation/#install-leapmux-desktop). Klicken Sie dann auf „Weitere Informationen“ (More info) und auf „Trotzdem ausführen“ (Run anyway).
3. Öffnen Sie **LeapMux Desktop** über das Startmenü und klicken Sie auf **Connect**.
{{< /tab >}}

{{< tab name="Linux" >}}
1. Unter Debian oder Ubuntu [laden Sie das `.deb`-Paket herunter](/download/#linux). Verwenden Sie für eine andere Distribution das [AppImage](/docs/getting-started/installation/#install-leapmux-desktop).
2. Wechseln Sie in den Download-Ordner und installieren Sie das Paket:

   ```sh
   sudo apt install ./leapmux-desktop_*.deb
   ```

3. Öffnen Sie **LeapMux Desktop** über das Menü Ihres Desktops und klicken Sie auf **Connect**.
{{< /tab >}}

{{< tab name="Webbrowser" >}}
1. Installieren Sie unter macOS oder Linux den Befehl `leapmux`. Verwenden Sie für Windows die [Archivdatei](/download/#install-from-an-archive).

   {{< install-command kind="install-script" >}}

2. Starten Sie LeapMux:

   ```sh
   leapmux up
   ```

   Wenn Ihr Terminal `leapmux` nicht findet, führen Sie `~/.local/bin/leapmux up` aus.

3. Der Befehl fragt, wann LeapMux automatisch starten soll. Drücken Sie Enter, um die vorgeschlagene Antwort zu übernehmen: bei Ihrer Anmeldung oder, auf einem Linux-Server ohne Desktop, beim Hochfahren des Computers.
4. Geben Sie bei `Apply this configuration? [y/N]` den Buchstaben `y` ein. Wenn Sie nur Enter drücken, startet LeapMux nicht. Unter Windows fragt LeapMux auch nach dem Passwort Ihres Windows-Kontos.
5. Wenn der Befehl `Solo started.` ausgibt, öffnen Sie `http://127.0.0.1:4327` in Ihrem Browser.
6. Geben Sie zweimal ein neues Passwort für das Konto `solo` ein und klicken Sie auf **Set Password**.

Auf einem Server kann `sudo` in Schritt 4 nach Ihrem Passwort fragen. Führen Sie vor Schritt 5 `ssh -L 4327:127.0.0.1:4327 <user>@<server>` auf Ihrem eigenen Computer aus und lassen Sie dieses Terminal geöffnet. Öffnen Sie die Adresse dann in Ihrem eigenen Browser.
{{< /tab >}}
{{< /tabs >}}

Sie sehen jetzt die Überschrift **Start Working** mit einem Formular darunter. Die Dokumentation nennt dieses Formular den Launcher.

### Den ersten Agent starten {#start-the-first-agent}

Lassen Sie im Formular **Agent** ausgewählt. Die Zeile über dem Nachrichtenfeld gibt an, wo der Agent arbeitet. Die Zeile darunter gibt an, welchen Agent Sie verwenden.

{{< screenshot src="quick-start-launcher" alt="Das Formular mit der Überschrift Start Working: Das Repository payments-api ist ausgewählt, die Branch-Schaltfläche zeigt Create New Worktree, der Branch-Name lautet explore, und das Nachrichtenfeld enthält die Nachricht für den Agent" caption="Das Formular, bevor Sie auf **Send** klicken." >}}

1. Klicken Sie auf die Ordnerschaltfläche über dem Nachrichtenfeld. Die Schaltfläche zeigt den Namen Ihres Home-Verzeichnisses.
2. Klicken Sie auf Ihr Home-Verzeichnis, um es zu öffnen, und gehen Sie weiter zu Ihrem Repository. Sie können den Pfad auch in das Feld über der Liste eingeben. Klicken Sie dann auf **Use Folder**. Eine Branch-Schaltfläche erscheint, zum Beispiel `main · Use Current State`.
3. Klicken Sie auf die Branch-Schaltfläche und wählen Sie **Create New Worktree** aus.
4. Ersetzen Sie unter **Branch name** den vorgeschlagenen Namen durch `explore`.
5. Prüfen Sie den Agent unter dem Nachrichtenfeld. Wenn Sie einen anderen Agent oder ein anderes Modell verwenden möchten, klicken Sie auf den jeweiligen Namen.
6. Geben Sie diese Nachricht ein und klicken Sie auf **Send**:

   ```text
   Read this repository, and tell me in five sentences what it does. Do not change any file.
   ```

Ein Chat öffnet sich, und der Agent beginnt, Dateien zu lesen. Die linke Seitenleiste zeigt einen neuen Workspace, der Ihre Tabs enthält. Sein Titel ist der Anfang Ihrer Nachricht. Den Namen des Agents wählt LeapMux, zum Beispiel `Agent Gabe`.

Ein Worktree ist ein zweiter Ordner desselben Repositorys mit einem eigenen Branch. LeapMux erstellt ihn neben Ihrem Repository, in `<repository>-worktrees/explore`.

An zwei Stellen kann eine Antwort von Ihnen nötig sein:

- **Eine Genehmigungsanfrage über dem Nachrichtenfeld:** Ein Agent kann nachfragen, bevor er einen Befehl ausführt oder eine Datei ändert. Klicken Sie auf **Allow** oder **Deny**. Siehe [Berechtigungen und Genehmigungen](/docs/agents/permissions/).
- **Eine Leiste am oberen Rand von LeapMux Desktop:** Sie bietet Tools für die Verwendung außerhalb von LeapMux an. Klicken Sie auf **Not Now**. Sie können [die Tools später einrichten](/docs/cli/developer-tools/).

### Den zweiten Agent starten {#start-the-second-agent}

1. Klicken Sie in der Tab-Leiste über dem Chat auf **New Agent** (das Symbol mit den Sternen). Das Formular öffnet sich wieder mit demselben Repository.
2. Klicken Sie auf die Branch-Schaltfläche und wählen Sie **Create New Worktree** aus.
3. Ersetzen Sie unter **Branch name** den vorgeschlagenen Namen durch `readme-fix`.
4. Geben Sie diese Nachricht ein und klicken Sie auf **Send**:

   ```text
   Improve one unclear sentence in the README file. Do not change any other file, and do not commit.
   ```

Die Tab-Leiste enthält jetzt zwei Tabs. Beide Agents arbeiten gleichzeitig.

### Beide Agents nebeneinander anzeigen {#show-both-agents-side-by-side}

1. Klicken Sie am rechten Ende der Tab-Leiste auf **Split Vertically** (das Symbol mit zwei Spalten). Rechts öffnet sich eine neue, leere Kachel. Eine Kachel ist ein Bereich des Fensters mit eigener Tab-Leiste.
2. Ziehen Sie den Tab des zweiten Agents auf die Tab-Leiste der neuen Kachel.

{{< screenshot src="quick-start-split" alt="Das LeapMux-Fenster mit zwei Kacheln: Links beschreibt der erste Agent das Repository, und rechts zeigt der zweite Agent seine Änderung an der README-Datei" caption="Zwei Agents in einem Repository, jeder mit eigener Kachel, eigenem Ordner und eigenem Branch." >}}

Das Nachrichtenfeld am unteren Rand des Fensters gehört zu dem Chat, den Sie zuletzt angeklickt haben. Die Dokumentation nennt dieses Nachrichtenfeld den Composer.

### Die Änderung prüfen {#review-the-change}

1. Warten Sie, bis unter der Antwort des zweiten Agents die Zeile „Turn ended“ (Durchgang beendet) erscheint, und klicken Sie auf seinen Chat.
2. Wählen Sie in der rechten Seitenleiste unter **Files** die Ansicht **Changed** aus. Die Liste zeigt die Dateien, die sich vom letzten Commit dieses Worktrees unterscheiden.
3. Klicken Sie auf die README-Datei. Die Datei öffnet sich in einem neuen Tab, der den Chat verdeckt, und der Tab zeigt den alten und den neuen Text.

Wenn Sie eine Korrektur wünschen, klicken Sie auf den Tab des Agents, um den Chat wieder zu sehen, und senden Sie eine Nachricht. Sie können auch [Zeilen des Diffs mit einer Notiz senden](/docs/guides/review-a-change/).

### Die Arbeit abschließen {#finish-the-work}

1. Gehen Sie zurück zum Tab des zweiten Agents und senden Sie diese Nachricht:

   ```text
   Commit your change with a clear message.
   ```

2. Wenn wieder „Turn ended“ erscheint, schließen Sie den Tab der README-Datei und danach den Tab des Agents. Der Dialog **Close Last Tab** öffnet sich, weil kein anderer Tab diesen Worktree verwendet.
3. Wenn der Dialog **Push** zeigt, klicken Sie darauf, um den Branch an `origin` zu senden. Der Dialog bleibt geöffnet.
4. Klicken Sie auf eine dieser Schaltflächen, und klicken Sie zur Bestätigung noch einmal darauf:
   - **Close Anyway** belässt den Ordner und den Branch auf Ihrer Festplatte.
   - **Delete Worktree** löscht den Ordner und den Branch. Wenn Sie den Branch weder gepusht noch gemergt haben, verlieren Sie seine Commits.
5. Schließen Sie den Tab des ersten Agents. Dieser Agent hat nichts geändert. Klicken Sie daher auf **Delete Worktree** und bestätigen Sie.

LeapMux hat keine Schaltfläche für einen Pull Request. Bitten Sie den Agent, einen zu öffnen, bevor Sie seinen Tab schließen.

### Die Agents weiterlaufen lassen {#keep-the-agents-running}

Agents arbeiten nur, solange LeapMux läuft und der Computer nicht im Ruhezustand ist.

- **In LeapMux Desktop:** LeapMux wird beendet, wenn Sie sein Fenster schließen, und Ihre Agents stoppen. Damit sie weiterlaufen, klicken Sie oben links auf die Schaltfläche **Menu** und öffnen Sie **Preferences → Desktop**. Aktivieren Sie **Menu bar icon** unter macOS oder **Tray icon** unter Windows und Linux.
- **In einem Webbrowser:** Sie können den Browser schließen, und Ihre Agents laufen weiter. Wenn Sie den Start bei der Anmeldung gewählt haben, stoppt LeapMux, sobald Sie sich vom Computer abmelden.

Wenn Sie LeapMux erneut starten, sind Ihre Tabs und Unterhaltungen wieder da. Die Seite [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/) führt jeden Fall auf.

{{% /steps %}}

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **Ihr Agent fehlt, oder Sie sehen „No agents available“ (keine Agents verfügbar):** Prüfen Sie, ob der Befehl des Agents in einem neuen Terminalfenster funktioniert. Öffnen Sie dann das Agent-Menü unter dem Nachrichtenfeld und klicken Sie oben in der Liste auf die Schaltfläche zum Aktualisieren. Weitere Prüfungen finden Sie auf der Seite [Probleme mit Agents und Terminals beheben](/docs/troubleshooting/agents-and-terminals/).
- **Es erscheint keine Branch-Schaltfläche:** Der ausgewählte Ordner ist nicht der oberste Ordner eines Git-Repositorys. Wählen Sie den Ordner aus, der `.git` enthält.
- **Auf einem Mac können Sie nicht auf Connect klicken:** LeapMux hat noch keinen Festplattenvollzugriff (Full Disk Access). Wiederholen Sie Schritt 3 des Tabs für macOS.
- **Ein Agent kann Ihr Projekt nicht bauen oder testen:** Ein neuer Worktree enthält nur die Dateien Ihres letzten Commits. Daher fehlen dort der Ordner `node_modules` und die Datei `.env`. Der Abschnitt [Einen neuen Worktree vorbereiten](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) zeigt eine Nachricht, die den Agent bittet, sie hinzuzufügen.

## Nächste Schritte {#next-steps}

- [Agents parallel ausführen](/docs/guides/parallel-agents/): Verteilen Sie eine größere Aufgabe auf mehrere Agents.
- [Eine Änderung prüfen und Kommentare senden](/docs/guides/review-a-change/): Zitieren Sie Zeilen eines Diffs für den Agent und pushen Sie das Ergebnis.
- [So funktioniert LeapMux](/docs/getting-started/how-it-works/): Lernen Sie die wenigen Begriffe kennen, die in der übrigen Dokumentation vorkommen.
- [Ein Setup wählen](/docs/getting-started/choose-a-setup/): Fügen Sie einen weiteren Rechner, ein Smartphone oder ein Team hinzu.
