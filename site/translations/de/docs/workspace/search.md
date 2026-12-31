---
title: "Suche"
description: "Durchsuchen Sie Chats, Code, Artefakte, Gedächtnis, Kommentarentwürfe und Automatisierungen auf Ihren Rechnern oder suchen Sie Text in geöffneten Tabs."
type: docs
weight: 15
source_blob: 595e25e86f92ba7434de8b0e065964c7b2cdfa2b
---

LeapMux indiziert Ihre Chats, Ihren Workspace-Code, Ihre Artefakte, Ihr gemeinsames Gedächtnis, Ihre Kommentarentwürfe und Ihre Automatisierungen auf jedem Worker. Diese Seite erklärt, wie Sie die globale Suche öffnen, das Such-Panel neben Ihren Kacheln andocken, Text in einem einzelnen Tab suchen, Suchfilter schreiben und die lokalen Indizes verwalten.

## Globale Suche öffnen {#open-global-search}

Drücken Sie unter macOS `⇧⌘F` oder unter Windows und Linux `Ctrl+Shift+F`, um **Global Search** zu öffnen. Unter Windows und Linux verwendet ein fokussiertes Terminal `Ctrl+Shift+F` stattdessen für die Terminalsuche.

Sie können **Global Search** auch auf zwei anderen Wegen öffnen:

- Öffnen Sie die [Befehlspalette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) (`⇧⌘P` / `Ctrl+Shift+P`), geben Sie beliebigen Text ein und wählen Sie **Search Everything for “…”** aus.
- Tippen Sie auf einem Smartphone oder einem schmalen Bildschirm in der oberen Leiste auf die Schaltfläche **Search**.

**Global Search** startet im Bereich **This workspace**. Wechseln Sie die Bereichsauswahl auf **Everywhere**, um alle Workspaces und alle Worker, die online sind, zu durchsuchen.

- Verwenden Sie die Bereichs-Tabs (**All**, **Chats**, **Code**, **Artifacts**, **Memory**, **Reviews**, **Automations**), um sich auf eine Ergebnisart zu konzentrieren. **Chats** umfasst auch frühere Failover-Versuche geöffneter Tabs mit der Kennzeichnung **Earlier attempt**, und **Reviews** findet Kommentarentwürfe in Dateien, Diffs, Zitaten, Artefakten, Chats sowie Dateinamen von Anhängen.
- Filtern Sie über die Menüs neben der Bereichsauswahl nach Worker oder wechseln Sie zwischen **Best Match** und **Newest**.
- Bewegen Sie sich mit `↑` und `↓` durch die Ergebnisse und prüfen Sie den Vorschaubereich.
- Drücken Sie `Enter`, um den ausgewählten Treffer zu öffnen. Drücken Sie `⌘Enter` / `Ctrl+Enter` oder klicken Sie auf **Dock Search**, um die Ergebnisse in ein angedocktes Panel neben Ihren Kacheln zu verschieben.

### Die Suche neben Ihren Kacheln andocken {#dock-search-beside-your-tiles}

Das angedockte Panel **Search** bleibt auf das aktuelle Fenster beschränkt und ändert das Layout auf Ihren anderen Geräten nicht.

- Ziehen Sie die Trennlinie neben dem angedockten Panel, um seine Größe zu ändern.
- Klicken Sie auf **Previous** und **Next** (oder drücken Sie `Shift+F4` und `F4`), um die Ergebnisse nacheinander durchzugehen, während die aktive Datei, der aktive Chat oder das aktive Artefakt neben der Liste geöffnet bleibt.
- Drücken Sie `Esc` oder klicken Sie auf **Close**, um das angedockte Panel auszublenden.

## In einem einzelnen Tab suchen {#find-inside-one-tab}

Drücken Sie unter macOS `⌘F` oder unter Windows und Linux `Ctrl+F`, um die Suchleiste **Find** im aktiven Tab zu öffnen. Unter Windows und Linux erhält ein fokussiertes Terminal `Ctrl+F` direkt; drücken Sie `Ctrl+Shift+F`, um **Find** in diesem Terminal zu öffnen.

Jeder Tab-Typ hat eine eigene Suchleiste mit eigenen Suchoptionen (**Case**, **Whole Word** und **Regex**):

- **Chats:** Durchsucht den vollständigen Chatverlauf auf dem Worker, einschließlich Nachrichten, die noch nicht in die Scroll-Ansicht geladen wurden, und eingeklappter Tool-Ausgaben. Treffermarkierungen erscheinen auf der Scroll-Leiste, und ein Klick auf **Search Everywhere** übergibt Ihre Suchanfrage an **Global Search**.
- **Dateien:** Durchsucht die gesamte Datei auf dem Worker und hebt sichtbare Treffer hervor. Bei Dateien über 1 MiB lädt der Sprung zu einem weiter entfernten Treffer einen Ausschnitt mit Zeilennummern rund um diesen Treffer, ohne die gesamte Datei herunterzuladen.
- **Artefakte:** Durchsucht gerenderte Vorschauen sowie Text- oder Code-Quelltextansichten, einschließlich gültigen UTF-8-Texts in Binärartefakten. Wenn Sie eine ältere Version aus **Global Search** öffnen, bleibt genau diese Version angeheftet, anstatt zur neuesten Version zu springen.
- **Terminals:** Durchsucht den Verlaufspuffer (Scrollback) und den sichtbaren Puffer des aktiven Terminals, ohne den Fokus aus dem Suchfeld zu nehmen.

## Suchsyntax {#query-syntax}

Einfache Wörter werden in allen indizierten Bereichen gesucht. Mit Operatoren grenzen Sie die Suche ein:

| Operator | Beispiel | Wonach gesucht wird |
| --- | --- | --- |
| `"..."` | `"connection refused"` | Exakte Wortfolge |
| `-term` | `oauth -mock` | Schließt Dokumente aus, die `term` enthalten |
| `in:` | `in:chat`, `in:code`, `in:artifact` | Ein einzelner Bereich (`chat`, `code`, `artifact`, `memory`, `review`, `automation`) |
| `is:closed` | `retryDelay is:closed` | Schließt geschlossene Agent-Chatverläufe ein, die während der 7-tägigen Aufbewahrungsfrist erhalten bleiben |
| `is:archived` | `migration is:archived` | Schließt archivierte Workspaces und Tabs ein |
| `versions:all` | `design versions:all` | Durchsucht alle früheren Versionen von Artefakten, nicht nur die neueste Version |
| `provider:` | `provider:claude` | Chats eines bestimmten Coding-Agents |
| `path:` | `path:backend/internal/` | Dateien oder Review-Kommentare unterhalb dieses Pfadpräfixes |
| `ext:` | `ext:go` | Dateien mit dieser Dateiendung |
| `worker:` | `worker:mac-studio` | Ergebnisse eines bestimmten Workers |

Wörter mit einzelnen Doppelpunkten wie `http://localhost:4327` oder `std::vector` bleiben wörtliche Suchbegriffe.

### Mehrsprachige Suche und Code-Suche {#multilingual-and-code-search}

LeapMux zerlegt Text in neun Sprachen in Tokens und bildet Wortstämme: Englisch, Deutsch, Spanisch, Französisch, Portugiesisch, Koreanisch, Japanisch, vereinfachtes Chinesisch und traditionelles Chinesisch. Außerdem zerlegt LeapMux Bezeichner in camelCase und snake_case, sodass eine Suche nach `retry` auch `retryDelay` und `retry_delay` findet und gemischte Suchanfragen wie `연결 retryDelay` ohne zusätzliche Syntax funktionieren.

## Indizes und Datenschutz verwalten {#manage-indexes-and-privacy}

Jeder Worker erstellt und speichert seine eigenen lokalen Suchindizes (`search.db` und `search-code.db`) in seinem Datenverzeichnis. Der Hub sieht Ihre Suchanfragen, Ergebnisse und Indexinhalte nie. Welche Garantien zu Speicherung und Löschung gelten, beschreibt die Seite [Vertrauensmodell](/docs/security/trust-model/).

Öffnen Sie **Preferences → Search**, um den Status der Indizes zu prüfen, die Speicherkontingente pro Worker anzupassen, die Indizierung im Hintergrund anzuhalten oder fortzusetzen, einen indizierten Ordner zu entfernen, einen Index neu aufzubauen oder alle lokalen Suchdaten auf einem Worker zu löschen.

Sie können dieselben Suchanfragen und Index-Aktionen über die Befehlszeile mit `leapmux search` ausführen. Siehe die [search-Befehle](/docs/reference/commands/search/).
