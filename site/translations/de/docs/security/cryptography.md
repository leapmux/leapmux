---
title: "Kryptografie"
description: "Für Prüfer: der Post-Quanten-Handshake Noise_NK zwischen App und Worker, Algorithmen, Grenzwerte und die Verschlüsselung übertragener Änderungen."
type: docs
weight: 5
llms_full: false
source_blob: 6b1abdf4c0a0e7c087d3628473d34a0cde602129
---

Diese Seite spezifiziert den verschlüsselten Kanal zwischen einem Client und einem Worker sowie die Verschlüsselung der [Änderungen, die ein Worker an die anderen sendet](#a-change-on-its-way). Sie richtet sich an Personen, die das Protokoll prüfen. Wenn Sie wissen möchten, was der Kanal in der Praxis schützt, lesen Sie zuerst die Seite [Vertrauensmodell](/docs/security/trust-model/).

Ein Client ist ein Browser, LeapMux Desktop, der Befehl `leapmux` oder ein anderer Worker. Der Client ist der Initiator, und der Worker ist der Responder.

## Der Handshake {#the-handshake}

LeapMux verwendet einen hybriden Post-Quanten-Handshake nach `Noise_NK`. `NK` bedeutet, dass der Initiator anonym ist und den statischen Schlüssel des Responders kennt. Wer den Datenverkehr nur aufzeichnet, muss sowohl P-521 als auch ML-KEM-1024 brechen, um ihn zu lesen.

```mermaid
sequenceDiagram
    participant C as Client
    participant H as Hub (Relay)
    participant W as Worker

    C->>H: 1. Öffentliche Schlüssel und Modus des Workers abfragen
    H-->>C: Schlüssel (P-521, ML-KEM-1024, SLH-DSA) und Modus
    Note over C: Schlüssel mit den gespeicherten vergleichen
    C->>H: 2. OpenChannel (Modus, Nachricht 1)
    Note over H: Aufrufer authentifizieren
    H->>W: Benutzer-ID des Aufrufers, Nachricht 1
    W-->>H: Modus, signierte Nachricht 2
    H-->>C: Benutzer-ID, Nachricht 2
    Note over C,W: Beide Seiten besitzen die Sitzungsschlüssel
    C->>W: 3. Verschlüsselter Ping über den WebSocket
    W-->>C: Verschlüsselter Pong
    Note over C: Beim ersten Kontakt die Schlüssel des Workers speichern
```

Die Schritte 1 und 2 sind Aufrufe an den Hub über HTTPS. Danach läuft der Kanal über den WebSocket `/ws/channel`. Der Client verwendet den Kanal erst, wenn der Ping erfolgreich war. Der Ping beweist, dass der Worker die passenden Schlüssel besitzt.

### Algorithmen {#algorithms}

| Zweck | Klassisch | Post-Quanten |
| --- | --- | --- |
| Schlüsselaustausch mit Forward Secrecy | P-521-ECDH, ephemere Schlüssel | ML-KEM-1024 (FIPS 203), ephemerer Schlüssel |
| Authentifizierung des Workers | P-521-Austausch mit dem statischen Schlüssel des Workers (`es`) | Kapselung für den statischen ML-KEM-1024-Schlüssel des Workers und eine Signatur mit SLH-DSA-SHAKE-256f (FIPS 205) über den Handshake-Hash |
| Verschlüsselung der Nachrichten | ChaCha20-Poly1305 | |
| Hash und Schlüsselableitung | BLAKE2b | |

Die Bezeichnung der Suite lautet `Noise_NKhfs+skem+sig_P521+MLKEM1024+SLHDSASHAKE256f_ChaChaPoly_BLAKE2b`. Der Handshake mischt zwei P-521-Secrets und zwei ML-KEM-Secrets in die Sitzungsschlüssel. Die Eingabe aus P-521 ist die unverarbeitete gemeinsame x-Koordinate (66 Byte).

### Was das Transkript abdeckt {#what-the-transcript-covers}

Der Handshake-Hash umfasst die folgenden Werte. Wenn sich einer davon ändert, schlägt der Handshake daher fehl:

- Die Bezeichnung der Suite
- Ein Prolog mit der Modus-ID und der exakten Worker-ID
- Die drei statischen öffentlichen Schlüssel des Workers
- Jede Handshake-Nachricht

Der Worker signiert diesen Hash in einer eigenen Signaturdomäne. Der Client prüft die Signatur, bevor er die Sitzung verwendet. Jeder spätere Frame authentifiziert seine Kanal-ID und seine Flags.

### Was ein Frame verrät {#what-a-frame-shows}

Der Hub liest zwei Teile jedes Frames: die Kanal-ID und ein Flag, das die Teile einer aufgeteilten Nachricht kennzeichnet. Er benötigt sie, um den Frame weiterzuleiten und die Größe einer Nachricht zu begrenzen.

Die Korrelations-ID, die eine Anfrage mit ihrer Antwort verbindet, liegt im verschlüsselten Teil. Der Hub kann deshalb nicht erkennen, welche Antwort zu welcher Anfrage gehört. Die Größe und den Zeitpunkt jedes Frames sieht er weiterhin.

### Modus {#mode}

`post-quantum` ist der einzige Modus und zugleich der Standard. Der Client sendet die Modus-ID in den ersten vier Byte von Nachricht 1 (Big-Endian), und der Worker muss dieselbe ID zurückgeben. Eine fehlende, unbekannte oder abweichende ID beendet den Handshake. Es gibt keinen Rückfall auf einen schwächeren Modus.

Die Einstellung heißt `encryption_mode`, auf der Befehlszeile `--encryption-mode`. Als andere Schreibweisen sind `pq` und `post_quantum` zulässig. Jeder andere Wert verhindert den Start.

### Die Identität des Aufrufers {#the-identity-of-the-caller}

Der Handshake authentifiziert den Client nicht. Der Hub authentifiziert den Aufrufer und teilt dem Worker dessen Benutzer-ID und Berechtigungen mit. Der Worker führt jede Anfrage auf dem Kanal mit dieser Identität aus. Deshalb [schützt die Verschlüsselung Sie nicht vor einem kompromittierten Hub](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from).

## Grenzwerte eines Kanals {#limits-of-a-channel}

| Eigenschaft | Wert | Wirkung |
| --- | --- | --- |
| Nachrichtenbytes in einem Frame | 65.511 Byte | LeapMux teilt eine größere Nachricht auf mehrere Frames auf. |
| Nachrichten mit einem Schlüssel, weicher Grenzwert | 2³¹ − 1 | Der Client ersetzt den Schlüssel. |
| Nachrichten mit einem Schlüssel, harter Grenzwert | 2³² − 1 | Verschlüsselung und Entschlüsselung schlagen fehl. |
| Alter eines Schlüssels | 1 Stunde | Der Client ersetzt den Schlüssel. |
| Alter eines Schlüssels, harter Grenzwert | 70 Minuten | Der Client schließt den Kanal und beginnt einen neuen Handshake. |
| Kürzeste Zeit zwischen zwei Schlüsselwechseln | 50 Minuten | Der Worker lehnt eine Anfrage vor Ablauf dieser Zeit ab, es sei denn, der weiche Grenzwert für Nachrichten ist erreicht. |
| Ein Frame, der sich nicht entschlüsseln lässt | | Die Seite der Verbindung, die dies feststellt, schließt den Kanal. |
| Eine Nachricht | Standardmäßig 16 MiB, höchstens 64 MiB (`max_message_size_bytes`), zuzüglich 64 KiB für den Envelope | Der Hub setzt diese Größe ohne Entschlüsselung durch. |

Der Hub lässt für jeden Kanal und jede Richtung nur eine aufgeteilte Nachricht gleichzeitig zu. Ein Worker lehnt eine bereits verwendete Kanal-ID ab, bevor er eine aufwendige Post-Quanten-Operation ausführt.

## Den Schlüssel eines aktiven Kanals ersetzen {#replacing-the-key-of-a-live-channel}

Der Client ersetzt den Schlüssel, ohne den Kanal zu schließen. Chats, Terminals und Tunnel laufen daher weiter.

- Jeder Wechsel mischt drei neue Secrets in den aktuellen Schlüssel: einen P-521-Austausch zwischen zwei ephemeren Schlüsseln, eine Kapselung für den statischen ML-KEM-1024-Schlüssel des Workers und einen ephemeren ML-KEM-1024-Austausch.
- Jede Richtung leitet ihren nächsten Schlüssel mit zwei HKDF-Schritten ab.
- Der Empfänger behält den vorherigen Schlüssel 10 Sekunden lang, für Frames, die noch unterwegs sind.
- Der aktuelle Schlüssel authentifiziert den Wechsel. Wer nur den aktuellen Schlüssel erfährt und mithört, kann den nächsten Schlüssel nicht berechnen. Wer den aktuellen Schlüssel erfährt und auch den Datenverkehr verändern kann, kann einen Wechsel fälschen.

Ein Client prüft das Alter des Schlüssels während der Nutzung, während der Kanal inaktiv ist und nachdem der Computer aus dem Ruhezustand erwacht ist. Unabhängig vom Schlüsselwechsel [schließt sich der Kanal](/docs/security/end-access/), wenn die Zugangsdaten ihre Gültigkeit verlieren.

## Änderungen auf dem Weg zu anderen Workern {#a-change-on-its-way}

Jeder Worker eines Benutzers speichert die Titel der Workspaces und das [gemeinsame Gedächtnis](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles). Wenn ein Worker einen Titel oder das Gedächtnis ändert, verschlüsselt er die Änderung, und der Hub speichert sie, bis jeder andere Worker sie gelesen hat, normalerweise aber höchstens {{< duration account-store-retention >}} lang. Zwischen diesen Workern besteht kein Kanal. Diese Verschlüsselung hat deshalb ein eigenes Format, das aus zwei Teilen besteht:

- **`LMXC`** enthält die Änderung oder eine Seite einer vollständigen Kopie für einen Worker, der auf eine solche Kopie wartet.
- **`LMXS`** enthält den Schlüssel eines `LMXC` für einen einzelnen Worker. Der schreibende Worker erstellt für jeden Worker des Benutzers ein eigenes.

| | `LMXC` | `LMXS` |
| --- | --- | --- |
| Header | `LMXC` und die Version 1 | `LMXS`, die Version 1, ein ephemerer P-521-Schlüssel und ein ML-KEM-1024-Chiffrat |
| Verschlüsselung | ChaCha20-Poly1305 mit einem zufälligen Schlüssel von 32 Byte, der eine einzige Änderung oder eine einzige Kopie verschlüsselt | ChaCha20-Poly1305 mit einem Schlüssel, den HKDF (BLAKE2b) aus dem P-521-Secret und dem ML-KEM-Secret ableitet |
| Nonce | 8 Nullbytes und die Nummer der Seite. Bei einer Änderung ist diese Nummer 0. | 12 Nullbytes, weil jeder Schlüssel nur einen einzigen Text verschlüsselt |
| Zusätzliche authentifizierte Daten (Associated Data) | Der Header, die Benutzer-ID, der Zweck, die ID der Änderung oder der Kopie und die Nummer der Seite | Der Header, der SHA-256-Digest der öffentlichen Schlüssel des Empfängers, dessen Worker-ID, der Zweck und die ID der Änderung oder der Kopie |
| Größe | Die kleinste passende Zweierpotenz von 1 KiB bis 2 MiB. Nullen füllen den Rest. | Immer 1.754 Byte |

Der Zweck ist `account-change` oder `account-copy`. Eine Seite einer Kopie lässt sich daher nie als Änderung entschlüsseln. Die Größe eines `LMXC` verrät dem Hub nur eine Größenklasse.

Diese Verschlüsselung bietet in drei Punkten weniger Schutz als der Kanal:

- **Beim ersten Kontakt gibt es keinen Nachweis.** Ein Worker akzeptiert den Schlüssel eines anderen Workers beim ersten Kontakt so, wie der Hub ihn bekannt gibt. Ein Client, der einen Kanal öffnet, erhält vom Besitzer des Schlüssels immerhin eine Signatur und eine Antwort auf seinen Ping.
- **Es gibt keine Forward Secrecy.** Wer den Datenverkehr oder eine Sicherung des Hubs aufbewahrt und später die Datei `credentials.json` eines Workers erhält, kann jede Änderung und jede Kopie lesen, die für diesen Worker verschlüsselt wurde.
- **Nichts beweist, welcher Worker eine Änderung geschrieben hat.** Wer die Hub-Zugangsdaten eines Workers hat, aber nicht dessen private Schlüssel, kann die verschlüsselten Änderungen und deren IDs abrufen, aber nicht deren Inhalt lesen. Außerdem kann ein solcher Angreifer Änderungen schreiben, die kein Worker entschlüsseln kann, Kopien senden, die kein Worker verwenden kann, und die Worker zwingen, die Reihenfolge der Änderungen neu aufzubauen.

## Die Schlüssel eines Workers {#the-keys-of-a-worker}

`leapmux daemon worker register` erstellt die drei statischen Schlüsselpaare auf dem Rechner des Workers. LeapMux sendet die privaten Schlüssel nicht an einen anderen Rechner. Sie liegen unverschlüsselt in [`credentials.json`](/docs/security/encryption-and-data/#on-a-worker).

Der Hub bindet die öffentlichen Schlüssel dauerhaft an die Worker-ID und lehnt eine Verbindung mit anderen Schlüsseln ab. Ein Worker kann seine Schlüssel daher nicht ändern. Neue Schlüssel erfordern eine neue Registrierung, und dabei entsteht eine neue Worker-ID.

Gestohlene Hub-Zugangsdaten eines Workers reichen ohne die privaten Schlüssel nicht aus, um einen Handshake zu beantworten. Schützen Sie die Datei trotzdem, denn diese Zugangsdaten ermöglichen die folgenden Aktionen:

- Delegierungstoken abrufen, die für den Besitzer des Workers handeln, und diese Token ungültig machen.
- Die aktive Verbindung des Workers ersetzen. Dadurch geht der Worker offline.
- Den Worker abmelden.
- Die IDs der Tabs des Workers lesen und diese Tabs entfernen.
- Die [Übertragung der Änderungen](#a-change-on-its-way) zwischen den Workern des Benutzers stören.

Wenn eine Registrierung abbricht, kann der Worker sie später abschließen. Dafür muss er eine Challenge mit seinem privaten Schlüssel signieren. Danach erhält er neue Hub-Zugangsdaten.

### Format des öffentlichen Schlüssels {#format-of-the-public-key}

Der vollständige öffentliche Schlüssel ist der hexadezimale Text dieser Teile in Kleinbuchstaben, in dieser Reihenfolge:

| Teil | Größe |
| --- | --- |
| P-521-Punkt, unkomprimiert (SEC 1) | 133 Byte |
| ML-KEM-1024-Kapselungsschlüssel | 1.568 Byte |
| Öffentlicher Schlüssel für SLH-DSA-SHAKE-256f | 64 Byte |

Die Kurzform ist der SHA-256-Digest dieser Bytes, dargestellt als 64 hexadezimale Ziffern. `leapmux daemon worker status` zeigt den Digest in der Zeile `Key SHA-256`. Das Log des Workers zeigt beide Formen im Eintrag `worker initialized`, und zwar als `public_key_hex` und `key_sha256`.

### Wo Clients die Schlüssel speichern {#where-clients-remember-the-keys}

Ein Client vertraut den Schlüsseln eines Workers beim ersten Kontakt, nachdem die Signatur und der Ping erfolgreich waren, und speichert sie. Dieses Verfahren heißt „Trust on First Use“ (TOFU, Vertrauen bei der ersten Verwendung). Zu diesem Zeitpunkt gibt nur der Hub an, dass die Schlüssel zum Worker gehören, und der Client kann das nicht prüfen. Später stellt der Client keine Verbindung her, wenn die Schlüssel abweichen.

| Client | Speicherort | Was bei einem anderen Schlüssel geschieht |
| --- | --- | --- |
| Browser und LeapMux Desktop | Die Browserdatenbank `leapmux-trust`, getrennt für jedes Konto. Die Einträge verfallen nach einem Jahr ohne Nutzung. | Die App zeigt beide Schlüssel an und fragt nach Ihrer Entscheidung. |
| Befehl `leapmux` | `pins.json`, eine Datei für jeden Hub, im Statusverzeichnis des Befehls | Der Befehl bricht ab und gibt den neuen Digest aus. |
| Ein Worker, der sich mit einem anderen Worker verbindet oder ihm eine Änderung sendet | `cross-worker-pins.json` im Statusverzeichnis des Workers | Die Verbindung schlägt fehl, und der neue Digest wird angegeben. Der andere Worker erhält keine Änderung. |

Ein Desktop-Tunnel verwendet die Schlüssel der App. Er behält den Schlüssel, mit dem er gestartet ist, und stoppt, wenn der Hub einen anderen bekannt gibt.

Die Seite [Ihre Rechner (Worker)](/docs/machines/workers/) beschreibt, wie Sie einen geänderten Schlüssel vergleichen und einen gespeicherten entfernen.

## Konformität {#conformance}

Die Go-Implementierung (Worker und Befehl `leapmux`) und die TypeScript-Implementierung (Browser und LeapMux Desktop) durchlaufen dieselben Testvektoren für das Transkript, die Schlüsselableitung und den Schlüsselwechsel.

## Verwandte Seiten {#related}

- Die Seite [Vertrauensmodell](/docs/security/trust-model/) beschreibt, was der Kanal schützt und was nicht.
- Die Seite [Verschlüsselung und Daten](/docs/security/encryption-and-data/) beschreibt die Verschlüsselung der Datenbank des Hubs.
