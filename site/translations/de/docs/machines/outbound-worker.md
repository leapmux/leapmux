---
title: "Einen Rechner ohne SSH-Zugang hinzufügen"
description: "Führen Sie Agents hinter einer Firewall, unter Windows oder auf einem ständig laufenden Server aus: Rechner beim Hub registrieren und LeapMux dort starten."
type: docs
weight: 5
source_blob: 33109230b5b24f4e5ce2c64132cc4b5665a398ac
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

{{< screenshot src="register-worker-dialog" alt="Der Dialog Register Worker mit einem Feld für den Namen des Workers, einer Auswahl zwischen POSIX und PowerShell, einem Befehl zum Registrieren des Rechners, einem Feld für den Code, den dieser Befehl ausgibt, und einem Befehl zum Starten des Workers" caption="Der Dialog zeigt die drei Schritte für den neuen Rechner." >}}

Der erste Befehl enthält kein Secret. Sie können ihn daher auf jedem beliebigen Weg an den Rechner senden.

### Den Befehl auf dem Rechner ausführen {#run-the-command-on-the-machine}

Kopieren Sie den ersten Befehl und führen Sie ihn auf dem neuen Rechner aus. Für PowerShell ist der Befehl länger. Für die anderen Shells sieht er so aus:

```bash
leapmux daemon worker register --hub 'https://hub.example.com' --name 'gpu-box'
```

Im Solo-Modus prüfen Sie die Adresse nach `--hub`. Wenn sie `127.0.0.1` oder `localhost` enthält, ersetzen Sie sie durch die Netzwerkadresse Ihres Computers, zum Beispiel `http://192.168.1.20:4327`.

Der Befehl gibt eine Adresse und einen Code mit sechs Zeichen aus und wartet. Wenn der Befehl den Hub nicht erreichen kann, versucht er es bis zu fünf Minuten lang erneut.

### Den Code genehmigen {#approve-the-code}

Geben Sie den Code im Dialog ein oder öffnen Sie die Adresse in einem Browser, in dem Sie angemeldet sind. LeapMux zeigt die IP-Adresse des Rechners und den Zeitpunkt der Anfrage. Vergleichen Sie beides mit Ihrem Rechner und klicken Sie auf **Approve**. LeapMux kann Sie vorher auffordern, [Ihre Identität nachzuweisen](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).

{{< callout type="warning" >}}
Genehmigen Sie nur einen Befehl, den Sie selbst ausgeführt haben. Genehmigen Sie niemals einen Code, den Ihnen eine andere Person gesendet hat. Der Rechner wird zu Ihrem Worker und kann Ihre Workspaces und Ihre anderen Rechner erreichen.
{{< /callout >}}

Danach gibt der Befehl `Approved by` mit Ihrem Benutzernamen und `Worker registered.` aus. Wenn dort ein anderer Benutzername steht, gehört der Worker jetzt dieser Person. Führen Sie dann `leapmux daemon worker deregister` auf dem Rechner aus und starten Sie den Worker nicht.

Der Code ist {{< duration registration-code-ttl >}} lang gültig. Wenn der Hub E-Mails senden kann und Ihre Adresse bestätigt ist, informiert er Sie außerdem per E-Mail über jeden neuen Worker.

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

Ein neuer Rechner erhält [die Titel Ihrer Workspaces und das gemeinsame Gedächtnis](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles) von einem Ihrer anderen Rechner. Lassen Sie einen davon online, bis **Preferences → Memory** den neuen Rechner als **Up to date** (aktuell) anzeigt.

## Über die Befehlszeile {#from-the-command-line}

Sie benötigen den Dialog nicht. Führen Sie die beiden Befehle aus den Schritten oben auf dem neuen Rechner aus und öffnen Sie die Adresse, die der erste Befehl ausgibt.

Prüfen Sie dann von Ihrem eigenen Computer aus die Verbindung und starten Sie einen Agent. Ersetzen Sie den Ordner durch ein Repository auf dem neuen Rechner. Wenn Sie mehr als einen Workspace haben, fügen Sie `--workspace <title>` hinzu. Im Solo-Modus lassen Sie den ersten Befehl weg:

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:gpu-box
leapmux agent open --worker name:gpu-box --provider claude --dir /home/dev/my-project \
  --worktree fix-login --message "Find out why the login test fails, and fix it."
```

Wie Sie viele Rechner vorbereiten, ohne jeden einzeln zu genehmigen, zeigt der Abschnitt [Per Skript registrieren](/docs/self-hosting/managing-workers/#register-from-a-script).

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### Wenn die Registrierung fehlschlägt {#when-registration-fails}

Wenn der erste Befehl gestoppt wurde, bevor er ein Ergebnis ausgegeben hat, zum Beispiel nach `Ctrl+C` oder einem Netzwerkfehler, führen Sie ihn erneut aus. Wenn der Hub den Rechner bereits registriert hat, schließt LeapMux diese Registrierung ab. Andernfalls zeigt es einen neuen Code an.

| Die Meldung lautet | Ursache | Was zu tun ist |
| --- | --- | --- |
| „no machine waits with this code“ (im Dialog) | Der Code enthält einen Tippfehler oder ist abgelaufen. | Prüfen Sie den Code oder führen Sie den Befehl erneut aus. |
| „A machine at an unknown address asked“ (im Dialog) | Der Hub befindet sich hinter einem Reverse-Proxy und kann die Adresse des Rechners nicht ermitteln. | Prüfen Sie, ob die Anfrage zum Zeitpunkt Ihres Befehls eingegangen ist, und genehmigen Sie nur einen Befehl, den Sie selbst ausgeführt haben. Der Administrator kann [die Header des Proxys](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers) korrigieren. |
| „This LeapMux Hub has no owner yet“ | Der Hub hat noch keinen Administrator oder im Solo-Modus noch kein Passwort. Solange das so ist, antwortet er nur unter den Adressen, die in der Meldung stehen. | Nutzen Sie eine der Möglichkeiten, die in der Meldung stehen, und führen Sie den Befehl erneut aus. |
| „nobody approved the registration before its code expired“ | Der Code ist {{< duration registration-code-ttl >}} lang gültig. | Führen Sie den Befehl erneut aus und genehmigen Sie den neuen Code. |
| „registration key invalid or already consumed“ | Ein Registrierungsschlüssel, den nur ein Skript verwendet, funktioniert nur einmal und ist {{< duration registration-key-ttl >}} lang gültig. | Erstellen Sie einen neuen Schlüssel und führen Sie den Befehl damit aus. |
| „a pending registration for Hub … exists“ | Ein früherer Versuch mit einem anderen Hub wurde nicht abgeschlossen. | Um ihn zu verwerfen, löschen Sie die Datei, die in der Meldung steht, und führen Sie den Befehl erneut aus. Um ihn abzuschließen, führen Sie den Befehl mit der Adresse des anderen Hubs aus. |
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
