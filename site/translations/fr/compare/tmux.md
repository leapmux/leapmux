---
title: "LeapMux et tmux"
description: "LeapMux ou tmux pour vos agents : un espace de travail avec discussions, diffs et worktrees, ou de simples terminaux, et les cas où chacun convient le mieux."
weight: 1
source_blob: f1944155640dbb3441fe8fbc8124641e67c80365
---

`tmux` est un multiplexeur de terminaux. Il maintient des shells actifs sur une machine, et de nombreuses personnes exécutent chaque agent de programmation dans l’un de ses volets. LeapMux est un espace de travail pour les agents de programmation, avec une discussion pour chaque agent, des diffs et des worktrees Git.

Les informations sur `tmux` figurant sur cette page proviennent de son manuel et de son dépôt, consultés le {{< compare-checked >}}.

## La différence principale {#the-main-difference}

`tmux` affiche le terminal de chaque programme sans savoir de quel programme il s’agit. Il peut marquer une fenêtre qui émet un signal sonore. La version de développement peut aussi afficher un état comme `blocked`, lorsque l’agent le communique par le protocole OSC 7501.

LeapMux utilise le protocole natif de chaque agent. Il affiche donc une discussion, le diff de chaque modification et les demandes d’approbation des agents qui en émettent. Il sait si un agent travaille ou vous attend, et il répertorie les agents en attente.

## Correspondance des concepts {#how-the-concepts-map}

{{< compare-table tool="tmux" >}}

Pour les raccourcis clavier et les commandes du quotidien, consultez la section [Vos tâches tmux quotidiennes](/docs/getting-started/migrating/#your-daily-tmux-tasks).

## Quand choisir tmux {#choose-tmux-when}

- Vous souhaitez un petit outil que vous pouvez installer sur presque toutes les machines Unix, sans application ni page web.
- Vous travaillez dans un terminal via SSH et vous ne souhaitez rien d’autre.
- Vous exécutez un ou deux agents, et leur propre interface de terminal vous suffit.
- Vous avez besoin d’un outil stable depuis de nombreuses années. LeapMux est un logiciel en préversion.
- Vous avez besoin d’une licence open source permissive. `tmux` est sous licence ISC, tandis que LeapMux est un logiciel à [code source disponible (source-available)](/docs/reference/legal/).

## Quand choisir LeapMux {#choose-leapmux-when}

- Vous exécutez plusieurs agents, et vous ne savez plus lequel vous attend.
- Vous souhaitez que LeapMux crée un worktree Git pour chaque agent et vous avertisse avant de supprimer des modifications non validées.
- Vous souhaitez lire les diffs dans une même interface pour tous les agents et citer des lignes d’un diff à l’agent.
- Vos agents s’exécutent sur une machine située derrière un NAT, et vous ne souhaitez pas ouvrir de port SSH.
- Vous souhaitez accéder à vos agents depuis un navigateur, y compris sur un téléphone.
- Vous souhaitez des scripts qui attendent un agent et lisent sa réponse au format JSON, et non à l’écran.

## Utiliser les deux {#use-both}

Vous pouvez démarrer `tmux` dans un onglet de terminal de LeapMux, car cet onglet est un terminal complet. Conservez une session `tmux` pour les tâches shell de longue durée, et exécutez vos agents dans des onglets de LeapMux.

## Migrer depuis tmux {#move-from-tmux}

La page [Migrer depuis tmux ou un autre outil](/docs/getting-started/migrating/) décrit la procédure. Vous pouvez poursuivre une conversation que vous avez commencée avec un agent dans `tmux`.
