---
title: "Probleme mit Rechnern und Netzwerk beheben"
description: "Hilfe, wenn ein Rechner offline ist, ein Worker sich nicht registrieren lässt, eine SSH-Verbindung scheitert oder ein Hub hinter einem Reverse-Proxy versagt."
type: docs
weight: 3
source_blob: 1d51752091f28ba7c8454146abee1de3d23904e3
---

Lesen Sie diese Seite, wenn LeapMux einen Ihrer Rechner nicht erreicht oder wenn ein Hub hinter einem Reverse-Proxy nicht funktioniert. Jeder Abschnitt beginnt mit dem, was Sie sehen.

Viele Prüfungen funktionieren nur auf einem bestimmten Computer. Deshalb gibt jede Prüfung an, wo Sie sie ausführen. Ein Worker ist das LeapMux-Programm auf dem Rechner, auf dem Ihre Agents laufen. Ein Hub ist der Server, der Sie mit Ihren Workern verbindet.

## Ein Rechner wird als offline angezeigt {#a-machine-shows-offline}

Der Rechner hat im Abschnitt **Workers** einen roten Punkt, oder der Launcher bietet ihn nicht an. Sein Worker hat keine Verbindung zum Hub.

Der Worker versucht es von selbst erneut, mindestens alle vier Minuten. Starten Sie ihn jetzt nicht neu, denn seine Agents arbeiten möglicherweise noch, und ein Neustart beendet sie. Führen Sie diese Prüfungen der Reihe nach aus:

1. **Auf Ihrem Computer:** Klicken Sie unter dem Namen des Rechners auf **Refresh Status**. Wenn Sie die LeapMux-Befehlszeile installiert haben, führen Sie `leapmux worker list` aus. Wenn der Punkt grün wird oder die Spalte `ONLINE` den Wert `true` zeigt, ist der Rechner in Ordnung.
2. **Am Rechner:** Prüfen Sie, ob er eingeschaltet, nicht im Ruhezustand und mit dem Netzwerk verbunden ist.
3. **Auf dem Rechner:** Führen Sie `leapmux daemon worker status` aus und lesen Sie diese Zeilen:
   - `Registration: Unregistered`: Siehe [Der Worker ist nicht registriert](#the-worker-is-unregistered).
   - `Worker: Stopped` oder `Worker: Failed`: Führen Sie `leapmux daemon worker start` aus.
   - `Hub:` zeigt eine falsche Adresse: [Registrieren Sie den Worker erneut](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub) mit der richtigen Adresse.
   - `Connection: Disconnected`: Lesen Sie `Last error` und fahren Sie mit der nächsten Prüfung fort.
4. **Auf dem Rechner:** Öffnen Sie die Adresse des Hubs, zum Beispiel mit `curl -sI https://hub.example.com/`. Wenn Sie keine Antwort erhalten, blockiert eine Firewall, ein Proxy oder das DNS des Rechners die Verbindung, oder der Hub läuft nicht. Der Rechner benötigt ausgehende Verbindungen zum Port des Hubs und keine eingehenden.
5. **Auf dem Rechner:** Führen Sie `leapmux daemon worker logs -n 100` aus und suchen Sie die letzte Meldung in dieser Tabelle.

| Meldung im Log | Ursache | Was zu tun ist |
| --- | --- | --- |
| `connection refused`, `no such host` oder ein Timeout | Der Rechner erreicht den Hub nicht. | Führen Sie Prüfung 4 aus. Wenn der Hub nur auf `127.0.0.1` Verbindungen annimmt, benötigen andere Rechner seine [Proxy-Adresse](/docs/self-hosting/reverse-proxy/). |
| Unter Linux: `no such host` oder ein Timeout, wenn die Adresse des Hubs auf `.local` endet | Unter Linux sucht der Befehl `leapmux` Namen nur in `/etc/hosts` und im DNS. Ein `.local`-Name stammt meist aus mDNS, der Namensauflösung des lokalen Netzwerks. Der Befehl verwendet mDNS nicht. | Fügen Sie auf dem Rechner die IP-Adresse und den Namen des Hubs zu `/etc/hosts` hinzu, zum Beispiel `192.168.1.20 nas.local`. |
| `x509: certificate …` | Der Rechner vertraut dem Zertifikat des Hubs nicht. | Verwenden Sie ein öffentliches Zertifikat, oder fügen Sie Ihre eigene Zertifizierungsstelle dem System des Rechners hinzu. |
| `HTTP 401` oder `HTTP 403` | Der Hub kennt den Worker nicht, oder ein Proxy lehnt ihn ab. | Siehe [HTTP 401 oder HTTP 403](#http-401-or-http-403). |
| `HTTP 426 Upgrade Required` | Der Proxy leitet keine WebSocket-Verbindungen weiter. | Leiten Sie diese unter `/ws/` weiter. Siehe [Reverse-Proxy](/docs/self-hosting/reverse-proxy/#what-the-proxy-must-do). |
| `disconnected from hub, reconnecting...` immer wieder nach derselben Zeit | Der Proxy schließt inaktive Verbindungen zu früh. | Setzen Sie sein Timeout auf eine Minute oder mehr. |
| `the hub refused this worker's public keys` | Der Hub hat andere Schlüssel für diesen Worker. | Siehe [Der Hub hat die Schlüssel abgelehnt](#the-hub-refused-the-keys-of-a-worker). |
| `the hub reports that this worker was deleted` | Jemand hat den Worker entfernt. | [Registrieren Sie ihn erneut](/docs/machines/outbound-worker/). |

Wenn das Log mehr als vier Minuten lang keinen neuen Versuch zeigt, starten Sie den Worker mit `leapmux daemon worker restart` neu. Dies stoppt seine Agents und Shells. Die Agents starten danach von selbst wieder.

Für zwei Arten von Rechnern sind die Prüfungen auf dem Rechner anders:

- **Ein Rechner, mit dem sich LeapMux über SSH verbindet:** Lesen Sie den Abschnitt [Die SSH-Verbindung zu einem Rechner schlägt fehl](#a-machine-does-not-connect-over-ssh).
- **Ein Worker in einem Container:** Führen Sie `docker logs <container>` anstelle von `leapmux daemon worker logs` aus.

### HTTP 401 oder HTTP 403 {#http-401-or-http-403}

Der Worker behält seine Registrierung und versucht es erneut. Finden Sie zuerst heraus, wer ihn ablehnt.

- **Ein Proxy lehnt ihn ab:** Dies ist der übliche Grund für 403. Der Proxy verlangt für `/ws/worker` eine Anmeldung. Schalten Sie diese für `/ws/` aus, weil der Worker dem Hub sein eigenes Token sendet.
- **Der Hub kennt das Token nicht:** Nach fünf Ablehnungen mit 401 steht dies im Log. Das hat eine dieser Ursachen:
  - Der Worker gehört zu einem anderen Hub.
  - Jemand hat ihn vor mehr als sieben Tagen entfernt.
  - Die Datenbank des Hubs wurde aus einer älteren Sicherung wiederhergestellt.
  - Ein Administrator hat den Token-Pepper geändert oder `encryption.key` ersetzt. Dies betrifft jeden Worker des Hubs.

Wenn der Hub das Token nicht mehr kennt, registrieren Sie den Worker erneut:

1. **In der App:** Wenn die Liste **Workers** den Rechner noch zeigt, wählen Sie in seinem Menü **Deregister…**.
2. **Auf dem Rechner:** Führen Sie `leapmux daemon worker stop` aus.
3. **Auf dem Rechner:** Löschen Sie `credentials.json` im Datenverzeichnis, standardmäßig `~/.local/share/leapmux/worker`.
4. [Registrieren Sie den Rechner](/docs/machines/outbound-worker/) erneut.

Löschen Sie die Datei `worker.db` nicht. Sie enthält die Titel Ihrer Workspaces und das gemeinsame Gedächtnis. Wenn LeapMux Sie in Schritt 1 bittet, dem Entfernen der einzigen Kopie zuzustimmen, stimmen Sie zu: Der Rechner bringt seine Kopie wieder mit, nachdem Sie ihn erneut registriert haben.

### Der Worker ist nicht registriert {#the-worker-is-unregistered}

`start` oder `run` meldet „the Worker is unregistered“. Der Rechner hat in dem Datenverzeichnis, das der Befehl verwendet, keine Registrierung.

- Wenn Sie den Rechner nie registriert haben, [registrieren Sie ihn](/docs/machines/outbound-worker/).
- Wenn Sie `--data-dir` oder `--config` mit `register` verwendet haben, geben Sie jetzt dieselbe Option an.
- Wenn Sie `register` unter einem anderen Konto ausgeführt haben, zum Beispiel mit `sudo`, verwenden Sie dieses Konto, oder registrieren Sie den Worker unter dem richtigen Konto erneut.

### Der Hub hat die Schlüssel eines Workers abgelehnt {#the-hub-refused-the-keys-of-a-worker}

Der Hub speichert die Schlüssel eines Workers bei der Registrierung. Wenn sich die Schlüssel in der Datei `credentials.json` des Workers später ändern, lehnt der Hub den Worker ab, und der Worker stoppt.

- **Ein Worker, den Sie registriert haben:** [Registrieren Sie ihn erneut](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub) beim selben Hub.
- **Der Worker von LeapMux Desktop, `solo` oder `dev`:** Starten Sie LeapMux neu. LeapMux registriert von selbst einen neuen Worker.

## Ein Rechner ist online, meldet aber „Connection interrupted“ {#a-machine-is-online-but-says-connection-interrupted}

Der Hub sieht den Rechner, aber Ihr Fenster hat seine eigene Verbindung zu ihm verloren. Das geschieht nach dem Ruhezustand oder nach einem Wechsel des Netzwerks. Klicken Sie unter dem Namen des Rechners auf **Retry Connection**. Wenn das nicht hilft, laden Sie die Seite neu. Die Agents arbeiten in dieser Zeit weiter.

## LeapMux meldet „Worker public key changed“ {#leapmux-says-worker-public-key-changed}

Der Rechner zeigt einen anderen Schlüssel als zuvor. LeapMux sendet nichts an den Rechner, bis Sie sich entschieden haben. Wählen Sie zuerst **Reject**. Führen Sie dann `leapmux daemon worker status` auf dem Rechner aus und [vergleichen Sie die Schlüssel](/docs/machines/workers/#when-the-key-of-a-machine-changed).

## Ich kann keinen Worker registrieren {#i-cannot-register-a-worker}

Lesen Sie die Meldung von `leapmux daemon worker register`. Der Abschnitt [Wenn die Registrierung fehlschlägt](/docs/machines/outbound-worker/#when-registration-fails) erklärt die Meldungen.

## Die SSH-Verbindung zu einem Rechner schlägt fehl {#a-machine-does-not-connect-over-ssh}

LeapMux führt den Befehl `ssh` auf einem Ihrer Computer aus. Das ist Ihr eigener Computer oder der Worker, den die Liste nach `via` zeigt. Führen Sie diese Prüfung dort aus:

```bash
ssh -o BatchMode=yes <machine> true
```

Wenn der Befehl einen Fehler ausgibt, liegt das Problem in Ihrem SSH-Setup und nicht in LeapMux. LeapMux Desktop kann nach einem Passwort fragen. Ein Fehler wegen eines Passworts spielt dort daher keine Rolle. Wenn der Befehl nichts ausgibt, suchen Sie in dieser Liste den Text, den LeapMux unter dem Namen des Rechners zeigt:

- **„Sign-in required“:** LeapMux benötigt Ihr Passwort oder Ihre Passphrase und fragt während eines automatischen Versuchs nie danach. Klicken Sie auf **Sign In**.
- **„Permission denied“:** Der Rechner hat Ihren Schlüssel abgelehnt, oder LeapMux konnte nicht nach einem Passwort fragen. Nur LeapMux Desktop fragt danach. Verwenden Sie mit `leapmux up` oder einem anderen Worker einen Schlüssel ohne Passphrase, oder laden Sie den Schlüssel in `ssh-agent`.
- **„SSH host key changed“:** Siehe [SSH host key changed](/docs/machines/ssh-hosts/#ssh-host-key-changed).
- **„OpenSSH client ('ssh') was not found on PATH“:** Installieren Sie OpenSSH auf dem Computer, der `ssh` ausführt, und starten Sie LeapMux dort neu.
- **„unsupported remote platform“ oder „unsupported remote OS“:** Über SSH unterstützt LeapMux Linux (`amd64`, `arm64`) und macOS auf Apple Silicon. Für Windows [installieren Sie LeapMux auf dem Rechner](/docs/machines/outbound-worker/).
- **„is mounted noexec“ oder „is not writable“:** Wählen Sie unter **Remote dir** in den [erweiterten Optionen](/docs/machines/ssh-options/#advanced-options) einen anderen Ordner.
- **„direct transport mode requires a valid http(s) Hub URL“:** LeapMux hat keine Adresse, die der Rechner öffnen kann. Setzen Sie **Transport** auf **Auto**, oder [fügen Sie eine Adresse hinzu](/docs/machines/ssh-options/#direct-in-solo-mode).
- **„identity_file … must reside inside …“:** Verschieben Sie den privaten Schlüssel nach `~/.ssh`, oder setzen Sie `IdentityFile` in Ihrer SSH-Konfiguration.

### LeapMux Desktop fragt nicht nach einem Passwort {#leapmux-desktop-does-not-ask-for-a-password}

Öffnen Sie **Preferences → Desktop → Interactive SSH authentication**. Der Bereich **Diagnostics** zeigt, was LeapMux gefunden hat.

- **Die SSH-Abfragen sind deaktiviert:** Aktivieren Sie **Enable interactive SSH prompts**. Prüfen Sie außerdem, ob **Require non-interactive SSH only** in den Optionen des Rechners deaktiviert ist.
- **OpenSSH ist älter als 8.5:** Aktualisieren Sie OpenSSH und klicken Sie auf **Refresh**.
- **„SSH agent: Not detected“:** Eine App, die Sie über den Desktop starten, sieht `SSH_AUTH_SOCK` nicht immer. Setzen Sie `IdentityAgent` in `~/.ssh/config`, oder exportieren Sie `SSH_AUTH_SOCK` im Profil Ihrer Login-Shell. Klicken Sie dann auf **Refresh**. Dies gilt auch für die SSH-Agents von 1Password, Secretive und Bitwarden.
- **Unter Linux fehlt die Möglichkeit, ein Passwort zu speichern:** LeapMux benötigt das Programm `secret-tool` und einen laufenden Passwortspeicher, zum Beispiel GNOME Keyring.

### LeapMux fragt erneut nach einem gespeicherten Passwort {#leapmux-asks-again-for-a-saved-password}

LeapMux verwendet ein gespeichertes Passwort nur für denselben Serverschlüssel und dieselbe Abfrage. Wenn der Server das Passwort einmal abgelehnt hat, sendet LeapMux es nicht noch einmal. Klicken Sie auf **Sign In** und geben Sie das Passwort erneut ein. Um das alte zu löschen, wählen Sie im Menü des Rechners **Forget Saved Password**.

### Die Web-App meldet, dass sie SSH nicht ausführen kann {#the-web-app-says-that-it-cannot-run-ssh}

Ein Browser kann `ssh` nicht ausführen. Der Abschnitt [Den Rechner auswählen, der ssh ausführt](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh) zeigt drei Wege, einen solchen Rechner hinzuzufügen.

### Meine Agents auf einem anderen Rechner wurden beendet, nachdem ich ihn entfernt hatte {#my-remote-agents-stopped-after-i-removed-a-machine}

**Remove SSH Host…** beendet auch die Agents, es sei denn, Sie deaktivieren **Deregister linked LeapMux Worker**. Um nur die Verbindung zu schließen, wählen Sie **Disconnect SSH**.

## Die Seite wird geladen, aber Terminals verbinden sich nicht {#the-page-loads-but-terminals-do-not-connect}

Die App öffnet sich unter der Adresse Ihres Proxys, aber Terminals bleiben leer, und Änderungen aus anderen Fenstern erscheinen nicht. Der Proxy leitet die WebSocket-Verbindungen nicht richtig weiter.

Sehen Sie auf dem Server mit `leapmux daemon hub logs` in das Log des Hubs:

- **`websocket upgrade failed` mit `is not authorized for Host`:** Der Proxy ändert den Header `Host`, oder er entfernt den Port. Leiten Sie den Header unverändert weiter. Verwenden Sie bei nginx auf einem anderen Port als 443 `$http_host` anstelle von `$host`.
- **Keine Meldung:** Der Proxy leitet die Verbindung nicht weiter. Vergleichen Sie Ihre Datei mit den [getesteten Dateien](/docs/self-hosting/reverse-proxy/).

## Ich muss mich hinter einem Proxy immer wieder anmelden {#i-must-sign-in-again-and-again-behind-a-proxy}

1. Sehen Sie sich die Adresse in Ihrem Browser an. Wenn **Secure cookies** aktiviert ist oder wenn **Public base URL** denselben Host mit `https://` enthält, funktioniert die Anmeldung nur unter einer Adresse mit `https://`. Unter `http://` lehnt der Browser das Cookie ab.
2. Führen Sie [den Schritt für die drei Hub-Einstellungen](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies) aus. Halten Sie die Reihenfolge in diesem Schritt ein. Danach müssen sich alle noch einmal anmelden.
3. Wenn die Anmeldung erst nach einigen Tagen ohne Nutzung endet, erhöhen Sie die [Sitzungsdauer](/docs/self-hosting/configuration-reference/#hub-settings).

## Alle Sitzungen zeigen die Adresse des Proxys {#all-sessions-show-the-address-of-the-proxy}

Die Liste der Sitzungen zeigt für alle dieselbe Adresse, oder ein falsches Passwort eines Benutzers sperrt die anderen aus. Der Hub vertraut Ihrem Proxy noch nicht.

1. Fügen Sie die Adresse des Proxys unter **Preferences → Administration → Network Access → Trusted reverse proxies** hinzu. Bei einem Hub in einem Container ist dies [das Gateway des Docker-Netzwerks](/docs/self-hosting/reverse-proxy/#other-setups). Wenn **Secure cookies** deaktiviert ist und **Public base URL** kein `https://` enthält, müssen sich nach dieser Änderung alle, die LeapMux über diesen Proxy verwenden, erneut anmelden.
2. Wenn sich nichts ändert, prüfen Sie, welchen Header der Proxy schreibt. Der Hub liest `X-Forwarded-For`, es sei denn, Sie wählen auf derselben Seite unter **Header of the trusted proxies** den Header `Forwarded` aus. Wenn der Proxy nur den anderen Header schreibt, kennt der Hub von keinem Benutzer die Adresse.

## Verwandte Seiten {#related}

- [Ihre Rechner (Worker)](/docs/machines/workers/): was jeder Status und jede Schaltfläche bedeutet.
- [Probleme mit Diensten und Containern beheben](/docs/troubleshooting/services-and-containers/): ein Hub oder ein Worker, der nicht startet.
- [Probleme mit Anmeldung und Daten beheben](/docs/troubleshooting/auth-and-data/): Konten, Passkeys und die Datenbank.
