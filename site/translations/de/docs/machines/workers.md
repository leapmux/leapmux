---
title: "Ihre Rechner (Worker)"
description: "Die Liste Workers zeigt, welche Rechner online sind. Dort können Sie Rechner neu verbinden, stoppen, neu starten, aktualisieren und geänderte Schlüssel prüfen."
type: docs
weight: 2
source_blob: 9c41bac13184e5849a3b9d7adb97f0f737246c50
---

Diese Seite erklärt den Abschnitt **Workers** der linken Seitenleiste. Er zeigt die Rechner, auf denen Ihre Agents laufen, und Sie steuern dort jeden Rechner.

Ein Worker ist der Teil von LeapMux, der auf einem Rechner läuft und dort die Agents, Terminals und Browser-Tabs startet. Im Solo-Modus startet LeapMux von selbst einen Worker auf Ihrem eigenen Computer. Jeder Rechner, den Sie hinzufügen, erhält eine eigene Zeile.

## Die Liste lesen {#read-the-list}

{{< screenshot src="workers-sidebar-ssh" alt="Der Abschnitt Workers mit vier Rechnern: ml-train mit einem blauen CPU-Symbol und dem Badge SSH, gpu-devbox mit einem orangefarbenen Linux-Symbol, Local mit einem petrolfarbenen macOS-Symbol (jeweils mit grünem Punkt) sowie staging-box mit einem gelben Punkt, dem Text Unknown host key und der Schaltfläche Verify Key" caption="Jede Zeile ist ein Rechner. Sein farbiges Symbol kennzeichnet ihn in der gesamten App, und der Punkt zeigt seinen Zustand." >}}

- **Grüner Punkt:** Der Rechner ist online.
- **Roter Punkt:** Der Rechner ist offline. Seine Tabs zeigen ihren letzten Inhalt, und Sie können sie nicht verwenden.
- **Gelber Punkt:** Der Rechner erfordert Ihre Aufmerksamkeit. Die Zeile unter dem Namen gibt den Grund an.
- **Badge SSH:** LeapMux verbindet sich mit diesem Rechner [über SSH](/docs/machines/ssh-hosts/).

Jeder Rechner erhält beim Registrieren oder ersten Start ein Symbol für sein Betriebssystem (Linux, macOS oder Windows) und eine Farbe aus der Palette des aktiven Farbschemas. Wenn Sie mehr als einen Rechner haben, zeigt LeapMux das farbige Symbol des Rechners an Checkouts, Ordnern und Tabs an, damit Sie sofort erkennen, zu welchem Rechner jedes Element gehört. In der Zeile eines Workspaces mit nur einem Ort steht das Symbol vor dem Titel. Tabs innerhalb eines Checkouts oder Ordners lassen das wiederholte Rechnersymbol weg, es sei denn, ein untergeordneter Tab läuft auf einem anderen Rechner.

Klicken Sie auf eine Zeile, um die [Tunnel](/docs/machines/tunnels/) zu diesem Rechner zu sehen. Öffnen Sie das Menü `⋯` oder klicken Sie mit der rechten Maustaste auf die Zeile, um die Version, das Betriebssystem und alle Aktionen anzuzeigen – darunter **Check Agents…** (womit Sie **Preferences → Agents** mit aufgeklapptem Eintrag für diesen Rechner öffnen) und **Automation Runs…** (womit Sie festlegen, wie viele beendete [Automatisierungsausführungen](/docs/automations/runs/#cleanup-of-old-runs) auf diesem Rechner erhalten bleiben). Um den Namen zu ändern, doppelklicken Sie darauf.

### Symbol und Farbe eines Rechners ändern {#change-a-machines-icon-and-color}

{{< screenshot src="worker-appearance-dialog" alt="Der Dialog Customize Worker für gpu-devbox zeigt eine Live-Vorschau mit einer Beispielzeile für einen Checkout, dreizehn Farbfelder des Farbschemas mit ausgewähltem Orange, die Schaltfläche Random, Tabs für Symbolkategorien, ein Suchfeld und ein Symbolraster." caption="Wählen Sie für einen Rechner eine Farbe aus dem Farbschema und ein Symbol aus." >}}

1. Klicken Sie in **Workers** auf das Symbol des Rechners oder öffnen Sie sein Menü `⋯` und wählen Sie **Change Icon & Color…** aus.
2. Wählen Sie eine Farbe aus der Palette des Farbschemas aus oder klicken Sie auf **Random**, um eine andere Farbe zu erhalten.
3. Wählen Sie ein Symbol aus und klicken Sie auf **Save**. Unter **OS & Devices** finden Sie Linux-Distributionen wie Ubuntu, Debian und Fedora. Unter **Server & Cloud** finden Sie Plattformen wie Docker und Kubernetes. Über das Suchfeld durchsuchen Sie alle Kategorien einschließlich der gesamten Lucide-Sammlung.

Die Auswahl wird auf dem Rechner gespeichert und passt sich automatisch an, wenn Sie das Farbschema wechseln. Sie können auch `--icon` und `--icon-color` an `leapmux daemon worker register` übergeben. Verwenden Sie zum Beispiel `--icon os:ubuntu`, `--icon platform:docker` oder `--icon lucide:rocket`.

Wenn Sie einen Agent, ein Terminal oder einen Browser-Tab starten, wählen Sie den Rechner im Menü **Worker** des Launchers aus.

## Einen Rechner hinzufügen {#add-a-machine}

| Ihre Situation | Was zu tun ist |
| --- | --- |
| Sie können den Rechner mit `ssh` erreichen | Klicken Sie in der Kopfzeile des Abschnitts auf `>_`. Siehe [Einen Rechner über SSH hinzufügen](/docs/machines/ssh-hosts/). |
| Sie können ihn nicht mit `ssh` erreichen, auf ihm läuft Windows, oder er muss erreichbar bleiben, wenn Ihr Computer ausgeschaltet ist | Klicken Sie in der Kopfzeile des Abschnitts auf **+**. Siehe [Einen Rechner ohne SSH-Zugang hinzufügen](/docs/machines/outbound-worker/). |
| Es handelt sich um diesen Computer, und LeapMux Desktop ist mit einem Hub auf einem anderen Rechner verbunden | Aktivieren Sie **Preferences → Desktop → Run local Worker on this device** |

Der lokale Worker aus der letzten Zeile läuft, solange LeapMux Desktop geöffnet ist und Sie angemeldet sind. Seine Agents stoppen, wenn Sie sich abmelden, **Switch Mode…** auswählen oder die App beenden.

## Wenn ein Rechner offline ist {#when-a-machine-is-offline}

Ein Worker verbindet sich von selbst wieder. Nach jedem Fehlschlag wartet er länger, aber nie mehr als etwa vier Minuten. Starten Sie den Worker nicht neu, um das zu beschleunigen, denn ein Neustart beendet seine Agents und Shells.

Die Zeile unter dem Namen sagt Ihnen, was nicht stimmt:

| Text | Bedeutung | Schaltfläche |
| --- | --- | --- |
| **Worker offline** | Der Rechner hat keine Verbindung zum Hub | **Refresh Status** liest den Zustand erneut ein |
| **Connection interrupted** | Der Rechner ist online, aber dieses Fenster hat seine Verbindung zu ihm verloren | **Retry Connection** stellt die Verbindung sofort wieder her |
| **Reconnecting…** | Der lokale Worker dieses Computers wartet auf seinen nächsten Versuch | **Reconnect** stellt die Verbindung sofort wieder her |
| **Local Worker failed** | Der lokale Worker dieses Computers ist nicht gestartet | **Retry Local Worker** startet ihn erneut |
| **SSH disconnected** oder **Sign-in required** | LeapMux hat die SSH-Verbindung verloren | Siehe [Die Verbindung wiederherstellen](/docs/machines/ssh-hosts/#reconnect) |
| **Unknown host key** | Der Computer, der `ssh` ausführt, kennt den Schlüssel dieses SSH-Rechners nicht | **Verify Key** zeigt den Schlüssel, damit Sie [ihn vergleichen](/docs/machines/ssh-hosts/#check-the-key-of-the-machine) können |
| **Host key changed** | Der SSH-Rechner zeigt einen anderen Schlüssel als zuvor | **Verify Key** zeigt den neuen Schlüssel und [die Schritte](/docs/machines/ssh-hosts/#ssh-host-key-changed) |

Wenn in der Zeile steht, dass ein Gateway offline ist, starten Sie den Rechner, den die Zeile angibt. Dieser Rechner stellt die [SSH-Verbindung](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh) zu dem Rechner her, bei dem diese Zeile steht.

Wenn ein Rechner offline bleibt, prüfen Sie, ob er eingeschaltet, nicht im Ruhezustand und mit dem Netzwerk verbunden ist. Führen Sie dann `leapmux daemon worker status` darauf aus. Weitere Ursachen behandelt die Seite [Probleme mit Rechnern und Netzwerk beheben](/docs/troubleshooting/workers-and-network/).

## Einen Rechner stoppen oder neu starten {#stop-or-restart-a-machine}

Sowohl ein Stopp als auch ein Neustart beenden jeden Agent, jede Shell, jeden Browser-Tab und jeden Tunnel auf diesem Rechner, und zwar in allen Workspaces. Der Rechner bleibt registriert, und LeapMux behält die Unterhaltungen und den letzten Bildschirminhalt jedes Terminals. Wenn dieser Rechner die SSH-Verbindung zu anderen Rechnern herstellt, enden auch diese Verbindungen, aber die Agents dort laufen weiter.

1. Öffnen Sie das Menü des Rechners und wählen Sie **Restart Worker…** oder **Stop Worker…** aus.
2. Öffnen Sie **View Affected Tabs** und vergewissern Sie sich, dass nichts Wichtiges läuft.
3. Klicken Sie auf **Restart Worker** oder **Stop Worker**. Wenn noch Aufgaben laufen, heißt die Schaltfläche für den Neustart **Stop Work and Restart**. Wenn Sie länger als 60 Sekunden warten, klicken Sie zuerst auf **Check Again**, denn die Liste kann veraltet sein.

Nach einem Neustart starten die Agents von selbst wieder und behalten ihre Unterhaltungen. Ein durch den Neustart abgebrochener Durchgang wird nicht fortgesetzt. Siehe [Was nach einem Stopp wiederhergestellt wird](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop).

Wie Sie den Worker nach einem Stopp wieder starten, hängt davon ab, wie er läuft:

| Wie der Worker läuft | Wie Sie ihn wieder starten |
| --- | --- |
| Hintergrunddienst | Führen Sie `leapmux daemon worker start` auf dem Rechner aus. Der Worker startet auch bei der nächsten Anmeldung oder beim nächsten Hochfahren. |
| Über SSH | Wählen Sie im Menü des Rechners **Connect SSH** oder **Reconnect SSH** aus |
| Lokaler Worker von LeapMux Desktop | Aktivieren Sie **Run local Worker on this device** erneut |
| In einem Terminal mit `leapmux daemon worker run` | Führen Sie den Befehl erneut aus |

LeapMux deaktiviert eine Aktion, die bei einem Rechner nicht funktioniert:

- **Ihr eigener Computer im Solo-Modus:** Der Worker ist ein Teil von LeapMux selbst. Beenden Sie LeapMux Desktop und öffnen Sie es wieder, oder führen Sie `leapmux daemon solo restart` aus.
- **Lokaler Worker von LeapMux Desktop:** Sie können ihn nur auf diesem Computer stoppen. Um ihn neu zu starten, starten Sie die App neu.
- **Container:** Sie können den Worker neu starten, aber nur Ihr Container-Tool kann ihn stoppen.
- **Ein Rechner, der offline ist, oder ein Worker, der mit Administratorrechten läuft:** Verwenden Sie die Befehle auf dem Rechner selbst.

Wenn der Dialog **Restart unconfirmed** oder **Stop unconfirmed** zeigt, hat LeapMux die Verbindung verloren, bevor es das Ergebnis erhalten hat. Prüfen Sie den Rechner, bevor Sie es erneut versuchen.

**Restart Hermes Gateway…** im selben Menü steuert einen anderen Dienst. Siehe [Das Hermes-Gateway neu starten](/docs/agents/hermes-gateway/).

## Wenn ein Rechner eine andere Version hat {#when-a-machine-has-another-version}

Auf einem Rechner sollte dieselbe Version von LeapMux laufen wie auf dem Hub. Bei einer anderen Version lassen sich einige Tabs nicht wieder öffnen. Die Zeile unter dem Namen zeigt einen dieser Texte:

- **Update available:** LeapMux kann diesen SSH-Rechner für Sie aktualisieren. Klicken Sie auf **Update**. Siehe [LeapMux auf dem Rechner aktualisieren](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine).
- **Newer than Hub** oder **Build mismatch:** Klicken Sie auf **Details**, um die Versionen zu vergleichen und den Befehl zu kopieren.

Installieren Sie bei einem Hintergrunddienst die Version des Hubs auf dem Rechner und starten Sie den Worker dort neu. Das beendet seine Agents und Shells. Die Seite [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/) enthält die Schritte, auch für einen Container.

## Wenn sich der Schlüssel eines Rechners geändert hat {#when-the-key-of-a-machine-changed}

Jeder Worker hat einen Schlüssel, der seine Identität nachweist. LeapMux merkt sich den Schlüssel bei der ersten Verbindung. Wenn der Schlüssel später ein anderer ist, sendet LeapMux nichts an den Rechner und öffnet **Worker public key changed**.

Das kommt selten vor. Ein Worker behält seinen Schlüssel, und ein Rechner, den Sie erneut registrieren, gilt als neuer Rechner und löst diese Warnung nicht aus. Ein anderer Schlüssel kann bedeuten, dass sich ein anderes Programm als Ihr Rechner ausgibt. Prüfen Sie den Schlüssel, bevor Sie ihn akzeptieren.

{{< screenshot src="worker-key-mismatch" alt="Der Dialog Worker public key changed mit dem erwarteten und dem gemeldeten SHA-256-Wert, dem jeweiligen vollständigen öffentlichen Schlüssel und den Schaltflächen Reject und Accept" caption="Vergleichen Sie den Wert unter Announced mit dem Wert auf dem Rechner selbst." >}}

1. Kopieren Sie den Wert **SHA-256** unter **Announced** und klicken Sie auf **Reject**.
2. Öffnen Sie ohne LeapMux eine Shell auf dem Rechner, zum Beispiel mit `ssh`.
3. Zeigen Sie den Zustand des Workers an:

   ```bash
   leapmux daemon worker status
   ```

4. Vergleichen Sie die Zeile `Key SHA-256` mit dem Wert, den Sie kopiert haben.
5. Wenn die Werte gleich sind, öffnen Sie unter **Workers** das Menü des Rechners und wählen Sie **Verify Worker Key…** aus. Klicken Sie im Dialog auf **Accept** und klicken Sie zur Bestätigung noch einmal darauf.
6. Wenn sich die Werte unterscheiden, akzeptieren Sie den Schlüssel nicht. Informieren Sie die Person, die den Hub betreibt.

Für diese Rechner ist der Befehl in Schritt 3 ein anderer:

- **Ein Computer mit LeapMux Desktop im Solo-Modus oder mit `leapmux up`:** `leapmux daemon solo status`
- **Ein Worker in einem Container:** `docker exec <container> leapmux daemon worker status`
- **Ein Rechner, mit dem sich LeapMux über SSH verbindet:** Der Wert ist `key_sha256` in der letzten Zeile dieser Ausgabe:

  ```bash
  grep 'worker initialized' ~/.local/state/leapmux/ssh-worker/hubs/*/worker.log
  ```

### Wenn ein Befehl den Schlüssel ablehnt {#when-a-command-refuses-the-key}

Der Befehl `leapmux` merkt sich die Schlüssel getrennt von der App. Wenn er einen Schlüssel ablehnt, gibt er den neuen Wert hinter `presented` aus. Vergleichen Sie diesen Wert auf dieselbe Weise. Wenn er korrekt ist, entfernen Sie den alten Schlüssel auf dem Computer, auf dem der Befehl fehlgeschlagen ist:

```bash
leapmux worker pins list
leapmux worker pins remove <worker>
```

Wenn der Befehl `--hub` verwendet hat, übergeben Sie hier dieselbe Option `--hub`. Die nächste Verbindung speichert den neuen Schlüssel.

Auch ein Worker merkt sich die Schlüssel Ihrer anderen Worker. Er benötigt diese Schlüssel, um Änderungen an den Titeln Ihrer Workspaces und am gemeinsamen Gedächtnis zu senden, und für einen Tunnel, der in einem Tab gestartet wird. Solange der Schlüssel eines anderen Rechners vom gespeicherten Schlüssel abweicht, erhält dieser andere Rechner keine Änderung, und **Preferences → Memory** weist darauf hin. Nachdem Sie den neuen Schlüssel geprüft haben, entfernen Sie den gespeicherten Schlüssel auf dem Rechner, der den neuen ablehnt:

```bash
leapmux daemon worker cross-worker-pins list
leapmux daemon worker cross-worker-pins remove <worker-id>
```

Um den SHA-256-Wert jedes Schlüssels zu sehen, dem diese App oder dieser Browser vertraut, öffnen Sie **Preferences → Advanced → Trusted Worker keys**.

## Einen Rechner entfernen {#remove-a-machine}

**Deregister…** im Menü beendet alles, was auf dem Rechner läuft, und entfernt den Rechner aus LeapMux. Bei einem SSH-Rechner enthält das Menü stattdessen [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove). Um den Rechner wieder zu verwenden, fügen Sie ihn erneut hinzu. Die Seite [Worker verwalten](/docs/self-hosting/managing-workers/#remove-a-worker) erklärt, was auf seinem Datenträger bleibt.

Wenn dies Ihr einziger Rechner ist, verlieren Sie auch [die Titel Ihrer Workspaces und das gemeinsame Gedächtnis](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles). Der Dialog bittet Sie dann, dem zuzustimmen.

## Verwandte Seiten {#related}

- [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/): was jede Aktion mit Ihren Agents macht.
- [Einen Dienst auf einem anderen Rechner erreichen](/docs/machines/tunnels/): die Tunnel in dieser Liste.
- [Vertrauensmodell](/docs/security/trust-model/): warum LeapMux sich Schlüssel merkt und was ein Hub sehen kann.
