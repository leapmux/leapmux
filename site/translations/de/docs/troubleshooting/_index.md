---
title: "Fehlerbehebung"
description: "Finden Sie das Symptom, führen Sie eine Prüfung aus, die nichts ändert, und öffnen Sie die Seite mit der Lösung. Außerdem: Logs finden und Probleme melden."
type: docs
weight: 10
sidebar:
  open: false
source_blob: 4a317fad0aa19db18c8896a0ec578f22e352d60f
---

Suchen Sie in einer der Tabellen, was Sie auf dem Bildschirm sehen, und führen Sie die Prüfung daneben aus. Klicken Sie dann auf das Symptom, um die Lösung zu öffnen. Keine Prüfung ändert Ihr Setup.

## Die häufigsten Probleme {#the-most-frequent-problems}

Für diese Prüfungen benötigen Sie den Befehl `leapmux` nicht.

| Was Sie sehen | Zuerst prüfen |
| --- | --- |
| [Der Launcher zeigt „No agents available“, oder Ihr Agent fehlt](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | Öffnen Sie in LeapMux einen Terminal-Tab und starten Sie dort Ihren Agent, zum Beispiel mit `claude`. |
| [Ihre Agents wurden beendet, als Sie das Fenster geschlossen haben](/docs/troubleshooting/desktop-app/#my-agents-stopped-when-i-closed-the-window) | Ist **Menu bar icon** (macOS) oder **Tray icon** unter **Preferences → Desktop** aktiviert? |
| [Ein Agent tut nichts, nachdem Sie eine Nachricht gesendet haben](/docs/troubleshooting/agents-and-terminals/#my-message-waits-and-the-agent-does-nothing) | Sehen Sie über dem Composer nach, dem Nachrichtenfeld des Chats. Stellt Ihnen der Agent eine Frage, oder ist die Warteschlange angehalten? |
| [Ein Rechner hat im Abschnitt **Workers** einen roten Punkt](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline) | Ist der Rechner eingeschaltet, nicht im Ruhezustand und mit dem Netzwerk verbunden? |
| [LeapMux Desktop stellt keine Verbindung her](/docs/troubleshooting/desktop-app/) | Lesen Sie die Meldung unter der Schaltfläche **Connect**. |

## Die richtige Seite finden {#find-the-right-page}

```mermaid
flowchart TD
  Open{"Lässt sich LeapMux öffnen?"}
  Open -- "Nein, die Desktop-App nicht" --> Desktop["LeapMux Desktop"]
  Open -- "Nein, die Webseite nicht" --> Services["Dienste und Container"]
  Open -- "Ich kann mich nicht anmelden" --> Auth["Anmeldung und Daten"]
  Open -- Ja --> Machine{"Ist der Rechner verbunden?"}
  Machine -- Nein --> Network["Rechner und Netzwerk"]
  Machine -- Ja --> What{"Was funktioniert nicht?"}
  What -- "Ein Agent oder ein Terminal" --> Agents["Agents und Terminals"]
  What -- "Ein Artefakt oder seine Vorschau" --> Artifacts["Artefakte"]

  click Desktop "/docs/troubleshooting/desktop-app/"
  click Services "/docs/troubleshooting/services-and-containers/"
  click Auth "/docs/troubleshooting/auth-and-data/"
  click Network "/docs/troubleshooting/workers-and-network/"
  click Agents "/docs/troubleshooting/agents-and-terminals/"
  click Artifacts "/docs/troubleshooting/artifacts/"
```

Ein grüner Punkt im Abschnitt **Workers** der linken Seitenleiste bedeutet, dass der Rechner verbunden ist.

## Den richtigen Rechner prüfen {#know-which-machine-to-check}

LeapMux hat drei Teile, die auf drei verschiedenen Computern laufen können. Eine Prüfung hilft nur auf dem richtigen Computer.

| Teil | Aufgabe | Wo der Teil läuft |
| --- | --- | --- |
| Die App | Zeigt Ihre Tabs an | Auf dem Computer oder dem Smartphone vor Ihnen |
| Der Worker | Führt Ihre Agents und Terminals aus | Auf dem Rechner, auf dem Ihr Code liegt |
| Der Hub | Verbindet die App mit den Workern und speichert Ihr Konto | Auf einem Server |

Mit LeapMux Desktop im Solo-Modus oder mit `leapmux up` laufen alle drei auf einem Computer.

Wenn Sie den [Befehl `leapmux`](/docs/cli/cli-guide/) haben, beginnen Sie mit `leapmux doctor` auf dem Computer vor Ihnen. Der Befehl prüft den Hub, Ihre Anmeldung, die Schlüssel Ihrer Rechner und jeden verbundenen Rechner. In einem Terminal-Tab in LeapMux ist der Befehl bereits vorhanden, außer in der `.AppImage`-Version von LeapMux Desktop.

`leapmux doctor` kann „no local daemon running“ (kein lokaler Hintergrunddienst läuft) ausgeben. Das ist normal, wenn Sie LeapMux Desktop verwenden oder wenn Ihr Hub auf einem anderen Computer läuft.

## LeapMux Desktop {#leapmux-desktop}

Führen Sie diese Prüfungen auf dem Computer aus, auf dem die App läuft. Alle Lösungen finden Sie auf der Seite [Probleme mit LeapMux Desktop beheben](/docs/troubleshooting/desktop-app/).

| Was Sie sehen | Zuerst prüfen |
| --- | --- |
| [Die App lässt sich nicht öffnen](/docs/troubleshooting/desktop-app/#leapmux-desktop-does-not-open) | Starten Sie die App unter macOS und Linux aus einem Terminal und lesen Sie ihre Ausgabe. |
| [Sie können nicht auf **Connect** klicken, und die App verlangt den Festplattenvollzugriff](/docs/troubleshooting/desktop-app/#the-start-screen-asks-for-full-disk-access-macos) | Öffnen Sie Systemeinstellungen → Datenschutz & Sicherheit → Festplattenvollzugriff (System Settings → Privacy & Security → Full Disk Access). Ist LeapMux Desktop aktiviert? |
| [„the data directory is in use by another instance“](/docs/troubleshooting/desktop-app/#the-start-screen-says-the-data-directory-is-in-use-by-another-instance) | `leapmux daemon solo status` |
| [„cannot reach Hub“](/docs/troubleshooting/desktop-app/#the-start-screen-says-cannot-reach-hub) | Öffnen Sie dieselbe Adresse in einem Webbrowser. |
| [Die App öffnet sich mit dem falschen Hub](/docs/troubleshooting/desktop-app/#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub) | Lesen Sie auf der Anmeldeseite die Adresse hinter „Hub:“. |
| [Kein Tray-Symbol unter Linux](/docs/troubleshooting/desktop-app/#the-tray-icon-does-not-appear-on-linux) | Lesen Sie die Meldung unter **Tray icon** in **Preferences → Desktop**. |
| [Ihr eigenes Terminal findet `leapmux` nicht](/docs/troubleshooting/desktop-app/#a-terminal-says-that-leapmux-is-not-found) | Sehen Sie unter macOS in **Preferences → Developer Tools** in der Spalte **Terminal** nach. Ist der Schalter dieses Computers aktiviert? |

## Agents und Terminals {#agents-and-terminals}

Alle Lösungen finden Sie auf der Seite [Probleme mit Agents und Terminals beheben](/docs/troubleshooting/agents-and-terminals/).

| Was Sie sehen | Zuerst prüfen | Wo |
| --- | --- | --- |
| [Ein Agent fehlt im Launcher](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | `leapmux agent providers --worker name:<worker>` | Auf einem beliebigen Computer, auf dem Sie angemeldet sind |
| [Ein Agent startet nicht](/docs/troubleshooting/agents-and-terminals/#the-agent-fails-to-start) | Starten Sie denselben Agent in einem Terminal-Tab und lesen Sie die Fehlermeldung. | Auf dem Rechner des Agents |
| [Die erste Nachricht an ZCode schlägt fehl](/docs/troubleshooting/agents-and-terminals/#the-first-message-to-zcode-fails) | Öffnen Sie die Desktop-App von ZCode. Sind Sie dort angemeldet? | Auf dem Rechner des Agents |
| [Ein Befehl oder ein API-Schlüssel funktioniert in Ihrem Terminal, aber nicht in einem Agent](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent) | Führen Sie den Befehl in einem neuen Terminal-Tab von LeapMux aus. | Auf dem Rechner des Agents |
| [Ein Tab ist verschwunden](/docs/workspace/tabs/#a-tab-is-gone) | Öffnen Sie das Pfeilmenü der Tab-Leiste. Können Sie auf **Reopen Closed Tab** klicken? | In der App |
| [Ein Terminal nimmt keine Eingaben an und zeigt „Press Enter to restart“](/docs/troubleshooting/agents-and-terminals/#a-terminal-takes-no-input-and-shows-press-enter-to-restart) | Die Shell wurde beendet. Lesen Sie die Zeilen über der Meldung. | In der App |
| [Ihre Shell fehlt im Launcher](/docs/troubleshooting/agents-and-terminals/#my-shell-does-not-appear-in-the-launcher) | `leapmux terminal shells --worker name:<worker>` | Auf einem beliebigen Computer, auf dem Sie angemeldet sind |
| [`leapmux` meldet „no Hub selected“](/docs/troubleshooting/agents-and-terminals/#leapmux-says-no-hub-selected) | `leapmux whoami` | Im Tab oder Terminal mit dem Fehler |
| [„This Worker cannot run a browser“](/docs/self-hosting/worker-browser/) | Lesen Sie den Grund unter dieser Meldung im Tab. | In der App |

## Rechner und Netzwerk {#machines-and-network}

Alle Lösungen finden Sie auf der Seite [Probleme mit Rechnern und Netzwerk beheben](/docs/troubleshooting/workers-and-network/).

Wenn ein Rechner offline ist, führen Sie diese Prüfungen in der angegebenen Reihenfolge aus. Ersetzen Sie `https://hub.example.com` durch die Adresse Ihres Hubs.

1. Auf einem beliebigen Computer, auf dem Sie angemeldet sind, zeigt `leapmux worker list`, welche Rechner der Hub sieht.
2. Auf dem Rechner zeigt `leapmux daemon worker status`, ob der Worker läuft und ob er registriert ist.
3. Auf dem Rechner zeigt `leapmux daemon worker logs -n 100`, warum der Worker keine Verbindung herstellen kann.
4. Auf dem Rechner zeigt `curl -sI https://hub.example.com/`, ob der Hub überhaupt antwortet.

Wenn Sie den Rechner über SSH hinzugefügt haben, führen Sie anstelle der zweiten und der dritten Prüfung den Befehl `leapmux ssh list` aus, und zwar auf einem Computer, auf dem Sie angemeldet sind. Lesen Sie dann den Abschnitt [Die SSH-Verbindung zu einem Rechner schlägt fehl](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh).

| Was Sie sehen | Zuerst prüfen | Wo |
| --- | --- | --- |
| [Der Hub lehnt einen Registrierungsschlüssel ab](/docs/machines/outbound-worker/#when-registration-fails) | `leapmux admin worker reg-key list` | Auf dem Computer eines Administrators |
| [„Worker public key changed“](/docs/troubleshooting/workers-and-network/#leapmux-says-worker-public-key-changed) | `leapmux worker pins list` | Auf dem Computer, der die Meldung zeigt |
| [„SSH host key changed“](/docs/machines/ssh-hosts/#ssh-host-key-changed) | `ssh-keygen -l -F <host>` gibt den alten Schlüssel aus. | Auf dem Computer, der die SSH-Verbindung öffnet |
| [„Connection interrupted“ bei einem Rechner](/docs/troubleshooting/workers-and-network/#a-machine-is-online-but-says-connection-interrupted) | War dieser Computer im Ruhezustand, oder hat er das Netzwerk gewechselt? | In der App |
| [HTTP 401 oder 403 im Log eines Rechners](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) | `leapmux daemon worker status` | Auf dem Rechner |
| [Die Seite wird geladen, aber Terminals bleiben leer](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect) | `leapmux daemon hub logs -n 100` | Auf dem Server |
| [Sie müssen sich hinter einem Proxy immer wieder anmelden](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy) | `leapmux admin settings get public_url` | Auf dem Computer eines Administrators |
| [Alle Sitzungen zeigen die Adresse Ihres Proxys](/docs/troubleshooting/workers-and-network/#all-sessions-show-the-address-of-the-proxy) | Prüfen Sie die vertrauenswürdigen Proxys unter **Preferences → Administration → Network Access**. | In der App, als Administrator |

## Anmeldung und Daten {#sign-in-and-data}

Alle Lösungen finden Sie auf der Seite [Probleme mit Anmeldung und Daten beheben](/docs/troubleshooting/auth-and-data/).

| Was Sie sehen | Zuerst prüfen | Wo |
| --- | --- | --- |
| [Der Hub lehnt Ihr Passwort ab](/docs/troubleshooting/auth-and-data/#the-hub-refuses-my-password) | `leapmux admin user get <user>` | Auf dem Computer eines Administrators |
| [LeapMux fordert Sie auf, den ersten Administrator anzulegen](/docs/troubleshooting/auth-and-data/#leapmux-asks-me-to-create-the-first-administrator) | Ist der Hub neu? Wenn nicht, wurde der Hub mit einem leeren Datenverzeichnis gestartet. | Auf dem Server |
| [Auf der Anmeldeseite fehlt der Link **Sign Up**](/docs/troubleshooting/auth-and-data/#i-cannot-create-an-account) | `leapmux admin settings get signup_enabled` | Auf dem Computer eines Administrators |
| [Sie können keinen Passkey verwenden](/docs/troubleshooting/auth-and-data/#the-passkey-option-is-missing-or-disabled) | Verwendet die Adresse des Hubs HTTPS, und enthält sie einen Namen statt einer IP-Adresse? | In der App |
| [Ihr Browser bietet Ihren Passkey nicht an](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey) | Befindet sich der Passkey auf diesem Gerät oder auf einem anderen? | Im Browser |
| [Ein Anmeldeanbieter funktioniert nicht, oder seine Schaltfläche fehlt](/docs/troubleshooting/auth-and-data/#a-sign-in-with-github-google-or-another-provider-fails) | `leapmux admin idp list` | Auf dem Computer eines Administrators |
| [Ein Befehl oder eine App meldet `permission_denied`](/docs/troubleshooting/auth-and-data/#an-app-or-a-command-has-no-permission) | `leapmux auth status` | Auf dem Computer, der den Befehl ausführt |
| [Eine App meldet `invalid_grant`](/docs/troubleshooting/auth-and-data/#an-app-lost-its-access-invalid_grant) | `leapmux auth credentials` | Auf einem beliebigen Computer, auf dem Sie angemeldet sind |
| [Ihre Workspaces sind nach einem Neustart verschwunden](/docs/troubleshooting/auth-and-data/#my-workspaces-and-accounts-are-gone-after-a-restart) | `leapmux daemon hub status`, oder `docker inspect <container>` für die Volumes | Auf dem Server |
| [Der Hub startet nicht, nachdem Sie eine Sicherung wiederhergestellt haben](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) | `leapmux daemon hub logs -n 100` | Auf dem Server |
| [Der lokale Browser- oder App-Speicher ist beschädigt](/docs/troubleshooting/auth-and-data/#local-browser-or-app-storage-is-corrupted) | Öffnen Sie **Menu → Troubleshooting…** und setzen Sie den lokalen Speicher zurück. | In der App |

## Dienste und Container {#services-and-containers}

Führen Sie diese Prüfungen auf dem Computer aus, auf dem der Dienst oder der Container läuft. `<mode>` steht für `solo`, `hub`, `worker` oder `dev`. Alle Lösungen finden Sie auf der Seite [Probleme mit Diensten und Containern beheben](/docs/troubleshooting/services-and-containers/).

| Was Sie sehen | Zuerst prüfen |
| --- | --- |
| [„Startup wait expired“](/docs/troubleshooting/services-and-containers/#startup-wait-expired) | `leapmux daemon <mode> status` |
| [„Shutdown could not be confirmed.“](/docs/troubleshooting/services-and-containers/#shutdown-could-not-be-confirmed) | `leapmux daemon <mode> status` |
| [LeapMux läuft nach einem Neustart des Computers oder einem Absturz nicht](/docs/troubleshooting/services-and-containers/#leapmux-does-not-run-after-a-reboot-or-a-crash) | `leapmux daemon <mode> status` |
| [Der Dienst startet nicht, nachdem Sie Ihr Windows-Passwort geändert haben](/docs/troubleshooting/services-and-containers/#windows-refuses-the-password) | `leapmux daemon <mode> status` |
| [„the data directory … belongs to …“](/docs/troubleshooting/services-and-containers/#the-data-directory--belongs-to-) | `leapmux daemon <mode> status --data-dir <path>` |
| [Port 4327 ist belegt](/docs/troubleshooting/services-and-containers/#address-already-in-use) | `sudo lsof -nP -iTCP:4327` unter macOS und Linux oder `netstat -ano` unter Windows |
| [Ein anderer Computer oder ein Smartphone kann LeapMux nicht öffnen](/docs/troubleshooting/services-and-containers/#another-computer-cannot-open-leapmux) | `leapmux daemon <mode> status` zeigt die Adresse. Eine Adresse mit `127.0.0.1` funktioniert nur auf demselben Computer. |
| [Ein Container stoppt sofort oder kann seine Daten nicht schreiben](/docs/troubleshooting/services-and-containers/#a-container-stops-immediately) | `docker logs <container>` |

## Artefakte {#artifacts}

Alle Lösungen finden Sie auf der Seite [Probleme mit Artefakten beheben](/docs/troubleshooting/artifacts/).

| Was Sie sehen | Zuerst prüfen | Wo |
| --- | --- | --- |
| [Ein Agent kann kein Artefakt veröffentlichen](/docs/troubleshooting/artifacts/#an-agent-or-a-terminal-cannot-publish-an-artifact) | `leapmux whoami` | In einem Terminal-Tab auf demselben Rechner |
| [Eine CSV- oder TSV-Tabelle zeigt einen Fehler](/docs/troubleshooting/artifacts/#a-table-shows-an-error-instead-of-rows) | Lesen Sie die Nummer des Datensatzes in der Meldung. | In der App |
| [„Cannot open the artifact link“](/docs/troubleshooting/artifacts/#a-revision-link-does-not-open) | Sind Sie mit dem Konto angemeldet, das den Link erstellt hat? | In der App |
| [Eine HTML-Vorschau bleibt statisch](/docs/troubleshooting/artifacts/#an-html-preview-stays-static-or-does-not-run) | Lesen Sie die Meldung über der Vorschau. | In der App |

## Einen Agent die Ursache suchen lassen {#ask-an-agent-to-find-the-cause}

Ein Agent in LeapMux kann diese Prüfungen für Sie ausführen. Öffnen Sie einen Agent auf dem Rechner mit dem Problem und senden Sie diesen Prompt. Beschreiben Sie das Problem in der letzten Zeile.

{{< copy-prompt label="LeapMux von Ihrem Coding-Agent untersuchen lassen" >}}
Lies https://leapmux.dev/docs/troubleshooting/index.md und finde heraus, warum LeapMux nicht wie erwartet funktioniert. Führe nur lesende Befehle aus und ändere nichts. Nenne mir die Ursache, die Belege und die Lösung. Das Problem ist:
{{< /copy-prompt >}}

## Die Logs finden {#find-the-logs}

| Was läuft | So lesen Sie das Log |
| --- | --- |
| LeapMux Desktop | Klicken Sie auf die Schaltfläche **Menu** (☰), wählen Sie **About LeapMux Desktop…** und klicken Sie auf **Open Log Folder**. [Wenn sich die App nicht öffnen lässt](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is), öffnen Sie den Ordner selbst. |
| `leapmux up` | `leapmux daemon solo logs` |
| Ein Worker | `leapmux daemon worker logs` |
| Ein Hub | `leapmux daemon hub logs` |
| Ein Container | `docker logs <container>` |

Führen Sie den Befehl auf dem Computer aus, auf dem der jeweilige Teil läuft. Fügen Sie `-n 500` hinzu, um mehr Zeilen zu sehen, oder `-f`, um neue Zeilen sofort zu sehen. Die Dateien von `leapmux up`, einem Worker und einem Hub liegen in `~/.local/state/leapmux/<mode>/logs/` und unter Windows in `%LOCALAPPDATA%\leapmux\state\<mode>\logs`.

Wenn das Log eines Hintergrunddienstes das Problem nicht erklärt, lassen Sie LeapMux mehr Details schreiben. Das Log eines Workers enthält dann auch den Text Ihrer Chats und den Inhalt von Dateien. Veröffentlichen Sie es daher nicht. In diesen Schritten steht `<mode>` für `solo`, `hub` oder `worker`:

1. Warten Sie, bis die Agents und Terminals auf diesem Computer fertig sind, denn der Neustart in Schritt 3 beendet sie. Der Neustart eines Hubs beendet keinen Agent.
2. Fügen Sie der [Konfigurationsdatei](/docs/self-hosting/configuration/#set-a-startup-option) `~/.config/leapmux/<mode>/<mode>.yaml` die Zeile `log_level: debug` hinzu. Wenn die Datei nicht vorhanden ist, erstellen Sie sie.
3. Führen Sie `leapmux daemon <mode> restart` aus.
4. Wiederholen Sie, was Sie getan haben, und lesen Sie das Log erneut.
5. Entfernen Sie die Zeile und starten Sie LeapMux noch einmal neu. Andernfalls schreibt LeapMux weiterhin Debug-Logs.

## Ein Problem melden {#report-a-problem}

[Erstellen Sie ein Issue auf GitHub](https://github.com/leapmux/leapmux/issues) mit diesen Angaben:

1. Was Sie getan haben, was Sie erwartet haben und was stattdessen geschehen ist. Kopieren Sie die genaue Meldung.
2. Die Version. Führen Sie `leapmux version` aus, oder klicken Sie auf die Schaltfläche **Menu** (☰) und wählen Sie **About LeapMux Desktop…** oder in einem Webbrowser **About…**.
3. Ihr Betriebssystem und die Art, wie Sie LeapMux ausführen: LeapMux Desktop, `leapmux up`, ein Container oder ein eigener Hub.
4. Der Teil des Logs aus dem Zeitraum des Problems.

Entfernen Sie vorher Passwörter, Token und private Pfade, denn jeder kann ein Issue lesen.
