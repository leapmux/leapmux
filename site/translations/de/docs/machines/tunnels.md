---
title: "Einen Dienst auf einem anderen Rechner erreichen"
description: "Mit LeapMux Desktop oder leapmux tunnel erreichen Sie eine Datenbank, einen Entwicklungsserver oder SSH eines anderen Rechners über einen Port Ihres Computers."
type: docs
weight: 7
source_blob: 124823e34a27269d61b9b7dddd6af498589a83ed
---

Ein Tunnel stellt einen Port eines anderen Rechners auf Ihrem eigenen Computer bereit. Damit verbinden Sie einen Datenbankclient, ein Skript oder `ssh` mit einem Dienst, den nur der andere Rechner erreichen kann. Der Datenverkehr läuft Ende-zu-Ende-verschlüsselt über LeapMux. Sie müssen daher auf dem anderen Rechner keinen Port öffnen.

Um eine Webseite auf einem anderen Rechner anzusehen, benötigen Sie keinen Tunnel. Öffnen Sie einen [Browser-Tab](/docs/workspace/browser/) auf diesem Rechner und geben Sie den Port in das Adressfeld ein, zum Beispiel `5173`.

## Einen Weg wählen {#choose-a-way}

| Ihr Ziel | Methode |
| --- | --- |
| Klicken, statt einen Befehl einzugeben | [**Add Tunnel…** in LeapMux Desktop](#in-leapmux-desktop) |
| Einen Port aus einer Shell oder einem Skript auf Ihrem Computer öffnen | [`leapmux tunnel forward`](#from-a-shell) |
| `ssh` mit einem Rechner hinter einer Firewall verwenden | [`leapmux tunnel connect`](#use-ssh-through-leapmux) |
| Einem Agent einen Port eines anderen Rechners bereitstellen | [Dieselben Befehle in einem Tab](#from-a-tab-in-leapmux) |

In einem Webbrowser enthält das Menü den Eintrag **Add Tunnel…** nicht, denn eine Webseite kann keinen Port auf Ihrem Computer öffnen. Verwenden Sie in diesem Fall den Befehl.

## In LeapMux Desktop {#in-leapmux-desktop}

1. Klicken Sie im Abschnitt **Workers** der linken Seitenleiste mit der rechten Maustaste auf den Rechner und wählen Sie **Add Tunnel…** aus.
2. Lassen Sie **Port forwarding** ausgewählt.
3. Geben Sie den Port des Dienstes unter **Target port** ein, zum Beispiel `5432`.
4. Lassen Sie `127.0.0.1` unter **Target address** stehen, wenn der Dienst auf diesem Rechner läuft. Für einen Dienst auf einem anderen Computer im Netzwerk des Rechners geben Sie die Adresse dieses Computers ein.
5. Klicken Sie auf **Create**. Der Tunnel erscheint unter dem Rechner, zum Beispiel `127.0.0.1:5432 → 127.0.0.1:5432`.
6. Verbinden Sie Ihr Programm auf Ihrem eigenen Computer mit `127.0.0.1:5432`.

Wenn Ihr Computer diesen Port bereits verwendet, geben Sie unter **Bind port** einen freien ein. **Bind address** akzeptiert nur Ihren eigenen Computer, weil ein Tunnel kein Passwort hat. Um den Port für Ihr Netzwerk zu öffnen, verwenden Sie den [Befehl](#from-a-shell).

Um den Tunnel zu beenden, klicken Sie mit der rechten Maustaste darauf und wählen Sie **Delete…** aus. **Delete All Desktop Tunnels…** im Menü des Rechners beendet alle Tunnel. Die Tunnel enden auch, wenn Sie sich abmelden oder LeapMux Desktop beenden.

Die Liste kann einen Tunnel enthalten, den Sie nicht hinzugefügt haben. **Open in System Browser** in einem [Browser-Tab](/docs/workspace/browser/) fügt einen hinzu, um eine `localhost`-Seite eines anderen Rechners anzuzeigen. Dieser Tunnel bleibt, bis Sie ihn löschen.

### Ein ganzes Netzwerk mit SOCKS5 erreichen {#reach-a-whole-network-with-socks5}

Wählen Sie **SOCKS5** aus, um mit einem einzigen Tunnel viele Adressen im Netzwerk des Rechners zu erreichen. LeapMux öffnet einen SOCKS5-Proxy auf `127.0.0.1:1080`. Stellen Sie diesen Proxy in Ihrem Programm ein, zum Beispiel:

```bash
curl --proxy socks5h://127.0.0.1:1080 http://intranet.example.com/
```

## Aus einer Shell {#from-a-shell}

Sie benötigen den Befehl `leapmux` auf Ihrem Computer und müssen angemeldet sein. Siehe [Die Befehlszeile verwenden](/docs/cli/cli-guide/). Ersetzen Sie `db-box` durch den Namen Ihres Rechners:

```bash
leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:db-box
```

Die drei Teile sind der Port auf Ihrem Computer, die Adresse, mit der sich der Rechner verbindet, und deren Port. Der Tunnel bleibt geöffnet, bis Sie `Ctrl+C` drücken. Mit `0` als erstem Port wählt LeapMux einen freien Port und gibt ihn aus.

Für einen Rechner aus Ihrer SSH-Konfiguration verwenden Sie `--ssh <host>` statt `--worker`.

Der Port ist nur für Programme auf Ihrem Computer geöffnet. Um ihn für Ihr ganzes Netzwerk zu öffnen, stellen Sie eine Adresse voran, zum Beispiel `0.0.0.0:8080:127.0.0.1:3000`. Der Tunnel hat kein Passwort, daher kann dann jeder im Netzwerk den Dienst verwenden.

### SSH über LeapMux verwenden {#use-ssh-through-leapmux}

`leapmux tunnel connect` verbindet ein Programm direkt mit einem Port, ohne einen Port auf Ihrem Computer zu öffnen. Dieser Befehl meldet Sie am SSH-Server von `build-box` an, auch wenn Sie diesen Rechner nicht direkt erreichen können:

```bash
ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:build-box" alice@127.0.0.1
```

`127.0.0.1` ist hier der Rechner selbst, weil `build-box` die Verbindung öffnet.

## Aus einem Tab in LeapMux {#from-a-tab-in-leapmux}

Ein Agent oder ein Skript in einem Tab kann dieselben Befehle ausführen. Der Port wird dann auf dem Rechner geöffnet, auf dem der Tab läuft, und nicht auf Ihrem Computer. Um einen Port auf Ihrem eigenen Computer zu erhalten, führen Sie den Befehl in einer Shell außerhalb von LeapMux aus.

- Nur Programme auf diesem Rechner können den Port verwenden. LeapMux lehnt eine Adresse wie `0.0.0.0` ab.
- Ohne `--worker` führt der Tunnel zum Rechner des Tabs.
- Der Tunnel endet, wenn der Befehl endet oder der Tab geschlossen wird.

Der Abschnitt **Workers** zeigt den Tunnel unter dem Rechner, zu dem er führt. Um den Tunnel dort zu beenden, klicken Sie mit der rechten Maustaste darauf und wählen Sie **Stop…** aus.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **LeapMux kann den Port nicht öffnen:** Ein anderes Programm auf Ihrem Computer verwendet ihn. Wählen Sie unter **Bind port** einen anderen Port oder geben Sie im Befehl eine andere erste Zahl an.
- **Der Tunnel öffnet sich, aber Ihr Programm erhält keine Antwort:** Der Dienst läuft nicht, oder er verwendet eine andere Adresse. Prüfen Sie das in einem Terminal auf diesem Rechner.
- **„Stopped. Worker key changed.“:** Klicken Sie auf **Verify Worker Key** und [prüfen Sie den Schlüssel des Rechners](/docs/machines/workers/#when-the-key-of-a-machine-changed), bevor Sie ihn akzeptieren.

## Verwandte Seiten {#related}

- [Einen Rechner über SSH hinzufügen](/docs/machines/ssh-hosts/): Verbinden Sie zuerst den anderen Rechner.
- [Befehle für Tunnel](/docs/reference/commands/workers-and-events/#leapmux-tunnel): alle Optionen.
- [Kryptografie](/docs/security/cryptography/): wie ein Tunnel den Schlüssel des anderen Rechners prüft.
