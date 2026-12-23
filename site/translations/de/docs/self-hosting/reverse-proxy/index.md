---
title: "Reverse-Proxy"
description: "Geben Sie Ihrem LeapMux-Hub eine HTTPS-Adresse mit Caddy, nginx, Traefik, HAProxy oder Apache: getestete Dateien, die Einstellungen des Hubs und Prüfungen."
type: docs
weight: 6
source_blob: 56609361bec54441496fe0d9041f360f2ce87078
---

Der Hub stellt HTTPS nicht selbst bereit. Schalten Sie ihm einen Reverse-Proxy vor. Personen und Worker verbinden sich dann mit `https://hub.example.com`. Diese Seite enthält getestete Konfigurationsdateien für fünf Proxys.

Wenn Sie noch keinen Proxy haben, verwenden Sie Caddy. Caddy bezieht und erneuert das Zertifikat von selbst.

## Bevor Sie beginnen {#before-you-start}

- **Der Hub läuft und hat einen Administrator.** Die erste Person, die einen neuen Hub öffnet, wird sein Administrator. Erstellen Sie Ihr Konto, bevor Sie den Hub erreichbar machen, zum Beispiel mit [`leapmux recover create-admin`](/docs/self-hosting/recover/).
- **Solange der Hub keinen Administrator hat,** antwortet er nur unter einer IP-Adresse, unter `localhost`, unter einem Hostnamen aus seiner Option `listen` und unter seiner öffentlichen Adresse. Unter jedem anderen Hostnamen antwortet er mit dem Status `421`.
- **Der Hub hat einen eigenen Hostnamen,** zum Beispiel `hub.example.com`, und der DNS-Eintrag zeigt auf Ihren Server. Ein Pfad wie `https://example.com/leapmux` funktioniert nicht.
- **Die Ports 80 und 443 sind in der Firewall des Servers offen.**

Für LeapMux im Solo-Modus gelten dieselben Schritte. [Legen Sie zuerst ein Passwort fest](/docs/machines/phone-and-other-devices/). Ohne Passwort kann der erste Besucher es festlegen.

## HTTPS einrichten {#set-up-https}

{{% steps %}}

### Den Hub an Loopback binden {#bind-the-hub-to-loopback}

Niemand soll den Hub ohne den Proxy erreichen. Tragen Sie dies in die [Konfigurationsdatei](/docs/self-hosting/configuration/) des Hubs ein und starten Sie ihn neu:

```yaml
listen:
  - "127.0.0.1:4327"
```

Im Solo-Modus ist dies der Standard.

### Den Proxy konfigurieren {#configure-the-proxy}

Kopieren Sie die Datei für Ihren Proxy. Der Titel jedes Blocks ist der Pfad der Datei unter Debian und Ubuntu. Ersetzen Sie `hub.example.com` durch Ihren Hostnamen.

{{< tabs >}}
{{< tab name="Caddy" >}}
Caddy 2 oder neuer. Sie benötigen kein Zertifikat.

{{< config-file file="Caddyfile" lang="caddyfile" >}}

Laden Sie die neue Datei:

```bash
sudo systemctl reload caddy
```
{{< /tab >}}

{{< tab name="nginx" >}}
Beziehen Sie zuerst ein Zertifikat, zum Beispiel mit [Certbot](https://certbot.eff.org/). Die Datei verwendet die Pfade von Certbot.

Die Datei benötigt nginx 1.25.1 oder neuer. Debian 12 und Ubuntu 24.04 enthalten eine ältere Version. Löschen Sie für eine solche Version die Zeile `http2 on;` und schreiben Sie `listen 443 ssl http2;` anstelle von `listen 443 ssl;`.

{{< config-file file="nginx.conf" lang="nginx" >}}

Prüfen und laden Sie die neue Datei:

```bash
sudo nginx -t && sudo systemctl reload nginx
```
{{< /tab >}}

{{< tab name="Traefik" >}}
Traefik 3 oder neuer. Die erste Datei öffnet die Ports:

{{< config-file file="traefik.yml" lang="yaml" >}}

Die zweite Datei sendet die Anfragen an den Hub. Ändern Sie am Ende der Datei die Pfade des Zertifikats:

{{< config-file file="traefik-dynamic.yml" lang="yaml" >}}

Starten Sie Traefik neu.

Traefik kann das Zertifikat auch selbst beziehen. Definieren Sie einen Zertifikat-Resolver in `traefik.yml`, legen Sie `tls.certResolver` für den Router fest und entfernen Sie `tls.certificates`.
{{< /tab >}}

{{< tab name="HAProxy" >}}
HAProxy 2.4 oder neuer. Beziehen Sie zuerst ein Zertifikat. Die PEM-Datei muss die Zertifikatskette und danach den privaten Schlüssel enthalten.

{{< config-file file="haproxy.cfg" lang="haproxy" >}}

Prüfen und laden Sie die neue Datei:

```bash
sudo haproxy -c -f /etc/haproxy/haproxy.cfg && sudo systemctl reload haproxy
```
{{< /tab >}}

{{< tab name="Apache" >}}
Apache httpd 2.4.47 oder neuer. Beziehen Sie zuerst ein Zertifikat, zum Beispiel mit [Certbot](https://certbot.eff.org/). Die Datei verwendet die Pfade von Certbot.

{{< config-file file="apache.conf" lang="apache" >}}

Aktivieren Sie unter Debian und Ubuntu die Module und die Site-Konfiguration:

```bash
sudo a2enmod ssl http2 proxy proxy_http headers
sudo a2ensite leapmux
sudo apache2ctl configtest && sudo systemctl restart apache2
```
{{< /tab >}}
{{< /tabs >}}

### Öffentliche URL, sichere Cookies und vertrauenswürdige Proxys festlegen {#set-the-public-url-secure-cookies-and-trusted-proxies}

Öffnen Sie `https://hub.example.com` und melden Sie sich als Administrator an. Klicken Sie oben links auf die Schaltfläche **Menu** und wählen Sie **Preferences…**. Ändern Sie dann drei Einstellungen unter **Administration**, in dieser Reihenfolge:

1. Setzen Sie in **General** die Einstellung **Public base URL** auf `https://hub.example.com`. Der Hub verwendet sie in E-Mails und im Befehl zum Registrieren eines Workers. Außerdem verwendet er unter dieser Adresse ab jetzt sichere Cookies. Dadurch werden alle Personen abgemeldet, auch Sie. Melden Sie sich wieder an und öffnen Sie die Einstellungen erneut.
2. Aktivieren Sie in **General** die Einstellung **Secure cookies**. Der Hub verwendet sichere Cookies dann auch unter jeder anderen Adresse.
3. Suchen Sie in **Network Access** nach **Trusted reverse proxies**. Klicken Sie auf **Add → IP Address or Range** und geben Sie `127.0.0.1` ein. Fügen Sie `::1` auf dieselbe Weise hinzu und klicken Sie auf **Apply**. Der Hub kennt nun die tatsächliche Adresse jedes Benutzers. Wenn der Hub in einem Container läuft oder wenn sich der Proxy auf einem anderen Rechner befindet, verwenden Sie die Adresse aus [Andere Setups](#other-setups).

Beginnen Sie nicht mit den vertrauenswürdigen Proxys. Dieser Schritt würde alle Personen abmelden, die LeapMux über den Proxy verwenden, auch Sie, bevor die beiden anderen Einstellungen gespeichert sind.

Wenn Sie diese Seiten nicht sehen, klicken Sie auf **Unlock Administration…** und bestätigen Sie Ihre Identität.

{{< screenshot src="preferences-admin" alt="Die Seite Network Access der Verwaltungseinstellungen mit dem Abschnitt Trusted reverse proxies, einer Warnung zu Adressbereichen von Anbietern, Beispielen für Adressen und den Schaltflächen Add, Cancel und Apply" caption="Fügen Sie die Adresse Ihres Proxys unter Trusted reverse proxies hinzu." >}}

Dasselbe können Sie mit dem Befehl `leapmux` tun. Er benötigt [eine Anmeldung mit Administratorberechtigungen](/docs/self-hosting/admin-cli/):

```bash
leapmux admin settings set public_url "https://hub.example.com"
leapmux admin settings set secure_cookies true
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

Die Dateien auf dieser Seite schreiben `X-Forwarded-For`. Diesen Header liest der Hub standardmäßig. Wenn Ihr Proxy `Forwarded` schreibt, wählen Sie diesen Header aus, bevor Sie die vertrauenswürdigen Proxys hinzufügen. Siehe [Wie der Hub die Header liest](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers).

### HTTPS und HTTP/2 prüfen {#verify-https-and-http2}

Führen Sie diesen Befehl auf einem anderen Computer aus. Er gibt `2 200` aus: Die Web-App antwortet über HTTP/2.

```bash
curl -s -o /dev/null -w '%{http_version} %{http_code}\n' https://hub.example.com/
```

### Einen Worker über den Proxy registrieren und starten {#register-and-start-a-worker-through-the-proxy}

[Registrieren Sie einen Worker](/docs/machines/outbound-worker/) mit `--hub https://hub.example.com` und starten Sie ihn. Er erscheint mit einem grünen Punkt im Abschnitt **Workers**. Öffnen Sie auf dem Worker ein Terminal: Wenn Sie eine Eingabeaufforderung sehen, funktionieren auch die WebSocket-Verbindungen.

{{% /steps %}}

## Was der Proxy tun muss {#what-the-proxy-must-do}

Wenn Sie einen anderen Proxy verwenden oder eine Datei ändern, halten Sie diese Regeln ein:

- **Leiten Sie WebSocket-Verbindungen** unter `/ws/` weiter. Die Live-Aktualisierungen, die Terminals und die Worker nutzen sie; die Verbindungen bleiben stundenlang offen.
- **Warten Sie mindestens eine Minute,** bevor Sie eine inaktive Verbindung schließen. Der Hub sendet alle 10 Sekunden einen Ping, daher ist eine intakte Verbindung nie so lange inaktiv.
- **Behalten Sie den Header `Host` bei.** Der Hub lehnt einen WebSocket ab, wenn sich dessen `Host` von der Adresse im Browser unterscheidet.
- **Entfernen Sie die Header `Forwarded` und `X-Forwarded-*` des Clients** und setzen Sie sie anhand der tatsächlichen Verbindung neu. Andernfalls könnte ein Client eine falsche Adresse senden.
- **Erlauben Sie Anfragen von bis zu 16 MiB.** Der Standardwert von nginx ist 1 MiB. Die Datei deaktiviert dieses Limit deshalb. Der Hub hat ein eigenes Limit.
- **Verwenden Sie HTTP/1.1 für die Verbindung zum Hub.** Browser können für die Verbindung zum Proxy HTTP/2 verwenden.

## Andere Setups {#other-setups}

- **Ein anderer Port als 443:** Fügen Sie den Port zu `public_url` hinzu, zum Beispiel `https://hub.example.com:8443`. Ersetzen Sie bei nginx außerdem in der Zeile `proxy_set_header Host` den Wert `$host` durch `$http_host`, weil `$host` keinen Port enthält.
- **Der Proxy befindet sich auf einem anderen Rechner:** Lassen Sie den Hub auf einer privaten Adresse Verbindungen annehmen und tragen Sie diese Adresse in die Proxy-Datei ein. Fügen Sie die Adresse des Proxys den vertrauenswürdigen Proxys hinzu. Die Verbindung zwischen beiden ist nicht verschlüsselt. Verwenden Sie deshalb ein privates Netzwerk.
- **Der Hub läuft in einem Container:** Lassen Sie seine Option `listen` unverändert und veröffentlichen Sie den Port mit `-p 127.0.0.1:4327:4327`. Der Hub sieht das Gateway des Docker-Netzwerks als Proxy. Vertrauen Sie dieser Adresse, zum Beispiel `172.17.0.1`. Der Befehl `docker network inspect bridge` gibt sie als `Gateway` aus. Untersuchen Sie bei Compose stattdessen das Netzwerk `<project>_default`.
- **Cloudflare oder CloudFront ist Ihrem Proxy vorgeschaltet:** Lesen Sie den Abschnitt [Vertrauenswürdige Reverse-Proxys](/docs/self-hosting/configuration/#trusted-reverse-proxies), bevor Sie den Adressen eines Anbieters vertrauen.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **Die Seite wird geladen, aber Terminals und Live-Aktualisierungen funktionieren nicht:** Siehe [Die Seite wird geladen, aber Terminals verbinden sich nicht](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect).
- **Ein Worker verbindet sich und trennt die Verbindung immer wieder:** Siehe [Ein Rechner wird als offline angezeigt](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline).
- **Sie müssen sich immer wieder anmelden:** Siehe [Ich muss mich hinter einem Proxy immer wieder anmelden](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy).

## Verwandte Seiten {#related}

- [Einen Hub auf Ihrem Server betreiben](/docs/guides/host-a-hub/): der ganze Weg von einem leeren Server zu zwei Workern.
- [Checkliste für den Produktivbetrieb](/docs/self-hosting/production-checklist/): was ein Hub für ein Team neben HTTPS benötigt.
- [Health-Endpunkte](/docs/self-hosting/configuration-reference/#health-endpoints): die Pfade für einen Load-Balancer oder eine Verfügbarkeitsprüfung.
