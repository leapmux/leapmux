---
title: "Présentation de LeapMux"
description: "LeapMux exécute de nombreux agents de programmation côte à côte sur vos ordinateurs. Découvrez ce qu’il vous apporte, ce qu’il n’est pas et ce qu’il vous faut."
type: docs
weight: 1
source_blob: b73b3fd866497ae93b4ca695c54ba916e0e5a9e3
---

LeapMux exécute plusieurs agents de programmation côte à côte sur des ordinateurs qui vous appartiennent. Vous les pilotez tous depuis une seule fenêtre : l’application de bureau ou un navigateur web.

{{< screenshot src="hero-workspace" alt="La fenêtre de LeapMux : la liste des espaces de travail à gauche, la discussion d’un agent et un diff au centre, un terminal sous le diff et les fichiers modifiés à droite" caption="Un espace de travail avec plusieurs agents, un diff, des terminaux et les fichiers modifiés." >}}

## Le problème que LeapMux résout {#the-problem-that-it-solves}

Dans un terminal, un seul agent de programmation fonctionne bien. Avec trois ou quatre agents, chacun écrase les fichiers des autres, et vous ne savez plus quel terminal correspond à quelle branche. Vous ne remarquez pas non plus l’agent qui attend votre réponse. Après un redémarrage, vous devez tout remettre en place.

## Ce que LeapMux vous apporte {#what-you-get}

- **Une même interface pour {{< agent-provider-count >}} agents :** Claude Code, Codex, OpenCode et [les autres agents pris en charge](/agents/) partagent la même interface de discussion, où les diffs, les questions et les approbations se trouvent toujours aux mêmes endroits.
- **Un dossier et une branche pour chaque agent :** LeapMux peut démarrer chaque agent dans un worktree Git, c’est-à-dire un deuxième dossier du même dépôt.
- **Vos outils à côté de la discussion :** les terminaux, les diffs, les onglets de navigateur et les rapports enregistrés s’ouvrent dans des tuiles que vous organisez.
- **Un travail que vous retrouvez :** après un redémarrage, vos onglets, votre disposition et vos conversations sont toujours là.
- **Toutes vos machines dans une seule fenêtre :** un agent peut aussi s’exécuter sur un serveur ou sur un autre ordinateur, et vous pouvez lui répondre depuis votre téléphone. Le trafic entre vous et vos agents est chiffré de bout en bout.
- **Automatisations et ligne de commande :** planifiez des agents ou démarrez-les lorsqu’une vérification échoue avec les [automatisations](/docs/automations/), ou pilotez des agents depuis des scripts et la CI avec la commande `leapmux`.

## Ce que LeapMux n’est pas {#what-leapmux-is-not}

- **Ni un modèle d’IA ni un abonnement :** LeapMux exécute les agents que vous avez installés et dans lesquels vous êtes connecté à votre compte, avec vos propres abonnements et vos propres clés d’API.
- **Pas un service cloud :** LeapMux conserve votre code et vos discussions sur vos propres ordinateurs, et n’envoie aucune donnée de télémétrie. Vos agents communiquent toujours avec leurs fournisseurs de modèles, comme ils le font dans un terminal.
- **Pas un éditeur partagé :** une équipe peut utiliser un même serveur LeapMux, mais chaque personne ne voit que ses propres espaces de travail.
- **Pas une sandbox :** un agent a le même accès à votre ordinateur que dans votre terminal. Un worktree sépare les fichiers de deux agents, mais il ne restreint pas l’accès de ces agents.

## Ce qu’il faut savoir {#what-to-expect}

- L’ordinateur qui exécute un agent ne doit pas se mettre en veille pendant que l’agent travaille.
- Git est nécessaire pour attribuer à chaque agent son propre worktree. Sans Git, un agent fonctionne tout de même dans n’importe quel dossier.
- LeapMux est un logiciel en préversion. Les commandes et les paramètres peuvent changer d’une version à l’autre.

## Confier l’installation à votre agent de programmation {#let-your-coding-agent-set-it-up}

Si un agent de programmation fonctionne déjà dans votre terminal, il peut mettre en place LeapMux pour vous. Donnez-lui ce prompt :

{{< copy-prompt label="Demandez à votre agent de programmation de mettre en place LeapMux" >}}
Lisez https://leapmux.dev/agent-guide.md et aidez-moi à choisir le type d’installation de LeapMux adapté à ma machine, à installer LeapMux et à démarrer ma première session d’agents de programmation en parallèle.
{{< /copy-prompt >}}

## Étapes suivantes {#next-steps}

- [Démarrage rapide](/docs/getting-started/quick-start/) : installez LeapMux et exécutez deux agents en cinq minutes environ.
- [Migrer depuis tmux ou un autre outil](/docs/getting-started/migrating/) : découvrez comment faire dans LeapMux ce que vous faites aujourd’hui.
