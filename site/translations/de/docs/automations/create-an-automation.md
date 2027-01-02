---
title: "Eine Automatisierung erstellen"
description: "Eine Automatisierung in LeapMux erstellen: Zeitplan oder Prüfung, zufällige Verzögerung, Bedingung, Benachrichtigungen und Start über die CLI."
type: docs
weight: 1
source_blob: 899e40a79fabf7e29e757efd37cf16468ac30a80
---

Erstellen Sie eine Automatisierung, um nach einem Zeitplan, nach einer Prüfung oder über einen Webhook einen Agent zu starten oder einen Befehl im Terminal auszuführen. Sie können eine Ausführung auch selbst starten.

## Bevor Sie beginnen {#before-you-begin}

Sie benötigen:

- Einen Rechner (Worker), der online ist. Für Ausführungen mit einem Agent installieren Sie das Programm des Agents und melden Sie sich darin an.
- Einen Arbeitsordner oder **Scratch** für einen neuen, leeren Ordner bei jeder Ausführung.

## Eine Automatisierung in der App erstellen {#create-one-in-the-app}

1. Öffnen Sie das Menü **`⋯`** neben **Workspaces** in der linken Seitenleiste und wählen Sie **New Automation…**, oder führen Sie **New Automation…** über die [Befehlspalette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) aus.
2. Geben Sie einen **Name** für die Automatisierung ein. Beim Speichern erstellt LeapMux einen Workspace mit diesem Namen.
3. Fügen Sie unter **Starts on** ein oder mehrere Ereignisse hinzu:
   - **Time:** ein Zeitplan wie `weekdays 09:00` oder `0 */6 * * *`, eine Zeitzone, eine Verzögerung unter **Start** und das Verhalten, wenn der Rechner ausgeschaltet war (**Missed**).
   - **Check:** ein Befehl und das Intervall, in dem er läuft. Siehe [Prüfungen und Bedingungen](/docs/automations/checks/).
   - **Webhook:** ein HTTPS-Endpunkt, der eine Ausführung startet, wenn ein externes System LeapMux benachrichtigt. Siehe [Über einen Webhook starten](#start-from-a-webhook).
4. Wählen Sie unter **Each run starts** die Option **Agent** oder **Terminal**. Wählen Sie den Rechner, den Ordner und den Git-Modus aus.
   - Geben Sie für **Create New Worktree** und **Create New Branch** ein **Branch prefix** ein. Jede Ausführung erstellt einen eindeutigen Branch, der mit diesem Branch-Präfix beginnt.
   - Eine Ausführung mit einem Agent startet mit Ihren [Startstandards](/docs/agents/permissions/#launch-defaults) für neue Automatisierungen (Agent, Modell, Denkaufwand und Berechtigungen). Sie können diese im Formular ändern.
   - Eine Rolle kann aus Ihrem Konto oder aus `.leapmux/conf/roles.yaml` im Repository stammen. Jede Ausführung liest `.leapmux/conf/roles.yaml` aus dem Arbeitsordner der Automatisierung und nicht aus dem neuen Worktree, den die Ausführung erstellt.
5. Geben Sie die Aufgabe an.
   - Wählen Sie für **Agent** eine Rolle, einen Agent und die Berechtigungen aus. Schreiben Sie die Anweisungen in Markdown. Ein Slash-Befehl am Anfang der Anweisung wird nicht als Befehl ausgeführt.
   - Wählen Sie für **Terminal** die Shell aus und geben Sie den Befehl ein. Der Worker führt ihn direkt unter Ihrem Konto aus. Die Shell erhält den gespeicherten Befehl ohne die Ausgabe der Prüfung und ohne den Text des Webhooks.
6. Klicken Sie neben **Run Options** auf **Change…**, um eine Bedingung, ein Zeitlimit oder Benachrichtigungen festzulegen.
7. Klicken Sie auf **Create Automation**.

{{< screenshot src="automation-form" alt="Formular für die Automatisierung mit Name und den Ereignissen unter Starts on im oberen Bereich. Darunter steht Each run starts mit Rechner, Ordner, Scratch, Git-Modus, Branch prefix, Base branch und Anweisung." caption="Das Formular für Automatisierungen: oben Name und Ereignisse unter Starts on, unten Each run starts." >}}

Um eine Automatisierung später zu bearbeiten, öffnen Sie das Menü **`⋯`** ihres Workspaces in der Seitenleiste und wählen Sie **Edit…**. LeapMux öffnet **Configuration** im Tab der Automatisierung. Um sofort eine Ausführung zu starten, ohne auf ein Ereignis zu warten, wählen Sie in demselben Menü **Run Now**. Bei einer Agent-Ausführung können Sie mit **Run Now with Text…** eine Nachricht hinzufügen.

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

## Über einen Webhook starten {#start-from-a-webhook}

Ein Webhook-Ereignis startet eine Automatisierung, wenn ein externes Skript, ein CI-Job oder ein Dienst eine HTTPS-Anfrage an den Hub sendet. Wählen Sie einen von zwei Modi:

| Modus | Erforderliche Berechtigung | Body | Offline-Worker |
| --- | --- | --- | --- |
| **Doorbell** | `automation:fire` | Nur leer | Gibt `503` zurück |
| **Sealed Mailbox** | `automation:deposit` | Ende-zu-Ende-verschlüsselte Nutzdaten | Bis zu 24 Stunden in der Warteschlange des Hubs |

{{< screenshot src="automation-webhook" alt="Das Formular für Automatisierungen mit einem Webhook-Ereignis, den Modi Doorbell und Sealed Mailbox, der Endpunkt-URL, den Steuerelementen für das Signatur-Secret und dem Ratenlimit" caption="Konfigurieren Sie ein Doorbell- oder Sealed-Mailbox-Webhook-Ereignis unter Starts on." >}}

- **Doorbell:** Sendet eine leere Benachrichtigung, um einen Worker aufzuwecken, der online ist. Verwenden Sie diesen Modus, wenn die Automatisierung den aktuellen Zustand selbst liest (zum Beispiel mit `gh` oder `git fetch`).
- **Sealed Mailbox:** Verschlüsselt den Body und die Header der Anfrage mit dem öffentlichen Schlüssel des Workers, bevor sie an den Hub gesendet werden. Der Hub speichert daher nur Chiffretext und reiht Ereignisse in eine Warteschlange ein, solange der Worker offline ist. Das Postfach jedes Workers fasst bis zu 256 ausstehende Ereignisse oder 16 MiB.
- **Signatur-Secret:** Jedes **Sealed Mailbox**-Webhook-Ereignis kann eine HMAC-SHA256-Signatur auf dem Worker prüfen (Doorbell-Ereignisse haben einen leeren Body und verwenden keine Signatur-Secrets). Der Worker speichert das Secret außerhalb der YAML-Datei der Automatisierung. Verwalten Sie es im Formular oder mit `leapmux automation webhook secret set`, `rotate` und `clear`.
- **Ratenlimits und Deduplizierung:** Legen Sie für das Ereignis **Max runs per hour** fest und senden Sie einen Header mit einer Zustellungs-ID des Absenders, um doppelte Ausführungen bei Wiederholungsversuchen zu verhindern. Prüfen Sie die letzten Zustellungen mit `leapmux automation webhook deliveries <automation>`.
- **Über ein Skript oder ein Relay auslösen:** Führen Sie `leapmux automation fire` für eine Doorbell aus, `leapmux automation fire --seal` zum Verschlüsseln und Hinterlegen von Nutzdaten oder `leapmux automation relay` neben einem externen Webhook-Absender, um den unveränderten Body und den Signatur-Header mit dem gepinnten öffentlichen Schlüssel des Workers zu verschlüsseln und sie zur Prüfung auf dem Worker an das Hub-Postfach weiterzuleiten. Verbinden Sie sich einmal mit dem Worker, während er online ist, damit die CLI seinen öffentlichen Schlüssel pinnt. Danach können Sie Ereignisse auch dann verschlüsseln, wenn der Worker offline ist.

## Quiet oder Tell Me wählen {#choose-quiet-or-tell-me}

Unter **Run Options** steuert **When a run ends**, was passiert, wenn eine Ausführung ohne Problem endet:

- **Quiet** (Standard): Eine beendete Ausführung erscheint nicht in [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/) und spielt keinen Ton am Ende des Durchgangs ab. Der Agent kann Sie trotzdem mit `leapmux notify` benachrichtigen.
- **Tell Me**: Eine beendete Ausführung erscheint in **Tabs That Need You** und spielt den Ton am Ende des Durchgangs ab.

In beiden Modi erreichen Sie eine Frage, eine Genehmigungsanfrage, ein Fehler und eine Ausführung, die ihr Zeitlimit erreicht, trotzdem. Siehe [Ausführungen, Bereinigung und Änderungen durch Agents](/docs/automations/runs/#notifications-and-attention).

## Über die Befehlszeile erstellen und testen {#create-and-test-from-the-command-line}

Verwenden Sie für eine Ausführung im Terminal den Abschnitt `terminal` anstelle von `agent` und `instruction`. In diesem Beispiel läuft `git status` montags bis freitags. Ersetzen Sie `/src/api` durch den Ordner Ihres Repositorys.

```yaml
name: Repository status
events:
  - time: weekdays 09:00
terminal:
  working_dir: /src/api
  command: |
    git status --short
```

Speichern Sie das Beispiel als `ci-watch.yaml`. Erstellen Sie die Automatisierung und starten Sie eine Ausführung.

```sh
leapmux automation create ci-watch.yaml
leapmux automation run "Repository status"
```

Wenn Ihre Datei Prüfungen oder eine **Only if**-Bedingung enthält, können Sie diese mit `leapmux automation test --file ci-watch.yaml` testen, ohne eine Ausführung zu starten.

Verwenden Sie `leapmux automation apply ci-watch.yaml`, um eine vorhandene Automatisierung aus derselben Datei zu aktualisieren, oder `leapmux automation export <automation>`, um eine vorhandene Automatisierung als YAML auszugeben. Ein Agent mit dem [Skill `leapmux-automations`](/docs/cli/agent-skills/) kann Automatisierungen ebenfalls für Sie schreiben, testen und speichern.

Siehe [Automatisierungsbefehle](/docs/reference/commands/automations/) für alle Befehle und Optionen.

## Verwandte Seiten {#related}

- [Prüfungen und Bedingungen](/docs/automations/checks/): Exit-Codes, Shells, Ausgabelimits und getestete Beispiele.
- [Ausführungen, Bereinigung und Änderungen durch Agents](/docs/automations/runs/): Ablauf einer Ausführung, Worktree-Bereinigung und Wiederherstellen von Änderungen durch Agents.
- [Gemeinsames Gedächtnis und Rollen](/docs/workspace/shared-memory/#tidy-up-regularly): eine Automatisierung erstellen, die das gemeinsame Gedächtnis aufräumt.
