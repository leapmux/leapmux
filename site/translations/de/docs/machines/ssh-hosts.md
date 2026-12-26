---
title: "Einen Rechner über SSH hinzufügen"
description: "Führen Sie Agents und Terminals auf einem per ssh erreichbaren Linux- oder Mac-Rechner aus. LeapMux kopiert sich dorthin, Sie müssen vorher nichts installieren."
type: docs
weight: 3
source_blob: 6a61665159b802cc2b7229b8beb7938cf0502cb6
---

Verbinden Sie einen Rechner, den Sie mit `ssh` erreichen können, und führen Sie dort Agents und Terminals aus. Sie müssen LeapMux dort nicht vorher installieren, denn LeapMux kopiert sich selbst auf den Rechner.

LeapMux verwendet den Befehl `ssh`, die Datei `~/.ssh/config` und die SSH-Schlüssel Ihres eigenen Computers. Agents, Terminals, Dateien und Git-Worktrees funktionieren auf dem Rechner dann genauso wie auf Ihrem eigenen Computer. Die Agents laufen dort weiter, während Ihr Computer im Ruhezustand ist.

{{< video-clip src="remote-workers-ssh" alt="Animierte Vorführung: In der Seitenleiste steht bereits ein Worker mit eigener Verbindung zum Hub. Connect SSH Host wird geöffnet, ein Linux-Rechner aus der SSH-Konfiguration ausgewählt und sein SHA-256-Fingerabdruck geprüft. LeapMux lädt einen Worker auf den Rechner hoch und startet ihn dort, und ein Terminal auf dem Rechner führt uname und git status aus" caption="Wählen Sie einen Rechner aus Ihrer SSH-Konfiguration aus, prüfen Sie seinen Schlüssel und öffnen Sie dort ein Terminal." >}}

## Bevor Sie beginnen {#before-you-start}

- LeapMux läuft auf Ihrem Computer, als LeapMux Desktop im Solo-Modus oder mit `leapmux up`. Für ein anderes Setup siehe [Den Rechner auswählen, der ssh ausführt](#choose-the-machine-that-runs-ssh).
- `ssh <machine>` funktioniert in einem Terminal auf Ihrem Computer. Auch ein Jump-Host in Ihrer `~/.ssh/config` funktioniert.
- Auf dem Rechner läuft Linux (`amd64` oder `arm64`) oder macOS auf Apple Silicon. Für Windows oder einen Rechner, den Sie nicht mit `ssh` erreichen können, siehe [Einen Rechner ohne SSH-Zugang hinzufügen](/docs/machines/outbound-worker/).
- Ihr Coding-Agent, zum Beispiel `claude` oder `codex`, ist auf dem Rechner installiert, und Sie haben sich dort beim Agent angemeldet.

## Den Rechner verbinden {#connect-the-machine}

{{% steps %}}

### Das Formular öffnen {#open-the-form}

Klicken Sie im Abschnitt **Workers** der linken Seitenleiste auf `>_` (**Connect SSH Host**).

### Den Rechner auswählen {#choose-the-machine}

Klicken Sie unter **From ~/.ssh/config** auf einen Namen. Wenn der Rechner nicht in der Liste steht, geben Sie ihn unter **SSH host** ein, zum Beispiel `gpu-box`, `alice@10.0.0.42` oder `alice@10.0.0.42:2222`.

### Die Verbindung testen {#test-the-connection}

Klicken Sie auf **Test Connection**. LeapMux zeigt das Betriebssystem des Rechners und die Coding-Agents, die es dort gefunden hat.

{{< screenshot src="ssh-host-dialog" alt="Der Dialog Connect SSH Host mit zwei Rechnern aus der SSH-Konfiguration, dem ausgewählten Rechner ml-train und einem grünen Testergebnis mit linux amd64 und den erkannten Agents agy, claude und codex" caption="Der Test zeigt das Betriebssystem und die Agents, die LeapMux gefunden hat." >}}

### Den Schlüssel des Rechners prüfen {#check-the-key-of-the-machine}

Wenn sich Ihr Computer noch nie mit diesem Rechner verbunden hat, öffnet sich **Verify SSH Host Key**. Vergleichen Sie den Fingerabdruck mit dem Fingerabdruck, den Ihr Serveradministrator oder Ihre Cloud-Konsole angibt. Wenn beide übereinstimmen, klicken Sie auf **Trust & Test**. Wenn sie sich unterscheiden, klicken Sie auf **Cancel**, denn möglicherweise antwortet ein anderer Server anstelle Ihres Servers. LeapMux fügt einen Schlüssel, dem Sie vertrauen, zur Datei `known_hosts` Ihres Computers hinzu.

### Verbinden {#connect}

Klicken Sie auf **Save & Connect**. LeapMux kann Sie zuerst auffordern, [Ihre Identität nachzuweisen](/docs/security/authentication/#why-leapmux-asks-for-your-password-again). Danach kopiert es sein Programm auf den Rechner und startet es. Der Rechner erscheint unter **Workers** mit einem grünen Punkt und dem Badge **SSH**.

### Dort einen Agent öffnen {#open-an-agent-there}

Starten Sie einen neuen Agent oder ein neues Terminal. Klicken Sie im Launcher auf die Schaltfläche, die den Namen eines Rechners zeigt, und wählen Sie im Menü **Worker** den neuen Rechner aus. Wählen Sie dann einen Ordner auf diesem Rechner aus.

{{% /steps %}}

**Save** speichert den Rechner, ohne ihn zu verbinden. Er erscheint dann unter **Workers**. Dort verbindet ihn ein Klick.

## Passwörter, Passphrasen und Sicherheitsschlüssel {#passwords-passphrases-and-security-keys}

Wenn SSH ein Passwort, eine Passphrase, einen Einmalcode oder die Berührung eines Sicherheitsschlüssels benötigt, fragt LeapMux Desktop Sie danach. Dafür ist OpenSSH 8.5 oder neuer auf Ihrem Computer erforderlich. Sie wählen, wie lange LeapMux ein Passwort oder eine Passphrase behält:

- **Use once:** LeapMux vergisst die Eingabe sofort.
- **Until LeapMux quits** bei einer Passphrase oder **This session** bei einem Passwort: LeapMux behält die Eingabe im Arbeitsspeicher. Standardmäßig vergisst LeapMux sie nach 12 Stunden oder wenn sie 4 Stunden lang nicht verwendet wurde.
- **Der Passwortspeicher Ihres Betriebssystems**, zum Beispiel der Schlüsselbund (Keychain) von macOS: LeapMux behält die Eingabe, bis Sie diese löschen. Um ein Passwort zu löschen, wählen Sie im Menü des Rechners **Forget Saved Password** aus. Eine gespeicherte Passphrase wird dadurch nicht gelöscht. Um eine Passphrase zu löschen, öffnen Sie den Passwortspeicher und entfernen Sie den Eintrag von `LeapMux SSH Credentials`, dessen Konto mit `key-v1` beginnt.

LeapMux bietet nie an, einen Einmalcode oder eine PIN zu speichern. Um die beiden Zeiten zu ändern oder die Fragen abzuschalten, öffnen Sie [**Preferences → Desktop → Interactive SSH authentication**](/docs/preferences/settings/#choose-how-long-leapmux-keeps-an-ssh-key-unlocked).

Mit `leapmux up` und mit dem Befehl `leapmux` fragt LeapMux nie. Sie benötigen dann einen Schlüssel, der ohne Rückfrage funktioniert, zum Beispiel über `ssh-agent`. Dieser Befehl muss auf dem Computer erfolgreich sein, der `ssh` ausführt:

```bash
ssh -o BatchMode=yes <machine> true
```

LeapMux verwendet auch den SSH-Agent Ihres Systems oder Ihres Passwortmanagers. Die Seite [Vertrauensmodell](/docs/security/trust-model/) erklärt, wie LeapMux diese Secrets schützt.

## Die Verbindung wiederherstellen {#reconnect}

Nach dem Ruhezustand oder einem Netzwerkfehler verbindet sich LeapMux von selbst wieder. Nach jedem Fehlschlag wartet es länger, aber nie viel länger als eine Minute. Um es sofort zu versuchen, klicken Sie unter dem Namen des Rechners auf **Retry Now** oder **Reconnect**.

- **Sign-in required:** Ein automatischer Versuch fragt nie nach einem Passwort. Klicken Sie auf **Sign In**.
- **Der Rechner wurde neu gestartet:** LeapMux verbindet sich wieder und startet dort sein Programm. Die Agents starten wieder und behalten ihre Unterhaltungen, aber [ein durch den Neustart abgebrochener Durchgang wird nicht fortgesetzt](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop). Wenn der Rechner noch einen grünen Punkt hat, aber nicht antwortet, wählen Sie in seinem Menü **Reconnect SSH** aus.
- **LeapMux wurde auf Ihrem Computer neu gestartet:** Klicken Sie auf **Reconnect**. Um den Rechner nach jedem Start von LeapMux zu verbinden, aktivieren Sie **Auto-connect when LeapMux starts** in seinen [erweiterten Optionen](/docs/machines/ssh-options/#advanced-options).

## Trennen, stoppen oder entfernen {#disconnect-stop-or-remove}

Wählen Sie die Aktion im Menü des Rechners aus:

| Aktion | Agents und Terminals dort | Der Rechner in LeapMux |
| --- | --- | --- |
| **Disconnect SSH** | Laufen weiter | Bleibt, ist aber offline. Mit dem [Transport **Direct**](/docs/machines/ssh-options/#transport) bleibt er online. |
| **Restart Worker…** | Stoppen, und die Agents starten wieder | Bleibt |
| **Stop Worker…** | Stoppen | Bleibt. LeapMux verbindet sich erst wieder, wenn Sie das auswählen. |
| **Remove SSH Host…** | Stoppen | Verschwindet |

{{< callout type="warning" >}}
**Remove SSH Host…** beendet die Agents und Terminals auf einem verbundenen Rechner. Damit sie weiterlaufen, deaktivieren Sie im Dialog **Deregister linked LeapMux Worker**. Wenn der Rechner nicht verbunden ist, laufen seine Agents weiter, und Sie können sie nicht sehen. Um diese Agents zu beenden, wählen Sie **Stop remote Worker daemon** aus.

Wenn dies Ihr einziger Rechner ist, verlieren Sie mit dem Entfernen auch [die Titel Ihrer Workspaces und das gemeinsame Gedächtnis](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles).
{{< /callout >}}

## LeapMux auf dem Rechner aktualisieren {#update-leapmux-on-the-machine}

LeapMux zeigt **Update available** an, wenn es eine neuere Version auf dem Rechner installieren kann. Die Aktualisierung beendet die Agents und Shells auf dem Rechner. Danach starten die Agents wieder.

1. Klicken Sie unter dem Namen des Rechners auf **Update**.
2. Lassen Sie **Refresh remote LeapMux binary before restarting** ausgewählt.
3. Vergleichen Sie die Versionen und klicken Sie auf **Update & Restart**. Wenn noch Arbeit läuft, heißt die Schaltfläche **Stop Work, Update and Restart**.

Wenn die Schaltfläche **Downgrade & Restart** heißt, würden Sie eine ältere Version installieren, als derzeit auf dem Rechner vorhanden ist. Bei einigen Entwicklungs-Builds kann LeapMux nicht feststellen, welche Version älter ist. Der Dialog warnt Sie dann.

## Den Rechner auswählen, der `ssh` ausführt {#choose-the-machine-that-runs-ssh}

Ein Webbrowser kann `ssh` nicht ausführen, und der Hub führt es nie aus. Ein Worker führt es für Sie aus. LeapMux nennt diesen Worker das SSH-Gateway. Das Gateway benötigt die SSH-Schlüssel, und es muss online sein, während Sie den Remote-Rechner verwenden.

| Wie Sie LeapMux verwenden | Was `ssh` ausführt |
| --- | --- |
| LeapMux Desktop im Solo-Modus oder `leapmux up` | Ihr Computer. Sie müssen nichts tun. |
| LeapMux Desktop, verbunden mit einem Hub auf einem anderen Rechner | Ihr Computer, nachdem Sie in **Connect SSH Host** auf **Run Local Worker on This Device** geklickt haben |
| Ein Webbrowser, verbunden mit einem Hub auf einem anderen Rechner | [Ein anderer Worker](/docs/machines/outbound-worker/), der Ihre SSH-Schlüssel hat |

Wenn mehrere Worker `ssh` ausführen können, wählen Sie einen unter **Connect via Worker** aus. Die Liste **Workers** zeigt dann `via <gateway>` unter jedem SSH-Rechner.

Wenn Sie keinen anderen Worker haben, verwenden Sie den Befehl `leapmux` auf Ihrem Computer. Der Rechner bleibt verbunden, bis Sie `Ctrl+C` drücken:

```bash
leapmux auth login --hub https://hub.example.com
leapmux ssh bridge <host>
```

## Über die Befehlszeile {#from-the-command-line}

Diese Befehle erledigen dieselbe Aufgabe. Führen Sie die Befehle in einem Terminal außerhalb von LeapMux aus. In einem Tab in LeapMux funktionieren nur `leapmux ssh list` und `leapmux ssh get`.

```bash
leapmux ssh config list
leapmux ssh test gpu-box
leapmux ssh connect gpu-box --auto-connect
leapmux ssh list
leapmux ssh disconnect gpu-box
```

Um einen einzelnen Befehl auf dem Rechner auszuführen, fügen Sie ihm `--ssh <host>` hinzu. Siehe [Befehle auf einem anderen Rechner ausführen](/docs/cli/remote-commands/).

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### SSH host key changed (SSH-Host-Schlüssel geändert) {#ssh-host-key-changed}

Der Rechner zeigt einen anderen Schlüssel als zuvor. Jemand hat den Server neu aufgesetzt, oder ein anderer Server antwortet an seiner Stelle. LeapMux verweigert die Verbindung, und diese Prüfung lässt sich mit keiner Schaltfläche überspringen.

1. Vergleichen Sie den Fingerabdruck unter **Presented** mit dem Fingerabdruck, den Ihr Serveradministrator oder Ihre Cloud-Konsole angibt.
2. Wenn beide übereinstimmen, führen Sie den Befehl `ssh-keygen -R`, den der Dialog zeigt, auf dem Computer aus, der `ssh` ausführt.
3. Verbinden Sie sich erneut und prüfen Sie den neuen Schlüssel.

### Die Schaltfläche, mit der Sie dem Schlüssel vertrauen, ist deaktiviert {#the-button-to-trust-the-key-is-disabled}

Die Schaltfläche heißt **Trust & Test** oder **Trust & Connect**. Sie ist deaktiviert, wenn der Schlüssel des Jump-Hosts unbekannt ist, denn LeapMux kann nur den Schlüssel des letzten Rechners hinzufügen. Führen Sie einmal `ssh <jump-host>` in einem Terminal des Computers aus, der `ssh` ausführt, und akzeptieren Sie den Schlüssel dort.

### Der Rechner kann das Programm nicht ausführen {#the-machine-cannot-run-the-program}

Einige Rechner blockieren Programme im Home-Verzeichnis mit der Mount-Option `noexec`. Wählen Sie in den [erweiterten Optionen](/docs/machines/ssh-options/#advanced-options) unter **Remote dir** einen anderen Ordner aus. Sie können `leapmux` auch selbst auf dem Rechner installieren und vor der ersten Verbindung **Existing** als [Quelle des Programms](/docs/machines/ssh-options/#binary-source) auswählen.

### Reset SSH Worker registration? (Registrierung zurücksetzen) {#reset-ssh-worker-registration}

LeapMux hat den Rechner erreicht, aber der Hub kennt ihn nicht mehr. Das geschieht zum Beispiel, nachdem der Hub aus einer alten Sicherung wiederhergestellt wurde.

Das Zurücksetzen beendet die Agents und Shells auf dem Rechner, löscht seine alte Registrierung und registriert ihn neu. Prüfen Sie zuerst, ob der Dialog den richtigen Rechner zeigt und ob Sie den richtigen Hub verwenden. Klicken Sie dann auf **Reset Registration** und bestätigen Sie. Wenn Sie nicht sicher sind, klicken Sie auf **Cancel**.

Weitere Fehler behandelt die Seite [Probleme mit Rechnern und Netzwerk beheben](/docs/troubleshooting/workers-and-network/).

## Verwandte Seiten {#related}

- [SSH-Optionen und Host-Schlüssel](/docs/machines/ssh-options/): ein anderer Port, Schlüssel oder Ordner und der Weg, auf dem der Rechner LeapMux erreicht.
- [Ihre Rechner (Worker)](/docs/machines/workers/): was die Punkte und das Menü eines Rechners bedeuten.
- [Einen Dienst auf einem anderen Rechner erreichen](/docs/machines/tunnels/): Öffnen Sie eine Datenbank oder einen Entwicklungsserver dieses Rechners.
- [Befehle für SSH](/docs/reference/commands/workers-and-events/#leapmux-ssh): jede Option von `leapmux ssh`.
