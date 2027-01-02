---
title: "Automatiser les tâches récurrentes avec des rôles"
description: "Combinez rôles de dépôt, paramètres par défaut au démarrage, mémoire partagée et automatisations : CI en échec, résumés matinaux et pull requests Dependabot."
type: docs
weight: 9
source_blob: b6b9094710fb14638c937a7d7437e589fe67df66
---

Ce guide combine les [rôles de dépôt](/docs/workspace/shared-memory/#share-roles-in-a-repository), les [paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults), la [mémoire partagée](/docs/workspace/shared-memory/) et les [automatisations](/docs/automations/) dans une même configuration récurrente pour un dépôt Git. À la fin, votre machine surveille la CI sur `main`, envoie un résumé chaque matin de semaine et trie seule les pull requests Dependabot.

## Avant de commencer {#before-you-begin}

Vous avez besoin des éléments suivants :

- Une machine (Worker) en ligne sur laquelle au moins un agent de programmation est installé et connecté à son compte.
- Un checkout Git sur cette machine, tel que `~/src/payments-api`, avec la CLI GitHub (`gh`) connectée.
- La [mémoire partagée](/docs/workspace/shared-memory/#turn-the-shared-memory-on) activée dans **Preferences → Memory**, afin que les exécutions partagent les faits et les instructions du dépôt.
- Les [paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults) configurés dans **Preferences → Agents** pour **New automations** (par défaut : autorisations **Smart**). Les rôles ne remplacent que les champs qu’ils définissent ; les paramètres par défaut au démarrage fournissent le reste.

## 1. Définir des rôles réutilisables dans `.leapmux/conf/roles.yaml` {#1-define-reusable-roles-in-leapmuxconfrolesyaml}

Créez `.leapmux/conf/roles.yaml` à la racine de votre dépôt afin que chaque automatisation et votre équipe partagent les mêmes rôles. Chaque rôle définit `when` (pour que les agents et les skills sachent quand le choisir), `instructions`, ainsi qu’une liste ordonnée d’agents de repli sous `agents`. LeapMux démarre le premier agent de la liste qui est installé et autorisé sur cette machine.

```yaml
roles:
  - name: CI Fixer
    when: Diagnose a failed CI workflow on main and prepare a minimal fix.
    instructions: |
      Reproduce the failure locally before editing code.
      Commit the fix and a regression test on the run branch, push, and open a draft pull request.
      Never merge a pull request or push directly to main.
    agents:
      - provider: claude
        model: opus
        effort: high
        permissions: smart
      - provider: codex
        model: gpt-5.5
        effort: high
        permissions: smart

  - name: Reviewer
    when: Review pull requests for correctness, breaking changes, and missing tests.
    instructions: |
      Inspect the full diff and CI status.
      Report only defects that you can prove in the code.
      Never merge, approve, or push without explicit permission.
    agents:
      - provider: codex
        model: gpt-5.5
        effort: xhigh
        permissions: smart
      - provider: claude
        model: opus
        effort: high
        permissions: smart

  - name: Morning Digest
    when: Summarize recent repository activity and open risks each weekday morning.
    instructions: |
      Read only; change no files and open no pull requests.
      Keep the summary under 10 bullet points with links to open pull requests and failed runs.
    agents:
      - provider: claude
        model: sonnet
        effort: medium
        permissions: smart
```

Vérifiez que LeapMux lit le fichier sans erreur :

```sh
leapmux role list --dir ~/src/payments-api
```

Vous voyez `CI Fixer`, `Reviewer` et `Morning Digest` avec l’origine `repository`.

## 2. Écrire trois fichiers d’automatisation {#2-write-three-automation-files}

Enregistrez chaque automatisation dans un fichier YAML. Remplacez `~/src/payments-api` par le chemin de votre checkout sur le Worker, et remplacez `zone` par votre fuseau horaire IANA.

Dans un fichier d’automatisation, `agent.worktree` définit le préfixe de branche (**Branch prefix**) pour **Create New Worktree**. LeapMux ajoute la date et l’heure au nom de la branche de chaque exécution : `worktree: automation/ci` crée donc des branches qui commencent par `automation/ci-`.

### Corriger une CI en échec sur `main` {#fix-broken-ci-on-main}

Cette automatisation interroge la CI sur `main` toutes les 10 minutes. La vérification renvoie le code de sortie `126` si `gh` échoue (afin qu’une coupure réseau ne réveille jamais un agent), renvoie `0` lorsque la CI réussit ou qu’une pull request `automation/ci-*` attend déjà une relecture, et renvoie `1` lorsque la CI échoue. Avec `notify_when_done: false`, les exécutions silencieuses n’apparaissent pas dans la barre latérale, sauf si l’agent appelle `leapmux notify`.

Enregistrez le fichier sous `ci-fixer.yaml` :

```yaml
name: Fix CI on main
agent:
  role: CI Fixer
  working_dir: ~/src/payments-api
  worktree: automation/ci
  base_branch: origin/main
events:
  - check: |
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
    every: 10m
    title: CI failed on main
instruction: |
  Investigate the failed CI run reported by the check output.
  1. Check whether an open pull request on an `automation/ci-*` branch already addresses this failure. If so, end immediately.
  2. Read the failing workflow logs, reproduce the failure locally, and commit a minimal fix with a regression test.
  3. Push the branch, open a draft pull request linking the failed run, and run `leapmux notify` with the pull request URL.
  4. If you cannot reproduce or fix the failure safely, run `leapmux notify` with the root cause and stop.
stop_after: 2h
notify_when_done: false
```

### Résumé matinal du dépôt en semaine {#weekday-morning-repository-digest}

Cette automatisation s’exécute en semaine à `09:00` avec un délai aléatoire pouvant atteindre 15 minutes (`random_delay: 15m`). Avec `notify_when_done: true`, l’exécution terminée apparaît dans [Onglets qui ont besoin de vous](/docs/workspace/attention/) lorsque le résumé est prêt.

Enregistrez le fichier sous `morning-digest.yaml` :

```yaml
name: Morning repository digest
agent:
  role: Morning Digest
  working_dir: ~/src/payments-api
events:
  - time: weekdays 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
instruction: |
  Summarize the last 24 hours of activity on main, open pull requests waiting for review, and any failing workflows.
  Highlight blockers first and keep the report concise.
stop_after: 30m
notify_when_done: true
```

### Trier les pull requests Dependabot avec `only_if` {#triage-dependabot-pull-requests-with-only_if}

Cette automatisation s’exécute tous les jours à `09:00`, uniquement lorsqu’au moins une pull request Dependabot est ouverte. Dans `only_if`, le code de sortie `0` démarre l’exécution, `1` l’ignore et `2` signale une erreur si `gh` échoue.

Enregistrez le fichier sous `dependabot-triage.yaml` :

```yaml
name: Triage Dependabot PRs
agent:
  role: Reviewer
  working_dir: ~/src/payments-api
  worktree: automation/dependabot
  base_branch: origin/main
events:
  - time: daily 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
only_if: |
  prs=$(gh pr list --author "app/dependabot" --state open --json number --jq 'length') || exit 2
  [ "${prs:-0}" -gt 0 ]
instruction: |
  Review all open Dependabot pull requests in this repository.
  1. Check each diff, changelog, and CI status.
  2. If no open Dependabot pull requests remain, end immediately.
  3. Run `leapmux notify` with a short table of which pull requests look safe to merge and which need manual attention.
stop_after: 1h
notify_when_done: false
```

## 3. Tester, créer et exécuter les automatisations {#3-test-create-and-run-the-automations}

Testez chaque fichier avant de créer l’automatisation. `leapmux automation test --file <path>` vérifie le YAML, contrôle que le rôle est trouvé et exécute chaque commande `check` et `only_if` sans démarrer d’agent :

```sh
leapmux automation test --file ci-fixer.yaml
leapmux automation test --file morning-digest.yaml
leapmux automation test --file dependabot-triage.yaml
```

Vérifiez que chaque commande affiche le code de sortie et la sortie attendus. Créez ensuite les automatisations sur votre Worker :

```sh
leapmux automation create ci-fixer.yaml
leapmux automation create morning-digest.yaml
leapmux automation create dependabot-triage.yaml
```

Lancez une exécution manuelle pour vérifier le fonctionnement de bout en bout sans attendre le calendrier :

```sh
leapmux automation run "Morning repository digest"
```

Chaque automatisation apparaît comme son propre espace de travail dans la barre latérale gauche, et l’exécution manuelle ouvre un onglet dans **Morning repository digest**.

## 4. Consulter les exécutions et examiner les modifications des agents {#4-inspect-runs-and-review-agent-changes}

- **Consulter les exécutions :** ouvrez le menu **`⋯`** de l’espace de travail d’une automatisation dans la barre latérale gauche et choisissez **Show Runs…** (ou exécutez `leapmux automation runs "Fix CI on main"`) pour voir l’état, la durée et les worktrees conservés de chaque exécution, ou pour choisir **Pause** ou lancer **Run Now**.
- **Examiner les modifications d’automatisations par les agents :** si un agent crée, modifie ou supprime une automatisation, **New Automation**, **Changed Automation** ou **Deleted Automation** apparaît dans [Onglets qui ont besoin de vous](/docs/workspace/attention/). Cliquez sur **Review…** pour examiner chaque champ modifié, ou sur **Restore** pour restaurer une version antérieure.
- **Examiner les modifications apportées par les agents aux rôles et aux paramètres par défaut au démarrage :** lorsqu’un agent crée, modifie ou supprime un rôle du compte, modifie des instructions, active ou désactive la mémoire partagée ou modifie les paramètres par défaut au démarrage, la modification s’applique immédiatement et publie une carte dans **Tabs That Need You**. Cliquez sur **Review…** pour examiner les modifications cumulées et les versions antérieures, cliquez sur **Restore** pour revenir en arrière (y compris pour restaurer les entrées supprimées avec un rôle), ou cliquez sur **Acknowledge** pour conserver l’état actuel.
- **Laisser un agent écrire de nouvelles automatisations :** installez les [Agent Skills](/docs/cli/agent-skills/) dans **Preferences → Developer Tools**, puis appelez `/leapmux-automations` dans n’importe quel onglet d’agent et décrivez le calendrier ou la vérification souhaités. L’agent écrit le fichier YAML, teste chaque vérification avec `leapmux automation test --file <path>` et crée l’automatisation pour vous.

## Étapes suivantes {#next-steps}

- [Créer une automatisation](/docs/automations/create-an-automation/) : toutes les options du formulaire **New Automation**.
- [Vérifications et conditions](/docs/automations/checks/) : codes de sortie, règles de shell et autres exemples testés.
- [Exécutions, nettoyage et modifications par les agents](/docs/automations/runs/) : conservation, nettoyage des worktrees et confiance accordée aux dossiers.
- [Mémoire partagée et rôles](/docs/workspace/shared-memory/) : rôles du compte, portées de la mémoire et **Tidy Up Regularly…**.
