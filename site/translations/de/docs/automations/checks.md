---
title: "Prüfungen und Bedingungen"
description: "Prüfbefehle und Bedingungen mit Only if für Automatisierungen: Exit-Codes, Shells, YAML-Formatierung, Ausgabelimits und getestete Beispiele."
type: docs
weight: 2
source_blob: f202c11261e7d630c5836cd69a98e6ee756fa0bd
---

Eine **Prüfung** fragt ein System in einem festen Intervall ab und startet eine Ausführung, wenn sie ein Problem findet. Eine **Only if**-Bedingung läuft vor jeder geplanten oder durch eine Prüfung ausgelösten Ausführung und entscheidet, ob die Ausführung starten darf. Diese Seite erklärt Exit-Codes, Shells, Grenzen und getestete Befehle.

## Exit-Codes im Vergleich {#exit-codes-side-by-side}

Prüfungen und **Only if**-Bedingungen geben dem Exit-Code `0` gegensätzliche Bedeutungen:

| Exit-Code | In einer Prüfung (`check`) | In einer Bedingung (`only_if`) |
| --- | --- | --- |
| `0` | Nichts zu tun. Es startet keine Ausführung. | Bedingung erfüllt. Die Ausführung startet. |
| `1` | Problem gefunden. Eine Ausführung startet. | Bedingung nicht erfüllt. Es startet keine Ausführung. |
| `2` bis `125` | Problem gefunden. Eine Ausführung startet. | Fehler. Es startet keine Ausführung, und LeapMux benachrichtigt Sie, ohne die Automatisierung anzuhalten. |
| `126` oder höher | Fehler. Drei Fehler in Folge benachrichtigen Sie, während die Prüfung ihr Intervall beibehält. | Fehler. Es startet keine Ausführung, und LeapMux benachrichtigt Sie, ohne die Automatisierung anzuhalten. |

Beenden Sie eine Prüfung bei einem Übertragungsfehler oder einer fehlenden Anmeldung mit `126` statt `1`. LeapMux überspringt die Ausführung dann, statt in jedem Intervall einen Agent zu starten, und zeigt nach drei Fehlern in Folge eine Benachrichtigung unter **Tabs That Need You** an. Beenden Sie eine **Only if**-Bedingung bei einem Fehler mit `2`, damit LeapMux sofort eine Benachrichtigung anzeigt, ohne die Automatisierung anzuhalten, statt den Fehler mit „nichts zu tun“ zu verwechseln.

Solange eine durch eine Prüfung gestartete Ausführung arbeitet, hält LeapMux diese Prüfung zurück, statt sie in ihrem Intervall laufen zu lassen, und wartet nach dem Ende der Ausführung 30 Minuten, bevor LeapMux erneut prüft. Siehe [Sich überschneidende Ausführungen](/docs/automations/runs/#overlapping-runs) für das Zusammenspiel von Prüfungen mit anderen Ereignissen und gemeinsamen Ordnern.

## Wie LeapMux Befehle ausführt {#how-leapmux-runs-commands}

LeapMux führt jede Prüfung und jede Bedingung direkt auf dem Worker mit Ihrem Betriebssystemkonto und ohne Genehmigungsanfrage aus.

- **Shell-Umgebung:** LeapMux lädt die Umgebung Ihrer Login-Shell (einschließlich `PATH` und exportierter Variablen) und führt den Befehl anschließend in einer sauberen Shell aus, ohne interaktive Profile zu laden. Aliase und Funktionen aus `~/.bashrc` oder `~/.zshrc` existieren in einer Prüfung daher nicht; verwenden Sie einen Programmnamen aus `PATH` oder den vollständigen Pfad.
- **Fehlende Programme:** `sh`, `bash`, `zsh`, `fish` und PowerShell enden mit Exit-Code `127`, wenn ein Programm fehlt, was LeapMux als Fehler behandelt. `tcsh`, `csh`, `nu`, `xonsh` und `elvish` verbergen ein fehlendes Programm hinter Exit-Code `1` oder `2`, was in einer Prüfung wie ein Problem aussieht. In **Only if** verbergen `tcsh`, `csh`, `nu` und `xonsh` zudem ein fehlendes Programm oder einen Fehler hinter Exit-Code `1`, was wie „keine Ausführung“ aussieht. Testen Sie den Befehl zuerst mit **Test Check**, **Test Condition** oder `leapmux automation test`.
- **Pipes:** In einer Pipe (`a | b`) liefert nur das letzte Programm den Exit-Code. Speichern Sie die Ausgabe eines Programms mit `|| exit 126` (oder `|| exit 2` in **Only if**) in einer Variable, statt sie direkt an einen anderen Befehl weiterzuleiten.
- **Shell-Syntax:** `&&` und `||` funktionieren in `nu`, in `elvish` und in Windows PowerShell 5 nicht. Beenden Sie das Skript in PowerShell mit `exit 1`, wenn keine Ausführung starten soll.
- **Häufigkeit von Bedingungen:** Eine **Only if**-Bedingung läuft vor jeder Ausführung. Bei einem Prüfereignis kann sie also in jedem Intervall laufen. **Run Now** fragt die Bedingung nicht ab.

### Befehle in YAML mit `|` schreiben {#write-commands-in-yaml-with-}

Schreiben Sie in einer YAML-Datei für Automatisierungen eine Prüfung oder Bedingung hinter einen Literal-Blockskalar (`check: |` oder `only_if: |`):

```yaml
events:
  - check: |
      df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
    every: 30m
```

Ein Literal-Block erhält Anführungszeichen, Doppelpunkte, `#`-Zeichen und Zeilenumbrüche unverändert. Ohne `|` interpretiert YAML Doppelpunkte als Zuordnungen und `#` als Kommentare, wodurch Shell-Befehle stillschweigend beschädigt oder Dateien abgelehnt werden.

### Was der Agent von einer Prüfung erhält {#what-the-agent-receives-from-a-check}

Wenn eine Prüfung eine Ausführung mit einem Agent startet, fasst LeapMux die Standardausgabe und die Fehlerausgabe der Prüfung zusammen. LeapMux kennzeichnet diese Ausgabe als Daten und übergibt sie dem Agent. Bei einer Ausführung im Terminal erhält die Shell keine Ausgabe der Prüfung.

- LeapMux schneidet die Ausgabe nach 4.096 Bytes (4 KB) ab, damit ein gesprächiger Befehl den Kontext nicht füllt.
- Geben Sie nur die Fakten aus, die der Agent benötigt, zum Beispiel einen Statuscode, einen Einhängepunkt oder eine URL der Ausführung.
- **Geben Sie in einer Prüfung nie Text von Fremden aus** (zum Beispiel Texte aus Issues, Kommentare in Pull Requests oder nicht vertrauenswürdige HTTP-Antworten). Die Kennzeichnung der Prüfausgabe als Daten verhindert nicht, dass eine eingeschleuste Anweisung den Agent beeinflusst. Siehe [Vertrauensmodell](/docs/security/trust-model/#content-that-you-did-not-write).

## Getestete Beispiele {#tested-examples}

Die POSIX-Befehle unten wurden in `sh`, `bash` und `zsh -f` getestet, die Fish-Befehle in `fish`. Die PowerShell-Beispiele gelten für PowerShell 7 (`-SkipHttpErrorCheck` gibt es in Windows PowerShell 5 nicht).

### Only if: offene Pull Requests von Dependabot {#only-if-open-dependabot-pull-requests}

Endet mit `0`, wenn mindestens ein Pull Request von Dependabot offen ist, mit `1`, wenn keiner offen ist, und mit `2`, wenn `gh` fehlschlägt, damit Fehler nie verborgen bleiben:

```sh
# sh, bash und zsh. Die erste Zeile beendet mit 2, sodass ein Fehler von gh hier ein Fehler bleibt.
prs=$(gh pr list --author app/dependabot --json number --jq '.[].number') || exit 2
[ -n "$prs" ]
```

```fish
set prs (gh pr list --author app/dependabot --json number --jq '.[].number'); or exit 2
test -n "$prs"
```

### Prüfung: ein Web-Endpunkt, der mit 200 antworten muss {#check-a-web-endpoint-that-must-answer-200}

Unterscheidet einen Übertragungsfehler (`exit 126`) von einer HTTP-Antwort ungleich 200 (`exit 1`):

```sh
# sh, bash und zsh
code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://shop.example.com/health) || exit 126
[ "$code" = 200 ] && exit 0
echo "https://shop.example.com/health answers with HTTP $code"
exit 1
```

```fish
set code (curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://shop.example.com/health); or exit 126
test "$code" = 200; and exit 0
echo "https://shop.example.com/health answers with HTTP $code"
exit 1
```

```powershell
# PowerShell 7
try { $code = (Invoke-WebRequest https://shop.example.com/health -TimeoutSec 20 -SkipHttpErrorCheck).StatusCode } catch { exit 126 }
if ($code -eq 200) { exit 0 }
"https://shop.example.com/health answers with HTTP $code"
exit 1
```

### Prüfung: Speicherbelegung auf dem Worker {#check-disk-usage-on-the-worker}

```sh
# sh, bash, zsh und fish
df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
```

```powershell
$full = Get-PSDrive -PSProvider FileSystem | Where-Object { $_.Used + $_.Free -gt 0 } |
  Where-Object { $_.Used / ($_.Used + $_.Free) -gt 0.9 }
if (-not $full) { exit 0 }
$full | ForEach-Object { '{0} is {1:P0} full' -f $_.Root, ($_.Used / ($_.Used + $_.Free)) }
exit 1
```

### Prüfung: fehlgeschlagene CI auf `main` {#check-failed-ci-on-main}

Verwendet die normale `gh`-Anmeldung auf dem Worker. Endet mit `0`, solange die CI noch läuft oder bereits ein offener Pull Request dieser Automatisierung (`automation/ci-*`) auf ein Review wartet, und mit `126`, wenn `gh` fehlschlägt:

```sh
# sh, bash und zsh
run=$(gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"') || exit 126
open=$(gh pr list --state open --limit 100 --json headRefName,url \
  --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""') || exit 126
case $run in
  failure*|timed_out*|startup_failure*) ;;
  *) exit 0 ;;
esac
[ -z "$open" ] || exit 0
echo "CI failed on main: ${run#* }"
exit 1
```

```fish
set run (gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"'); or exit 126
set open (gh pr list --state open --limit 100 --json headRefName,url \
  --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""'); or exit 126
string match -qr '^(failure|timed_out|startup_failure) ' -- "$run"; or exit 0
test -z "$open"; or exit 0
echo "CI failed on main: "(string split -f 2 ' ' -- "$run")
exit 1
```

```powershell
$run = gh run list --branch main --workflow CI --event push --limit 1 --json conclusion,url | ConvertFrom-Json
if ($LASTEXITCODE -ne 0) { exit 126 }
$open = gh pr list --state open --limit 100 --json headRefName,url | ConvertFrom-Json |
  Where-Object headRefName -like 'automation/ci-*'
if ($LASTEXITCODE -ne 0) { exit 126 }
if ($run.conclusion -notin 'failure', 'timed_out', 'startup_failure') { exit 0 }
if ($open) { exit 0 }
"CI failed on main: $($run.url)"
exit 1
```

## Verwandte Seiten {#related}

- [Eine Automatisierung erstellen](/docs/automations/create-an-automation/): Ereignisse, zufällige Verzögerungen und Bedingungen kombinieren.
- [Ausführungen, Bereinigung und Änderungen durch Agents](/docs/automations/runs/): was bei sich überschneidenden Ausführungen geschieht und wann aufeinanderfolgende fehlgeschlagene oder ungelöste Ausführungen eine Automatisierung oder ein Prüfereignis anhalten.
- [Vertrauensmodell](/docs/security/trust-model/): Sicherheitsgrenzen von Prüfbefehlen und Prüfausgaben.
