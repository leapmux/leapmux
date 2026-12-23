---
title: "Ein Setup wählen"
description: "Wählen Sie Ihr Setup: Desktop-App oder leapmux up auf einem Computer, weitere Rechner über SSH, ein Hub für Rechner hinter einer Firewall oder für ein Team."
type: docs
weight: 5
source_blob: 8de471dc3effadef51c87d437353706c2540bfec
---

Diese Seite hilft Ihnen bei der Entscheidung, wie Sie LeapMux ausführen. Wenn Sie nicht sicher sind, beginnen Sie mit LeapMux Desktop auf einem einzelnen Computer. Weitere Rechner können Sie später hinzufügen.

| Ihre Situation | Setup | Was Sie installieren | Anmeldung |
| --- | --- | --- | --- |
| Sie arbeiten an einem einzelnen Computer | [LeapMux Desktop](#one-computer) mit **Solo** | Die Desktop-App | Keine |
| Agents müssen ohne geöffnete App laufen, oder Sie bevorzugen einen Webbrowser | [`leapmux up`](#one-computer) | Den Befehl `leapmux` | Ein Passwort |
| Ihr Code liegt auf Rechnern, die Sie über SSH erreichen | Eines der beiden vorigen Setups, dazu [SSH](#more-machines) | Auf den anderen Rechnern nur Ihre Coding-Agents | Keine oder ein Passwort |
| Ihr Code liegt auf einem anderen Rechner, der keinen offenen SSH-Port hat oder auf dem Windows läuft | [Ein Hub und ein Worker auf jedem Rechner](#more-machines) | Den Befehl `leapmux` auf einem Server und auf jedem Rechner | Ein Konto |
| Mehrere Personen verwenden LeapMux | [Ein Hub für das Team](#a-team) | Den Befehl `leapmux` auf einem Server und auf jedem Rechner | Ein Konto für jede Person |

Der Hub ist der Server, der Sie anmeldet und Nachrichten weiterleitet. Ein Worker ist das Programm, das Agents auf einem Rechner ausführt. Die Seite [So funktioniert LeapMux](/docs/getting-started/how-it-works/) erklärt beide. Im Solo-Modus laufen ein Hub und ein Worker zusammen, sodass Sie die beiden nicht einrichten müssen.

## Ein Computer {#one-computer}

LeapMux Desktop und `leapmux up` verwenden beide den Solo-Modus. Sie zeigen dieselbe Oberfläche und unterscheiden sich darin, wie sie laufen:

| | LeapMux Desktop | `leapmux up` |
| --- | --- | --- |
| Wo Sie LeapMux sehen | In einem eigenen Fenster | In einem Webbrowser |
| Wenn Sie das Fenster schließen | LeapMux wird beendet, es sei denn, Sie aktivieren das Tray-Symbol (unter macOS das Symbol in der Menüleiste) | LeapMux läuft weiter |
| Wenn Sie sich vom Computer abmelden | LeapMux stoppt | LeapMux stoppt oder läuft mit `--startup=boot` weiter |
| Netzwerk | Öffnet keinen Netzwerkport | Lauscht auf `127.0.0.1:4327`, nur für diesen Computer |
| Passwort | Keines | Sie legen es beim ersten Aufruf fest |

Wählen Sie LeapMux Desktop für den Computer, an dem Sie arbeiten. Wählen Sie `leapmux up` für einen Computer, auf dem Agents auch dann laufen müssen, wenn niemand angemeldet ist, zum Beispiel für einen Heimserver. Die Seite [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/) vergleicht beide im Detail.

Beide speichern ihre Daten im selben Ordner. Sie enthalten deshalb dieselben Workspaces, und es kann immer nur eines von beiden laufen. Beenden Sie LeapMux Desktop, bevor Sie `leapmux up` ausführen. Wenn Sie das Desktop-Fenster mit `leapmux up` verwenden möchten, wählen Sie auf dem Startbildschirm **Distributed** aus und geben Sie `http://127.0.0.1:4327` ein.

`leapmux up` installiert einen Dienst, der bei jeder Anmeldung oder beim Hochfahren des Computers wieder startet. Wenn Sie wieder nur LeapMux Desktop verwenden möchten, [entfernen Sie zuerst diesen Dienst](/docs/machines/keep-agents-running/#keep-agents-running-with-leapmux-up).

Die Seite [LeapMux installieren](/docs/getting-started/installation/) beschreibt die Installation beider Varianten.

## Weitere Rechner {#more-machines}

Ein Agent läuft auf dem Rechner, auf dem sein Code liegt. Installieren Sie Ihre Coding-Agents auf diesem Rechner und melden Sie sich dort bei ihnen an. LeapMux kopiert sie nicht von Ihrem Computer.

Sie können einen Rechner auf zwei Wegen hinzufügen:

| | [Über SSH](/docs/machines/ssh-hosts/) | [Mit einer ausgehenden Verbindung](/docs/machines/outbound-worker/) |
| --- | --- | --- |
| Was Sie benötigen | Ihr Computer erreicht den Rechner über SSH | Der Rechner erreicht Ihren Hub. Auch ein Solo-Setup eignet sich, sobald Sie [eine Netzwerkadresse hinzugefügt](/docs/machines/phone-and-other-devices/) haben. |
| Wie LeapMux dorthin gelangt | LeapMux installiert sich selbst | Sie installieren den Befehl `leapmux` |
| Ist ein Hub auf einem Server nötig? | Nein | Nur, wenn Sie den Rechner verwenden möchten, während Ihr eigener Computer ausgeschaltet ist |
| Systeme | Linux (x64, ARM64), macOS auf Apple Silicon | Linux, macOS auf Apple Silicon, Windows |
| Offene Ports auf dem Rechner | SSH | Keine |
| Wenn Ihr Computer im Ruhezustand ist | Agents laufen weiter, und Sie erreichen sie wieder, sobald er aufwacht | Agents laufen weiter. Mit einem Hub auf einem Server erreichen Sie sie von jedem anderen Gerät. |

Wählen Sie SSH, wenn Sie sich bereits über `ssh` mit dem Rechner verbinden. Dieser Weg funktioniert mit LeapMux Desktop und mit `leapmux up`.

Wählen Sie die ausgehende Verbindung, wenn der Rechner hinter einer Firewall oder einem Heimrouter steht, wenn auf ihm Windows läuft oder wenn Sie ihn erreichen müssen, während Ihr eigener Computer ausgeschaltet ist. Der Rechner verbindet sich mit einem dieser Hubs:

- **Ein Hub auf einem Server:** Sie können den Rechner jederzeit und von jedem Gerät aus verwenden. Die Seite [Einen Hub auf Ihrem Server betreiben](/docs/guides/host-a-hub/) beschreibt die Einrichtung von Anfang bis Ende.
- **LeapMux auf Ihrem eigenen Computer, im Solo-Modus:** Das funktioniert, wenn der Rechner eine Netzwerkadresse Ihres Computers erreichen kann, zum Beispiel im selben Heimnetz oder VPN. Dafür müssen Sie zuerst [diese Adresse hinzufügen](/docs/machines/phone-and-other-devices/). Sie können den Rechner nur verwenden, solange LeapMux auf Ihrem Computer läuft.

Wenn LeapMux Desktop mit einem Hub verbunden ist, kann es Agents auch auf Ihrem eigenen Computer ausführen. Aktivieren Sie dazu **Run local Worker on this device** unter **Preferences → Desktop**.

## Ein Smartphone oder ein zweiter Computer {#a-phone-or-a-second-computer}

Jedes Gerät, das denselben Hub öffnet, zeigt dieselben Workspaces.

- **Mit einem Solo-Setup:** Legen Sie ein Passwort fest und lassen Sie LeapMux auf einer Netzwerkadresse lauschen. Die Schritte und die Sicherheitsregeln finden Sie auf der Seite [Ein Smartphone oder einen anderen Computer verwenden](/docs/machines/phone-and-other-devices/).
- **Mit einem Hub auf einem Server:** Öffnen Sie seine Adresse im Browser des Geräts und melden Sie sich an.

## Ein Team {#a-team}

Betreiben Sie einen Hub auf einem Server. Jede Person erhält ein Konto und fügt die Rechner hinzu, die sie verwendet. LeapMux trennt die Konten voneinander: Niemand sieht die Workspaces, Agents oder Terminals einer anderen Person, und es gibt keine Möglichkeit, sie freizugeben.

1. Beginnen Sie mit der Seite [Einen Hub auf Ihrem Server betreiben](/docs/guides/host-a-hub/).
2. Arbeiten Sie die Seite [Checkliste für den Produktivbetrieb](/docs/self-hosting/production-checklist/) durch, bevor andere Personen den Hub verwenden.

Ein Hub ist am Anfang leer. Die Workspaces Ihres Solo-Setups werden nicht auf ihn übertragen.

Für Tests oder für einen einzelnen Container, der alles enthält, führt der Modus `dev` einen Hub und einen Worker zusammen aus, mit Konten und Anmeldung. Siehe [Ausführungsmodi](/docs/self-hosting/run-modes/).

## Nächste Schritte {#next-steps}

- [LeapMux installieren](/docs/getting-started/installation/): Installieren Sie die Desktop-App oder den Befehl `leapmux`.
- [Einen Rechner über SSH hinzufügen](/docs/machines/ssh-hosts/): Führen Sie Agents auf einem Rechner aus, den Sie mit `ssh` erreichen.
- [Einen Hub auf Ihrem Server betreiben](/docs/guides/host-a-hub/): Betreiben Sie einen Hub für sich selbst oder für ein Team.
