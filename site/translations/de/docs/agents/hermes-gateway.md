---
title: "Das Hermes-Gateway neu starten"
description: "Den Hintergrunddienst neu starten, der Ihre Hermes-Tabs in LeapMux bedient: was ein Neustart stoppt, die Schritte in der App und was jedes Ergebnis bedeutet."
type: docs
weight: 8
source_blob: 8e9442eddfccd8b07054671cafc1754e910d9081
---

Diese Seite zeigt, wie Sie das Hermes-Gateway aus LeapMux heraus neu starten, zum Beispiel um eine geänderte Konfiguration oder eine neue Version von Hermes zu laden. LeapMux startet das Gateway nie von selbst neu.

Hermes führt seine Sitzungen in einem einzigen Hintergrunddienst aus, dem Hermes-Gateway. Das Gateway bedient Ihre Hermes-Tabs und außerdem Ihre Hermes-Chats, -Bots und -Jobs außerhalb von LeapMux. Deshalb starten Sie immer das ganze Gateway neu und nicht einen einzelnen Tab. Wenn Sie einen Hermes-Tab schließen, stoppt LeapMux die Arbeit dieser Sitzung, und das Gateway läuft weiter.

{{< callout type="warning" >}}
Ein Neustart betrifft jedes Hermes-Profil, das das Gateway bedient, auch außerhalb von LeapMux. Er kann Chats, Bots und Jobs stoppen, und deren Programme müssen sich möglicherweise neu verbinden. Unter Linux kann er auch Befehle stoppen, die aus bereits beendeten Hermes-Gateways stammen und noch laufen.
{{< /callout >}}

## Bevor Sie beginnen {#before-you-begin}

LeapMux kann das Gateway neu starten, wenn alle diese Bedingungen erfüllt sind:

- Der Rechner gehört in LeapMux zu Ihrem Konto und ist online.
- Im Gateway laufen keine Aufgaben.
- Das Gateway läuft als Dienst Ihres Benutzerkontos: `hermes-gateway.service` in systemd unter Linux oder `ai.hermes.gateway` in launchd unter macOS.

Unter Windows startet LeapMux kein Gateway neu.

## Das Gateway neu starten {#restart-the-gateway}

1. Klicken Sie mit der rechten Maustaste auf einen Hermes-Tab oder öffnen Sie das Menü des Rechners im Abschnitt **Workers** der Seitenleiste. Wählen Sie **Restart Hermes Gateway…** aus.
2. Wählen Sie die Rechner aus. Ein Worker ist das Programm, das Ihre Agents auf einem Rechner ausführt. **This Worker** ist bereits ausgewählt und startet nur das Gateway dieses Rechners neu. **All Workers** schließt auch Ihre anderen Rechner ein, die einen verbundenen Hermes-Tab haben.
3. Prüfen Sie die Anzahl der Profile und lesen Sie die Warnungen. Öffnen Sie **View Affected Gateways**, um jedes Profil zu sehen und um ein Gateway eines anderen Rechners auszuschließen.
4. Klicken Sie innerhalb von 60 Sekunden auf **Restart Gateway**. Nach dieser Zeit klicken Sie zuerst auf **Check Again**.

**Ready** bedeutet, dass ein neues Gateway dieselben Profile bedient. Prüfen Sie Ihre anderen Hermes-Programme und verbinden Sie sie bei Bedarf neu. LeapMux ändert die Konfiguration des Dienstes nicht.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

Der Dialog kann den Neustart ablehnen, bevor dieser beginnt:

- **„Gateway is busy.“** Im Gateway laufen Aufgaben. Warten Sie, bis sie beendet sind, und klicken Sie auf **Check Again**.
- **„A verified Hermes user service is required.“** Das Gateway läuft nicht als Dienst Ihres Benutzerkontos, oder Hermes verwendet nicht den Ordner `~/.hermes`. Starten Sie das Gateway stattdessen in einem Terminal mit dem Befehl `hermes gateway` neu.
- **„Could not match this tab to the verified service.“** Der Tab hat keine Verbindung zu diesem Gateway. Beginnen Sie noch einmal über das Menü des Rechners im Abschnitt **Workers**.
- **„Could not verify activity.“** LeapMux hat keine brauchbare Auskunft über das Gateway erhalten. Prüfen Sie, ob der Rechner online ist und das Gateway läuft. Klicken Sie dann auf **Check Again**.

Nach dem Neustart zeigt jedes Gateway eines dieser Ergebnisse:

| Ergebnis | Was zu tun ist |
| --- | --- |
| **Ready** | Der Neustart war erfolgreich. |
| **Busy** | Nach der Prüfung hat im Gateway eine Aufgabe begonnen, deshalb hat LeapMux es nicht neu gestartet. Versuchen Sie es später noch einmal. |
| **Skipped** | Das Gateway hat sich nach der Prüfung geändert, oder die Prüfung lag zu lange zurück. Starten Sie den Vorgang noch einmal von vorn. |
| **Refused** | LeapMux hat dieses Gateway nicht neu gestartet. Der Text unter dem Ergebnis nennt den Grund. |
| **Unconfirmed** | LeapMux kennt das Ergebnis nicht, weil die Verbindung abgebrochen ist oder kein neues Gateway rechtzeitig geantwortet hat. Prüfen Sie zuerst den Rechner, denn der Neustart kann noch stattfinden. |
| **Not attempted** | LeapMux hat nach einem unbestätigten Ergebnis abgebrochen, oder die Prüfung lag zu lange zurück. Starten Sie den Vorgang für dieses Gateway noch einmal von vorn. |

## Verwandte Seiten {#related}

- [Hermes in LeapMux](/agents/hermes/): die Einrichtung, die Berechtigungen und die Grenzen dieses Agents.
- [Neu starten, fortsetzen und forken](/docs/agents/restart-and-fork/): Starten Sie einen Agent neu, der als eigenes Programm läuft.
- [Ihre Rechner (Worker)](/docs/machines/workers/): Starten Sie LeapMux selbst auf einem Rechner neu.
