---
title: "Eine Automatisierung erstellen"
description: "Eine Automatisierung in LeapMux erstellen: Zeitplan oder Prüfung, zufällige Verzögerung, Bedingung, Benachrichtigungen und Start über die CLI."
type: docs
weight: 1
source_blob: 92031f02a7168732f433a5f9cba8e5bc69edb9fb
---

Eine Automatisierung startet einen Coding-Agent auf einem Ihrer Rechner nach einem Zeitplan, wenn ein Prüfbefehl fehlschlägt oder wenn Sie die Automatisierung selbst starten. Diese Seite zeigt, wie Sie eine Automatisierung erstellen und wie ihre Optionen funktionieren.

## Bevor Sie beginnen {#before-you-begin}

Sie benötigen:

- Einen Rechner (Worker), der online ist und auf dem das Programm des Agents installiert und angemeldet ist.
- Einen Ordner für den Agent oder **Scratch** für einen neuen, leeren Ordner bei jeder Ausführung.

## Eine Automatisierung in der App erstellen {#create-one-in-the-app}

1. Öffnen Sie das Menü **`⋯`** neben **Workspaces** in der linken Seitenleiste und wählen Sie **New Automation…**, oder führen Sie **New Automation…** über die [Befehlspalette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) aus.
2. Geben Sie einen **Name** für die Automatisierung ein. Beim Speichern erstellt LeapMux einen Workspace mit diesem Namen.
3. Fügen Sie unter **Starts on** ein oder mehrere Ereignisse hinzu:
   - **Time:** ein Zeitplan wie `weekdays 09:00` oder `0 */6 * * *`, eine Zeitzone, eine Verzögerung unter **Start** und das Verhalten, wenn der Rechner ausgeschaltet war (**Missed**).
   - **Check:** ein Befehl und das Intervall, in dem er läuft. Siehe [Prüfungen und Bedingungen](/docs/automations/checks/).
4. Wählen Sie unter **Each run starts** den Rechner, den Ordner, den Git-Modus, die Rolle, den Agent und die Berechtigungen aus.
   - Geben Sie für **Create New Worktree** und **Create New Branch** ein **Branch prefix** ein. Jede Ausführung erstellt einen eindeutigen Branch, der mit diesem Branch-Präfix beginnt.
   - Eine neue Automatisierung startet mit Ihren [Startstandards](/docs/agents/permissions/#launch-defaults) für neue Automatisierungen (Agent, Modell, Denkaufwand und Berechtigungen). Sie können diese im Formular ändern.
   - Eine Rolle kann aus Ihrem Konto oder aus `.leapmux/conf/roles.yaml` im Repository stammen. Jede Ausführung liest `.leapmux/conf/roles.yaml` aus dem Arbeitsordner der Automatisierung und nicht aus dem neuen Worktree, den die Ausführung erstellt.
5. Schreiben Sie die Aufgabe in das Anweisungsfeld. Ein Slash-Befehl am Anfang der Anweisung wird nicht als Befehl ausgeführt.
6. Klicken Sie neben **Run Options** auf **Change…**, um eine Bedingung, ein Zeitlimit oder Benachrichtigungen festzulegen.
7. Klicken Sie auf **Create Automation**.

{{< screenshot src="automation-form" alt="Automatisierungsdialog mit Name und Starts on-Ereignissen oben sowie Each run starts mit Rechner, Ordner, Scratch, Git-Modus, Branch prefix, Base branch und Anweisung unten" caption="Das Formular für Automatisierungen: oben Name und Ereignisse unter Starts on, unten Each run starts." >}}

Um eine Automatisierung später zu bearbeiten, öffnen Sie das Menü **`⋯`** ihres Workspaces in der Seitenleiste und wählen Sie **Edit…**. Um sofort eine Ausführung zu starten, ohne auf ein Ereignis zu warten, wählen Sie in demselben Menü **Run Now** oder **Run Now with Text…**.

## Zeitpläne, Prüfungen und Bedingungen kombinieren {#combine-schedules-checks-and-conditions}

Eine Automatisierung kann unter **Starts on** mehrere Ereignisse haben und zusätzlich unter **Run Options** einen **Only if**-Befehl.

| Ihr Ziel | Wie Sie es umsetzen |
| --- | --- |
| Starten, sobald eines von mehreren Ereignissen auslöst (**OR**) | Fügen Sie unter **Starts on** mehrere Ereignisse hinzu. Jedes Ereignis startet eine eigene Ausführung. |
| Nur starten, wenn zwei Prüfungen oder Bedingungen gleichzeitig zutreffen (**AND**) | Kombinieren Sie sie mit `&&` in einem einzigen Prüfbefehl oder in **Only if**. |

Mit **Create New Worktree** oder **Scratch** können verschiedene Ereignisse derselben Automatisierung parallel laufen, während sich ein einzelnes Ereignis nie selbst überschneidet. In einem gemeinsamen Ordner arbeitet immer nur eine Ausführung gleichzeitig. Siehe [Sich überschneidende Ausführungen](/docs/automations/runs/#overlapping-runs) für das Verhalten von Prüfungen, Zeitplänen und **Run Now**, während eine Ausführung arbeitet.

### Ausführungen mit Start (zufällige Verzögerung) verteilen {#spread-runs-with-start-random-delay}

Bei einem Zeitereignis legt **Start** ein Zeitfenster für eine zufällige Verzögerung nach dem geplanten Zeitpunkt fest, zum Beispiel **Up to 15 Minutes Later**. LeapMux wählt für jede Ausführung einen zufälligen Zeitpunkt innerhalb dieses Fensters, damit Zeitpläne zur vollen Stunde nicht alle gleichzeitig denselben externen Dienst ansprechen.

### Ausführungen mit Only if steuern {#control-runs-with-only-if}

**Only if** ist ein Befehl, der vor jeder geplanten oder durch eine Prüfung ausgelösten Ausführung läuft. Exit-Code `0` lässt die Ausführung starten, `1` überspringt sie und `2` oder höher gilt als Fehler.

- Eine Bedingung läuft vor jeder Ausführung. Bei einem Prüfereignis kann sie also in jedem Intervall laufen.
- **Run Now** fragt die Bedingung nicht ab, sondern startet die Ausführung direkt.
- Die Seite [Prüfungen und Bedingungen](/docs/automations/checks/) zeigt, wie Sie einen **Only if**-Befehl schreiben, ohne Fehler zu verbergen.

## Quiet oder Tell Me wählen {#choose-quiet-or-tell-me}

Unter **Run Options** steuert **When a run ends**, was passiert, wenn eine Ausführung ohne Problem endet:

- **Quiet** (Standard): Eine beendete Ausführung erscheint nicht in [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/) und spielt keinen Ton am Ende des Durchgangs ab. Der Agent kann Sie trotzdem mit `leapmux notify` benachrichtigen.
- **Tell Me**: Eine beendete Ausführung erscheint in **Tabs That Need You** und spielt den Ton am Ende des Durchgangs ab.

In beiden Modi erreichen Sie eine Frage, eine Genehmigungsanfrage, ein Fehler und eine Ausführung, die ihr Zeitlimit erreicht, trotzdem. Siehe [Ausführungen, Bereinigung und Änderungen durch Agents](/docs/automations/runs/#notifications-and-attention).

## Über die Befehlszeile erstellen und testen {#create-and-test-from-the-command-line}

Schreiben Sie eine Automatisierung als YAML-Datei, testen Sie ihre Prüfbefehle, ohne eine Ausführung zu erstellen, und speichern Sie die Datei auf dem Worker:

```sh
leapmux automation test --file ci-watch.yaml
leapmux automation create ci-watch.yaml
leapmux automation run "Watch CI on main"
```

Verwenden Sie `leapmux automation apply ci-watch.yaml`, um eine vorhandene Automatisierung aus derselben Datei zu aktualisieren, oder `leapmux automation export <automation>`, um eine vorhandene Automatisierung als YAML auszugeben. Ein Agent mit dem [Skill `leapmux-automations`](/docs/cli/agent-skills/) kann Automatisierungen ebenfalls für Sie schreiben, testen und speichern.

Siehe [Automatisierungsbefehle](/docs/reference/commands/automations/) für alle Befehle und Optionen.

## Verwandte Seiten {#related}

- [Prüfungen und Bedingungen](/docs/automations/checks/): Exit-Codes, Shells, Ausgabelimits und getestete Beispiele.
- [Ausführungen, Bereinigung und Änderungen durch Agents](/docs/automations/runs/): Ablauf einer Ausführung, Worktree-Bereinigung und Wiederherstellen von Änderungen durch Agents.
- [Gemeinsames Gedächtnis und Rollen](/docs/workspace/shared-memory/#tidy-up-regularly): eine Automatisierung erstellen, die das gemeinsame Gedächtnis aufräumt.
