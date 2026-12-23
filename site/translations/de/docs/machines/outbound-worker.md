---
title: "Einen Rechner ohne SSH-Zugang hinzufügen"
description: "Führen Sie Agents hinter einer Firewall, unter Windows oder auf einem ständig laufenden Server aus: Rechner beim Hub registrieren und LeapMux dort starten."
type: docs
weight: 5
source_blob: 72e78e35414bfa2bbfbb623924dbd7cc7a36f59d
---

Fügen Sie einen Rechner hinzu, den Sie nicht mit `ssh` erreichen können, zum Beispiel eine Workstation im Büro oder einen Windows-Computer. Sie installieren LeapMux auf dem Rechner, und der Rechner verbindet sich von selbst mit Ihrem Hub. Sie müssen dort keinen Port öffnen.

Wählen Sie diesen Weg auch für einen Server, der erreichbar bleiben muss, wenn Ihr eigener Computer ausgeschaltet ist. Wenn Sie den Rechner mit `ssh` erreichen können, ist es weniger Arbeit, [ihn über SSH hinzuzufügen](/docs/machines/ssh-hosts/).

```mermaid
flowchart LR
  You["Ihr Computer oder Smartphone"]
  Hub["Ihr Hub"]
  Machine["Der neue Rechner"]

  You -->|"HTTPS"| Hub
  Machine -->|"HTTPS"| Hub
```

Beide Seiten verbinden sich mit dem Hub, und der Hub leitet den verschlüsselten Datenverkehr zwischen ihnen weiter. Der Rechner gehört zu dem LeapMux-Konto, das ihn hinzufügt. Kein anderer Benutzer kann ihn verwenden, auch kein Administrator. Daher fügt jede Person ihre eigenen Rechner hinzu.

## Bevor Sie beginnen {#before-you-start}

- **Ein Hub, den der Rechner erreichen kann.** Das ist eine dieser beiden Möglichkeiten:
  - **Ein Hub auf einem Server.** Sie benötigen ein Konto auf diesem Hub. Sie können den neuen Rechner auch verwenden, während Ihr eigener Computer ausgeschaltet ist. Die Seite [Einen Hub auf Ihrem Server betreiben](/docs/guides/host-a-hub/) zeigt, wie Sie einen Hub einrichten.
  - **LeapMux auf Ihrem eigenen Computer** im Solo-Modus. [Fügen Sie zuerst eine Netzwerkadresse hinzu](/docs/machines/phone-and-other-devices/), die der neue Rechner erreichen kann. Sie können den neuen Rechner nur verwenden, solange LeapMux auf Ihrem Computer läuft.
- **Der Befehl `leapmux`** auf dem neuen Rechner. Siehe [Installation](/docs/getting-started/installation/). Das Installationsskript fordert Sie auf, `leapmux up` auszuführen. Tun Sie das dort nicht, denn damit starten Sie eine zweite LeapMux-Instanz.
- **Ihr Coding-Agent** auf dem neuen Rechner, zum Beispiel `claude` oder `codex`. Sie haben sich dort beim Agent angemeldet.
- **Ein Betriebssystemkonto, das nicht `root` ist** und das `sudo` nicht ohne Passwort verwenden kann. Ein Agent kann alles tun, was dieses Konto tun kann. Der Abschnitt [Was ein Agent erreichen kann](/docs/security/trust-model/#what-an-agent-can-reach) zeigt, wie Sie das Konto prüfen.

Prüfen Sie auf dem neuen Rechner, ob der Hub antwortet. Geben Sie dabei die Adresse Ihres eigenen Hubs an. Unter Windows schreiben Sie `curl.exe` statt `curl`:

```bash
curl -sI https://hub.example.com/
```

## Den Rechner hinzufügen {#add-the-machine}

{{% steps %}}

### Die Befehle abrufen {#get-the-commands}

Klicken Sie in LeapMux im Abschnitt **Workers** der linken Seitenleiste auf **+**. Der Dialog **Register Worker** öffnet sich. Geben Sie unter **Worker name** einen Namen ein, zum Beispiel `gpu-box`. Für Windows wählen Sie **PowerShell** aus.

{{< screenshot src="register-worker-dialog" alt="Der Dialog Register Worker mit einem Feld für den Namen des Workers, einer Auswahl zwischen POSIX und PowerShell, einem Befehl zum Registrieren und einem Befehl zum Starten des Workers" caption="Der Dialog zeigt zwei Befehle für den neuen Rechner." >}}

Lassen Sie den Dialog bis zum letzten Schritt geöffnet. Der erste Befehl enthält einen Registrierungsschlüssel, der nur einmal funktioniert und fünf Minuten lang gültig ist. Der Dialog verlängert diese Zeit, solange er geöffnet ist. Wenn Sie ihn schließen, wird der Schlüssel ungültig.

### Den Rechner registrieren {#register-the-machine}

Kopieren Sie den ersten Befehl und führen Sie ihn auf dem neuen Rechner aus. Für PowerShell ist der Befehl länger. Für die anderen Shells sieht er so aus:

```bash
leapmux daemon worker register --hub 'https://hub.example.com' --registration-key '<key>' --name 'gpu-box'
```

Im Solo-Modus prüfen Sie die Adresse nach `--hub`. Wenn sie `127.0.0.1` oder `localhost` enthält, ersetzen Sie sie durch die Netzwerkadresse Ihres Computers, zum Beispiel `http://192.168.1.20:4327`.

Der Befehl gibt `Worker registered.` aus, sobald der Hub den Rechner kennt. Wenn der Befehl den Hub nicht erreichen kann, versucht er es bis zu fünf Minuten lang erneut.

### LeapMux auf dem Rechner starten {#start-leapmux-on-the-machine}

Führen Sie den zweiten Befehl auf dem Rechner aus:

```bash
leapmux daemon worker start
```

Der Befehl stellt zwei Fragen:

1. **Wann LeapMux startet:** Drücken Sie `Enter`, um die vorgeschlagene Antwort zu übernehmen. Auf einem Desktop-Computer oder Laptop startet LeapMux dann, wenn Sie sich am Computer anmelden. Auf einem Linux-Server ohne grafische Oberfläche startet es mit dem Rechner und läuft, auch wenn niemand angemeldet ist. Wenn Sie das auf einem anderen Rechner möchten, geben Sie `2` ein.
2. **Ob der Dienst installiert werden soll:** Geben Sie `y` ein. `Enter` allein ändert nichts.

Unter Windows fragt der Befehl danach nach dem Passwort Ihres Kontos. Unter macOS und Linux kann `sudo` nach Ihrem Passwort fragen, wenn LeapMux mit dem Rechner starten soll.

{{< callout type="warning" >}}
Setzen Sie kein `sudo` vor den Befehl. LeapMux und alle seine Agents würden sonst als `root` laufen.
{{< /callout >}}

### Prüfen, ob der Rechner online ist {#check-that-it-is-online}

Der Dialog in LeapMux zeigt nun „gpu-box is online“. Klicken Sie auf **Close**. Der Rechner hat unter **Workers** einen grünen Punkt.

### Dort einen Agent öffnen {#open-an-agent-there}

Starten Sie einen neuen Agent. Klicken Sie im Launcher auf die Schaltfläche, die den Namen eines Rechners zeigt, und wählen Sie im Menü **Worker** den neuen Rechner aus. Wählen Sie dann einen Ordner auf diesem Rechner aus, geben Sie eine Nachricht ein und klicken Sie auf **Send**.

{{% /steps %}}

Nach einem Netzwerkfehler oder einem Neustart verbindet sich der Rechner von selbst wieder.

## Über die Befehlszeile {#from-the-command-line}

Sie können den Schlüssel auch in einer Shell auf Ihrem eigenen Computer erstellen. Melden Sie sich einmal an und erstellen Sie einen Schlüssel. Im Solo-Modus lassen Sie den ersten Befehl weg:

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker key create
```

Führen Sie die beiden Befehle aus den Schritten oben mit diesem Schlüssel auf dem neuen Rechner aus. Prüfen Sie dann die Verbindung und starten Sie einen Agent. Ersetzen Sie den Ordner durch ein Repository auf dem neuen Rechner. Wenn Sie mehr als einen Workspace haben, fügen Sie `--workspace <title>` hinzu:

```bash
leapmux worker ping name:gpu-box
leapmux agent open --worker name:gpu-box --provider claude --dir /home/dev/my-project \
  --worktree fix-login --message "Find out why the login test fails, and fix it."
```

Wie Sie viele Rechner vorbereiten, zeigt der Abschnitt [Per Skript registrieren](/docs/self-hosting/managing-workers/#register-from-a-script).

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### Wenn die Registrierung fehlschlägt {#when-registration-fails}

Wenn der erste Befehl gestoppt wurde, bevor er ein Ergebnis ausgegeben hat, zum Beispiel nach `Ctrl+C` oder einem Netzwerkfehler, führen Sie ihn erneut aus. Sie können denselben Befehl oder einen Befehl mit einem neuen Schlüssel verwenden. Wenn der Hub den Rechner bereits registriert hat, schließt LeapMux diese Registrierung ab und verwendet den neuen Schlüssel nicht.

| Die Meldung lautet | Ursache | Was zu tun ist |
| --- | --- | --- |
| „registration key invalid or already consumed“ | Jemand hat den Schlüssel verwendet, er ist abgelaufen, oder der Dialog wurde geschlossen. | Öffnen Sie den Dialog erneut und führen Sie den neuen Befehl aus. |
| „a pending registration for Hub … exists“ | Ein früherer Versuch mit einem anderen Hub wurde nicht abgeschlossen. | Um ihn zu verwerfen, löschen Sie die Datei, die in der Meldung steht, und führen Sie den Befehl erneut aus. Um ihn abzuschließen, führen Sie den Befehl mit der Adresse und einem Schlüssel des anderen Hubs aus. |
| „this worker is already registered“ | Für den Rechner gibt es bereits eine Registrierung. | Starten Sie LeapMux dort oder [registrieren Sie ihn erneut](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub). |
| „this account already has … workers registered“ | Sie haben das Limit Ihres Hubs erreicht. | [Entfernen Sie einen alten Rechner](/docs/machines/workers/#remove-a-machine) oder bitten Sie den Administrator, [das Limit](/docs/self-hosting/configuration/#limits-for-each-user) zu erhöhen. |

### Wenn der Rechner nicht startet oder offline bleibt {#when-the-machine-does-not-start-or-stays-offline}

- **Der Startbefehl verweigert unter Linux den Start bei der Anmeldung:** Der Start bei der Anmeldung setzt eine aktive Desktop-Sitzung voraus. Führen Sie den Befehl erneut aus und wählen Sie `2`.
- **Der Startbefehl meldet „the Worker is unregistered“:** Sie haben den Rechner unter einem anderen Konto oder mit `sudo` registriert. Siehe [Der Worker ist nicht registriert](/docs/troubleshooting/workers-and-network/#the-worker-is-unregistered).
- **Der Rechner bleibt offline:** Führen Sie dort `leapmux daemon worker status` aus und gehen Sie [die Prüfschritte für einen Rechner, der offline ist](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline), durch.

## Verwandte Seiten {#related}

- [Ihre Rechner (Worker)](/docs/machines/workers/): der Zustand jedes Rechners und wie Sie ihn stoppen, neu starten oder entfernen.
- [Worker verwalten](/docs/self-hosting/managing-workers/): die Dateien auf dem Rechner und wie Sie ihn mit einem anderen Hub verbinden.
- [Als Dienst ausführen](/docs/self-hosting/services/): Start, Status und Logs auf dem Rechner.
- [Einen Dienst auf einem anderen Rechner erreichen](/docs/machines/tunnels/): Öffnen Sie eine Datenbank oder einen Entwicklungsserver dieses Rechners.
