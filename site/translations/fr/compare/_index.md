---
title: "Comparaison"
description: "LeapMux face à tmux, Orca, Herdr, cmux, T3 Code et Paseo : présentation de chaque outil, nombre d’agents pris en charge et cas où chacun est le meilleur choix."
breadcrumbs: false
cascade:
  type: docs
source_blob: 324ea5122a03ff9993096acada021f8e87c87197
---

LeapMux est l’un des outils qui permettent d’exécuter des agents de programmation en parallèle. Cette section le compare à six autres. Chaque page indique dans quels cas l’autre outil est le meilleur choix.

{{< cards >}}
  {{< card link="/compare/tmux/" title="LeapMux et tmux" icon="terminal" subtitle="Un multiplexeur de terminaux dans lequel de nombreuses personnes exécutent leurs agents." >}}
  {{< card link="/compare/orca/" title="LeapMux et Orca" icon="view-grid" subtitle="Une application de bureau open source pour exécuter des agents en parallèle dans des worktrees Git." >}}
  {{< card link="/compare/herdr/" title="LeapMux et Herdr" icon="collection" subtitle="Une application et un multiplexeur de terminaux open source pour les agents exécutés dans un terminal." >}}
  {{< card link="/compare/cmux/" title="LeapMux et cmux" icon="desktop-computer" subtitle="Une application Mac native pour les terminaux, les discussions avec des agents et les onglets de navigateur." >}}
  {{< card link="/compare/t3-code/" title="LeapMux et T3 Code" icon="chat-alt-2" subtitle="Une interface open source pour les agents, sur ordinateur, sur le web et sur téléphone." >}}
  {{< card link="/compare/paseo/" title="LeapMux et Paseo" icon="device-mobile" subtitle="Un environnement open source pour les agents, sur ordinateur, sur le web et sur téléphone." >}}
{{< /cards >}}

## En bref {#the-short-answer}

Choisissez **LeapMux** lorsque vos agents s’exécutent sur des machines qui vous appartiennent, que certaines de ces machines se trouvent derrière un NAT et que vous souhaitez héberger vous-même le relais. C’est aussi le bon choix lorsque plusieurs personnes utilisent un même serveur, chacune avec ses propres identifiants et ses espaces de travail privés.

Un autre outil est préférable dans les cas suivants :

- **Vous avez besoin d’une licence open source.** Les six outils en ont une pour leurs applications. LeapMux est un logiciel à code source disponible (source-available).
- **Vous souhaitez une application native pour téléphone.** Orca, Herdr, cmux, T3 Code et Paseo en ont une ; celles d’Orca et de cmux sont en version bêta. LeapMux fonctionne dans le navigateur d’un téléphone.
- **Vous souhaitez disposer de la gestion des pull requests et d’un éditeur à côté de vos agents.** Orca, T3 Code et Paseo offrent les deux. LeapMux n’a ni l’un ni l’autre : c’est un agent ou `gh` qui ouvre la pull request.
- **Vous souhaitez un script de préparation pour chaque nouveau worktree.** Orca, T3 Code et Paseo en exécutent un. Orca et Paseo copient aussi des fichiers ignorés par Git, comme `.env`. LeapMux crée le worktree uniquement à partir de Git.
- **Vous souhaitez un produit abouti, soutenu par une large communauté.** LeapMux est un logiciel en préversion, et il change souvent.

## Le nombre d’agents {#the-number-of-agents}

LeapMux propose une vue de discussion pour {{< agent-provider-count >}} agents, et chaque cellule de la [Matrice des fonctionnalités des agents](/docs/reference/agent-feature-matrix/) s’appuie sur un test de bout en bout automatisé. Tout autre agent en ligne de commande s’exécute dans un onglet de terminal. Certains outils prennent en charge davantage d’agents :

- Orca configure 42 agents et propose une discussion structurée pour 20 d’entre eux.
- Paseo intègre 11 agents et propose un catalogue d’au moins 37 agents compatibles avec l’Agent Client Protocol (ACP).
- T3 Code intègre 9 agents et exécute n’importe quel agent du registre ACP.
- Herdr, cmux et `tmux` exécutent n’importe quel agent dans un terminal. L’application de terminal de Herdr affiche l’état de 27 agents, et cmux présente sous forme de discussion les agents compatibles avec ACP.

## Présentation de chaque outil {#what-each-tool-is}

{{< compare-table >}}

Les informations sur les autres outils proviennent de leurs propres sites, de leur documentation et de leurs dépôts, consultés le {{< compare-checked >}}. Ces produits évoluent : vérifiez ces informations sur leurs sites avant de vous décider.

## Étapes suivantes {#next-steps}

- [Démarrage rapide](/docs/getting-started/quick-start/) : exécutez deux agents côte à côte en cinq minutes environ.
- [Migrer depuis tmux ou un autre outil](/docs/getting-started/migrating/) : emportez votre travail avec vous.
- [Modèle de confiance](/docs/security/trust-model/) : découvrez ce que le relais peut ou ne peut pas voir.
