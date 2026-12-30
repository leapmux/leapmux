---
title: "Browser auf einem Worker"
description: "Bereiten Sie einen Worker für Browser-Tabs vor: welcher Browser läuft, was jede Plattform benötigt, was Seiten erreichen und welche Limits Sie setzen können."
type: docs
weight: 8
source_blob: ecab471f82766016e467c9932828294907c8de81
---

Ein [Browser-Tab](/docs/workspace/browser/) benötigt einen Browser auf seinem Worker. Der Worker lädt einen Browser herunter, wenn jemand den ersten Browser-Tab öffnet. Unter macOS und unter Windows (x64) müssen Sie deshalb nichts tun. Unter Linux benötigt der Browser außerdem Systembibliotheken, und ein Container benötigt ein Image mit einem Browser. Diese Seite zeigt, wie Sie einen solchen Rechner vorbereiten, was eine Seite erreichen kann und wie Sie Limits festlegen.

## Welcher Browser läuft {#which-browser-runs}

Der Worker führt einen dieser Browser aus:

1. Den Browser, den Sie mit `--browser-executable <path>` festlegen.
2. Andernfalls eine feste Version von Chrome for Testing. Der Worker lädt sie herunter (etwa 200 MB), prüft sie anhand einer bekannten SHA-256-Prüfsumme und bewahrt sie in `~/.cache/leapmux/browser/chrome/` auf. Unter Windows ist das Verzeichnis `%LOCALAPPDATA%\leapmux\cache\browser\chrome`.

Der Worker führt niemals einen Chrome-, Chromium- oder Edge-Browser aus, den er auf dem Rechner findet. Chrome for Testing ist eine separate Anwendung, und die Richtlinien, die Ihre Organisation für Chrome festlegt, gelten dafür nicht.

## Den Rechner vorbereiten {#prepare-the-machine}

| Plattform | Vorbereitung |
| --- | --- |
| macOS und Windows (x64) | Nichts |
| Debian und Ubuntu (x64 oder arm64) | Folgen Sie den Schritten unten |
| Ein anderes Linux mit glibc, zum Beispiel Fedora | Installieren Sie die Abhängigkeiten des Chromium-Pakets der Distribution |
| Alpine Linux | Führen Sie `apk add chromium` aus und legen Sie dann `--browser-executable /usr/bin/chromium` fest |
| Ein Container | Verwenden Sie ein `-browser`-Image, siehe [Container](#containers) |
| Jede andere Plattform | Installieren Sie Chromium oder Chrome und legen Sie dann `--browser-executable <path>` fest |

Führen Sie unter Debian und Ubuntu diese Befehle auf dem Rechner des Workers aus, und zwar mit dem Benutzerkonto, unter dem der Worker läuft:

1. Laden Sie den Browser jetzt herunter, weil der nächste Schritt dessen Liste der Bibliotheken liest.

   ```sh
   leapmux daemon worker browser install
   ```

2. Installieren Sie die Bibliotheken, die der Browser benötigt. Dieser Befehl benötigt `sudo`.

   ```sh
   sudo apt-get install --no-install-recommends $(leapmux daemon worker browser deps)
   ```

3. Starten Sie den Browser einmal so, wie es der Worker tut. Der Befehl gibt die Version des Browsers aus oder den Grund, warum er nicht starten kann.

   ```sh
   leapmux daemon worker browser check
   ```

4. Wenn die Prüfung ein Problem mit der Sandbox meldet, fahren Sie mit dem nächsten Abschnitt fort.

Wenn Sie den Browser mit `install --dir <path>` in einem anderen Verzeichnis installieren, geben Sie außerdem den Pfad, den der Befehl ausgibt, bei `--browser-executable` an. Der Worker findet den Browser dort nicht von selbst.

### Die Sandbox unter Ubuntu 23.10 und neuer {#the-sandbox-on-ubuntu-2310-and-later}

Ein Browser führt jede Seite in einer Sandbox aus, damit eine schädliche Seite den Rest des Rechners nicht erreichen kann. Ubuntu 23.10 und neuere Versionen blockieren diese Sandbox für einen Browser, der nicht aus einem Paket stammt (`kernel.apparmor_restrict_unprivileged_userns=1`). Der Browser startet dann nicht.

Erlauben Sie die Sandbox mit einem AppArmor-Profil für den Browser. Die Anleitung von Chromium, [AppArmor User Namespace Restrictions](https://chromium.googlesource.com/chromium/src/+/main/docs/security/apparmor-userns-restrictions.md), beschreibt das Profil. Der Pfad des Browsers enthält dessen Version. Schreiben Sie das Profil deshalb für alle Versionen unter `~/.cache/leapmux/browser/chrome/`.

{{< callout type="warning" >}}
**Deaktivieren Sie die Sandbox nicht, um sich diese Arbeit zu sparen.** Ohne die Sandbox kann eine schädliche Seite einen Fehler des Browsers ausnutzen, um Befehle mit den Rechten des Worker-Benutzers auszuführen. Sie kann dann den Code und die Zugangsdaten dieses Benutzers lesen. Verwenden Sie `--browser-no-sandbox` nur in einem Container oder dort, wo die Sandbox nicht laufen kann.
{{< /callout >}}

### Container {#containers}

Verwenden Sie ein LeapMux-Image, dessen Image-Tag auf `-browser` endet. Es enthält einen Browser, dessen Bibliotheken und Schriftarten für Chinesisch, Japanisch, Koreanisch und Emojis. Ein Standardcontainer kann die Sandbox eines Browsers nicht ausführen. Dieses Image deaktiviert die Sandbox deshalb. Eine schädliche Seite kann dann alles im Container erreichen. Siehe [In einem Container ausführen](/docs/self-hosting/containers/).

Installieren Sie in Ihrem eigenen Image einen Browser und führen Sie den Worker mit `--browser-no-sandbox` aus.

## Eine Option festlegen {#set-an-option}

Legen Sie jede Option als Befehlszeilenoption von `leapmux daemon worker start`, als Schlüssel der Konfigurationsdatei oder als Umgebungsvariable fest. Starten Sie danach den Worker neu. Der integrierte Worker des Solo-Modus liest dieselben Schlüssel aus `solo.yaml`. Die [Konfigurationsreferenz](/docs/self-hosting/configuration-reference/) führt jede Form und jeden Standardwert auf.

| Ihr Ziel | Option |
| --- | --- |
| Browser-Tabs auf diesem Worker deaktivieren | `--browser-enabled=false` |
| Den Download des Browsers verbieten | `--browser-download=false` |
| Einen anderen Browser ausführen | `--browser-executable <path>` |
| Einen unbenutzten Browser länger als 15 Minuten laufen lassen | `--browser-idle-timeout 4h` |
| Mehr oder weniger als 16 Browser-Tabs erlauben | `--browser-max-sessions 32` |
| Auf diesem Mac niemals ein Browserfenster anbieten | `--browser-window off` |

Im Distributed-Modus verwendet der Worker, den LeapMux Desktop auf Ihrem Computer ausführt, die Standardwerte. Er hat keine Optionen für den Browser.

## Was eine Seite erreichen kann {#what-a-page-can-reach}

Eine Seite erreicht, was ihr Worker erreicht, weil jede Verbindung auf dem Worker beginnt:

- **Erlaubt:** `localhost` des Workers, das private Netzwerk des Workers und das Internet.
- **Abgelehnt:** Link-Local-Adressen, zu denen die Metadatenadresse von Cloud-Anbietern (`169.254.169.254`) gehört, die Namen dieser Metadatendienste und Multicast-Adressen.

Eine Seite kann deshalb einen internen Dienst öffnen, der keine Anmeldung erfordert. Betreiben Sie einen Worker in einem Netzwerk, in dem die Agents und ihre Seiten alles verwenden dürfen, was sie erreichen können.

Drei weitere Regeln gelten für jeden Browser-Tab:

- **Ein Name darf die Art seiner Adresse nicht wechseln.** Wenn ein öffentlicher Name später auf `localhost` oder auf das private Netzwerk zeigt, lehnt der Worker die Verbindung ab. Dies verhindert einen Angriff, der als DNS-Rebinding bekannt ist.
- **Kein UDP:** Der Browser verwendet weder QUIC noch UDP-Verbindungen für WebRTC.
- **Kein eigener Datenverkehr:** Der Worker deaktiviert die Anfragen, die Chrome for Testing von sich aus an Google sendet.

### Hinter einem HTTP-Proxy {#behind-an-http-proxy}

Der Browser verwendet den Proxy aus der Variablen `HTTPS_PROXY` oder `HTTP_PROXY` des Workers. Er verwendet den Proxy für jeden Host außer `localhost` und den Adressen des Workers selbst. Führen Sie die Hosts Ihres privaten Netzwerks in `NO_PROXY` auf, um sie direkt zu erreichen.

Der Proxy, nicht der Worker, löst jeden Namen in eine Adresse auf. Der Worker kann diese Adressen nicht prüfen. Konfigurieren Sie den Proxy deshalb so, dass er die Hosts ablehnt, die eine Seite nicht erreichen darf.

### Das Netzwerk eines anderen Workers {#the-network-of-another-worker}

Ein Benutzer kann den Browser auf einem Worker ausführen und die Verbindungen des Browsers von einem anderen Worker desselben Benutzers aus aufbauen. Der andere Worker wendet dann die Regeln dieses Abschnitts an. Er benötigt keinen Browser, und `--browser-enabled=false` auf dem anderen Worker verhindert diese Verwendung nicht. Um dies zu verhindern, [deaktivieren Sie den Zugriff Ihrer anderen Worker](/docs/self-hosting/managing-workers/#refuse-your-other-workers) auf dem betreffenden Worker.

## Was ein Browser verbraucht {#what-a-browser-uses}

Ein gemeinsamer Browser bedient alle temporären Browser-Tabs eines Workers. Jedes aktive persistente Profil führt einen eigenen isolierten Chromium-Prozess mit separatem `--user-data-dir` unterhalb des Datenverzeichnisses des Workers aus. Ein Browserprozess startet, wenn jemand einen Tab öffnet, und stoppt, wenn 15 Minuten lang kein Tab verwendet wird. Als grober Richtwert gilt: 16 Tabs verbrauchen etwa 1,3 GB Arbeitsspeicher.

- **Die Anzahl der Tabs:** Der Worker erlaubt 16 Browser-Tabs. Er zählt einen Tab ab dessen erster Verwendung nach dem Start des Workers, bis der Tab geschlossen wird, auch wenn dessen Browser gestoppt ist.
- **Persistente Profile:** Profilverzeichnisse liegen unterhalb des Datenverzeichnisses des Workers und bleiben bei Inaktivitätsstopps des Browsers, Abstürzen und Neustarts des Workers erhalten. LeapMux löscht ein Profilverzeichnis nur, wenn Sie das Profil löschen. Tabs mit persistentem Profil behalten genau dieselben Schutzmechanismen für Netzwerk, Uploads, Navigation und die Übergabe der Steuerung wie temporäre Tabs.
- **Aufzeichnungen:** Alle Aufzeichnungen eines Workers belegen höchstens 500 MB. Sie können dieses Limit nicht ändern.
- **Dateien eines Tabs:** Die Downloads und die Aufzeichnungen eines Tabs bleiben im Datenverzeichnis des Workers, bis der Tab geschlossen wird, auch nach einem Neustart.

Nach einem Absturz startet der Browser erst wieder, wenn jemand einen Tab verwendet.

## Das Browserfenster auf einem Mac {#the-browser-window-on-a-mac}

Unter macOS kann ein Benutzer eine Seite in einem Fenster auf dem Bildschirm des Rechners anzeigen. Die Einstellung `--browser-window` hat drei Werte:

- `auto`, der Standard, bietet das Fenster für LeapMux Desktop sowie für den Solo- und den Dev-Modus an, aber nicht für einen eigenständigen Worker.
- `on` bietet es für jeden Worker an.
- `off` bietet es niemals an.

Unter Linux und Windows hat der Browser bei keinem dieser Werte ein Fenster. Auf einem Mac, an dessen Bildschirm niemand angemeldet ist, zum Beispiel auf einem Mac, den Sie nur über SSH erreichen, läuft der Browser ohne Fenster.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

Ein Browser-Tab zeigt **This Worker cannot run a browser** (dieser Worker kann keinen Browser ausführen) mit dem Grund. Die häufigsten Gründe sind:

- **„Chrome for Testing needs libraries that this system lacks“ (dem System fehlen Bibliotheken):** Führen Sie den im Tab angezeigten Befehl oder Schritt 2 von [Den Rechner vorbereiten](#prepare-the-machine) aus.
- **Ein Text über AppArmor und `kernel.apparmor_restrict_unprivileged_userns=1`:** Siehe [Die Sandbox unter Ubuntu 23.10 und neuer](#the-sandbox-on-ubuntu-2310-and-later).
- **„The browser refuses to run as root with its sandbox“ (der Browser läuft mit Sandbox nicht als root):** Führen Sie den Worker unter einem anderen Benutzer als `root` aus.
- **„No browser is installed, and --browser-download=false forbids the download“ (kein Browser ist installiert, und der Download ist verboten):** Führen Sie `leapmux daemon worker browser install` aus oder legen Sie `--browser-executable` fest.
- **Die Schaltfläche New Browser ist deaktiviert:** Zeigen Sie mit der Maus darauf, um den Grund zu lesen. LeapMux deaktiviert sie nur, wenn kein Worker, der online ist, einen Browser ausführen kann.

Klicken Sie im Tab auf **Check Again**, nachdem Sie die Ursache behoben haben.

## Verwandte Seiten {#related}

- [Browser-Tabs](/docs/workspace/browser/): wie eine Person sie verwendet.
- [Den Browser einem Agent überlassen](/docs/cli/agent-browser/): was ein Agent lesen und tun kann.
- [Vertrauensmodell](/docs/security/trust-model/): was ein Agent auf einem Rechner erreichen kann.
