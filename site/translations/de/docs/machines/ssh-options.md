---
title: "SSH-Optionen und Host-Schlüssel"
description: "Legen Sie Benutzer, Port, Schlüssel, Ordner, Transport und Programmquelle eines SSH-Rechners fest und erfahren Sie, welche Host-Schlüssel LeapMux akzeptiert."
type: docs
weight: 4
source_blob: 85f4100e75dce53a9e6543657f7b7f45bc963970
---

Diese Seite erklärt die Optionen eines Rechners, mit dem sich LeapMux [über SSH verbindet](/docs/machines/ssh-hosts/), und die Regeln für seinen Host-Schlüssel. Die meisten Rechner benötigen keine Option, weil LeapMux Ihre `~/.ssh/config` liest.

Ein Worker führt `ssh` für Sie aus. Diese Seite nennt ihn das Gateway. Im Solo-Modus ist Ihr eigener Computer das Gateway. Für andere Setups siehe [Den Rechner auswählen, der ssh ausführt](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh).

## Erweiterte Optionen {#advanced-options}

Klicken Sie im Formular **Connect SSH Host** auf **Advanced Options**. Um das Formular eines gespeicherten Rechners zu öffnen, wählen Sie in seinem Menü im Abschnitt **Workers** den Eintrag **Edit SSH Host…** aus. Ein leeres Feld verwendet den Wert aus Ihrer `~/.ssh/config`.

| Option | Wirkung | Standardwert |
| --- | --- | --- |
| **User**, **Port**, **ProxyJump** | Ersetzen die Werte Ihrer SSH-Konfiguration | |
| **Identity file** | Der private Schlüssel, der verwendet wird. Er muss in `~/.ssh` liegen. | |
| **Remote dir** | Wo LeapMux sein Programm und seine Daten auf dem Rechner aufbewahrt | `~/.local/share/leapmux/ssh-worker` |
| **Binary source** | [Wie LeapMux sein Programm auf den Rechner bringt](#binary-source) | **Auto** |
| **Transport** | [Wie der Rechner den Hub erreicht](#transport) | **Auto** |
| **Auto-connect when LeapMux starts** | Verbindet den Rechner nach jedem Start von LeapMux | Aus |
| **Forward local SSH agent** | Erlaubt Programmen auf dem Rechner, Ihre SSH-Schlüssel zu verwenden. Verwenden Sie diese Option nur für einen Rechner, dem Sie vertrauen. | Aus |
| **Require non-interactive SSH only** | Fragt nie nach einem Passwort oder einer Passphrase | Aus |

## Transport {#transport}

Der Transport ist der Weg zwischen dem Rechner und dem Hub, also dem Teil von LeapMux, der Nachrichten weiterleitet. **Auto** verwendet immer **SSH bridge**.

| | **SSH bridge** | **Direct** |
| --- | --- | --- |
| Weg des Datenverkehrs | Durch die SSH-Verbindung | Vom Rechner zum Hub |
| Was der Rechner erreichen muss | Nichts | Die HTTP- oder HTTPS-Adresse des Hubs |
| Wenn das Gateway ausgeschaltet ist | Sie können den Rechner nicht erreichen | Sie können den Rechner weiterhin erreichen |
| Nach **Disconnect SSH** | Der Rechner ist offline | Der Rechner bleibt online |

Wählen Sie **Direct**, wenn Sie einen Hub auf einem Server verwenden, der Rechner die Adresse dieses Hubs erreichen kann und Sie den Rechner auch bei ausgeschaltetem Gateway erreichen möchten.

### Direct im Solo-Modus {#direct-in-solo-mode}

Behalten Sie im Solo-Modus **Auto** bei. Der Hub läuft dort auf Ihrem eigenen Computer. Daher können Sie den Rechner nicht erreichen, während dieser Computer ausgeschaltet ist. **Direct** ändert daran nichts.

Wenn Sie **Direct** trotzdem verwenden möchten, geben Sie Ihrem Computer zuerst eine Adresse, die der Rechner erreichen kann:

1. [Fügen Sie eine Netzwerkadresse hinzu](/docs/machines/phone-and-other-devices/), die der Rechner erreichen kann. Wählen Sie eine einzelne Adresse und nicht **All interfaces**.
2. Wenn Sie `leapmux up` verwenden oder mehrere Adressen hinzugefügt haben, öffnen Sie **Preferences → Administration → General**. Geben Sie unter **Public base URL** die Adresse ein, die der Rechner verwenden soll, zum Beispiel `http://192.168.1.20:4327`.

Ohne diese Schritte erhält der Rechner keine Adresse oder eine Adresse mit `127.0.0.1` oder `localhost`. Eine solche Adresse funktioniert nur auf Ihrem eigenen Computer. Der Rechner geht dann nie online.

## Quelle des Programms {#binary-source}

LeapMux benötigt sein eigenes Programm auf dem Rechner. **Auto** verwendet die erste Quelle, die funktioniert:

1. Eine Kopie derselben Version, die LeapMux zuvor auf dem Rechner abgelegt hat
2. Ein Befehl `leapmux` derselben Version, der auf dem Rechner installiert ist
3. Das Programm des Gateways, wenn beide Rechner dasselbe System haben
4. Ein Download der veröffentlichten Version, durch den Rechner selbst oder durch das Gateway

Die anderen Auswahlmöglichkeiten beschränken, woher das Programm kommt:

| Auswahl | Was LeapMux verwendet |
| --- | --- |
| **Upload** | Die bereits vorhandene Kopie. Wenn es keine gibt, sendet das Gateway das Programm. Der Rechner benötigt daher keinen Internetzugang. |
| **Download** | Die bereits vorhandene Kopie. Wenn es keine gibt, lädt der Rechner die veröffentlichte Version selbst herunter. |
| **Existing** | Nur den Befehl `leapmux`, der auf dem Rechner installiert ist. Er muss dieselbe Version haben wie LeapMux auf dem Gateway. |

Nach [einer Aktualisierung](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine) behält LeapMux das aktualisierte Programm für diesen Rechner bei, auch wenn Sie **Binary source** ändern. Um es zu ersetzen, führen Sie `leapmux ssh update <host>` in einem Terminal außerhalb von LeapMux aus.

## Host-Schlüssel {#host-keys}

Ein Host-Schlüssel beweist, dass ein Server der Rechner ist, den Sie erwarten. Die Einstellung `StrictHostKeyChecking` in der SSH-Konfiguration des Gateways bestimmt, was LeapMux bei einem neuen und bei einem geänderten Schlüssel tut:

| Einstellung | Neuer Schlüssel | Geänderter Schlüssel |
| --- | --- | --- |
| `ask` oder `yes`, auch wenn nichts eingestellt ist | LeapMux fragt Sie | Abgelehnt |
| `accept-new` | Akzeptiert | Abgelehnt |
| `no` oder `off` | Akzeptiert | Akzeptiert, aber SSH verweigert dann Passwörter und die Weiterleitung des SSH-Agents (agent forwarding) |

Wenn LeapMux bei einem neuen Schlüssel nachfragt, [vergleichen Sie den Fingerabdruck](/docs/machines/ssh-hosts/#check-the-key-of-the-machine), bevor Sie den Schlüssel akzeptieren. Wenn LeapMux einen geänderten Schlüssel ablehnt, folgen Sie den Schritten unter [SSH host key changed](/docs/machines/ssh-hosts/#ssh-host-key-changed).

## Verwandte Seiten {#related}

- [Einen Rechner über SSH hinzufügen](/docs/machines/ssh-hosts/): Verbinden, trennen und aktualisieren Sie einen Rechner.
- [Probleme mit Rechnern und Netzwerk beheben](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh): die Fehlermeldungen einer SSH-Verbindung.
- [Vertrauensmodell](/docs/security/trust-model/#machines-over-ssh): was ein kompromittierter Hub über ein Gateway tun kann.
- [Befehle für SSH](/docs/reference/commands/workers-and-events/#leapmux-ssh): die Optionen für diese Einstellungen.
