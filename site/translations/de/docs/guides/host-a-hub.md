---
title: "Einen Hub auf Ihrem Server betreiben"
description: "Machen Sie einen leeren Linux-Server zu einem LeapMux-Hub mit HTTPS, legen Sie Ihr Administratorkonto sicher an und verbinden Sie zwei Rechner für Ihre Agents."
type: docs
weight: 7
source_blob: 6673ab5f099024ae760bd70dfcb5f6ddec04c59e
---

Mit dieser Anleitung machen Sie aus einem leeren Linux-Server einen Hub mit HTTPS und verbinden danach zwei Rechner mit ihm. Der Hub ist der Server, der Sie anmeldet und Nachrichten weiterleitet. Ein Worker ist das Programm, das Ihre Agents auf einem der Rechner ausführt.

Sie benötigen einen Hub, wenn mehrere Personen LeapMux verwenden oder wenn Sie Ihre Rechner von jedem Gerät aus erreichen möchten. Für einen einzelnen Computer oder für Rechner, die Sie über SSH erreichen, [benötigen Sie keinen Hub](/docs/getting-started/choose-a-setup/).

## Bevor Sie beginnen {#before-you-begin}

- **Ein Server** mit Debian 12, Ubuntu 24.04 oder einer neueren Version. Für ältere Versionen gibt es kein Paket des Webservers, den diese Anleitung verwendet. Der Server hat eine öffentliche IP-Adresse und ein Konto, das `sudo` verwenden kann.
- **Ein Name für den Hub,** zum Beispiel `hub.example.com`. Sein DNS-Eintrag verweist auf den Server. Ersetzen Sie dieses Beispiel in jedem Schritt durch den Namen Ihres Hubs.
- **Offene Ports 80 und 443** in der Firewall. Port 4327 bleibt geschlossen.
- **Ein oder zwei Rechner für Ihre Agents,** mit Linux oder macOS. Ihr Coding-Agent ist dort installiert, und Sie sind bei ihm angemeldet.

## Den Server einrichten {#set-up-the-server}

{{% steps %}}

### Ein Konto für den Hub erstellen {#create-an-account-for-the-hub}

Der Hub läuft unter einem eigenen Konto, nicht als `root`.

```bash
sudo adduser leapmux
sudo usermod -aG sudo leapmux
sudo -iu leapmux
```

Der erste Befehl fragt nach einem neuen Passwort. Merken Sie es sich, denn `sudo` fragt später danach. Drücken Sie bei den übrigen Fragen `Enter`. Mit dem letzten Befehl wechseln Sie zum Konto `leapmux`. Bleiben Sie in dieser Shell, bis ein späterer Schritt Sie auffordert, sie zu verlassen.

### LeapMux und Caddy installieren {#install-leapmux-and-caddy}

Caddy ist ein Webserver. In einem späteren Schritt richten Sie damit HTTPS ein.

```bash
sudo apt update && sudo apt install -y curl caddy
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
leapmux --version
```

`LEAPMUX_INSTALL_DIR` legt das Programm in `/usr/local/bin` ab, wo jedes Konto es sofort findet. Ohne diese Variable verwendet das Skript `~/.local/bin`, und ein neues Konto findet dort ein Programm erst nach der nächsten Anmeldung.

Führen Sie `leapmux up` nicht aus, auch wenn das Skript Sie dazu auffordert. Dieser Befehl startet LeapMux nur für einen einzelnen Computer und belegt den Port Ihres Hubs.

### Den Hub vorerst privat halten {#keep-the-hub-private-for-now}

Mit dieser Datei können nur Programme auf dem Server den Hub erreichen. Ohne sie lauscht der Hub auf allen Netzwerkschnittstellen.

```bash
mkdir -p ~/.config/leapmux/hub
cat > ~/.config/leapmux/hub/hub.yaml <<'EOF'
listen:
  - "127.0.0.1:4327"
EOF
```

### Das Administratorkonto erstellen {#create-the-administrator}

{{< callout type="warning" >}}
Die erste Person, die einen neuen Hub öffnet, wird dessen Administrator. Erstellen Sie Ihr Konto, bevor Sie den Hub erreichbar machen.
{{< /callout >}}

```bash
leapmux recover create-admin alice
```

Verwenden Sie anstelle von `alice` Ihren eigenen Namen und geben Sie ein Passwort mit mindestens 8 Zeichen ein. Der Befehl gibt `Created administrator "alice"` mit dem Pfad der Datenbank aus. Er benötigt kein `--config`, weil Ihre Konfigurationsdatei nur die Listen-Adresse ändert, die dieser Befehl nicht verwendet.

### Den Hub starten {#start-the-hub}

```bash
leapmux daemon hub start --startup=boot
```

LeapMux zeigt den Dienst, den es installieren wird. Geben Sie `y` ein. Wenn `sudo` anschließend nach einem Passwort fragt, geben Sie das Passwort des Kontos `leapmux` ein. Der Befehl gibt `Hub started.` aus. Von jetzt an startet der Hub auch zusammen mit dem Server.

### HTTPS einrichten {#add-https}

Tragen Sie in die erste Zeile der Datei den Namen Ihres Hubs ein.

```bash
sudo tee /etc/caddy/Caddyfile <<'EOF'
hub.example.com {
	respond /metrics 404
	reverse_proxy 127.0.0.1:4327 {
		header_up -Forwarded
	}
}
EOF
sudo systemctl reload caddy
```

Caddy bezieht das Zertifikat selbst. Warten Sie einen Moment und öffnen Sie `https://hub.example.com`. Sie sehen die Anmeldeseite.

### Dem Hub-Konto das `sudo`-Recht entziehen {#remove-the-sudo-right-of-the-hub-account}

Der Hub ist jetzt aus dem Internet erreichbar, und sein Konto benötigt `sudo` nicht mehr. Verlassen Sie die Shell von `leapmux` mit `exit`. Führen Sie dann diese Befehle mit dem Konto aus, das Sie zuerst verwendet haben:

```bash
sudo usermod -rG sudo leapmux
sudo reboot
```

Der Neustart beendet jedes Programm, das noch das alte Recht hat. Warten Sie eine Minute und öffnen Sie `https://hub.example.com` erneut. Wenn die Seite erscheint, ist der Hub von selbst gestartet.

Das Hub-Konto kann den Dienst nicht mehr neu starten. Wenn eine andere Seite Sie auffordert, `leapmux daemon hub restart` auszuführen, führen Sie stattdessen `sudo reboot` mit Ihrem ersten Konto aus.

### Dem Hub seine Adresse mitteilen {#tell-the-hub-its-address}

Melden Sie sich als Administrator an. Klicken Sie oben links auf die Schaltfläche **Menu** und wählen Sie **Preferences…** aus. Ändern Sie dann drei Einstellungen unter **Administration**, in dieser Reihenfolge:

1. Setzen Sie unter **General** die Einstellung **Public base URL** auf `https://hub.example.com`.
2. Aktivieren Sie unter **General** die Einstellung **Secure cookies**. LeapMux meldet Sie ab. Melden Sie sich wieder an und öffnen Sie erneut **Preferences…**.
3. Suchen Sie unter **Network Access** die Einstellung **Trusted reverse proxies**. Klicken Sie auf **Add → IP Address or Range** und geben Sie `127.0.0.1` ein. Fügen Sie `::1` auf dieselbe Weise hinzu und klicken Sie auf **Apply**.

Wenn Sie diese Seiten nicht sehen, klicken Sie auf **Unlock Administration…** und geben Sie Ihr Passwort ein.

{{% /steps %}}

## Ihre Rechner verbinden {#connect-your-machines}

Führen Sie diese Schritte auf jedem Rechner aus.

{{% steps %}}

### Das Konto prüfen {#check-the-account}

Melden Sie sich mit dem Konto an, in dem Ihr Code liegt und Ihr Agent angemeldet ist. Ein Agent kann alles tun, was dieses Konto tun kann. Verwenden Sie daher niemals `root`. Die Installation und der Start benötigen `sudo`, aber `sudo` muss nach einem Passwort fragen. Prüfen Sie das:

```bash
sudo -k
sudo -n true
```

Mit dem ersten Befehl vergisst `sudo` ein Passwort, das Sie zuvor eingegeben haben. Der zweite Befehl versucht, `sudo` ohne Passwort zu verwenden. Eine Fehlermeldung ist das richtige Ergebnis.

Wenn Sie keine Meldung sehen, benötigt `sudo` kein Passwort, und jeder Agent auf dem Rechner kann `root` werden. Das ist beim ersten Konto eines Cloud-Servers üblich, zum Beispiel bei `ubuntu`. Verwenden Sie dieses Konto nicht. Erstellen Sie unter Debian und Ubuntu mit `sudo adduser <name>` und `sudo usermod -aG sudo <name>` ein anderes Konto und wechseln Sie mit `sudo -iu <name>` zu ihm. Installieren Sie dort Ihren Agent, wenn er fehlt, melden Sie sich bei ihm an und klonen Sie Ihr Repository.

### LeapMux auf dem Rechner installieren {#install-leapmux-on-the-machine}

```bash
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
```

Das ist derselbe Befehl wie auf dem Server. Wenn das Konto bereits `~/.local/bin` verwendet, funktioniert auch die Kurzform `curl -fsSL https://leapmux.dev/install.sh | sh`.

Führen Sie `leapmux up` auch hier nicht aus.

### Den Rechner registrieren {#register-the-machine}

Klicken Sie in LeapMux im Abschnitt **Workers** der linken Seitenleiste auf **+**. Geben Sie einen **Worker name** ein, zum Beispiel `build-1`. Kopieren Sie den ersten Befehl aus dem Dialog und führen Sie ihn auf dem Rechner aus. Er sieht so aus:

```bash
leapmux daemon worker register --hub 'https://hub.example.com' \
  --registration-key '<key>' --name 'build-1'
```

Der Befehl gibt `Worker registered.` aus. Hinweise zu Fehlern finden Sie im Abschnitt [Wenn die Registrierung fehlschlägt](/docs/machines/outbound-worker/#when-registration-fails).

### Den Worker starten {#start-the-worker}

Führen Sie den zweiten Befehl des Dialogs auf dem Rechner aus:

```bash
leapmux daemon worker start
```

Der Befehl fragt, wann LeapMux starten soll. Geben Sie `2` ein, damit der Worker auch läuft, wenn niemand angemeldet ist. Geben Sie dann `y` ein und Ihr Passwort, wenn `sudo` danach fragt. Der Dialog meldet jetzt, dass der Rechner online ist. Schließen Sie den Dialog und öffnen Sie ihn für den nächsten Rechner erneut, denn jeder Schlüssel funktioniert nur einmal.

{{% /steps %}}

## Das Ergebnis prüfen {#check-the-result}

[Installieren Sie den Befehl `leapmux`](/docs/getting-started/installation/) auf Ihrem eigenen Computer und führen Sie dies aus:

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:build-1
```

Der erste Befehl öffnet Ihren Browser, damit Sie die Anmeldung bestätigen. Der zweite Befehl sendet eine verschlüsselte Nachricht über den Hub zum Rechner und zurück und gibt `latency_ms` aus. Jetzt können Sie auf dem Rechner [einen Agent starten](/docs/agents/start-an-agent/).

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **Der Browser zeigt keine Seite oder einen Zertifikatsfehler:** Prüfen Sie, ob der DNS-Eintrag auf den Server verweist und ob die Ports 80 und 443 offen sind. `sudo journalctl -u caddy -n 50` zeigt, warum Caddy kein Zertifikat erhalten hat.
- **Die Seite zeigt „Create the first administrator account“ (erstes Administratorkonto erstellen):** Der Hub hat keinen Administrator. Erstellen Sie das Konto sofort, bevor es jemand anderes tut.
- **Der Hub startet nicht:** Wechseln Sie auf dem Server mit `sudo -iu leapmux` zum Hub-Konto. Führen Sie `leapmux daemon hub status` aus und suchen Sie die Meldung auf der Seite [Probleme mit Diensten und Containern beheben](/docs/troubleshooting/services-and-containers/).
- **Ein Worker startet nicht, oder ein Rechner bleibt offline:** Führen Sie `leapmux daemon worker status` auf dem Rechner aus. Siehe [Probleme mit Rechnern und Netzwerk beheben](/docs/troubleshooting/workers-and-network/).

## Nächste Schritte {#next-steps}

- [Checkliste für den Produktivbetrieb](/docs/self-hosting/production-checklist/): Erfahren Sie, was Sie ergänzen sollten, bevor andere Personen den Hub verwenden.
- [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/): Erstellen Sie Ihre erste Sicherung.
- [Einen laufenden Hub verwalten](/docs/self-hosting/admin-cli/): Erstellen Sie Konten für Ihr Team.
