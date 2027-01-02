---
title: "Vertrauensmodell"
description: "Was ein LeapMux-Hub sehen kann, warum die Verschlüsselung nicht vor einem kompromittierten Hub schützt und was Agents, Tabs und SSH-Rechner erreichen können."
type: docs
weight: 1
source_blob: e296ddcfcc2ba4b60bb1c0dfb629d849deed47c9
---

Diese Seite beschreibt, was der Hub sehen kann, wovor die Verschlüsselung Sie nicht schützt und was ein Agent erreichen kann. Der Hub ist der Server zwischen Ihrer App und Ihren Rechnern. Auf der Startseite von LeapMux heißt er Relay-Server.

Das Wichtigste in Kürze:

- **Ein Hub, der Nachrichten nur weiterleitet, kann Ihre Arbeit nicht lesen.** Die App und der Worker, also das Programm, das Ihre Agents ausführt, übertragen Chats, Terminals und Dateien Ende-zu-Ende-verschlüsselt.
- **Die Verschlüsselung schützt Sie nicht vor einem kompromittierten Hub.** Der Hub entscheidet, wer Sie sind. Ein Hub, den ein Angreifer kontrolliert, kann auf Ihren Rechnern in Ihrem Namen handeln.
- **Ein Agent kann alles tun, was das Konto seines Workers tun kann.** Ein Worktree trennt Dateien. Er ist keine Sandbox.

Verwenden Sie daher einen Hub, den Sie selbst betreiben, oder einen, dessen Betreiber Sie Ihre Rechner anvertrauen.

```mermaid
flowchart LR
    Frontend["Frontend (Browser oder LeapMux Desktop)"]
    Hub["Hub (Konten, Layouts, Weiterleitung)"]
    Worker["Worker (Agents, Terminals, Dateien)"]

    Frontend <-->|"HTTPS"| Hub
    Hub <-->|"HTTPS und WebSocket"| Worker
    Frontend -.->|"Ende-zu-Ende-verschlüsselter Kanal, vom Hub weitergeleitet"| Worker
```

Die gepunktete Linie ist der verschlüsselte Kanal. Er läuft durch den Hub, aber der Hub kann ihn nicht lesen. Den übrigen Datenverkehr auf den durchgezogenen Linien kann der Hub lesen, zum Beispiel Ihre Anmeldung und das Layout Ihrer Workspaces.

## Was der Hub sehen kann und was nicht {#what-the-hub-can-and-cannot-see}

In dieser Tabelle steht „der Hub“ für alle, die seinen Arbeitsspeicher, seine Logs oder seine Datenbank zusammen mit der Schlüsseldatei lesen können.

| Das **kann** der Hub sehen | Das kann der Hub **nicht** sehen |
| --- | --- |
| Ihren Benutzernamen, Ihren Anzeigenamen, Ihre E-Mail-Adresse und den Hash Ihres Passworts | Ihre Chats mit Agents: Prompts, Antworten, Tool-Aufrufe und deren Ergebnisse |
| Ihre Anmeldungen: den Zeitpunkt, die IP-Adresse und den Browser oder die App | Was Sie in ein Terminal eingeben, und dessen Ausgabe |
| Ihre Passkeys (öffentlicher Teil), verknüpfte Anmeldeanbieter, verbundene Apps und deren Berechtigungen | Den Inhalt von Dateien und Diffs |
| Die ID, die Versionsnummer, den Zeitpunkt und eine Größenklasse jeder Änderung eines Workspace-Titels oder des gemeinsamen Gedächtnisses und welcher Rechner sie vorgenommen hat | Die Titel von Workspaces und Tabs sowie die Namen, Pfade und Branches Ihrer Repositorys |
| Ob eine solche Änderung zu einem Titel oder zum gemeinsamen Gedächtnis gehört | Die Einträge, die Anweisungen und die Rollen des [gemeinsamen Gedächtnisses](/docs/workspace/shared-memory/) |
| Ihr Layout: den Typ, die Position und den Worker jedes Tabs sowie die Größe von Kacheln und Fenstern | Die Seiten in Ihren Browser-Tabs |
| Welche Ansicht ein Datei-Tab oder ein Artefakt-Tab zeigt, zum Beispiel einen Diff | Ihre Artefakte und deren Titel |
| Ihre Worker: ID, öffentliche Schlüssel, IP-Adresse, Online-Status und Zeitpunkt der letzten Verbindung | Den Namen, den Hostnamen und das Betriebssystem eines Workers |
| Die Reihenfolge der Orte, Änderungen an dieser Reihenfolge sowie den Worker und die ID jedes Orts | Den Checkout oder Ordner hinter der ID. Für jeden Workspace sendet der Worker der App über den verschlüsselten Kanal eine eigene Orts-ID. |
| Dass ein Workspace einen angehefteten Ordner hat und auf welchem Worker | Den Pfad dieses Ordners |
| Ihre Kontoeinstellungen und welcher Ihrer Clients aktiv ist | Ihren Tokenverbrauch und Ihre Kosten |
| Wann ein Client den Hub auffordert, auf Ihren anderen Geräten eine Erinnerung an die Einrichtung zu schließen | Welche Dateien auf einem Worker repariert werden müssen |
| Metadaten eingehender Webhooks (Ziel-Worker, Ereignis-ID, Zeitstempel und Größe des Chiffretexts) sowie welcher Worker eine Messaging-Listener-Lease hält | Nutzdaten von Sealed-Mailbox-Webhooks, den Text von Web-Push-Benachrichtigungen sowie Token, Ziele und Allowlists von Messaging-Kanälen |
| Den Zeitpunkt und die Größe jeder verschlüsselten Nachricht | Den Inhalt verschlüsselter Nachrichten |
| Nichts über Ihre Suchanfragen oder lokalen Indexdateien | Ihre Suchanfragen, Suchergebnisse und lokalen Suchindizes auf dem Worker |

### Wie LeapMux die Titel von Workspaces schützt {#how-leapmux-protects-workspace-titles}

Jeder Ihrer Rechner speichert die Titel aller Ihrer Workspaces und das vollständige [gemeinsame Gedächtnis](/docs/workspace/shared-memory/). Der Hub speichert weder die Titel noch das Gedächtnis. Er leitet nur Änderungen weiter: Der Rechner, der eine Änderung vornimmt, verschlüsselt sie für Ihre anderen Rechner, und nur diese können sie entschlüsseln. Der Hub löscht die verschlüsselte Änderung, wenn jeder Rechner sie hat oder wenn sie {{< duration account-store-retention >}} alt ist. Eine Änderung, die keiner der derzeit registrierten Rechner hat, speichert der Hub länger, weil ein Rechner, der sich später wieder verbindet, sie noch benötigen kann.

Diese Verschlüsselung schützt die Titel und das Gedächtnis vor einem Hub, der nur seinen Arbeitsspeicher, seine Datenbank und seinen Datenverkehr liest. Der Schutz hat diese Grenzen:

- **Ein Hub, der gegen Sie arbeitet, kann in Ihrem Namen handeln.** Er kann daher alle Titel und das ganze Gedächtnis lesen, ändern und löschen. Einige dieser Eingriffe hinterlassen keine Spur: eine falsche Zeitangabe, eine falsche Liste gelöschter Workspaces, ein alter Text, der wieder auftaucht, und eine unvollständige Kopie.
- **Ein solcher Hub kann Ihren Rechnern einen falschen Schlüssel geben,** und zwar für einen Rechner, den sie noch nie gesehen haben. Dann kann er lesen, was Ihre Rechner an diesen Rechner senden. Er kann auch einen eigenen Rechner in Ihrem Namen registrieren, der dann alles erhält. Die App kann Sie nicht darauf hinweisen, dass ein Schlüssel falsch ist. Um einen neuen Rechner zu prüfen, vergleichen Sie die Zeile `Key SHA-256` in der Ausgabe von `leapmux daemon worker status` auf diesem Rechner mit der Ausgabe von `leapmux daemon worker cross-worker-pins list` auf einem anderen Rechner.
- **Ein Rechner, den Sie entfernt haben,** behält seine vorhandene Kopie. Spätere Änderungen erhält er nicht.
- **Jeder Rechner speichert alles.** Einen Chat speichert LeapMux nur auf dem Rechner seines Agents und einen [Nebenchat](/docs/agents/side-chats/#find-a-side-chat-again) mit dem von Ihnen markierten Text nur auf dem Rechner des Agents, der die erste Frage des Nebenchats beantwortet hat. Die Titel und das Gedächtnis speichert es dagegen auf allen Ihren Rechnern. Die Option, mit der ein Worker [Zugriffe von Ihren anderen Workern ablehnt](/docs/self-hosting/managing-workers/#refuse-your-other-workers), ändert daran nichts.

### Lokale Suchindizes auf einem Worker {#local-search-indexes-on-a-worker}

Jeder Worker führt zwei lokale, verwerfbare SQLite-Indexdateien in seinem Datenverzeichnis mit den Dateiberechtigungen `0600`: `search.db` (Chats und Artefakte) und `search-code.db` (Workspace-Code). Das gemeinsame Gedächtnis, Kommentarentwürfe und Automatisierungen werden direkt auf jedem Worker durchsucht, ohne dass ihre Inhalte in `search.db` geschrieben werden. Der Hub erhält niemals Suchanfragen, Ergebnisse oder Indexinhalte im Klartext; jeder Such-RPC läuft über den Ende-zu-Ende-verschlüsselten Kanal zwischen der App oder CLI und dem jeweiligen Worker.

- **Physische Löschung:** Wenn Sie einen Chat oder ein Artefakt löschen oder endgültig entfernen oder **Clear Search Data…** ausführen, löscht der Worker die indizierten Zeilen, leert die Vokabulartabellen, optimiert den FTS5-Index und führt einen WAL-Checkpoint durch, damit gelöschte Bytes nicht in `search.db` oder `search.db-wal` verbleiben.
- **Zurücksetzen bei Besitzerwechsel:** Wenn ein Worker erneut für ein anderes Konto registriert wird, erkennt der Worker den Besitzerwechsel, entfernt beide lokalen Indexdateien und baut sie für den neuen Besitzer neu auf.

## Wovor die Verschlüsselung Sie nicht schützt {#what-the-encryption-does-not-protect-you-from}

Der Worker kann nicht prüfen, wer einen Kanal öffnet. Der Hub meldet Sie an und teilt dem Worker mit, wer Sie sind. Die Verschlüsselung bietet daher keinen Schutz vor Folgendem:

- **Ein kompromittierter oder bösartiger Hub.** Er kann in Ihrem Namen einen eigenen Kanal zu Ihrem Worker öffnen und dann Dateien lesen und Befehle ausführen. Er kann auch veränderten Code an Ihren Webbrowser senden.
- **Ein Administrator des Hubs.** Ein Administrator kann Ihr Passwort zurücksetzen und sich in Ihrem Namen anmelden oder ein Token für Ihr Konto ausstellen.
- **Ihr Anmeldeanbieter.** Wer Ihr Konto bei GitHub, Google oder einem anderen verknüpften Anbieter kontrolliert, kann sich in Ihrem Namen anmelden.
- **Gestohlene Sitzungen oder Zugangsdaten.** Wer das Sitzungs-Cookie Ihres Browsers oder die Datei mit den Zugangsdaten des Befehls `leapmux` kopiert, kann in Ihrem Namen handeln, bis Sie [diesen Zugriff beenden](/docs/security/end-access/).
- **Personen mit Zugang zum Rechner des Workers.** Der Worker speichert Ihre Unterhaltungen und Terminalausgaben in einer [Datei ohne Verschlüsselung](/docs/security/encryption-and-data/#on-a-worker). Diese Datei enthält auch die Titel aller Ihrer Workspaces und das gemeinsame Gedächtnis.

LeapMux Desktop und der Befehl `leapmux` beseitigen eines dieser Risiken. Beide führen den Code aus, den Sie installiert haben. Ein Hub kann ihnen daher keinen veränderten Code senden. Die anderen Risiken bleiben bestehen.

### Was der Schlüssel eines Workers beweist {#what-the-key-of-a-worker-proves}

Jeder Worker hat einen eigenen Schlüssel. Ihre App merkt sich den Schlüssel bei der ersten Verbindung. Wenn der Schlüssel später abweicht, stellt LeapMux keine Verbindung her und bittet Sie, ihn zu prüfen. Die Seite [Ihre Rechner (Worker)](/docs/machines/workers/) zeigt die Schritte.

Der Schlüssel hat Grenzen:

- **Bei der ersten Verbindung** hat LeapMux keinen früheren Schlüssel zum Vergleichen. LeapMux akzeptiert den Schlüssel, den der Hub bekannt gibt. Ein kompromittierter Hub kann daher einen falschen Schlüssel liefern. Vergleichen Sie zur Prüfung den SHA-256-Wert unter **Preferences → Advanced → Trusted Worker keys** mit der Zeile `Key SHA-256` von `leapmux daemon worker status` auf dem Rechner. Die Seite [Ihre Rechner (Worker)](/docs/machines/workers/#when-the-key-of-a-machine-changed) enthält den Befehl für jede Art von Rechner.
- **In einem Webbrowser** kommt der Code, der die Schlüssel vergleicht, vom Hub.
- **Ein kompromittierter Hub** kann weiterhin auf dem echten Worker in Ihrem Namen handeln, auch ohne einen anderen Schlüssel.

## Was ein Agent erreichen kann {#what-an-agent-can-reach}

Die [Berechtigungen des Betriebssystems](/docs/getting-started/operating-system-permissions/) gelten für die Programme, mit denen Sie Ihre Agents starten. Unter macOS kann eine Shell oder ein Agent den Festplattenvollzugriff (Full Disk Access) von dem Programm erben, das die Shell oder den Agent startet.

Ein Agent ist ein Programm auf dem Rechner des Workers. Er läuft unter dem Betriebssystemkonto des Workers:

- Er kann jede Datei dieses Kontos lesen und ändern, auch außerhalb der Ordner, die Sie ausgewählt haben. Die [Berechtigungen](/docs/agents/permissions/) bestimmen, wann er Sie vorher fragt.
- Er kann die Zugangsdaten dieses Kontos lesen: SSH-Schlüssel, Git-Token, die Schlüsseldatei des Workers und die gespeicherte Anmeldung des Befehls `leapmux`.
- Er kann die Datenbank des Workers lesen. Diese enthält auch die Titel aller Ihrer Workspaces und das gesamte gemeinsame Gedächtnis, einschließlich der Einträge, die Ihre Agents auf anderen Rechnern gespeichert haben.
- Er kann zu `root` werden, wenn dieses Konto `sudo` ohne Passwort verwenden kann oder zur Gruppe `docker` gehört.
- Im [Solo-Modus](#solo-mode) kann er sich außerdem ohne Anmeldung mit dem lokalen Socket von LeapMux verbinden und ist dann ein Administrator.

Nur das Betriebssystem kann das verhindern. Führen Sie den Worker unter einem eigenen Konto, in einem Container oder in einer virtuellen Maschine aus.

Das erste Konto eines Cloud-Servers kann `sudo` oft ohne Passwort verwenden. Um ein Konto zu prüfen, führen Sie diese Befehle in seiner Shell aus:

```bash
sudo -k
sudo -n true
```

Der erste Befehl sorgt dafür, dass `sudo` ein zuvor eingegebenes Passwort vergisst. Wenn der zweite Befehl einen Fehler ausgibt, kann dieses Konto `sudo` nicht ohne Passwort verwenden. Wenn er nichts ausgibt, ist es möglich. Verwenden Sie dann ein anderes Konto für den Worker.

In einem Agent- oder Terminal-Tab benötigt der Befehl `leapmux` keine Anmeldung. Der Worker besitzt ein einziges Delegierungstoken für alle seine Tabs und verwendet es für diese Befehle. Dieses Token handelt für den Besitzer des Workers:

- **Es erreicht** alle Workspaces des Besitzers sowie die Agents, Terminals, Dateien und Browser-Tabs auf **jedem** Worker des Besitzers. Ein Tab kann auch [Artefakte auf einem anderen Worker lesen](/docs/workspace/artifacts/#read-from-another-worker), sie ausblenden und wieder einblenden sowie den Titel oder die Zusammenfassung einer Gruppe ändern.
- **Es kann Folgendes nicht:** den Hub verwalten, das Passwort oder das Profil des Kontos ändern, einen Worker registrieren oder abmelden, Entwicklertools einrichten oder Ihre gewöhnlichen Workspaces erstellen, umbenennen, archivieren oder löschen. Über den Worker **kann** ein Agent den Workspace einer [Automatisierung](/docs/automations/) erstellen, umbenennen und löschen.
- **Es erlaubt keinem Agent, über seine eigenen Berechtigungen zu entscheiden.** Ein Agent kann seine eigenen Anfragen nicht beantworten, seine Berechtigungen nicht ändern und sich selbst keinen Slash-Befehl senden, den sein Anbieter ausführt. Auch ein Terminal, ein Agent oder eine Automatisierung, die er geöffnet oder geändert hat, kann dies auf keinem Worker für ihn tun. Ein Agent kann jedoch für jeden Agent entscheiden, außer für die Agents, die ihn direkt oder über einen anderen Agent geöffnet haben: Er kann die Anfragen eines Agents beantworten, den er geöffnet hat, und dessen Berechtigungen ändern. Dasselbe kann er bei einem Agent tun, den Sie selbst geöffnet haben.
- **Es erlaubt einem Agent, Rollen, Anweisungen, Einstellungen des Gedächtnisses und Startstandards sofort zu ändern – mit nachträglicher Prüfung und Wiederherstellung.** LeapMux genehmigt diese Befehle nicht automatisch; ein Agent im Modus **Smart** fragt daher zuerst nach der Shell-Berechtigung, während ein Agent mit **Bypass permissions** sie sofort anwendet. Jede Änderung erstellt eine Prüfkarte in [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/) (auch wenn das gemeinsame Gedächtnis deaktiviert ist) mit kumulativen Diffs, früheren Versionen, die {{< duration account-store-retention >}} lang wiederherstellbar bleiben, und **Restore** per Klick (einschließlich der Wiederherstellung von Einträgen, die mit einer Rolle gelöscht wurden). Ein Agent kann eine Prüfkarte weder schließen noch zurückstellen.
- **Es erlaubt einem Agent, Automatisierungen sofort zu erstellen oder zu ändern.** Ein Agent kann jede Automatisierung auf Ihren Workern erstellen, bearbeiten, anhalten oder löschen – auch Automatisierungen, die Sie selbst erstellt haben – und einer Automatisierung einen Prüfbefehl oder **Bypass permissions** geben. Ein Prüfbefehl läuft mit Ihrem Betriebssystemkonto und ohne Genehmigungsanfrage, auch wenn ein Agent ihn erstellt hat; eine Prüfung, die `gh` aufruft, verwendet Ihre normale `gh`-Anmeldung auf diesem Rechner. Eine solche Änderung wird wirksam, bevor Sie sie prüfen. Die Liste [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/) zeigt jeden Eintrag **New Automation**, **Changed Automation** und **Deleted Automation** samt früheren Versionen an, damit Sie sehen können, was ein Agent getan hat, und eine frühere Version wiederherstellen können.
- **Eine Automatisierung zum Aufräumen des Gedächtnisses** hat das Recht, `leapmux memory check` und `leapmux memory tidy-next` auszuführen und Einträge über alle Repositorys auf diesem Worker hinweg zu prüfen. Auch ein Agent kann eine solche Automatisierung erstellen. Eine Nachricht eines anderen Agents kann eine laufende Aufräum-Ausführung erreichen, die diese Rechte besitzt.
- **Es erlaubt einem Agent, einen anderen Agent mit weiter reichenden Berechtigungen als seinen eigenen zu öffnen,** zum Beispiel mit **Bypass permissions**. Die Genehmigungsanfrage für den Befehl `leapmux` ist Ihre einzige Gelegenheit, dies abzulehnen. Wählen Sie deshalb keine Berechtigung aus, mit der jeder `leapmux`-Befehl ohne Rückfrage läuft. Für das gemeinsame Gedächtnis benötigen Sie eine solche Berechtigung nicht: Solange es aktiviert ist, genehmigt LeapMux von sich aus einen einfachen `leapmux memory`-Befehl, zum Beispiel `leapmux memory list`. Bei einem Befehl mit einer Pipe, einer Variablen, der Option `--file` oder einem zweiten Befehl sehen Sie weiterhin eine Genehmigungsanfrage. Bei einem Agent auf einem Windows-Rechner sehen Sie jede Anfrage.
- **Es wird ungültig,** wenn der letzte Agent oder das letzte Terminal auf dem Worker geschlossen wird, oder {{< duration access-token >}}, nachdem der Worker es zuletzt erneuert hat. Nachdem Sie diesen Worker abgemeldet haben, erreicht das Token keinen anderen Worker, und niemand kann es erneuern.

Diese Grenzen schützen vor Versehen. Ein bösartiges Programm halten sie nicht auf, denn es kann eine Anmeldung verwenden, die Sie auf dem Rechner gespeichert haben, oder Text in ein Terminal eingeben, das Sie geöffnet haben. Führen Sie `leapmux auth login` mit `admin:`-Berechtigungen daher nicht unter einem Betriebssystemkonto aus, unter dem auch Agents laufen.

Um die Agents Ihrer anderen Worker von einem Rechner fernzuhalten, [deaktivieren Sie deren Zugriff](/docs/self-hosting/managing-workers/#refuse-your-other-workers) auf dem betreffenden Rechner.

Wenn zwei Projekte einander nicht erreichen dürfen, geben Sie jedem ein eigenes LeapMux-Konto und einen eigenen Worker unter einem eigenen Betriebssystemkonto. Zwei Worker eines einzigen Kontos reichen nicht aus, weil jeder davon die Titel und das gemeinsame Gedächtnis beider Projekte speichert.

## Solo-Modus {#solo-mode}

Im Solo-Modus laufen der Hub und ein Worker auf Ihrem Computer, und ein einziges Konto mit dem Namen `solo` besitzt alles.

- **Programme Ihres Betriebssystemkontos benötigen keine Anmeldung.** Diese Programme verbinden sich über einen lokalen Socket, und LeapMux prüft, ob die Gegenseite unter demselben Konto läuft. Jedes dieser Programme ist ein vollwertiger Administrator von LeapMux.
- **Niemand kann LeapMux Desktop über das Netzwerk erreichen,** bis Sie unter **Preferences → Administration → Network Access** eine Adresse hinzufügen. `leapmux up` lauscht auf `127.0.0.1:4327`. Diese Adresse können nur Programme auf demselben Computer erreichen.
- **Ein Webbrowser benötigt immer das Passwort.** Das gilt auch auf demselben Computer.

{{< callout type="warning" >}}
Solange das Konto `solo` kein Passwort hat, können alle, die den Port erreichen, das Passwort festlegen und Ihre LeapMux-Instanz übernehmen. Legen Sie das Passwort fest, bevor Sie eine Adresse hinzufügen, die andere Computer erreichen können.

Eine Webseite, die Sie öffnen, kann dies nicht ausnutzen: Solange das Konto kein Passwort hat, antwortet LeapMux nur unter `localhost`, unter einer IP-Adresse und unter den Adressen, die Sie konfiguriert haben.
{{< /callout >}}

Wenn eine andere Person das Passwort zuerst festgelegt hat, ersetzen Sie es auf dem Computer, auf dem LeapMux läuft. Dadurch wird jeder Browser abgemeldet. Öffnen Sie in LeapMux Desktop **Preferences → Account** und klicken Sie auf **Change Password**. Bei `leapmux up` verwenden Sie [`leapmux recover reset-password solo`](/docs/self-hosting/recover/#reset-a-password).

In den Modi `hub` und `dev` gewährt der lokale Socket keinen solchen Zugriff. Dort müssen sich alle anmelden.

## Rechner über SSH {#machines-over-ssh}

Wenn Sie [einen Rechner über SSH hinzufügen](/docs/machines/ssh-hosts/), führt ein Worker, der Ihnen gehört, das Programm `ssh` aus und startet LeapMux auf dem anderen Rechner. Dieser Worker ist das Gateway. Der Hub führt `ssh` nie aus und erhält nie Ihre Liste der SSH-Rechner, Ihre Schlüssel oder Ihre SSH-Konfiguration.

LeapMux prüft zwei Identitäten, und keine ersetzt die andere:

- **Der SSH-Host-Schlüssel** beweist, dass das Gateway mit dem richtigen Rechner kommuniziert. OpenSSH prüft ihn anhand von `known_hosts`. LeapMux zeigt Ihnen einen neuen Schlüssel zuerst an und lehnt einen geänderten Schlüssel ab. Die SSH-Konfiguration des Gateway-Kontos kann diese Prüfung ausschalten. Siehe [Host-Schlüssel](/docs/machines/ssh-options/#host-keys).
- **Der Schlüssel des Workers** beweist, dass Ihre App über den Hub mit dem richtigen Worker kommuniziert.

Ein Gateway bringt ein zusätzliches Risiko mit sich. Ein kompromittierter Hub kann in Ihrem Namen handeln. Er kann Ihr Gateway daher auch auffordern, mit den SSH-Schlüsseln seines Kontos Verbindungen zu anderen Rechnern aufzubauen. LeapMux selbst akzeptiert keine SSH-Option, die einen Befehl ausführt, und leitet Ihren SSH-Agent nicht weiter, es sei denn, Sie schalten das ein. OpenSSH liest jedoch weiterhin die Datei `~/.ssh/config` des Kontos, und diese Datei kann Befehle ausführen, zum Beispiel mit `ProxyCommand`.

Schalten Sie das Gateway auf einem Worker, der sich mit keinem anderen Rechner verbindet, mit `--ssh-enabled=false` aus. Siehe [SSH-Verbindungen steuern](/docs/self-hosting/managing-workers/#control-ssh-connections).

## Inhalte, die nicht von Ihnen stammen {#content-that-you-did-not-write}

- **Git-Repositorys.** Git kann Programme ausführen, die in der Datei `.git/config` eines Repositorys festgelegt sind. Wenn LeapMux ein Repository liest, schaltet es den Dateisystemmonitor und die externen Diff-Programme aus. Filter schaltet es nicht aus, und Agents und Terminals führen Git ohne diesen Schutz aus. Öffnen Sie daher keinen Repository-Ordner, den Sie als Archivdatei von jemandem erhalten haben, dem Sie nicht vertrauen. Ein normales `git clone` kopiert diese Datei nicht.
- **HTML-Artefakte.** LeapMux zeigt ein HTML-Artefakt ohne dessen Skripte an. Wenn Sie auf **Run Preview** klicken, läuft das Skript isoliert, ohne Zugriff auf das Netzwerk, Ihre Dateien oder LeapMux. Die Seite [Artefakte](/docs/workspace/artifacts/) beschreibt die Vorschau.
- **Das gemeinsame Gedächtnis.** Ein Agent, der einem fremden Text folgt, zum Beispiel einem Issue oder einer Webseite, kann diesen Text als Eintrag speichern, und andere Agents lesen ihn dann. Weitreichende Änderungen (zum Beispiel an Einträgen unter **You**, **Role** oder mit **Confirmed**) erstellen eine Prüfkarte in [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/). Die Ebenen des Gedächtnisses schirmen Ihre Agents nicht voneinander ab: Ein Agent, der Befehle ausführen kann, kann auch die Einträge eines anderen Repositorys lesen und ändern. Jeder Eintrag zeigt, welcher Agent ihn geschrieben hat, und jede Änderung lässt sich {{< duration account-store-retention >}} lang rückgängig machen oder wiederherstellen. Siehe [Prüfen, was Agents ändern](/docs/workspace/shared-memory/#review-what-agents-change).
- **Repository-Rollen (`.leapmux/conf/roles.yaml`).**
  - Eine Rolle in `.leapmux/conf/roles.yaml` kann einen Agent mit **Bypass permissions** starten, auch wenn jemand anderes die Datei geschrieben hat. LeapMux bittet nicht um eine zusätzliche Bestätigung.
  - Der Launcher zeigt die Berechtigungen vor dem Start an, und `leapmux role get` gibt sie aus. `leapmux agent open --role <role>` gibt seinen Hinweis erst aus, nachdem der Agent gestartet ist; Starts über `leapmux workspace apply`, einen Fork oder eine Automatisierung geben keinen Hinweis aus.
  - Ein Agent kann `.leapmux/conf/roles.yaml` schreiben und anschließend einen anderen Agent mit einer Rolle aus dieser Datei starten. Die Genehmigungsanfrage für diesen Befehl zeigt den Namen der Rolle, nicht deren Berechtigungen.
- **Automatisierungen.** Die Ausgabe eines Prüfbefehls und der Text von **Run Now with Text…** erreichen den Agent als Daten gekennzeichnet. Diese Kennzeichnung schützt den Agent nicht vor einer Anweisung, die in nicht vertrauenswürdigem Text versteckt ist. Eine Prüfung darf daher keinen Text von Fremden ausgeben. Siehe [Prüfungen und Bedingungen](/docs/automations/checks/).
- **Webseiten und persistente Profile.** Ein Browser-Tab läuft auf dem Rechner des Workers und erreicht das Netzwerk dieses Rechners. Wenn Sie sich dort anmelden, kann ein Agent lesen, was Sie senden, auch [das Passwort](/docs/workspace/browser/#sign-in-for-an-agent). Ein Agent kann einen Browser-Tab mit einem persistenten Profil erst beobachten oder steuern, wenn Sie ihm die Kontrolle übergeben; nachdem Sie den Tab zurückgegeben haben, kann der Agent auf die Seiten und Cookies dieses Profils zugreifen, bis Sie die Kontrolle wieder übernehmen oder den Tab schließen.
- **Externe Benachrichtigungsintegrationen.** Wenn Sie **Web Push** auf einem Gerät abonnieren, sendet jeder abonnierte Worker nach RFC 8291 verschlüsselte Push-Nutzdaten direkt an den Push-Endpunkt Ihres Browseranbieters; der Hub sieht den Text der Benachrichtigung nicht. Wenn Sie einen **Messaging channel** für Slack, Discord oder Telegram aktivieren, sendet jeder online befindliche Worker seine eigenen konfigurierten Benachrichtigungstitel, Zusammenfassungen sowie Genehmigungsanfragen und Fragen, die kein Secret verlangen, direkt über HTTPS REST an diese externe Plattform, während der einzelne aktive Listener-Worker eingehende Antworten von Benutzer-IDs aus der Allowlist auf dieser Plattform entgegennimmt und an den Worker weiterleitet, dem die Anfrage gehört. Anfragen, die ein Secret verlangen, enthalten niemals Genehmigungsschaltflächen und senden nur einen Link.

## Verwandte Seiten {#related}

- Die Seite [Anmeldung und erhöhte Berechtigung](/docs/security/authentication/) enthält die Gültigkeitsdauer aller Zugangsdaten und die Checkliste für Administratoren.
- Die Seite [Verschlüsselung und Daten](/docs/security/encryption-and-data/) führt auf, wo jedes Secret gespeichert ist.
- Die Seite [Kryptografie](/docs/security/cryptography/) spezifiziert den Handshake und seine Grenzwerte.
