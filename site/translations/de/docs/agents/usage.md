---
title: "Nutzung und Limits"
description: "Sehen Sie für alle Rechner, wie viel von Ihren Agent-Abonnements übrig ist, wie viele Tokens Ihre Agents verbraucht haben und was das zu API-Preisen kostet."
type: docs
weight: 7
source_blob: 6575dc92f3fd604f66ed8dc3b2ea122a49005fbc
---

Die Ansicht **Usage** beantwortet zwei Fragen: wie viel von den Limits Ihrer Abonnements übrig ist und wie viele Tokens Ihre Agents verbraucht haben. Sie umfasst jeden Agent auf jedem Rechner, der mit LeapMux verbunden ist.

Drücken Sie `⌘U` / `Ctrl+U`, um die Ansicht als Tab zu öffnen. Der Tab hat drei Modi: **Overview**, **Limits** und **Sessions**.

{{< video-clip src="usage-dashboard" alt="Der Tab Usage: Der Benutzer blendet Cache read in der Tagesgrafik aus, wechselt zu Limits, um die Kontingentzeiträume und die Guthaben zu sehen, klappt in Sessions eine Sitzung auf, um ihre Durchgänge zu sehen, und öffnet über die Seitenleiste die Übersicht Usage Limits" caption="Overview zeigt, was Sie verbraucht haben, Limits zeigt, was übrig ist, und Sessions zeigt jede Unterhaltung." >}}

## Sehen, wie viel übrig ist {#see-how-much-is-left}

Der Abschnitt **Usage** der linken Seitenleiste zeigt immer die Limits, die Sie als Erstes erreichen werden. Klicken Sie darauf, um die Übersicht **Usage Limits** zu öffnen. Klicken Sie neben der Abschnittsüberschrift auf **Refresh Limits**, um die Limits zu aktualisieren, ohne die Übersicht zu öffnen. Wenn die Seitenleiste eingeklappt ist, zeigt die Schaltfläche mit der Grafik den höchsten Prozentsatz.

{{< screenshot src="usage-quick-popover" alt="Die Übersicht Usage Limits über dem Abschnitt Usage der Seitenleiste: drei Konten mit ihren Prozentsätzen und den Zeitpunkten der Zurücksetzung, ein Guthaben und drei Agents, die gerade Tokens verbrauchen" caption="Die Übersicht zeigt jedes Konto, den Zeitpunkt seiner Zurücksetzung und die Agents, die gerade Tokens verbrauchen." >}}

Für mehr Details klicken Sie auf **Open Usage Tab** oder wählen Sie im Tab den Modus **Limits** aus. Dort sehen Sie diese Bereiche:

- **Rolling quota windows:** eine Karte für jedes Konto mit jedem Limit des Tarifs, zum Beispiel einem Zeitraum von 5 Stunden und einem von 7 Tagen. LeapMux zählt ein Konto nur einmal, auch wenn mehrere Rechner es verwenden. Wenn Sie zwei oder mehr Konten mit einem Agent verwenden, zeigt eine weitere Karte deren gemeinsamen Verbrauch. Die Markierung **Overage** bedeutet, dass Sie mehr verbrauchen, als Ihr Tarif enthält. Das kann zusätzliche Kosten verursachen.
- **Credit, budget & prepaid balances:** Guthaben und im Voraus bezahlte Beträge, in der Einheit des Anbieters.
- **Pay-as-you-go agents:** was Sie mit einem Agent ausgegeben haben, für den kein Tariflimit gilt.
- **Burning now & waiting for reset:** die Agents, die gerade Tokens verbrauchen, und die Agents, die warten, bis ein Limit zurückgesetzt wird. **Focus Tab** öffnet den Tab, **Interrupt** stoppt den Durchgang, und **Cancel Retry** entfernt eine geplante Wiederholung.

{{< screenshot src="usage-limits" alt="Der Tab Usage im Modus Limits: Karten für ein Konto von Claude Code, eines von Codex und eines von OpenCode mit ihren Zeiträumen von 5 Stunden und 7 Tagen und ein Codex-Guthaben" caption="Die dünne Markierung auf jedem Balken zeigt das gleichmäßige Tempo. Wenn ein Balken über die Markierung hinausreicht, verbrauchen Sie Ihr Kontingent zu schnell." >}}

Mit den Filtern für Agents und Worker legen Sie fest, welche Limits angezeigt werden. In jedem Menü können Sie mehrere Einträge auswählen. Wählen Sie zum Beispiel Claude Code und Codex und dann drei Worker aus, um die beiden Agents auf diesen Rechnern zu sehen. Mit dem ersten Menüeintrag setzen Sie den jeweiligen Filter zurück.

Klicken Sie neben der Überschrift im Tab auf **Refresh Usage**, um die Werte für die ausgewählten Agents und Worker zu aktualisieren.

Die dünne Markierung auf einem Balken zeigt, wie viel Sie bei gleichmäßigem Tempo bis jetzt verbraucht hätten. Die Zeile unter dem Balken nennt das Ergebnis: **Lasts to reset** (reicht bis zur Zurücksetzung) oder die Zeit, bis Sie das Limit erreichen. Mit der Schaltfläche **Pace** legen Sie fest, ob LeapMux fünf Arbeitstage oder alle sieben Tage einer Woche zählt.

LeapMux zeigt ein Limit nur, wenn der Agent oder sein Anbieter eines meldet. Für einen Agent, den Sie mit einem API-Schlüssel verwenden, gilt kein Tariflimit.

Auch der Launcher zeigt den Prozentsatz in seiner Liste der Agents, sodass Sie einen anderen Agent auswählen können, bevor Sie ein Limit erreichen. Wenn der ausgewählte Agent nahe an einem Limit ist oder es vor der Zurücksetzung erreichen wird, zeigt der Launcher dieses Limit auch über dem Nachrichtenfeld. Zum Beispiel bedeutet `Claude Code 74% 5h · ~1h 9m`, dass 74 % des Kontingents für den Zeitraum von 5 Stunden verbraucht sind und dass Sie das Limit bei diesem Tempo in etwa 1 Stunde und 9 Minuten erreichen.

## Sehen, was Sie verbraucht haben {#see-what-you-used}

Wählen Sie **Overview** aus. Dieser Modus zeigt zunächst die letzten 30 Tage. Ändern Sie den Zeitraum mit **Today**, **7d**, **30d** oder **Custom…** und wechseln Sie zwischen **Tokens** und **Est. cost**.

{{< screenshot src="usage-overview" alt="Der Tab Usage im Modus Overview: die Limits, die Sie als Erstes erreichen, die Gesamtzahl der Tokens mit einer Liste der Agents und eine Grafik mit einem gestapelten Balken für jeden Tag" caption="Klicken Sie auf einen Agent, um nur diesen Agent zu sehen. Klicken Sie erneut auf denselben Agent, um wieder alle Agents zu sehen." >}}

In **Overview** und **Sessions** können Sie auch mehrere Konten, Modelle oder Projektordner auswählen. Bei **Refresh Usage** bleiben Ihre Filter erhalten. Wenn Sie Aktivitäten außerhalb von LeapMux einbeziehen, lesen die ausgewählten Worker vor der Aktualisierung der Summen die lokalen Verläufe, für die Sie den Zugriff erlaubt haben.

Die Grafik teilt die Tokens in fünf Teile auf:

| Teil | Was er zählt |
| --- | --- |
| **Uncached input** | Eingaben, die das Modell zum ersten Mal gelesen hat |
| **Cache read** | Eingaben, die der Anbieter aus einer früheren Anfrage gespeichert hatte, zu einem niedrigeren Preis |
| **Cache write** | Eingaben, die der Anbieter für eine spätere Anfrage gespeichert hat |
| **Output** | Der Text der Antworten |
| **Reasoning** | Der Denkprozess des Modells |

**Cache read** ist meistens der größte Teil. Klicken Sie unter der Grafik darauf, um ihn auszublenden und die anderen Teile besser zu sehen.

Unter der Grafik folgen **Cache hit rate** und vier weitere Gesamtwerte. Die Tabelle **Breakdown** führt dieselben Tokens für jedes Modell, jeden Rechner oder jeden Arbeitsordner auf, und ein Kalender zeigt die letzten acht Wochen.

## Eine einzelne Unterhaltung untersuchen {#look-into-one-conversation}

Wählen Sie **Sessions** aus und klicken Sie auf eine Sitzung, um ihre Durchgänge zu sehen. Zu jedem Durchgang sehen Sie das Modell, die Tokens und die Kosten. Ein Subagent hat eigene Zeilen unter dem Durchgang, der ihn gestartet hat, und LeapMux zählt seine Tokens nicht doppelt.

Bei Antigravity CLI fassen **Breakdown** und der Modellfilter alle Stufen des Denkaufwands eines Modells zusammen. So zählen etwa `gemini-4-neon-high` und `gemini-4-neon-low` beide zu `gemini-4-neon`. **Sessions** zeigt den Denkaufwand getrennt an, wenn der Agent ihn angibt.

Hermes speichert nur die Summen je Modell einer Sitzung. Eine Hermes-Sitzung zeigt deshalb diese Summen statt ihrer Durchgänge, und LeapMux rechnet sie dem Tag der ersten Anfrage zu.

Klicken Sie auf **Jump**, um zu einem Durchgang im Chat zu gehen, oder auf **Open Child**, um den Tab eines Subagents zu öffnen.

{{< screenshot src="usage-sessions" alt="Der Tab Usage im Modus Sessions mit einer aufgeklappten Sitzung, die vier Durchgänge mit Modell, Tokens, Kosten und einer Schaltfläche Jump zeigt" caption="„Live tab“ kennzeichnet eine Sitzung mit einem offenen Tab. „External“ kennzeichnet eine Sitzung von außerhalb von LeapMux oder aus einem Tab, den Sie geschlossen haben." >}}

## Sitzungen außerhalb von LeapMux einbeziehen {#include-sessions-from-outside-leapmux}

LeapMux zählt die Agents, die in LeapMux laufen. Es kann auch die Sitzungsdateien derselben Agents in Ihrem eigenen Terminal lesen, aber nur, wenn Sie es erlauben.

Wenn Sie den Tab zum ersten Mal öffnen, fragt er **Include local CLI history?** (lokalen CLI-Verlauf einbeziehen?). Wählen Sie eine Antwort aus:

- **Enable All:** LeapMux liest die Dateien jedes Agents, den es gefunden hat.
- **Choose Agents…:** Sie wählen die Agents aus.
- **LeapMux Only:** LeapMux liest keine Dateien.

LeapMux liest diese Dateien nur und ändert sie nicht. Um Ihre Antwort zu ändern, öffnen Sie **Preferences → Usage**. Um die Sitzungen von außerhalb vorübergehend auszublenden, klicken Sie auf **Scope: All Activity**.

## Die Kosten verstehen {#understand-the-cost}

Die Kosten sind eine Schätzung zu API-Preisen. **Diese Schätzung ist nicht die Rechnung für Ihr Abonnement.** Für jeden Durchgang verwendet LeapMux den ersten dieser Preise, der vorhanden ist:

1. Die Kosten, die der Agent meldet.
2. Ihr eigener Preis für das Modell.
3. Die Preisliste von LeapMux. Sie enthält den Preis, der am Tag des Durchgangs galt.

Ein Modell ohne Preis zeigt **Plan quota**. Um einen Preis hinzuzufügen, klicken Sie in der Tabelle **Breakdown** neben dem Modell auf **Set Price**.

Bei Antigravity CLI gilt ein Preis, den Sie für `gemini-4-neon` festlegen, für alle Stufen des Denkaufwands dieses Modells. Ein Preis, den Sie für `gemini-4-neon-high` festlegen, hat für diese Variante Vorrang.

Jeder Rechner lädt einmal am Tag die neueste Preisliste von leapmux.dev herunter. Um sie sofort herunterzuladen, klicken Sie auf **Set Price** und dann auf **Check for New Prices**. Sie können [den Download ausschalten](/docs/self-hosting/configuration-reference/#model-catalog-options). Der Rechner verwendet dann die Preise, die mit seiner Version von LeapMux geliefert wurden.

## Namen ausblenden und die Daten exportieren {#hide-names-and-export-the-data}

- **Redact PII** blendet die E-Mail-Adressen von Konten, die Namen von Organisationen und die Namen von Ordnern aus. Schalten Sie diese Option ein, bevor Sie Ihren Bildschirm teilen.
- **Export** speichert die Ansicht als CSV oder JSON. Die Datei berücksichtigt die Filter und **Redact PII**.

Jeder Rechner bewahrt seinen eigenen Nutzungsverlauf 92 Tage lang auf, und der Hub erhält ihn nicht. Sie können die Anzahl der Tage für jeden Rechner unter **Preferences → Usage** ändern. Die Seite [Einstellungen](/docs/preferences/settings/) führt die anderen Optionen auf.

## Die Befehlszeile verwenden {#use-the-command-line}

[`leapmux usage`](/docs/reference/commands/usage/) gibt dieselben Zahlen aus. Der Standardzeitraum sind die letzten sieben Tage.

```sh
leapmux usage                     # totals, cache hit rate, and estimated cost
leapmux usage limits              # quota windows, balances, and active agents
leapmux usage prices opus         # the price and the context window of one model
leapmux usage sessions --json     # one entry for each session
```

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **Eine Karte zeigt „Stale“:** Die Zahl ist älter als 15 Minuten. Klicken Sie auf **Refresh Usage**. Jeder Worker wartet zwischen manuellen Anfragen an denselben Anbieter mindestens eine Minute. Der Anbieter kann eine längere Wartezeit vorgeben.
- **Ein Rechner ist offline:** Prüfen Sie den Verbindungsstatus im Worker-Filter. **Overview** berücksichtigt gespeicherte Summen nur, wenn Zeitraum und Filter übereinstimmen. Wählen Sie nur die Worker aus, die online sind, um gespeicherte Summen auszuschließen.
- **Der Tab öffnet sich nicht:** Damit Sie einen neuen Tab **Usage** öffnen können, muss mindestens ein Rechner online sein.
