---
title: "Eine zweite Meinung einholen"
description: "Lassen Sie einen Agent eines anderen Anbieters eine Änderung vor dem Merge prüfen: in der App, mit /leapmux-review oder per Skript mit geprüfter Antwort."
type: docs
weight: 4
source_blob: 5a52a44534999d542fad4486db3787be3dd329cf
---

Ein Agent, der seine eigene Änderung prüft, übersieht denselben Fehler oft zweimal. Diese Anleitung zeigt, wie ein zweiter Agent, der ein Modell eines anderen Anbieters verwendet, die Änderung liest und Ihnen Fehler meldet.

Im Beispiel hat Claude Code die Änderung geschrieben, und Codex prüft sie.

## Bevor Sie beginnen {#before-you-begin}

- Eine Änderung auf einem Branch, committet oder nicht.
- Ein zweiter Agent, der in LeapMux funktioniert. Siehe [Unterstützte Agents](/agents/).

## In der App {#in-the-app}

1. Wählen Sie den Tab des Agents aus, der die Änderung geschrieben hat. Ein neuer Agent startet dann im selben Ordner.
2. Klicken Sie in der Tab-Leiste auf **New Agent**. Behalten Sie **Use Current State** bei, damit der prüfende Agent dieselben Dateien sieht.
3. Wählen Sie unter dem Nachrichtenfeld Codex aus.
4. Klicken Sie auf **More Agent Options** (**…**). Öffnen Sie in der Liste **Settings** den Eintrag **Permissions** und wählen Sie **Read Only** aus. Codex fragt Sie dann, bevor es eine Datei ändert. Behalten Sie bei einem anderen Agent einen Modus bei, der Sie fragt.
5. Geben Sie die Aufgabe ein und klicken Sie auf **Send**:

   ```text
   Review the change on this branch against main, including the changes without a commit. Look for wrong conditions, missing error handling, and race conditions. Do not change any file. Report each problem with its file, its line, and an example that shows it.
   ```

6. Lesen Sie den Bericht und prüfen Sie jedes Problem im Code. Auch ein prüfender Agent kann sich irren.
7. Markieren Sie im Chat eine zutreffende Meldung und klicken Sie auf **Copy**. Fügen Sie die Meldung in den Composer des ersten Agents ein und bitten Sie um die Korrektur.
8. Schließen Sie den Tab des prüfenden Agents. Der Ordner und die Änderung bleiben erhalten.

## Mit dem Skill {#with-the-skill}

Der Agent, der die Änderung geschrieben hat, kann den prüfenden Agent selbst starten. [Installieren Sie die Agent Skills](/docs/cli/agent-skills/) und senden Sie diese Nachricht im Tab des Agents, der die Änderung geschrieben hat:

```text
/leapmux-review --provider codex Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

Der prüfende Agent erscheint als untergeordneter Tab. Ihr Agent wartet auf ihn, vergleicht jedes gemeldete Problem mit dem Code und sagt Ihnen, welche Probleme tatsächlich bestehen.

Um zwei prüfende Agents unterschiedlicher Modellanbieter parallel auszuführen und ihre Ergebnisse zusammenzuführen, übergeben Sie `--reviewers 2` (oder wiederholen Sie `--provider`):

```text
/leapmux-review --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

Um eine [Rolle](/docs/workspace/shared-memory/#give-an-agent-a-role) zu verwenden, die Ihre bevorzugten prüfenden Agents und Anweisungen festlegt, übergeben Sie `--role <role>` (mit `--reviewers <n>`, um zu begrenzen, wie viele einsatzbereite Agents der Rolle geöffnet werden):

```text
/leapmux-review --role Reviewer --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

## Aus einem Skript {#from-a-script}

Ein Skript benötigt eine Antwort, die es lesen kann. Mit `--output-schema` prüft LeapMux die Antwort anhand eines JSON-Schemas. Wenn die Antwort nicht dazu passt, fragt LeapMux den Agent erneut, höchstens zweimal.

Führen Sie diese Befehle in einem Terminal-Tab von LeapMux im Ordner der Änderung aus. LeapMux setzt dort `LEAPMUX_DIR` und weist Git an, den darunterliegenden Ordner `tmp` zu ignorieren. Schreiben Sie zuerst das Schema:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/review-schema.json" <<'EOF'
{
  "type": "object",
  "required": ["verdict", "findings"],
  "properties": {
    "verdict": { "type": "string", "enum": ["approve", "changes_requested"] },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["severity", "file", "line", "problem"],
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "file": { "type": "string" },
          "line": { "type": "integer" },
          "problem": { "type": "string" }
        }
      }
    }
  }
}
EOF
```

Starten Sie dann den prüfenden Agent und warten Sie auf seine Antwort:

```sh
leapmux agent open --provider codex --title change-review --no-focus \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json" \
  --message "Review the change on this branch against main, including the changes without a commit. Do not change any file."
```

Der Befehl gibt die Antwort als JSON aus und endet mit Exit-Code `0`. Ohne `--provider`, `--model`, `--effort` oder `--permissions` verwendet `leapmux agent open` Ihre [Startstandards](/docs/agents/permissions/#launch-defaults). Er endet mit Exit-Code `6`, wenn die Zeit abläuft, wenn der prüfende Agent auf Ihre Genehmigung wartet oder wenn keine Antwort zum Schema passt. Sehen Sie in diesem Fall nach, was der prüfende Agent benötigt:

```sh
leapmux agent requests title:change-review
leapmux agent messages title:change-review --limit 5
```

Antworten Sie dem prüfenden Agent oder geben Sie ihm mehr Zeit. Fordern Sie die Antwort danach erneut an, denn LeapMux prüft eine Antwort nur, während ein Befehl auf sie wartet:

```sh
leapmux agent send title:change-review "Report the result now." \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

Schließen Sie zum Schluss den prüfenden Agent. `--worktree keep` stellt sicher, dass der Ordner und der Branch erhalten bleiben:

```sh
leapmux agent close title:change-review --worktree keep
```

`leapmux skill show leapmux-review --reference review-schemas` gibt weitere Schemas aus, zum Beispiel für die Prüfung eines Plans.

## Nächste Schritte {#next-steps}

- [Eine Änderung prüfen und Kommentare senden](/docs/guides/review-a-change/): Senden Sie eigene Kommentare zu einzelnen Zeilen.
- [Agents aus der CI heraus starten](/docs/guides/run-in-ci/): Starten Sie einen Agent aus einem CI-Job heraus.
- [Agent Skills](/docs/cli/agent-skills/): Befragen Sie mit `/leapmux-council` mehrere Agents zu einer einzelnen schwierigen Entscheidung.
