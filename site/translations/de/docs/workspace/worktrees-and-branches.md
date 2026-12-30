---
title: "Worktrees und Branches"
description: "Geben Sie jedem Agent einen eigenen Git-Worktree, bereiten Sie ihn vor, wechseln oder erstellen Sie einen Branch und committen und pushen Sie das Ergebnis."
type: docs
weight: 6
source_blob: f5c95fe26b11ecc63e531e559457159f073246e5
---

Zwei Agents, die im selben Ordner arbeiten, überschreiben sich gegenseitig die Dateien. Diese Seite zeigt, wie Sie jedem Agent einen eigenen Git-Worktree geben, wie Sie den Branch wechseln und wie Sie die Arbeit pushen. Was Sie nach Abschluss der Arbeit tun, beschreibt die Seite [Worktrees schließen und löschen](/docs/workspace/close-and-delete-worktrees/).

Ein **Worktree** ist ein zweiter Ordner mit einer eigenen Kopie der Dateien eines Repositorys und einem eigenen Branch. Alle Worktrees eines Repositorys teilen sich eine Historie. Sie können die Branches daher wie gewohnt mergen. Der Ordner, den Sie geklont haben, ist der **Haupt-Checkout**.

## Einem Agent einen eigenen Worktree geben {#give-an-agent-its-own-worktree}

Sie benötigen ein Git-Repository mit mindestens einem Commit.

1. Klicken Sie in der [Tab-Leiste](/docs/workspace/open-a-tab/) auf **New Agent**. Dadurch öffnet sich der Launcher, das Formular für einen neuen Tab.
2. Wählen Sie den obersten Ordner des Repositorys aus. Im Launcher ist [der Ordner des aktuellen Tabs](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab) vorausgewählt. Bei einem Unterordner zeigt er keine Git-Schaltfläche.
3. Klicken Sie auf die Schaltfläche, die den Branch und **Use Current State** zeigt, und wählen Sie **Create New Worktree**.
4. Behalten Sie den vorgeschlagenen Namen unter **Branch name** bei oder geben Sie einen eigenen ein. Der neue Branch beginnt beim letzten Commit des Branches unter **Base branch**.
5. Schreiben Sie Ihre Nachricht und starten Sie den Agent.

Die linke Seitenleiste zeigt eine neue Zeile mit dem Repository und dem neuen Branch. Darunter befindet sich der Tab des Agents.

{{< screenshot src="launcher-git-options" alt="Launcher für einen Agent mit der Git-Schaltfläche main, Use Current State und ihrem geöffneten Menü, das die fünf Git-Modi auflistet" caption="Die Git-Schaltfläche des Launchers zeigt den Branch und den Git-Modus." >}}

{{< callout type="warning" >}}
Im Launcher ist **Use Current State** voreingestellt. Dieser Modus erstellt keinen Worktree. Zwei Agents, die Sie auf diese Weise in einem Ordner starten, teilen sich die Dateien, den Branch und die gestagten Änderungen. Das gilt auch für einen zweiten Agent, den Sie aus dem Tab eines Agents in einem Worktree starten.
{{< /callout >}}

LeapMux legt den Worktree neben dem Repository an, in einem Ordner mit der Endung `-worktrees`:

```text
~/code/shop/                      the main checkout
~/code/shop-worktrees/fix-login/  the worktree of the branch fix-login
```

Ein Worktree trennt Dateien. Er schränkt nicht ein, was ein Agent auf dem Rechner tun kann. Siehe dazu [Berechtigungen und Genehmigungen](/docs/agents/permissions/).

## Einen neuen Worktree vorbereiten {#prepare-a-new-worktree}

Ein neuer Worktree enthält nur die Dateien, die im letzten Commit des Basis-Branches enthalten sind. Ihre nicht committeten Änderungen fehlen und ebenso die Dateien, die Git ignoriert, zum Beispiel `.env`, `node_modules` und Build-Ausgaben.

LeapMux kopiert diese Dateien nicht und führt keinen Setup-Befehl aus. Bevor Sie das Projekt ausführen, kopieren Sie die Dateien und installieren Sie die Abhängigkeiten in einem Terminal, oder senden Sie dem Agent zuerst diese Nachricht:

{{< copy-prompt label="Erste Nachricht an einen Agent in einem neuen Worktree" >}}
Dieser Ordner ist ein neuer Git-Worktree. Kopiere die Datei .env aus dem Haupt-Checkout, den du mit „git worktree list“ findest. Installiere dann die Abhängigkeiten des Projekts.
{{< /copy-prompt >}}

## Die fünf Git-Modi {#the-five-git-modes}

Der Launcher für einen Agent und der Launcher für ein Terminal haben dieselben Git-Modi:

| Modus | Wo sich der Tab öffnet | Was mit Ihren nicht committeten Änderungen geschieht |
| --- | --- | --- |
| **Use Current State** | Im Ordner, auf dessen aktuellem Branch | Der neue Tab sieht sie. |
| **Switch to Branch** | Im Ordner, auf einem anderen Branch | Git behält sie oder verweigert den Wechsel. |
| **Create New Branch** | Im Ordner, auf einem neuen Branch | Die Änderungen werden in den neuen Branch übernommen. |
| **Create New Worktree** | In einem neuen Ordner, auf einem neuen Branch | Die Änderungen bleiben im alten Ordner. |
| **Use Existing Worktree** | In einem Worktree, den Sie bereits haben | Die Änderungen bleiben im alten Ordner. Der neue Tab sieht die Änderungen des ausgewählten Worktrees. |

**Switch to Branch** und **Create New Branch** wechseln den Branch für jeden Tab in diesem Ordner. Ein Agent, der dort läuft, arbeitet mit den Dateien des neuen Branches weiter.

Wenn Sie einem Agent mehr als einen Ordner geben, gilt der Modus nur für den ersten.

## Den Branch eines Checkouts wechseln {#change-the-branch-of-a-checkout}

Sie können den Branch eines Ordners wechseln, während dessen Tabs geöffnet sind.

1. Öffnen Sie in der linken Seitenleiste das Menü **`⋯`** des Checkouts. Der Branch-Name unter dem Nachrichtenfeld eines Agents öffnet dasselbe Menü.
2. Wählen Sie **Switch to Branch…**, **Create New Branch…** oder **Create New Worktree…**.
3. Wählen Sie den Branch aus und klicken Sie auf **Apply**.

{{< screenshot src="branch-context-menu" alt="Menü eines Checkouts in der Seitenleiste mit New Tab Here, Pin Checkout, Switch to Branch, Create New Branch, Create New Worktree, Mention in Chat, Move Checkout to New Workspace, Archive Checkout Tabs, Delete Worktree und Listen von Agents und Shells" caption="Das Menü eines Checkouts öffnet sich in der linken Seitenleiste." >}}

Committen Sie Ihre Änderungen, bevor Sie zu einem anderen Branch wechseln. Andernfalls verweigert Git den Wechsel oder nimmt die Änderungen in den anderen Branch mit.

**Create New Worktree…** ändert die geöffneten Tabs nicht. Der Befehl öffnet einen neuen Agent oder ein neues Terminal in dem Worktree. Wählen Sie unter **Open as**, was davon geöffnet wird.

## Die Arbeit committen und pushen {#commit-and-push-the-work}

Bitten Sie den Agent, einen Commit zu erstellen, oder führen Sie `git` in einem Terminal-Tab aus. LeapMux hat keinen Befehl für einen Pull Request. Bitten Sie den Agent, einen zu erstellen, oder führen Sie ein Tool wie `gh` in einem Terminal-Tab aus.

Die Dialoge, die den letzten Tab schließen oder einen Worktree löschen, haben eine Schaltfläche, die die Arbeit vorher sichert:

- **Commit and Push** fügt alle Änderungen hinzu, committet sie mit der Nachricht `WIP` und pusht den Branch zu `origin`.
- **Push** erscheint, wenn es nichts zu committen gibt. Die Schaltfläche pusht den Branch zu `origin`.

In diesen Fällen hat der Dialog keine dieser Schaltflächen:

- Es gibt nichts zu committen, und `origin` enthält bereits alle Commits des Branches.
- Das Repository hat kein Remote mit dem Namen `origin`.
- In dem Checkout ist kein Tab geöffnet.

Git läuft auf dem Rechner des Checkouts und kann Sie nicht nach einem Passwort fragen. Richten Sie dort für ein privates Remote einen SSH-Agent oder einen Git Credential Helper ein. LeapMux bricht einen Push ab, der länger als 60 Sekunden dauert. Führen Sie für einen großen Push oder ein langsames Remote `git push` in einem Terminal-Tab aus.

## Einen Branch des Haupt-Checkouts löschen {#delete-a-branch-of-the-main-checkout}

Wenn Sie den Branch des Haupt-Checkouts löschen, bleibt der Ordner erhalten und wechselt zu einem anderen Branch. Ihre Tabs bleiben geöffnet und arbeiten auf diesem Branch weiter.

1. Öffnen Sie in der linken Seitenleiste das Menü **`⋯`** des Haupt-Checkouts und wählen Sie **Delete Branch…**.
2. Wählen Sie unter **Switch this working directory to:** den Branch aus, den der Ordner als Nächstes verwendet.
3. Klicken Sie auf **Delete Branch** und klicken Sie zur Bestätigung noch einmal darauf.

Durch das Löschen können Commits verloren gehen, die kein anderer lokaler Branch, kein Tag und kein Remote-Tracking-Branch enthält. Der Dialog zeigt dann, wie viele es sind, und auf der Schaltfläche steht **Force Delete Branch**. Pushen Sie zuerst den Branch oder aktivieren Sie das Kontrollkästchen, um diese Commits zu löschen. Wie Sie den Branch später wiederherstellen, beschreibt der Abschnitt [Einen gelöschten Branch zurückholen](/docs/workspace/close-and-delete-worktrees/#get-a-deleted-branch-back).

## Wenn LeapMux den Worktree nicht erstellen kann {#if-leapmux-cannot-create-the-worktree}

- **Der Pfad existiert bereits:** Es gibt dort bereits einen Ordner mit diesem Namen. Wählen Sie einen anderen Branch-Namen oder wählen Sie **Use Existing Worktree**.
- **Der Branch existiert bereits:** Wählen Sie einen anderen Namen. Um einen Branch zu verwenden, der bereits einen Worktree hat, wählen Sie **Use Existing Worktree**.

## Verwandte Seiten {#related}

- [Worktrees schließen und löschen](/docs/workspace/close-and-delete-worktrees/): Schließen Sie den letzten Tab, löschen Sie einen Worktree und finden Sie alte Worktrees.
- [Dateien und Diffs](/docs/workspace/files-and-diffs/): Sehen Sie sich die Änderungen eines Checkouts an, bevor Sie sie committen.
- [Agents parallel ausführen](/docs/guides/parallel-agents/): ein vollständiges Beispiel mit einem Worktree für jeden Agent.
- [Git- und Dateibefehle](/docs/reference/commands/git-and-files/): Erstellen und prüfen Sie Worktrees mit einem Skript.
