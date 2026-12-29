---
title: "So funktioniert LeapMux"
description: "Erfahren Sie, aus welchen drei Teilen LeapMux besteht, was Hub, Worker, Frontend, Workspace, Kachel, Tab und Checkout bedeuten und wo Ihre Daten liegen."
type: docs
weight: 4
source_blob: b312247284aacc4755245e3857f878c6bb6e7236
---

Diese Seite erklärt die Teile von LeapMux und die Begriffe, die in der übrigen Dokumentation vorkommen. Für den Einstieg benötigen Sie dieses Wissen nicht: Auf einem einzelnen Computer führt LeapMux alle Teile für Sie aus.

## Die drei Teile {#the-three-parts}

Jedes LeapMux-Setup besteht aus denselben drei Teilen:

- **Frontend:** die App, die Sie sehen. Das ist LeapMux Desktop oder eine Seite in Ihrem Webbrowser.
- **Worker:** das Programm, das Ihre Agents und Terminals ausführt. Es läuft auf dem Computer, auf dem Ihr Code liegt. Ein Setup kann mehrere Worker haben, einen auf jedem Computer.
- **Hub:** der Server dazwischen. Er übernimmt die Anmeldung, speichert Ihre Workspaces und Layouts und leitet Nachrichten zwischen dem Frontend und den Workern weiter.

```mermaid
flowchart LR
  FE["Frontend (Desktop-App oder Browser)"]
  Hub["Hub (Anmeldung, Layouts, Weiterleitung)"]
  W1["Worker auf Ihrem Laptop (Agents, Terminals, Dateien)"]
  W2["Worker auf einem Server (Agents, Terminals, Dateien)"]

  FE <--> Hub
  Hub <--> W1
  Hub <--> W2
```

Wo die Teile laufen, hängt von Ihrem Setup ab:

- **Solo-Modus:** Der Hub und ein Worker laufen zusammen auf einem Computer. So arbeitet LeapMux Desktop, wenn Sie **Solo** auswählen, und ebenso `leapmux up`. In diesem Modus gibt es ein einziges Konto für eine Person.
- **Distributed-Modus:** Der Hub läuft auf einem Server, und auf jedem Computer mit Code läuft ein eigener Worker. Mehrere Personen können einen Hub gemeinsam verwenden.

Auch ein Solo-Setup können Sie um weitere Computer erweitern. Die Seite [Ein Setup wählen](/docs/getting-started/choose-a-setup/) hilft Ihnen bei der Entscheidung.

## Was Sie im Fenster sehen {#what-you-see-in-the-window}

Das Fenster hat drei Spalten:

- **Linke Seitenleiste:** die Abschnitte **Workspaces**, **Archived**, **Workers** und **Usage**.
- **Mitte:** die Tabs eines Workspaces, angeordnet in Kacheln.
- **Rechte Seitenleiste:** die Abschnitte **Files**, **Artifacts**, **Goals & To-dos** und **Background tasks** für den Tab, den Sie gerade verwenden.

Vier Begriffe beschreiben, wie Ihre Arbeit organisiert ist:

| Begriff | Bedeutung | Wann es endet |
| --- | --- | --- |
| Workspace | Der Rahmen für eine Aufgabe, mit eigenen Tabs und eigenem Layout. Die Tabs können beliebige Ordner auf beliebigen Rechnern verwenden. | Wenn Sie den Workspace archivieren oder löschen. |
| Kachel (tile) | Ein Bereich der mittleren Spalte mit eigener Tab-Leiste. Wenn Sie Kacheln teilen, sehen Sie mehrere Tabs gleichzeitig. | Wenn Sie die Kachel schließen. Dabei können Sie die Tabs in eine andere Kachel verschieben. |
| Tab | Ein Agent, ein Terminal, eine Browserseite, eine Datei, ein Bild oder ein Artefakt (artifact). Auch das Nutzungs-Dashboard und die Liste der Artefakte sind Tabs. | Wenn Sie den Tab schließen. |
| Checkout | Ein Ordner mit einer Arbeitskopie eines Repositorys: Ihr eigener Ordner oder ein Git-Worktree. Jeder Agent arbeitet in einem Checkout. | Wenn Sie den Ordner löschen. Beim Schließen eines Tabs bleibt der Ordner erhalten, es sei denn, Sie entscheiden sich dafür, den Worktree zu löschen. |

Zwei weitere Begriffe bezeichnen Teile des Fensters. Der **Launcher** ist das Formular, mit dem Sie einen Tab öffnen. Der **Composer** ist das Nachrichtenfeld unter einem Chat.

Agents, Terminals und Dateien gehören jeweils zu einem Worker, den Sie beim Öffnen des Tabs auswählen. Sie können diese nur nutzen, solange der Worker läuft und verbunden ist.

Ein Workspace gehört zu genau einem Konto. Andere Personen auf demselben Hub können ihn nicht öffnen, und es gibt keine Einstellung, mit der Sie ihn freigeben können.

## Wo Ihre Daten liegen {#where-your-data-lives}

- **Auf dem Worker:** Ihre Repositorys, die Unterhaltungen mit Ihren Agents, die Ausgabe Ihrer Terminals und Ihre Artefakte. Jeder Worker speichert außerdem die Titel aller Ihrer Workspaces und das [gemeinsame Gedächtnis](/docs/workspace/shared-memory/) Ihrer Agents.
- **Auf dem Hub:** Konten, Layouts und Einstellungen.
- **In Ihrem Browser oder in der Desktop-App:** eine Kopie der Nachrichten, die Sie bereits angesehen haben, und die letzten Titel Ihrer Workspaces, damit beides schnell angezeigt wird.

Wenn Sie LeapMux auf einem einzelnen Computer verwenden, bleiben alle diese Daten dort. Die Seite [Verschlüsselung und Daten](/docs/security/encryption-and-data/) führt jede Datei auf und beschreibt, wie LeapMux sie schützt.

## Was die Verschlüsselung schützt {#what-encryption-protects}

Das Frontend und der Worker verschlüsseln alles, was sie einander senden. Der Hub leitet die verschlüsselten Nachrichten weiter. Ein Hub, der den Datenverkehr nur beobachtet, kann Ihre Chats, Terminals und Dateien daher nicht lesen. Auch die Titel Ihrer Workspaces und Ihr gemeinsames Gedächtnis, die er von einem Worker an die anderen weiterleitet, kann er nicht lesen. Namen und Zeitpunkte sieht er trotzdem, zum Beispiel Ihren Benutzernamen und den Zeitpunkt jeder Nachricht. Der Hub prüft außerdem, wer Sie sind. Die Verschlüsselung schützt Sie deshalb nicht vor einem Hub, den ein Angreifer kontrolliert. Die genauen Grenzen beschreibt die Seite [Vertrauensmodell](/docs/security/trust-model/).

## Was nach einem Neustart erhalten bleibt {#what-survives-a-restart}

Nach einem Neustart von LeapMux stehen Ihre Workspaces, Tabs und Unterhaltungen wieder zur Verfügung, und Sie setzen die Arbeit mit einer neuen Nachricht fort. Den Durchgang, den der Neustart unterbrochen hat, wiederholt LeapMux nicht. Ein Terminal zeigt seinen letzten Bildschirminhalt, aber das Programm darin läuft nicht mehr. Drücken Sie dort Enter, um eine neue Shell zu starten. Die Seite [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/) behandelt alle anderen Fälle, zum Beispiel den Ruhezustand und das Abmelden.

## Nächste Schritte {#next-steps}

- [Ein Setup wählen](/docs/getting-started/choose-a-setup/): Entscheiden Sie, wo der Hub und die Worker laufen.
- [Einen Agent starten](/docs/agents/start-an-agent/): Lernen Sie jede Option des Formulars für einen neuen Agent kennen.
- [Worktrees und Branches](/docs/workspace/worktrees-and-branches/): Geben Sie jedem Agent einen eigenen Checkout und pushen Sie seine Arbeit.
- [Glossar](/docs/reference/glossary/): Schlagen Sie weitere Begriffe nach.
