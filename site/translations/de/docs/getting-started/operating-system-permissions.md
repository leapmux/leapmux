---
title: "Berechtigungen des Betriebssystems"
description: "Erfahren Sie, welches Programm unter macOS, Linux oder Windows Zugriff auf Dateien und den Desktop braucht und wie Sie den Zugriff für einen Dienst einrichten."
type: docs
weight: 7
source_blob: 9372b9ec0a3d03199c70912e892db6daf4577845
---

Erteilen Sie die Berechtigungen auf dem Computer, auf dem Ihre Agents laufen. Ein Computer, der nur einen Workspace auf einem anderen Rechner anzeigt, braucht keine dieser Berechtigungen.

| System | Dateien | Computer Use, wenn Sie es einschalten | Hintergrunddienst |
| --- | --- | --- | --- |
| [macOS](#macos) | Festplattenvollzugriff (Full Disk Access) für das Programm, das den Worker ausführt | Bildschirmaufnahme und Steuerung aller Apps für LeapMux Computer Use | Erlauben Sie LeapMux Service den Dateizugriff, bevor Sie sich auf den Start beim Hochfahren verlassen. |
| [Linux](#linux) | Das Konto braucht Zugriff auf die Dateien. | Nur für den physischen X11-Desktop ist der Zugriff auf die Tastatur nötig. | Wenn der Dienst bei der Anmeldung startet, verwendet er Ihr Konto. Für die Einrichtung des Starts beim Hochfahren brauchen Sie `sudo`. |
| [Windows](#windows) | Meist keine zusätzliche Berechtigung | Verwenden Sie einen Desktop, an dem Sie angemeldet sind. Meist brauchen Sie keine zusätzliche Berechtigung. | Wenn der Dienst bei der Anmeldung startet, verwendet er Ihren Desktop. Für den Start beim Hochfahren brauchen Sie ein Passwort. Der Dienst hat dann keinen Desktop. |

Ein Hub allein führt keine Agents aus. Er braucht keinen Zugriff auf deren Dateien oder Bildschirme.

## macOS {#macos}

Gewähren Sie den Zugriff nur dem Programm, das ihn braucht. Mit Festplattenvollzugriff können dieses Programm und die Agents und Shells, die es startet, auf dem gesamten Mac geschützte Dateien lesen und ändern.

- Wählen Sie **LeapMux Desktop** für **Solo** oder einen lokalen Worker im Distributed-Modus.
- Wählen Sie **LeapMux Service** für einen Worker, den Sie mit dem Befehl `leapmux` als Dienst ausführen. Wenn Sie mit beiden Programmen Agents ausführen, erteilen Sie jedem Programm die Berechtigung einzeln.
- Erteilen Sie die beiden optionalen Berechtigungen für den Desktop nur **LeapMux Computer Use**. Ein Agent, der die Steuerung hat, kann System- und Passwortabfragen beantworten.

### Zwei ähnliche Dialoge {#two-similar-dialogs}

Der Name „Festplattenvollzugriff“ (Full Disk Access) bleibt gleich. Ab macOS 27.3 erscheint für LeapMux Computer Use anstelle von „Bedienungshilfen“ (Accessibility) der Eintrag „Umgehen von Schutzfunktionen für System und Apps“ (System & App Protection Override). Keine der beiden Berechtigungen schließt die andere ein.

| Berechtigung | Programm | Erste Auswahl | Letzte Schaltfläche |
| --- | --- | --- | --- |
| Festplattenvollzugriff (Full Disk Access) | LeapMux Desktop oder LeapMux Service | Schutzfunktionen des Systems umgehen (**Bypass System Protections**) | Festplattenvollzugriff aktivieren (**Turn On Full Disk Access**) |
| Umgehen von Schutzfunktionen für System und Apps (System & App Protection Override) | LeapMux Computer Use | Schutzfunktionen des Systems umgehen (**Override System Protections**) | Umgehen von Schutzfunktionen für System und Apps erlauben (**Allow System & App Protection Override**) |

[Apple erklärt die Warnungen](https://support.apple.com/en-us/149699). Unter macOS 27.0 bis 27.2 heißt die Berechtigung für die Steuerung „Gerätesteuerung und Datenzugriff“ (Device Control and Data Access). Öffnen Sie in älteren Versionen „Bedienungshilfen“ (Accessibility). Auf einem verwalteten Mac kann Ihr Administrator diese Einstellungen festlegen.

### Festplattenvollzugriff (Full Disk Access) {#full-disk-access}

Klicken Sie in LeapMux Desktop auf **Solo**. Wenn der Startbildschirm nach einer Berechtigung fragt, klicken Sie auf **Open System Settings**. Verwenden Sie für einen Dienst den Pfad, den der Befehl ausgibt. In beiden Fällen öffnet sich „Datenschutz & Sicherheit“ (Privacy & Security).

1. Öffnen Sie „Festplattenvollzugriff“ (**Full Disk Access**) und klicken Sie auf **+**.
2. Wählen Sie im Ordner „Programme“ (Applications) die App **LeapMux Desktop** aus. Drücken Sie für den Dienst stattdessen `⇧⌘G`, geben Sie den Pfad aus der Befehlsausgabe ein und drücken Sie `Return`. Klicken Sie auf „Hinzufügen“ (**Add**).
3. Klicken Sie auf „Schutzfunktionen des Systems umgehen“ (**Bypass System Protections**) und nicht auf „Ordner auswählen“ (**Choose Folders**).

{{< screenshot src="settings-fda-choice" alt="Der Dialog für den Dateizugriff mit den Schaltflächen Bypass System Protections und Choose Folders." >}}

4. Lesen Sie alle drei Warnungen. Scrollen Sie nach unten, um alle zu sehen. Klicken Sie neben jeder Warnung auf **OK** und dann auf „Festplattenvollzugriff aktivieren“ (**Turn On Full Disk Access**).

{{< screenshot src="settings-fda-warnings" alt="Die drei Warnungen vor dem Aktivieren des Festplattenvollzugriffs." >}}

Geben Sie Ihr Mac-Passwort ein und drücken Sie `Return`. Wenn macOS fragt, wann die App beendet werden soll, klicken Sie auf **Quit Later**. Prüfen Sie, ob der Schalter eingeschaltet ist.

{{< screenshot src="settings-fda-granted" alt="Der Festplattenvollzugriff ist für LeapMux Desktop aktiviert." >}}

Wenn Sie auf „Ordner auswählen“ (**Choose Folders**) geklickt haben, klicken Sie unter „Dateien & Ordner“ (Files & Folders) auf „Fertig“ (**Done**). Klicken Sie einmal auf **Back**, um zum Festplattenvollzugriff zurückzukehren. Klicken Sie auf **+** und fügen Sie das Programm erneut hinzu.

Auf dem Startbildschirm können Sie auch **Computer Use** einschalten, bevor Sie auf **Launch** klicken. LeapMux Desktop startet dann einmal neu. Wenn Sie auf **Quit Now** geklickt haben, öffnen Sie LeapMux Desktop erneut. Mit Festplattenvollzugriff startet **Solo** direkt.

Wenn Sie den lokalen Worker im Distributed-Modus verwenden, beenden Sie LeapMux Desktop, nachdem Sie den Dateizugriff erlaubt haben. Öffnen Sie die App erneut.

### Computer Use {#computer-use}

Beide Downloads für macOS enthalten LeapMux Computer Use. Wenn Sie nur den Befehl verwenden, nehmen Sie das Angebot beim Einrichten des Dienstes an oder schalten Sie [Computer Use in einem lokalen Terminal ein](/docs/workspace/computer-setup/#turn-computer-use-on).

Jeder Worker führt die Begleit-App aus seinem eigenen Paket aus. Der Worker kopiert die App in sein Datenverzeichnis. Wenn Sie im selben Verzeichnis zwischen LeapMux Desktop und dem Dienst wechseln, aktualisiert der nächste Worker diese Kopie auf die Version aus seinem Paket. Beide Kopien verwenden dieselben Einträge in den Systemeinstellungen (System Settings).

#### Den Bildschirm aufnehmen {#record-the-screen}

1. Klicken Sie im macOS-Dialog auf **Open System Settings**. Wenn der Dialog nicht erscheint, öffnen Sie „Datenschutz & Sicherheit → Aufnahme von Bildschirm & Systemaudio“ (**Privacy & Security → Screen & System Audio Recording**). In älteren Versionen heißt der Eintrag „Bildschirmaufnahme“ (Screen Recording).

{{< screenshot src="settings-dialog" alt="LeapMux Computer Use bittet um die Berechtigung, den Bildschirm aufzunehmen." >}}

2. Aktivieren Sie **LeapMux Computer Use**. Wenn macOS Sie dazu auffordert, geben Sie Ihr Mac-Passwort ein und drücken Sie `Return`.

3. Wählen Sie **Quit & Reopen**, falls macOS danach fragt.

Klicken Sie auf **Allow**, wenn macOS Sie um direkten Zugriff auf den Bildschirm bittet. Um diese Berechtigung zu prüfen, nimmt LeapMux Computer Use ein einzelnes Bild auf und verwirft es sofort. macOS kann einmal pro Worker und nach etwa einem Monat erneut nachfragen. Klicken Sie auf **Allow** oder überlassen Sie das dem Agent, der die Steuerung hat.

#### Alle Apps steuern {#control-all-apps}

1. Öffnen Sie unter „Datenschutz & Sicherheit“ (Privacy & Security) den Eintrag „Umgehen von Schutzfunktionen für System und Apps“ (**System & App Protection Override**).

2. Klicken Sie auf **+**. Wählen Sie unter **Recently Requested** die App **LeapMux Computer Use** aus. Ihr Symbol zeigt einen Bildschirm und einen Funken. Auch LeapMux Desktop kann hier erscheinen.

{{< screenshot src="settings-recent" alt="LeapMux Computer Use steht unter Recently Requested." >}}

3. Klicken Sie auf „Schutzfunktionen des Systems umgehen“ (**Override System Protections**) und nicht auf „Apps“ (**Choose Apps**). Wenn Sie einzelne Apps ausgewählt haben, wählen Sie LeapMux Computer Use aus und klicken Sie auf **−**. Beginnen Sie erneut bei Schritt 2.

{{< screenshot src="settings-choice" alt="Wählen Sie Override System Protections, um alle Apps zu steuern." >}}

4. Lesen Sie alle fünf Warnungen. Scrollen Sie nach unten und klicken Sie neben jeder Warnung auf **OK**.
5. Klicken Sie auf „Umgehen von Schutzfunktionen für System und Apps erlauben“ (**Allow System & App Protection Override**). Geben Sie Ihr Mac-Passwort ein und drücken Sie `Return`.

Prüfen Sie, ob im Eintrag **Control your entire Mac and all apps** steht. Führen Sie `leapmux daemon worker computer check` aus, während der Worker läuft. Suchen Sie in der Ausgabe nach `Physical mode: available`.

Wenn der Eintrag in einer der beiden Listen fehlt, führen Sie `leapmux daemon worker computer check` aus. Hängen Sie `/LeapMux Computer Use.app` an den ausgegebenen Pfad des Datenverzeichnisses des Workers an. Klicken Sie auf **+**. Wenn ein Menü erscheint, wählen Sie **Choose App…**. Drücken Sie `⇧⌘G`, geben Sie den Pfad ein und drücken Sie `Return`. Klicken Sie auf „Hinzufügen“ (**Add**). Im Solo-Modus lautet der Standardpfad `~/.local/share/leapmux/solo/worker/LeapMux Computer Use.app`.

## Linux {#linux}

Wählen Sie den Start bei der Anmeldung, wenn der Worker Ihren Desktop, Ihren Schlüsselbund oder die Audioausgabe braucht. Unter Fedora kann der Worker sowohl bei der Anmeldung als auch beim Hochfahren ohne zusätzliche Berechtigung auf die Dateien in Ihrem Home-Verzeichnis zugreifen. Beim Hochfahren hat der Worker weder eine Desktop-Sitzung noch einen D-Bus für den Benutzer. Eine Verbindung zum Schlüsselbund bei der Anmeldung entsperrt den Schlüsselbund nicht.

Ein virtueller Desktop verwendet Sway oder Xvfb. Er braucht keinen Zugriff auf die physische Tastatur. Führen Sie den Worker für den physischen Desktop in der X11-Sitzung des angemeldeten Benutzers aus. Installieren Sie für die Steuerungsanzeige Pango mit Cairo. LeapMux kann keinen physischen Wayland-Desktop steuern.

LeapMux Computer Use liest die Tastatureingaben für das [Stopp-Tastenkürzel](/docs/workspace/computer/#stop-control-at-the-machine). Gehört ein Konto zur Gruppe `input`, können Programme, die unter diesem Konto laufen, Tastatureingaben in anderen Anwendungen mitlesen. Bitten Sie den Administrator nur dann, das Konto des Workers dieser Gruppe hinzuzufügen, wenn der Worker von keiner Tastatur Eingaben lesen kann.

Führen Sie `leapmux daemon worker computer check` lokal aus, um den Befehl für Ihr Konto zu sehen. Melden Sie sich von allen Sitzungen ab und wieder an. Wenn Sie den Start beim Hochfahren gewählt haben, starten Sie den Computer neu. Führen Sie die Prüfung erneut aus und suchen Sie nach `Physical mode: available`. Eine SSH-Shell hat möglicherweise keinen Zugriff auf einen Bildschirm, auch wenn der laufende Worker darauf zugreifen kann. Verwenden Sie das Ergebnis des laufenden Workers.

### Browser-Tabs unter Ubuntu {#browser-tabs-on-ubuntu}

Chrome for Testing verwendet für seine Sandbox ein AppArmor-Profil. Auch andere Programme im Browserverzeichnis von LeapMux dürfen Benutzer-Namespaces erstellen, wenn ihr Pfad dem Muster im Profil entspricht. Schränken Sie den Schreibzugriff auf dieses Verzeichnis ein.

Das `.deb`-Paket von LeapMux Desktop installiert das Standardprofil. Führen Sie bei anderen Installationen `leapmux daemon worker browser setup` unter dem Konto des Workers aus. Wenn Sie `browser install --dir` verwendet haben, geben Sie bei `browser setup --dir` dasselbe Verzeichnis an. Prüfen Sie die Befehle, bevor Sie sie genehmigen. Wenn Sie ablehnen oder die Einrichtung ohne Terminal starten, gibt das Programm die Befehle aus.

Beim Entfernen des `.deb`-Pakets wird auch das gemeinsame Standardprofil entfernt, selbst wenn der Befehl es zuerst installiert hat. Führen Sie die Einrichtung erneut aus, wenn ein anderer Worker das Profil noch braucht.

Wenn Sie das Profil entfernen, startet der Browser möglicherweise nicht mehr. Um die Ausnahme zu entfernen, führen Sie diese Befehle der Reihe nach aus. Wenn Sie ein eigenes Verzeichnis verwenden, tragen Sie in beiden Befehlen stattdessen den Pfad ein, den das Programm bei der Einrichtung ausgegeben hat.

```sh
sudo apparmor_parser -R /etc/apparmor.d/leapmux-browser
sudo rm /etc/apparmor.d/leapmux-browser
```

Die übrigen Voraussetzungen finden Sie auf der Seite [Browser auf einem Worker](/docs/self-hosting/worker-browser/).

### SELinux beim Hochfahren {#selinux-at-boot}

Unter Fedora kann ein Dienst bei der Anmeldung aus einem Home-Verzeichnis starten, wenn Sie eine grafische Sitzung haben. Wenn Sie den Start beim Hochfahren brauchen und der Dienst mit `203/EXEC` fehlschlägt, prüfen Sie das Audit-Protokoll von SELinux. Wenn SELinux die Ausführung aus dem Home-Verzeichnis blockiert hat, installieren Sie eine vertrauenswürdige Kopie außerhalb dieses Verzeichnisses.

Beide Methoden ersetzen `/usr/local/bin/leapmux`. Prüfen Sie Quelle und Ziel, bevor Sie die Befehle ausführen.

Verwenden Sie beim Installationsskript dieselben Befehle für die Installation und für Updates.

```sh
curl -fsSL https://leapmux.dev/install.sh -o install.sh
sudo env LEAPMUX_INSTALL_DIR=/usr/local/bin sh install.sh
```

Wenn Sie Homebrew verwenden, wiederholen Sie diesen Kopiervorgang nach jedem Upgrade.

```sh
sudo install -o root -g root -m 0755 "$(brew --prefix)/bin/leapmux" /usr/local/bin/leapmux
```

Verwenden Sie für `enable`, `start` und `restart` den Pfad `/usr/local/bin/leapmux` mit denselben Optionen.

## Windows {#windows}

Wählen Sie für Computer Use den Start bei der Anmeldung, damit der Worker in Ihrer Desktop-Sitzung läuft. Führen Sie für den Solo-Modus `leapmux up --startup=login` aus. Führen Sie für einen registrierten Worker `leapmux daemon worker start --startup=login` aus. Für den Start bei der Anmeldung brauchen Sie weder ein Kontopasswort noch die Zustimmung eines Administrators.

Sie können in Ihrer Desktop-Sitzung auch LeapMux Desktop öffnen oder einen Worker im Vordergrund ausführen. Lassen Sie für die Ausführung im Vordergrund das Terminal geöffnet.

- Führen Sie für den Solo-Modus `leapmux daemon solo run` aus.
- Führen Sie für einen registrierten Worker `leapmux daemon worker run` aus.

{{< callout type="warning" >}}
Wenn Sie den Start beim Hochfahren genehmigen, erteilt Windows dem ausgewählten Konto das Recht „Anmelden als Dienst“ (**Log on as a service**). Das Konto behält dieses Recht, auch nachdem Sie den Dienst entfernt haben.

Wenn Sie den Start beim Hochfahren für eine andere Person genehmigen, führt Windows bei der Einrichtung die LeapMux-Kopie dieser Person mit vollen Administratorrechten aus. Genehmigen Sie die Anfrage nur, wenn Sie dieser Person und ihrer Kopie von LeapMux vertrauen.
{{< /callout >}}

Wählen Sie für den unbeaufsichtigten Betrieb den Start beim Hochfahren. Dafür brauchen Sie Ihr Kontopasswort und die Zustimmung eines Administrators. Der Windows-Dienst läuft in Sitzung 0. Diese Sitzung hat keinen interaktiven Desktop. Auch mit anderen Berechtigungen erhält der Dienst keinen Desktop.

Wenn die App „Windows-Sicherheit“ (Windows Security) einen Schreibzugriff blockiert, öffnen Sie im Schutzverlauf den Eintrag für den blockierten Ordnerzugriff (**Protection history → Protected folder access blocked**). Prüfen Sie unter **App or process blocked**, welches Programm Windows blockiert hat. Lassen Sie nur ein Programm zu, dem Sie vertrauen. Wählen Sie „Auf dem Gerät zulassen“ (**Actions → Allow on device**) und bestätigen Sie die Auswahl. Wenn Sie LeapMux zulassen, gilt das nicht für ein separates Programm, das ein Agent ausführt.

Wenn ein Hub auch Verbindungen von anderen Computern annimmt, kann die App „Windows-Sicherheit“ (Windows Security) um Netzwerkzugriff bitten. Klicken Sie für die lokale Nutzung auf **Cancel**. Prüfen Sie für die Nutzung von anderen Rechnern aus unter „Show more“ das Programm und die Netzwerke. Erlauben Sie den Zugriff nur für die Netzwerke, die Sie brauchen.
