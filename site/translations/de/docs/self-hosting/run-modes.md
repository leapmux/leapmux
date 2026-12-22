---
title: "Ausführungsmodi"
description: "Vergleichen Sie die vier Modi des Befehls leapmux, hub, worker, solo und dev: was jeder ausführt, wer sich anmelden muss und welche Funktionen er bietet."
type: docs
weight: 2
source_blob: 39f1809fd9f09db756f4a5e34b53972d253604bf
---

Der Befehl `leapmux` hat vier Modi. Der Modus entscheidet, welche Teile von LeapMux auf einem Rechner laufen und wer sich anmelden muss. Diese Seite vergleicht die Modi für die Person, die einen Server betreibt.

Wenn Sie nur wissen möchten, wie Sie LeapMux für sich selbst ausführen, lesen Sie stattdessen die Seite [Ein Setup wählen](/docs/getting-started/choose-a-setup/).

## Die vier Modi {#the-four-modes}

| Modus | Was läuft | Verwendung |
| --- | --- | --- |
| `hub` | Der Server, an dem sich Personen anmelden, ohne Agents | Ein Team oder Ihre eigenen Rechner hinter Firewalls |
| `worker` | Das Programm, das Agents und Terminals ausführt, verbunden mit einem Hub | Jeder Rechner, auf dem Ihr Code liegt |
| `solo` | Ein Hub und ein Worker in einem Programm, für eine Person | Ihr eigener Computer |
| `dev` | Ein Hub und ein Worker in einem Programm, mit Konten | Ein Test oder ein Container für alles |

Starten Sie einen Modus mit `leapmux daemon <mode> start`, zum Beispiel:

```bash
leapmux daemon hub start
```

`leapmux up` und `leapmux down` sind Kurzformen von `leapmux daemon solo start` und `leapmux daemon solo stop`. LeapMux läuft dann als [Hintergrunddienst](/docs/self-hosting/services/). [In einem Container](/docs/self-hosting/containers/) legt die Variable `LEAPMUX_MODE` den Modus fest.

{{< callout type="warning" >}}
Ein neuer Hub im Modus `hub` oder `dev` gehört der ersten Person, die ihn öffnet. Beide Modi nehmen außerdem standardmäßig in jedem Netzwerk des Rechners Verbindungen an. [Erstellen Sie den Administrator](/docs/self-hosting/recover/#create-the-first-administrator), bevor Sie den Hub starten.
{{< /callout >}}

## Netzwerk und Anmeldung {#network-and-sign-in}

| | `hub` | `worker` | `solo` | `dev` |
| --- | --- | --- | --- | --- |
| Listen-Adresse | `:4327`, jedes Netzwerk | Keine | `127.0.0.1:4327`, nur dieser Computer | `:4327`, jedes Netzwerk |
| Anmeldung in einem Webbrowser | Ein Konto | | Das Passwort des Kontos `solo`, das Sie beim ersten Besuch festlegen | Ein Konto |
| Anmeldung auf demselben Computer über den lokalen Socket | Ein Konto | | Keine | Ein Konto |
| Eine Adresse ohne Neustart hinzufügen | Nein | | Ja, unter **Network Access** | Nein |

Nur das Betriebssystemkonto, unter dem LeapMux läuft, kann den lokalen Socket von `solo` verwenden. LeapMux Desktop verwendet im Solo-Modus diesen Socket und öffnet standardmäßig keinen Netzwerkport. Wie Sie eine `solo`-Instanz von einem anderen Gerät aus erreichen, beschreibt die Seite [Ein Smartphone oder einen anderen Computer verwenden](/docs/machines/phone-and-other-devices/).

## Funktionen jedes Modus {#features-of-each-mode}

| | `hub` | `solo` | `dev` |
| --- | --- | --- | --- |
| Eigener Worker, ohne Registrierung | Nein | Ja | Ja |
| [Weitere Worker](/docs/machines/outbound-worker/) können sich verbinden | Ja | Ja | Ja |
| Mehrere Konten | Ja | Nein | Ja |
| Neue Personen können sich selbst registrieren | Standardmäßig deaktiviert | Nein | Standardmäßig aktiviert |
| [Passkeys](/docs/security/authentication/) und [Anmeldeanbieter](/docs/self-hosting/sign-in-providers/) | Ja | Nein | Ja |
| E-Mail, Kontowiederherstellung und Schutz vor Bots | Ja | Nein | Ja |
| [Zugriff für Apps](/docs/self-hosting/app-authorization/) | Ja | Ja | Ja |
| [PostgreSQL, MySQL und andere Datenbanken](/docs/self-hosting/configuration/) | Ja | Ja | Ja |

Verwenden Sie für mehrere Personen `hub` und führen Sie die Worker auf anderen Rechnern aus. Im Modus `dev` laufen die Agents unter demselben Betriebssystemkonto wie der Hub und können deshalb dessen Datenbank und Schlüssel lesen.

## Dateien jedes Modus {#files-of-each-mode}

Jeder Modus hat eine eigene Konfigurationsdatei und ein eigenes Datenverzeichnis:

```text
~/.config/leapmux/<mode>/<mode>.yaml
~/.local/share/leapmux/<mode>/
```

- Die Konfigurationsdatei ist optional. Die Seite [Konfiguration](/docs/self-hosting/configuration/) erklärt sie.
- Bei `solo` und `dev` enthält das Datenverzeichnis die Verzeichnisse `hub/` und `worker/`. Lassen Sie beide zusammen, wenn Sie die Daten kopieren oder verschieben.
- Ein Datenverzeichnis gehört zu einem einzigen Modus. Sie können `hub` nicht mit den Daten von `solo` starten, und kein Befehl konvertiert die Daten.

Die [CLI-Referenz](/docs/reference/cli-reference/) führt jeden Pfad auf, auch für Windows.

## Verwandte Seiten {#related}

- [Einen Hub auf Ihrem Server betreiben](/docs/guides/host-a-hub/): Richten Sie `hub` und zwei Worker von Anfang bis Ende ein.
- [Als Dienst ausführen](/docs/self-hosting/services/): Start, Status, Logs und Einstellungen eines Modus.
- [Konfigurationsreferenz](/docs/self-hosting/configuration-reference/): alle Optionen jedes Modus.
- [`leapmux daemon`](/docs/reference/commands/daemon/): alle Befehle und Optionen jedes Modus.
