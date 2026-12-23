---
title: "Checkliste für den Produktivbetrieb"
description: "Prüfen Sie einen LeapMux-Hub, bevor Ihr Team ihn verwendet: Konto, Datenbank, Administrator, HTTPS, Anmeldung, Worker, Sicherungen und Überwachung."
type: docs
weight: 1
source_blob: 012b5a3d01f5e59465236c749513cd6993371bc0
---

Gehen Sie diese Liste durch, bevor andere Personen Ihren Hub verwenden. Jeder Punkt beschreibt, was erfüllt sein muss, und verweist auf die Seite, die ihn erklärt.

Wenn Sie noch keinen Hub haben, beginnen Sie mit der Anleitung [Einen Hub auf Ihrem Server betreiben](/docs/guides/host-a-hub/). Mit dieser Anleitung erledigen Sie die Punkte, die mit „In der Anleitung“ markiert sind. Die Reihenfolge der ersten drei Abschnitte ist wichtig, weil ein neuer Hub ohne Administrator der ersten Person gehört, die ihn öffnet.

```mermaid
flowchart LR
    People["Browser, LeapMux Desktop<br/>und der Befehl leapmux"]
    Workers["Worker"]
    subgraph Server["Der Server des Hubs"]
        Proxy["Reverse-Proxy<br/>Ports 80 und 443"]
        Hub["Hub<br/>127.0.0.1:4327"]
        Data[("Datenbank und<br/>encryption.key")]
        Proxy --> Hub
        Hub --> Data
    end
    People -->|"HTTPS"| Proxy
    Workers -->|"HTTPS"| Proxy
```

Alle verbinden sich mit dem Proxy, auch die Worker. Ein Worker benötigt keinen offenen Port, und niemand erreicht den Hub ohne den Proxy.

## Den Server vorbereiten {#prepare-the-server}

- [ ] **Konto:** Der Hub läuft unter einem eigenen Konto, niemals als `root`. Dieses Konto benötigt `sudo` nur, um den Dienst zu installieren, zu starten oder neu zu starten, und Sie haben ihm dieses Recht danach wieder entzogen. (In der Anleitung)
- [ ] **Datenbank:** Für einen einzelnen Server genügt SQLite. Wählen Sie PostgreSQL, wenn Sie verwaltete Sicherungen möchten. LeapMux hat keinen Befehl, der die Daten später überträgt. Siehe [Eine Datenbank wählen](/docs/self-hosting/configuration/#choose-a-database).
- [ ] **Adresse:** `listen` in der Konfigurationsdatei ist `127.0.0.1:4327`, damit nur der Proxy den Hub erreicht. (In der Anleitung)
- [ ] **Secrets auf dem Datenträger:** Wenn die Konfigurationsdatei ein Datenbankpasswort enthält, hat sie den Modus `0600`. LeapMux schützt `encryption.key` selbst.

## Bevor der Hub erreichbar ist {#before-the-hub-is-reachable}

- [ ] **Administrator:** Der erste Administrator ist vorhanden. Erstellen Sie ihn mit [`leapmux recover create-admin`](/docs/self-hosting/recover/). Wenn die Konfigurationsdatei eine andere Datenbank oder ein anderes Datenverzeichnis festlegt, fügen Sie `--config <file>` hinzu. (In der Anleitung)
- [ ] **Start:** Der Dienst verwendet `--startup=boot`. Starten Sie den Server einmal neu und prüfen Sie mit `leapmux daemon hub status`, ob der Hub wieder läuft. Siehe [Als Dienst ausführen](/docs/self-hosting/services/). (In der Anleitung)

## HTTPS {#https}

- [ ] **Proxy:** Der Hub hat einen eigenen Hostnamen mit HTTPS, und der Proxy blockiert `/metrics`. Siehe [Reverse-Proxy](/docs/self-hosting/reverse-proxy/). (In der Anleitung)
- [ ] **Einstellungen des Hubs:** Sie haben **Public base URL**, **Secure cookies** und **Trusted reverse proxies** festgelegt, [in dieser Reihenfolge](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies). Ohne die letzte Einstellung sieht der Hub für jeden Benutzer die Adresse des Proxys, sodass falsche Passworteingaben einer einzigen Person alle aussperren können. (In der Anleitung)

## Personen {#people}

- [ ] **Konten:** Sie haben entschieden, wie Personen ein Konto erhalten. Die Registrierung ist standardmäßig deaktiviert. [Erstellen Sie Konten selbst](/docs/self-hosting/admin-cli/), verwenden Sie [einen Anmeldeanbieter](/docs/self-hosting/sign-in-providers/) oder aktivieren Sie **Open sign-up** unter **Preferences → Administration → Sign-Up & Access**.
- [ ] **Zweiter Administrator:** `leapmux admin user grant-admin <user>` gibt einer zweiten Person Zugriff für den Fall, dass die erste nicht verfügbar ist.
- [ ] **E-Mail:** Wenn Personen ein vergessenes Passwort selbst zurücksetzen sollen, ist der Hub für den Versand von E-Mails eingerichtet. Legen Sie **SMTP relay** unter **Preferences → Administration → Email (SMTP)** fest.
- [ ] **Sicherheit:** Sie haben die [Checkliste für Administratoren](/docs/security/authentication/) gelesen und wissen, [was der Hub sehen kann](/docs/security/trust-model/).
- [ ] **Worker:** Jede Person [registriert ihre eigenen Worker](/docs/machines/outbound-worker/), weil ein Worker nur für ein einziges Konto arbeitet. Auf einem Server verwendet jeder Worker `--startup=boot`.
- [ ] **Rechte der Agents:** Kein Worker läuft als `root`. Das Konto jedes Workers kann `sudo` nicht ohne Passwort verwenden, weil sonst jeder Agent auf diesem Rechner [zu `root` werden kann](/docs/security/trust-model/#what-an-agent-can-reach). (In der Anleitung)

## Betrieb {#operation}

- [ ] **Sicherung:** Ein Job kopiert die Datenbank und `encryption.key` zusammen und bewahrt die Kopie verschlüsselt und auf einem anderen Rechner auf. Sie haben eine Kopie zum Test wiederhergestellt. Die Unterhaltungen der Agents liegen nicht auf dem Hub. Sichern Sie deshalb auch die Worker. Siehe [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/).
- [ ] **Verfügbarkeit:** Ein Überwachungsdienst ruft [`https://hub.example.com/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints) ab und alarmiert Sie, wenn die Antwort nicht `200` ist. Sie benötigen dies, weil [LeapMux einen Dienst nach einem Absturz nicht wieder startet](/docs/self-hosting/services/#after-a-crash).
- [ ] **Metriken:** Prometheus liest `http://127.0.0.1:4327/metrics` auf dem Server. Beobachten Sie zuerst diese Werte:
  - `leapmux_active_workers`: die Anzahl der verbundenen Worker
  - `leapmux_connections_refused_total`: Verbindungen, die der Hub abgelehnt hat, zum Beispiel weil ein Benutzer das Limit erreicht hat
  - `leapmux_sendq_pool_overcommits_total`: Ein stetiger Anstieg bedeutet, dass [der Arbeitsspeicher für langsame Verbindungen](/docs/self-hosting/configuration-reference/#memory-for-slow-connections) zu klein ist.
- [ ] **Logs:** Der Hub bewahrt die Logs des aktuellen Starts und der zehn Starts davor auf, [höchstens 12 MiB für jeden Start](/docs/self-hosting/services/#check-status-and-logs). Sammeln Sie die Logs auf einem anderen System, wenn Sie mehr benötigen.

## Das Ergebnis testen {#test-the-result}

Führen Sie diese Befehle auf Ihrem eigenen Computer aus und setzen Sie dabei den Namen Ihres Hubs ein:

```bash
curl -s https://hub.example.com/readyz
curl -s -o /dev/null -w '%{http_code}\n' https://hub.example.com/metrics
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:<worker>
```

Der erste Befehl gibt `ok` aus. Der zweite gibt `404` oder `403` aus. Der letzte gibt die Zeit aus, die eine Nachricht zum Worker und zurück benötigt.

## Verwandte Seiten {#related}

- [Probleme mit Diensten und Containern beheben](/docs/troubleshooting/services-and-containers/): Der Hub startet nicht oder ist nicht erreichbar.
- [In einem Container ausführen](/docs/self-hosting/containers/): derselbe Hub mit Docker oder Compose.
- [Konfigurationsreferenz](/docs/self-hosting/configuration-reference/): alle Schlüssel, Health-Endpunkte und Metriken.
