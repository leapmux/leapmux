---
title: "Ein Smartphone oder einen anderen Computer verwenden"
description: "Öffnen Sie die LeapMux-Instanz Ihres Computers auf einem Smartphone, einem Tablet oder einem zweiten Computer, über Ihr Heimnetzwerk oder ein privates VPN."
type: docs
weight: 6
source_blob: 9352ad9186fb7ea578a2d6d05a33d5ada2138726
---

Öffnen Sie die LeapMux-Instanz, die auf Ihrem Computer läuft, mit einem Smartphone, einem Tablet oder einem zweiten Computer. Sie sehen dieselben Workspaces und können einem Agent von dort aus antworten.

Diese Schritte gelten für LeapMux auf Ihrem eigenen Computer: LeapMux Desktop im Solo-Modus oder `leapmux up`. Wenn Sie bereits einen Hub auf einem Server verwenden, öffnen Sie die Adresse dieses Hubs im Browser des anderen Geräts und melden Sie sich an.

Wenn `leapmux up` auf einem Server läuft, können Sie es ohne eine zusätzliche Adresse von Ihrem eigenen Computer aus öffnen. Führen Sie `ssh -L 4327:127.0.0.1:4327 <user>@<server>` auf Ihrem eigenen Computer aus und öffnen Sie dort `http://127.0.0.1:4327`.

{{< video-clip src="phone-agent" alt="Animierte Vorführung von LeapMux im Browser eines Smartphones: Ein Agent fragt, welche Jitter-Strategie er verwenden soll, der Benutzer antwortet mit zwei Fingertipps, und der Agent bearbeitet den Code, baut das Modul und beendet seine Antwort mit einem Diagramm des Backoffs" caption="Beantworten Sie die Frage eines Agents auf einem Smartphone und verfolgen Sie seine Arbeit." >}}

## Bevor Sie beginnen {#before-you-start}

- LeapMux läuft auf Ihrem Computer weiter, und der Computer ist wach. Siehe [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/).
- Beide Geräte sind im selben Netzwerk. Das ist Ihr Heimnetzwerk oder ein privates VPN wie Tailscale oder WireGuard. Mit einem VPN kann sich das andere Gerät an einem beliebigen Ort befinden.

{{< callout type="warning" >}}
Jeder, der sich über diese Adresse anmeldet, kann Befehle auf Ihrem Computer ausführen. Die Adresse verwendet einfaches HTTP, das Ihr Passwort bei der Anmeldung nicht verschlüsselt. Machen Sie LeapMux auf diese Weise nur in einem Netzwerk erreichbar, dem Sie vertrauen. Verwenden Sie in jedem anderen Netzwerk ein privates VPN oder [HTTPS](#use-https).
{{< /callout >}}

## LeapMux erreichbar machen {#make-leapmux-reachable}

Führen Sie diese Schritte auf dem Computer aus, auf dem LeapMux läuft.

1. Öffnen Sie **Preferences → Administration → Network Access**. Klicken Sie in einem Webbrowser zuerst auf **Unlock Administration…**, sofern die Schaltfläche erscheint, und geben Sie Ihr Passwort ein.
2. Klicken Sie unter **Additional addresses** auf **+ Add Address**.
3. Öffnen Sie in der neuen Zeile das Menü **All interfaces** und wählen Sie eine Adresse Ihres Computers aus:
   - Für Ihr Heimnetzwerk wählen Sie die Adresse Ihrer WLAN- oder Ethernet-Verbindung aus, zum Beispiel `192.168.1.20`.
   - Für ein VPN wählen Sie die Adresse des VPN aus, bei Tailscale zum Beispiel `100.101.102.103`. Dann können nur die Geräte im VPN LeapMux erreichen.
4. Behalten Sie den Port `4327` bei.
5. Wenn der Bereich **Sign-in password for the “solo” account** anzeigt, geben Sie zweimal ein neues Passwort ein.
6. Klicken Sie auf **Apply**. Die Adresse erscheint dann unter **TCP listeners**.

**All interfaces** macht LeapMux aus jedem Netzwerk erreichbar, mit dem sich der Computer verbindet. Wählen Sie diese Einstellung nicht auf einem Laptop, den Sie an andere Orte mitnehmen.

Jeder Webbrowser fragt nach diesem Passwort, auch ein Browser auf dem Computer selbst. Nur das Fenster von LeapMux Desktop fragt nicht danach.

## LeapMux auf dem anderen Gerät öffnen {#open-leapmux-on-the-other-device}

1. Öffnen Sie den Browser des Smartphones und geben Sie die vollständige Adresse ein, zum Beispiel `http://192.168.1.20:4327`. Geben Sie auch `http://` ein, denn viele Browser versuchen es zuerst mit HTTPS.
2. Melden Sie sich mit dem Benutzernamen `solo` und Ihrem Passwort an.

Sie sehen Ihre Workspaces. Ein neuer Tab, eine Nachricht oder ein geändertes Layout erscheint sofort auf beiden Geräten.

Auf einem zweiten Computer verwenden Sie dieselbe Adresse in einem Webbrowser. Sie können auch LeapMux Desktop verwenden: Wählen Sie auf dem Startbildschirm **Distributed** aus, geben Sie die Adresse unter **Hub URL** ein und klicken Sie auf **Connect**. Melden Sie sich dann mit Ihrem Browser an.

## Was auf einem Smartphone anders ist {#what-is-different-on-a-phone}

LeapMux verwendet das Layout für Smartphones, wenn das Fenster schmaler als 768 Pixel ist. Die meisten Tablets zeigen das normale Layout.

- **Immer nur eine Kachel:** Teilungen, Raster und schwebende Fenster bleiben auf dem Computer. Tippen Sie oben auf den Namen des aktuellen Tabs, um einen anderen Tab derselben Kachel auszuwählen.
- **Seitenleisten:** Wischen Sie nach rechts, um die Workspaces zu öffnen. Dort finden Sie die Tabs der anderen Kacheln. Wischen Sie nach links, um die Dateien zu öffnen. Die Schaltflächen oben tun dasselbe.
- **Menüs:** Halten Sie einen Tab oder eine Zeile gedrückt, um das Menü zu öffnen.
- **Terminal-Tasten:** Wenn die Bildschirmtastatur in einem Terminal geöffnet ist, finden Sie in einer Leiste über der Tastatur `Esc`, `Tab`, `^C`, Pfeiltasten und gängige Shell-Zeichen (`|`, `/`, `-`, `~`) sowie `Ctrl` und `Alt`, die jeweils nur für die nächste Taste gelten. Wenn Sie auf das Terminal tippen, bleibt die Tastatur geöffnet. Um sie zu schließen, tippen Sie am rechten Rand der Leiste auf **Hide Keyboard**.
- **Benachrichtigungen:** LeapMux sendet keine Push-Benachrichtigungen. Öffnen Sie die Seite, um zu sehen, welche Agents auf Sie warten.

## HTTPS verwenden {#use-https}

Ein privates VPN verschlüsselt die Verbindung bereits. Innerhalb des VPN benötigen Sie daher kein HTTPS.

Für eine Adresse mit HTTPS schalten Sie einen Webserver vor LeapMux. Siehe [Reverse-Proxy](/docs/self-hosting/reverse-proxy/). Wenn Sie LeapMux von überall aus erreichen oder mit anderen Personen gemeinsam verwenden möchten, [betreiben Sie einen Hub](/docs/guides/host-a-hub/) auf einem Server.

## Den Zugriff beenden {#stop-the-access}

Öffnen Sie erneut **Preferences → Administration → Network Access**. Klicken Sie neben der Adresse auf **×** und dann auf **Apply**.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **Das Smartphone kann die Seite nicht öffnen:** Prüfen Sie, ob der Computer wach ist, ob beide Geräte im selben Netzwerk sind und ob die Adresse mit `http://` beginnt. Eine Firewall auf dem Computer muss eingehende Verbindungen zum Port `4327` zulassen.
- **Bei der Adresse steht „bind failed“:** Der Computer hat diese Adresse nicht mehr. Ihr Router kann ihm jederzeit eine neue Adresse geben. Entfernen Sie die Zeile und fügen Sie die aktuelle Adresse hinzu. Eine feste Adresse in den Einstellungen Ihres Routers verhindert das.
- **Die Seite zeigt „Set a Password to Continue“:** Das Konto `solo` hat noch kein Passwort. Legen Sie das Passwort sofort fest, denn die erste Person, die die Seite öffnet, kann es festlegen.
- **Kopieren funktioniert nicht:** Einige Browser erlauben auf einer Seite ohne HTTPS keinen Zugriff auf die Zwischenablage.

## Verwandte Seiten {#related}

- [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/): Lassen Sie die Agents weiterlaufen, während Sie unterwegs sind.
- [Berechtigungen und Genehmigungen](/docs/agents/permissions/): Beantworten Sie die Fragen eines Agents.
- [Vertrauensmodell](/docs/security/trust-model/): wer LeapMux ohne Eingabe eines Passworts steuern kann.
