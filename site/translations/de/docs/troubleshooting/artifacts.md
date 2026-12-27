---
title: "Probleme mit Artefakten beheben"
description: "Was zu tun ist, wenn ein Agent kein Artefakt veröffentlichen kann, eine Tabelle einen Fehler zeigt oder ein Link oder eine HTML-Vorschau nicht funktioniert."
type: docs
weight: 6
source_blob: ac2ed5cde7f874aa7de5f2f989941f2779d950a5
---

Jede Überschrift nennt ein Problem, das Sie sehen. Die normale Verwendung beschreiben die Seiten [Artefakte](/docs/workspace/artifacts/) und [Artefakt-Gruppen](/docs/workspace/artifact-groups/).

## Ein Agent oder ein Terminal kann kein Artefakt veröffentlichen {#an-agent-or-a-terminal-cannot-publish-an-artifact}

`leapmux artifact publish` oder `leapmux artifact revise` schlägt fehl.

**Ursache:** Eine dieser Bedingungen trifft zu:

- Der Befehl läuft außerhalb eines LeapMux-Tabs oder im Quake-Terminal.
- Der Agent führt den Befehl aus, nachdem sein Durchgang beendet ist.
- Die Sandbox des Agents lässt nicht zu, dass der Befehl LeapMux erreicht.
- Die Datei ist leer oder größer als 10 MiB.
- LeapMux kann die Art nicht am Namen der Datei erkennen.

**Lösung:**

1. Geben Sie in dem Tab, in dem der Fehler auftritt, die Variable aus, die einen Befehl mit LeapMux verbindet:

   ```sh
   echo "$LEAPMUX_CONTROL_SOCK"
   ```

   Eine leere Zeile bedeutet, dass der Befehl nicht in einem LeapMux-Tab läuft. Führen Sie ihn in einem Agent-Tab oder in einem Terminal-Tab aus.

2. Wenn der Durchgang des Agents beendet ist, senden Sie eine Nachricht, die den Agent auffordert, die Datei zu veröffentlichen.
3. Wenn der Agent keine Berechtigung hat, den Socket zu verwenden, erlauben Sie den Befehl in der Genehmigungsanfrage des Agents. Sie können auch die Sandbox-Einstellungen des Agents ändern.
4. Wenn die Meldung `--kind` verlangt, geben Sie die Art an, zum Beispiel `--kind markdown`. `leapmux artifact publish --help` listet alle Arten auf.

## Eine Artefakt-Gruppe ist zum Veröffentlichen zu groß {#an-artifact-group-is-too-large-to-publish}

`leapmux artifact group publish` oder `leapmux artifact group revise` schlägt fehl, und die Meldung nennt einen Grenzwert.

**Ursache:** Eine dieser Bedingungen trifft zu:

- Die Gruppe hat mehr als 200 Artefakte, mehr als 64 Untergruppen oder mehr als 8 Ordnerebenen.
- Ein einzelner Befehl veröffentlicht mehr als 50 MiB, oder die gesamte Gruppe umfasst mehr als 100 MiB.
- Eine Datei ist leer oder größer als 10 MiB.

**Lösung:**

1. Schließen Sie die Dateien aus, die Sie nicht benötigen, zum Beispiel mit `--exclude "*.log"`.
2. Wenn der Grenzwert für einen einzelnen Befehl überschritten wird, veröffentlichen Sie zuerst einen Teil der Dateien. Fügen Sie die übrigen mit `leapmux artifact group revise <group> <folder>` hinzu.
3. Wenn die Gruppe immer noch zu groß ist, veröffentlichen Sie mehrere Gruppen.

## Eine neue Version wird abgelehnt, weil die Quelle nicht verfügbar ist {#a-new-version-is-refused-because-the-source-is-unavailable}

`leapmux artifact revise` schlägt fehl und meldet **artifact source or revision is unavailable** (Quelle oder Version des Artefakts ist nicht verfügbar).

**Ursache:** Der Workspace des Tabs, der diese Version veröffentlicht hat, ist archiviert. Ein Befehl in einem anderen Tab kann diese Version weder mit noch ohne `--fork` verwenden. Möglicherweise hat LeapMux das Artefakt auch gelöscht.

**Lösung:** Heben Sie die Archivierung des Workspaces auf und führen Sie den Befehl erneut aus. Oder veröffentlichen Sie die Datei mit `leapmux artifact publish` als neues Artefakt.

## Eine Tabelle zeigt einen Fehler statt Zeilen {#a-table-shows-an-error-instead-of-rows}

Ein CSV- oder TSV-Artefakt zeigt einen Fehler mit der Nummer eines Datensatzes und der Nummer eines Feldes.

**Ursache:** Die Tabelle verletzt eine dieser Regeln:

- Die erste Zeile ist eine Kopfzeile.
- Jede Zeile hat so viele Felder wie die Kopfzeile.
- Ein Feld, das ein Trennzeichen, ein Anführungszeichen oder einen Zeilenumbruch enthält, steht in Anführungszeichen.
- Die Tabelle hat höchstens 2.000 Zeilen, 128 Spalten und 20.000 Zellen.

**Lösung:** Korrigieren Sie die Zeile, die in der Meldung steht, und veröffentlichen Sie die Datei erneut. Um die Datei unverändert zu sehen, klicken Sie auf **Download Original**.

## Ein Link zu einer Version lässt sich nicht öffnen {#a-revision-link-does-not-open}

LeapMux zeigt **Cannot open the artifact link** (Der Link zum Artefakt kann nicht geöffnet werden).

**Ursache:** Eine dieser Bedingungen trifft zu:

- Sie sind nicht mit dem Konto angemeldet, das den Link erstellt hat.
- Der Rechner, auf dem das Artefakt liegt, ist offline.
- LeapMux hat das Artefakt gelöscht.

**Lösung:**

1. Melden Sie sich mit dem Konto an, das den Link erstellt hat. Für ein anderes Konto funktioniert der Link nicht.
2. Sehen Sie im Abschnitt **Workers** der linken Seitenleiste nach, der Ihre Rechner auflistet. Wenn der Rechner offline ist, starten Sie LeapMux dort.
3. Klicken Sie auf **Retry**.

Wenn der Link weiterhin nicht funktioniert, suchen Sie im Abschnitt **Artifacts** nach dem Titel. LeapMux kann ein Artefakt löschen, das nirgends verwendet wird, siehe [Ausblenden und löschen](/docs/workspace/artifacts/#hide-and-delete).

## Die Schaltfläche „Message“ findet die Nachricht nicht {#the-message-button-does-not-find-the-message}

Sie klicken in einem Artefakt-Tab auf **Message**, und der Tab meldet **The source message is unavailable. The saved version is still here.** (Die ursprüngliche Nachricht ist nicht verfügbar. Die gespeicherte Version ist weiterhin vorhanden.) Oder die Schaltfläche fehlt.

**Ursache:** Die Nachricht, mit der das Artefakt veröffentlicht wurde, existiert nicht mehr. Ein Artefakt, das Sie aus einer Datei gespeichert haben oder das ein Terminal veröffentlicht hat, hatte nie eine Nachricht.

**Lösung:** Es ist nichts verloren. Sie können das Artefakt lesen, zitieren und herunterladen.

## Eine HTML-Vorschau bleibt statisch oder läuft nicht {#an-html-preview-stays-static-or-does-not-run}

Die Schaltfläche **Run Preview** fehlt, oder die Vorschau stoppt mit einer Meldung.

**Ursache:** Die Seite hat kein Skript, oder sie verwendet etwas, das die isolierte Vorschau nicht unterstützt. Beispiele sind ein Canvas-Element, eine externe Datei und ein sehr großes Dokument.

**Lösung:** Lesen Sie die Meldung über der Vorschau. Klicken Sie dann auf **Open in Offline Browser Tab**, um die Seite in einem echten Browser ohne Netzwerkverbindung zu sehen. Um die Seite zu korrigieren, öffnen Sie ihre Ansicht **Source**.

## Eine PDF-Datei wird nicht angezeigt {#a-pdf-does-not-show}

**Ursache:** Die PDF-Datei ist mit einem Passwort geschützt. LeapMux kann eine solche Datei nicht anzeigen.

**Lösung:** Klicken Sie auf **Download Original** und öffnen Sie die Datei auf Ihrem Gerät.

## Ein Download meldet, dass sich die Git-Datei geändert hat {#a-download-says-that-the-git-file-changed}

Sie laden die Version **HEAD** oder die gestagte Kopie einer HTML-Datei herunter, und LeapMux zeigt **The selected Git file changed. Refresh it and try again.** (Die ausgewählte Git-Datei hat sich geändert. Aktualisieren Sie sie und versuchen Sie es erneut.)

**Ursache:** Jemand hat eine neue Version committet oder gestaged, während die Datei geöffnet war.

**Lösung:** Klicken Sie auf **Working**, dann wieder auf **HEAD**, und starten Sie den Download. Für die gestagte Kopie führen Sie `leapmux file open <path> --view-mode staged` erneut aus.
