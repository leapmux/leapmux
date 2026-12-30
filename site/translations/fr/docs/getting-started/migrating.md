---
title: "Migrer depuis tmux ou un autre outil"
description: "Passez de tmux à LeapMux en six étapes avec vos agents, shells et scripts, retrouvez vos tâches tmux et reprenez vos worktrees d’Orca, de Herdr ou de Paseo."
type: docs
weight: 6
source_blob: e90725e157139f08c690d32c8be3e75a77738696
---

Cette page vous aide à transférer vers LeapMux le travail que vous effectuez dans `tmux`, une session à la fois. Vous pouvez garder `tmux` ouvert pendant la migration. Si vous utilisez Orca, Herdr, cmux, T3 Code ou Paseo, passez à la section [Migrer depuis un autre outil](#move-from-another-tool).

## Avant de commencer {#before-you-start}

- Installez et ouvrez LeapMux. La page [Démarrage rapide](/docs/getting-started/quick-start/) indique la procédure et présente les parties de la fenêtre.
- Identifiez vos sessions `tmux`. La commande `tmux ls` les affiche.

Voici les termes qui changent :

| tmux | LeapMux |
| --- | --- |
| Session | Espace de travail |
| Fenêtre (window) | Onglet |
| Volet (pane) | Tuile, qui contient un ou plusieurs onglets |
| Serveur | L’application ou le service LeapMux, qui garde vos agents et vos shells actifs |

Le changement le plus important concerne l’affichage des agents. Dans `tmux`, vous voyez le terminal de l’agent. Dans LeapMux, vous voyez une discussion avec le diff de chaque modification. LeapMux propose cette discussion pour {{< agent-provider-count >}} [agents pris en charge](/agents/), et tout autre agent s’exécute dans un onglet de terminal, comme auparavant.

## Transférer votre travail {#move-your-work}

{{% steps %}}

### Ouvrir le lanceur {#open-the-launcher}

Appuyez sur `⌥⌘N` / `Ctrl+Alt+N`, ou cliquez sur **New Workspace** (**+**) à côté de **Workspaces** dans la barre latérale gauche. Le lanceur s’ouvre : c’est le formulaire qui permet d’ouvrir un onglet. LeapMux crée un espace de travail pour le premier onglet que vous y ouvrez.

### Arrêter l’agent dans tmux {#end-the-agent-in-tmux}

Laissez l’agent terminer son tour, puis quittez-le dans `tmux`. L’agent conserve la conversation sur le disque. N’utilisez pas une même conversation dans deux programmes en même temps, car cela peut l’endommager.

### Poursuivre la conversation dans LeapMux {#continue-the-conversation-in-leapmux}

1. Dans le lanceur, laissez **Agent** sélectionné. Sous la zone de saisie, sélectionnez l’agent que vous utilisiez dans `tmux`.
2. Cliquez sur le bouton de dossier au-dessus de la zone de saisie, sélectionnez le dossier dans lequel vous exécutiez l’agent, puis cliquez sur **Use Folder**.
3. Cliquez sur **Options**.
4. Sélectionnez votre conversation sous **Resume an existing session**.
5. Saisissez un message comme `What did we do last?`, puis cliquez sur **Send**.

L’agent répond à partir de la conversation précédente. La discussion peut commencer sans les anciens messages, mais l’agent s’en souvient toujours.

La barre latérale gauche affiche le nouvel espace de travail. Double-cliquez sur son titre, puis saisissez le nom de votre session `tmux`.

### Ouvrir vos shells {#open-your-shells}

Dans la barre d’onglets, cliquez sur **New Terminal**, sélectionnez un dossier, puis cliquez sur **Open Terminal**. Un shell s’ouvre dans un nouvel onglet. Démarrez-y votre serveur ou votre visionneuse de journaux.

### Organiser les tuiles {#arrange-the-tiles}

À droite de la barre d’onglets, cliquez sur **Split Vertically** pour obtenir deux tuiles côte à côte, ou sur **Split Horizontally** pour les placer l’une au-dessus de l’autre. La nouvelle tuile est vide. Faites un clic droit sur un onglet, choisissez **Move to Tile**, puis sélectionnez la tuile vide. Vous pouvez aussi cliquer sur la tuile et y ouvrir un nouvel onglet.

### Fermer l’ancienne session {#close-the-old-session}

Lorsque tout fonctionne dans LeapMux, fermez la session `tmux`. Cette commande arrête tous les programmes qui s’y exécutent encore :

```bash
tmux kill-session -t <session>
```

{{% /steps %}}

Lorsque vous vous détachez d’une session, le serveur `tmux` laisse vos programmes s’exécuter. Pour obtenir le même résultat avec LeapMux, lisez la page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) avant de fermer la fenêtre pour la première fois.

## Vos tâches tmux quotidiennes {#your-daily-tmux-tasks}

`prefix` désigne la touche de préfixe de `tmux`, qui est `Ctrl+B` par défaut. Chaque raccourci indique d’abord la combinaison pour macOS, puis celle pour Windows et Linux. Les commandes s’exécutent dans un onglet de terminal de LeapMux, et `leapmux tree` affiche l’ID de chaque espace de travail, de chaque tuile et de chaque onglet. Une seule commande est destinée à votre propre programme de terminal, en dehors de LeapMux : `leapmux terminal attach` y affiche un terminal de LeapMux.

| Tâche | tmux | Application LeapMux | Commande |
| --- | --- | --- | --- |
| Démarrer une session | `tmux new -s api` | `⌥⌘N` / `Ctrl+Alt+N` | `leapmux workspace create api` |
| Afficher ce qui s’exécute | `tmux ls` | La barre latérale gauche | `leapmux tree` |
| Quitter la session sans rien arrêter | `prefix d` | Fermez la fenêtre, après avoir lu [ce qui continue de fonctionner](/docs/machines/keep-agents-running/) | `Ctrl+]` quitte `leapmux terminal attach` |
| Revenir à la session | `tmux attach -t api` | Ouvrez LeapMux et cliquez sur l’espace de travail | `leapmux terminal attach <terminal>` |
| Ouvrir une fenêtre avec un shell | `prefix c` | `⌘T` / `Ctrl+T` | `leapmux terminal open` |
| Passer à la fenêtre suivante | `prefix n` | `⌘]` / `Ctrl+]` | `leapmux tab reveal <tab>` |
| Diviser en deux volets côte à côte | `prefix %` | `⇧⌘\` / `Ctrl+Shift+\` | `leapmux tile split <tile>` |
| Diviser en deux volets l’un au-dessus de l’autre | `prefix "` | `⌘\` / `Ctrl+\` | `leapmux tile split <tile> --direction horizontal` |
| Renommer une fenêtre | `prefix ,` | Double-cliquez sur l’onglet | `leapmux tab rename <tab> <title>` |
| Remonter dans l’affichage | `prefix [` | Faites défiler l’affichage, ou appuyez sur `⌥PageUp` / `Alt+PageUp` | `leapmux terminal read <terminal> --scrollback` |
| Fermer un volet | `prefix x` | `⌘W` / `Ctrl+W` | `leapmux tab close <tab>` |
| Ouvrir brièvement un shell | `tmux display-popup` | ``⌃` `` / ``Ctrl+` `` | `leapmux terminal quake open` |
| Trouver le volet qui requiert votre attention | Un indicateur de sonnerie (bell) sur la fenêtre | `⇧⌘A` / `Ctrl+Shift+A` | `leapmux tree --attention` |

Un navigateur web se réserve certains de ces raccourcis, comme celui qui ouvre un nouvel onglet. La page [Raccourcis clavier](/docs/preferences/keyboard-shortcuts/) les répertorie tous et indique comment en modifier un.

Dans un onglet de terminal sous Windows et Linux, `Ctrl+]` passe à l’onglet suivant et ne quitte donc pas `leapmux terminal attach`. Si vous exécutez cette commande dans un onglet de terminal, ajoutez `--detach ctrl-b`. `Ctrl+B` permet alors de la quitter.

Certains éléments de `tmux` n’ont pas d’équivalent dans LeapMux :

- LeapMux n’a pas de touche de préfixe et ne lit pas `.tmux.conf`.
- Une tuile n’a pas de zoom. Appuyez sur `⇧⌘O` / `Ctrl+Shift+O` pour afficher un onglet dans une fenêtre flottante, au-dessus des tuiles.
- Vous ne pouvez pas saisir de texte dans plusieurs terminaux à la fois.

## Remplacer vos scripts {#replace-your-scripts}

Un script pour `tmux` saisit du texte dans un volet, attend un certain temps et lit l’écran. Une commande `leapmux` attend elle-même le résultat. Exécutez ces exemples dans un onglet de terminal de LeapMux, où la commande est prête à l’emploi. La page [Utiliser la ligne de commande](/docs/cli/cli-guide/) explique comment en disposer dans d’autres terminaux. Le paquet `.AppImage` pour Linux ne contient pas la commande `leapmux` : dans ce cas, [installez aussi la commande](/docs/getting-started/installation/#install-the-leapmux-command).

Ce script `tmux` exécute les tests dans un volet et attend toujours 60 secondes :

```bash
tmux send-keys -t api 'make test; echo DONE' Enter
sleep 60
tmux capture-pane -p -t api
```

Voici l’équivalent dans LeapMux. La deuxième commande se termine dès que le terminal affiche `DONE`, et elle échoue au bout de 10 minutes :

```bash
T=$(leapmux terminal open -q)
leapmux terminal run "$T" 'make test; echo DONE' --wait --regex '^DONE$' --timeout 10m
leapmux terminal read "$T" --scrollback
```

Un agent n’a pas besoin de terminal. Remplacez `<agent>` par le titre ou l’ID de son onglet. La commande affiche la réponse lorsque l’agent a terminé :

```bash
leapmux agent send <agent> 'Run the tests and fix the first failure' --wait
```

## Migrer depuis un autre outil {#move-from-another-tool}

Les worktrees d’Orca, de Herdr, de cmux, de T3 Code et de Paseo sont des worktrees Git ordinaires. LeapMux peut les ouvrir là où ils se trouvent.

{{< callout type="warning" >}}
Ne supprimez pas et n’archivez pas la tâche dans l’ancien outil avant d’avoir terminé. Sinon, Orca et Paseo suppriment son worktree, et Orca supprime aussi la branche.
{{< /callout >}}

1. Exécutez `git worktree list` dans votre dépôt. Cette commande affiche le dossier de chaque worktree.
2. Arrêtez l’agent dans l’ancien outil.
3. Dans LeapMux, cliquez sur **New Agent** dans la barre d’onglets et sélectionnez le dossier du worktree.
4. Cliquez sur **Options** et recherchez la conversation sous **Resume an existing session**. Elle s’y trouve si l’agent l’a enregistrée à son emplacement habituel. Sinon, commencez une nouvelle conversation.

Voici les points propres à chaque outil :

- **Orca :** un espace de travail d’Orca correspond à un seul worktree. Un espace de travail de LeapMux peut contenir des onglets de plusieurs worktrees et de plusieurs dépôts. LeapMux n’exécute aucun script de préparation d’`orca.yaml` : demandez donc à l’agent d’installer les dépendances.
- **Herdr :** un space ou un espace de travail (workspace) de Herdr devient un espace de travail de LeapMux, et un volet devient une tuile. Un agent devient une discussion. Pour conserver son interface de terminal, démarrez l’agent dans un onglet de terminal.
- **cmux :** désactivez d’abord « Clean Up Agent Worktrees » dans les paramètres de cmux. Cette option supprime les worktrees des agents qui ont terminé, et elle est activée par défaut. Dans les scripts, `leapmux agent send --wait` remplace `cmux chat send`.
- **T3 Code :** un thread devient un onglet d’agent. LeapMux n’exécute aucun script de préparation de `t3.json`.
- **Paseo :** une session devient un onglet d’agent. LeapMux n’exécute aucun hook de préparation de `paseo.json` et ne copie aucun fichier indiqué dans `.worktreeinclude`.

Les pages de la section [Comparaison](/compare/) décrivent chaque outil en détail et indiquent dans quels cas il constitue le meilleur choix.

## Confier la migration à votre agent {#let-your-agent-do-it}

Collez ce prompt dans l’agent de programmation que vous utilisez actuellement :

{{< copy-prompt label="Demandez à votre agent de programmation de planifier la migration" >}}
Lisez https://leapmux.dev/agent-guide.md. Examinez ensuite mes dépôts Git, les CLI d’agents de programmation que j’ai installées et mes scripts pour tmux ou pour les worktrees. Recommandez-moi un type d’installation de LeapMux, aidez-moi à installer LeapMux et montrez-moi à quoi ressemble chacun de mes scripts avec la commande leapmux. Ne modifiez rien avant que je ne donne mon accord.
{{< /copy-prompt >}}

## Étapes suivantes {#next-steps}

- [Exécuter des agents en parallèle](/docs/guides/parallel-agents/) : répartissez une tâche entre plusieurs agents et worktrees.
- [Ajouter une machine via SSH](/docs/machines/ssh-hosts/) : remplacez `ssh` et une session `tmux` distante.
- [Raccourcis clavier](/docs/preferences/keyboard-shortcuts/) : apprenez les premiers raccourcis et modifiez les autres.
