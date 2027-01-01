---
title: "Agent Skills"
description: "Apprenez à vos agents à répartir une tâche, à demander un deuxième avis, à transmettre un travail et à publier des artefacts. Installation et mises à jour."
type: docs
weight: 7
source_blob: 195991add38c860587b5760e23da58549c382308
---

Avec les Agent Skills, un agent peut faire dans LeapMux ce que vous faites vous-même : démarrer d’autres agents, les attendre, répondre à leurs questions et combiner leur travail. Un skill est un fichier texte qui contient des instructions, qu’un agent de programmation lit lorsqu’il en a besoin. LeapMux en contient huit.

## Ce que vous pouvez demander {#what-you-can-ask-for}

Commencez par [installer les skills](#install-the-skills). Envoyez ensuite un message comme ceux-ci à un agent dans LeapMux :

| Je veux | Message à envoyer | Ce qui se passe |
| --- | --- | --- |
| Terminer plus vite une tâche de grande ampleur | `/leapmux-delegate Add a rate limit to the login: one agent for src/, one for docs/` | Chaque agent reçoit son propre worktree et s’ouvre dans un onglet enfant. Votre agent relit et teste le résultat combiné. |
| Demander un deuxième avis | `/leapmux-review --role Reviewer Review the change on this branch against main` | Un ou plusieurs agents issus d’un [rôle](/docs/workspace/shared-memory/#give-an-agent-a-role) ou de fournisseurs de modèles différents lisent la modification (passez `--role <role>`, `--reviewers 2` ou `--provider`). Votre agent regroupe les problèmes signalés et vérifie chacun d’eux. |
| Trancher une question difficile | `/leapmux-council --role Architect Why does this test fail only on Linux?` | Deux agents ou plus (les fournisseurs que vous indiquez, tous les agents prêts d’un rôle jusqu’à `--members <n>`, ou des candidats de fournisseurs différents) examinent la question en même temps. Votre agent confronte leurs réponses au code. |
| Continuer avec un autre agent | `/leapmux-handoff --provider codex Finish the tests` | Un nouvel agent s’ouvre avec un résumé du travail, et votre agent s’arrête. |
| Conserver un plan, un rapport ou une maquette | `/leapmux-artifacts Write a migration plan` | Le résultat s’ouvre en tant qu’[artefact](/docs/workspace/artifacts/) avec gestion des versions. |
| Exécuter une tâche selon un calendrier ou si une vérification échoue | `/leapmux-automations Fix CI when main breaks` | Votre agent écrit une automatisation YAML, teste sa commande de vérification et l’enregistre sur le Worker. |
| Apprendre ou réparer quelque chose dans LeapMux | `/leapmux-help Why is my machine offline?` | Votre agent lit cette documentation et effectue des vérifications qui ne modifient rien. |

Lorsque plusieurs agents travaillent ensemble, chacun peut indiquer ce qu’il fait dans l’[état affiché à côté du titre de son onglet](/docs/cli/inside-a-tab/#tell-the-user-what-happens). Les skills intégrés effacent ces indications temporaires à la fin de chaque tour. Dans l’onglet de l’agent qui coordonne le travail, le compteur ne concerne que la phase en cours. Par exemple, `2/3 reviews` signifie que deux des trois agents relecteurs ont remis leur rapport. L’agent qui coordonne le travail doit encore vérifier les problèmes signalés.

Le huitième skill, `leapmux`, explique la commande `leapmux`. Les autres s’appuient sur lui, et un agent le lit aussi lorsque vous demandez autre chose, par exemple « Ouvrez un terminal et démarrez le serveur de développement ».

- Si votre agent ne reconnaît pas un message qui commence par `/`, écrivez une phrase ordinaire : « Utilisez le skill leapmux-delegate pour répartir cette tâche. »
- Les agents démarrés par un skill suivent vos [paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults) pour **Agents that an agent opens** (autorisations **Smart** par défaut), sauf si un rôle choisi ou une option explicite les définit.
- Lorsque vous n’indiquez ni `--provider` ni `--role`, `/leapmux-review` et `/leapmux-council` consultent le texte **When to use it** de vos rôles avant de recourir à des candidats de fournisseurs différents.
- Les skills utilisent la commande `leapmux`. Ils ne fonctionnent pas dans la version `.AppImage` de LeapMux Desktop, qui ne la contient pas.

Les pages [Exécuter des agents en parallèle](/docs/guides/parallel-agents/) et [Demander un deuxième avis](/docs/guides/second-opinion-review/) présentent des exemples complets.

## Afficher les étapes clés dans vos propres skills {#show-milestones-in-your-own-skills}

Indiquez à votre agent les étapes clés de la tâche. Le [guide sur l’état des onglets](/skills/leapmux/references/tab-status.md) explique comment les afficher, y compris lorsqu’un skill appelle un autre skill ou attend une approbation. La CLI inclut ce guide même si vous n’avez jamais installé les skills.

Vous pouvez ajouter cette règle aux instructions de votre agent, par exemple dans `AGENTS.md`.

> Si une procédure ou une mission précise les étapes clés à afficher sur l’onglet et que la variable `LEAPMUX_CONTROL_SOCK` est définie et non vide, exécutez `leapmux guide tab-status` et suivez les règles d’affichage des étapes clés. Seul l’agent qui exécute la mission dans son propre onglet indique sa progression.

Précisez ensuite les étapes clés dans un skill ou dans la description de la tâche. Cet exemple concerne la publication d’une version.

> Utilisez le rôle `release` pour indiquer votre progression. Affichez `Preparing` à 0 %, puis `Verifying` de 20 % à 80 % en fonction du nombre de vérifications terminées, et `Publishing` à 80 %. N’affichez `Released` à 100 % qu’une fois la publication réussie.

L’agent exécute les commandes de mise à jour de l’état. Le résultat final reste visible sur l’onglet jusqu’à ce que quelqu’un remplace ou efface l’entrée, que l’onglet se ferme ou que son Worker s’arrête.

## Installer les skills {#install-the-skills}

Activez l’interrupteur **Coding agents** dans **Preferences → Developer Tools** pour chaque machine qui exécute des agents. La page [Configurer les outils de développement](/docs/cli/developer-tools/) décrit les étapes, ainsi que la façon de réparer ou de supprimer les skills. Démarrez ensuite un nouvel agent, car un agent déjà en cours d’exécution ne lit pas toujours les nouveaux skills.

{{< screenshot src="preferences-agent-skills" alt="La page Developer Tools dans Preferences, avec les interrupteurs Terminal et Coding agents pour une machine" caption="L’interrupteur Coding agents installe tous les skills sur cette machine." >}}

### Installer seulement certains skills {#install-only-some-of-them}

`leapmux skill install` vous donne davantage de contrôle :

```sh
# Deux skills, pour tous vos projets
leapmux skill install leapmux-review leapmux

# Tous les skills, uniquement pour le dépôt du dossier actuel
leapmux skill install --all --scope project

# Tous les skills sur une autre machine, avec les mises à jour
leapmux skill install --all --worker name:build-box --auto-sync
```

À son démarrage, LeapMux met à jour les copies situées dans votre dossier personnel lorsque l’interrupteur **Coding agents** est activé pour la machine, ou lorsque vous les avez installées avec `--worker` et `--auto-sync`. Dans tous les autres cas, et toujours pour un dépôt, exécutez de nouveau la commande après une mise à jour de LeapMux. `leapmux skill status` indique quelles copies ne sont plus à jour.

### Emplacement des skills {#where-the-skills-go}

| `--target` | Dossier | Utilisé sans `--target` |
| --- | --- | --- |
| `agents` | `~/.agents/skills` | Toujours |
| `claude` | `~/.claude/skills`, ou `skills` dans `CLAUDE_CONFIG_DIR` | Si `~/.claude` existe |
| `codex` | `~/.codex/skills` | Si le dossier existe |
| `antigravity` | `~/.gemini/config/skills` | Si le dossier existe |
| `hermes` | `~/.hermes/skills`, ou `skills` dans `HERMES_HOME` | Si le dossier existe |
| `dir:<path>` | Un dossier de votre choix, sur votre propre ordinateur | Jamais |

Avec `--scope project`, les dossiers se trouvent dans le dépôt, par exemple `.agents/skills` et `.claude/skills`. Ajoutez-les à un commit pour partager les skills avec votre équipe.

### Installer sans LeapMux {#install-without-leapmux}

`npx skills add leapmux/leapmux` installe les skills depuis le dépôt GitHub. Vous y trouvez leur version la plus récente, qui peut décrire des fonctionnalités absentes de votre version de LeapMux.

## Modifier un skill {#change-a-skill}

Vous pouvez modifier les fichiers installés. LeapMux ne remplace pas les fichiers que vous avez modifiés. Il ne les met donc pas non plus à jour.

- Pour comparer votre copie avec l’original, exécutez `leapmux skill diff leapmux-review`. Dans l’application, ouvrez la ligne de la machine dans **Developer Tools**, puis choisissez **View Diff**.
- Pour revenir à l’original, choisissez **Reset to Bundled** dans l’application, ou exécutez `leapmux skill install leapmux-review --force`. L’application enregistre d’abord une sauvegarde de votre copie.
- Pour supprimer un skill, exécutez `leapmux skill uninstall leapmux-review`. Ajoutez `--dry-run` pour voir au préalable ce que la commande supprime.

## Lire un skill {#read-a-skill}

`leapmux skill show leapmux-review` affiche un skill dans un shell. `leapmux guide` affiche le skill `leapmux`, ou l’une de ses sections. Vous pouvez aussi lire chaque skill ici :

| Skill | Autres pages du skill |
| --- | --- |
| [`leapmux`](/skills/leapmux/SKILL.md) | [Choix des agents](/skills/leapmux/references/choose-agents.md), [état de l’onglet](/skills/leapmux/references/tab-status.md), [supervision des agents](/skills/leapmux/references/supervise-agents.md), [Worktrees](/skills/leapmux/references/worktree-coordination.md), [vérifications du travail combiné](/skills/leapmux/references/integration-verification.md), [commandes à distance](/skills/leapmux/references/remote-execution.md), [commandes du navigateur](/skills/leapmux/references/browser.md), [mémoire partagée](/skills/leapmux/references/memory.md), [détails des commandes](/skills/leapmux/references/command-details.md) |
| [`leapmux-artifacts`](/skills/leapmux-artifacts/SKILL.md) | [Formats et limites](/skills/leapmux-artifacts/references/artifact-authoring.md) |
| [`leapmux-automations`](/skills/leapmux-automations/SKILL.md) | [Commandes de vérification et fichiers complets](/skills/leapmux-automations/references/checks.md) |
| [`leapmux-delegate`](/skills/leapmux-delegate/SKILL.md) | |
| [`leapmux-review`](/skills/leapmux-review/SKILL.md) | [Schémas pour une relecture](/skills/leapmux-review/references/review-schemas.md) |
| [`leapmux-council`](/skills/leapmux-council/SKILL.md) | [Examen croisé](/skills/leapmux-council/references/cross-examination.md) |
| [`leapmux-handoff`](/skills/leapmux-handoff/SKILL.md) | |
| [`leapmux-help`](/skills/leapmux-help/SKILL.md) | |

## Donner cette documentation à un agent {#give-an-agent-these-docs}

Un agent qui ne dispose pas des skills peut lire la documentation au format Markdown. [llms.txt](/llms.txt) répertorie toutes les pages et tous les skills.

## Pages associées {#related}

- [Utiliser la ligne de commande](/docs/cli/cli-guide/) : la commande que les skills utilisent.
- [Commandes dans un onglet](/docs/cli/inside-a-tab/) : ce qu’un agent peut et ne peut pas faire dans un onglet.
- [Commandes relatives aux skills](/docs/reference/commands/devtools/) : toutes les options de `leapmux skill`.
