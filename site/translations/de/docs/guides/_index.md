---
title: "Anleitungen"
description: "Von Anfang bis Ende: Agents parallel oder aus der CI ausführen, Änderungen und kombinierte Arbeit prüfen, Seiten korrigieren, Hub betreiben, App entwickeln."
type: docs
weight: 2
sidebar:
  open: false
source_blob: 88b95abe4d8829a5e75447bab76e319be4deda6b
---

Jede Anleitung führt Sie von Anfang bis Ende durch eine Aufgabe. Wenn Sie noch keinen Agent in LeapMux gestartet haben, beginnen Sie mit dem [Schnellstart](/docs/getting-started/quick-start/).

## Mit Ihren Agents arbeiten {#work-with-your-agents}

{{< cards >}}
  {{< card link="/docs/guides/parallel-agents/" title="Agents parallel ausführen" icon="view-grid" subtitle="Teilen Sie eine Aufgabe auf zwei Agents mit je einem eigenen Worktree auf und mergen Sie die Ergebnisse." >}}
  {{< card link="/docs/guides/review-a-change/" title="Eine Änderung prüfen und Kommentare senden" icon="document-text" subtitle="Lesen Sie den Diff, senden Sie einzelne Zeilen mit einem Kommentar zurück und committen Sie." >}}
  {{< card link="/docs/guides/fix-a-page-element/" title="Auf ein Seitenelement zeigen und es korrigieren lassen" icon="globe-alt" subtitle="Klicken Sie in Ihrem Entwicklungsserver auf das fehlerhafte Element und senden Sie es an den Agent." >}}
  {{< card link="/docs/guides/second-opinion-review/" title="Eine zweite Meinung einholen" icon="users" subtitle="Lassen Sie einen Agent eines anderen Anbieters die Änderung prüfen." >}}
  {{< card link="/docs/guides/verify-parallel-work/" title="Parallele Arbeit vor dem Merge prüfen" icon="check-circle" subtitle="Testen Sie die kombinierten Änderungen mehrerer Branches. Ihre Branches bleiben dabei unverändert." >}}
{{< /cards >}}

## Automatisieren und betreiben {#automate-and-host}

{{< cards >}}
  {{< card link="/docs/guides/run-in-ci/" title="Agents aus der CI heraus starten" icon="refresh" subtitle="Führen Sie Builds auf Ihrem eigenen Rechner aus und lassen Sie einen Agent in einem CI-Job die Änderung prüfen." >}}
  {{< card link="/docs/guides/host-a-hub/" title="Einen Hub auf Ihrem Server betreiben" icon="server" subtitle="Von einem leeren Linux-Server zu HTTPS, einem Administrator und zwei Workern." >}}
  {{< card link="/docs/guides/build-an-app/" title="Eine App für LeapMux entwickeln" icon="code" subtitle="Registrieren Sie eine eigene App, rufen Sie ein Token ab und führen Sie einen ersten Aufruf aus." >}}
{{< /cards >}}
