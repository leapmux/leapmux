---
title: "LeapMux et cmux"
description: "Comparaison de LeapMux et de cmux, l’application Mac native pour terminaux, discussions et navigateur : plateformes, machines distantes et critères de choix."
weight: 4
source_blob: 12ec2ee2a4092b00da7d492600730e42ebed4c97
---

cmux est une application Mac native qui réunit des terminaux, des discussions avec des agents et des onglets de navigateur Chromium. LeapMux remplit un rôle similaire d’une autre manière : c’est un serveur doté d’une interface web, qui fonctionne sous macOS, Linux et Windows.

Cette page décrit cmux NEXT, la version que cmux.com propose comme téléchargement principal. Elle est en préversion et change chaque jour. L’ancienne version, cmux classic, diffère sur plusieurs points. Les informations sur cmux proviennent de son site, de sa documentation et de son dépôt, consultés le {{< compare-checked >}}.

## La différence principale {#the-main-difference}

cmux réunit tout dans une seule application sur votre Mac. N’importe quel agent s’exécute dans son propre terminal. Un agent compatible avec l’Agent Client Protocol (ACP) peut aussi s’exécuter sous la forme d’une discussion qui affiche ses appels d’outils et ses diffs. cmux entoure d’un anneau chaque volet qui requiert votre attention. Un assistant nommé Chief peut démarrer des agents et les surveiller.

LeapMux sépare l’interface des machines. La même interface fonctionne dans l’application de bureau et dans n’importe quel navigateur. Les agents s’exécutent sur votre ordinateur, sur des hôtes SSH ou sur des machines situées derrière un NAT, qui établissent une connexion sortante vers un serveur relais que vous hébergez. LeapMux présente une même interface de discussion pour tous les agents qu’il prend en charge.

Les deux outils créent des worktrees Git, configurent une machine distante via SSH et affichent des onglets de navigateur que les agents peuvent contrôler. Dans les deux cas, les agents peuvent continuer à s’exécuter après la fermeture de la fenêtre.

## Correspondance des concepts {#how-the-concepts-map}

{{< compare-table tool="cmux" >}}

## Quand choisir cmux {#choose-cmux-when}

- Vous travaillez sur un Mac et vous souhaitez une application native. cmux est écrit en Swift, repose sur un cœur en Rust et lit votre configuration Ghostty.
- Vous souhaitez, sur votre Mac, des onglets de navigateur avec les extensions Chrome et les cookies de votre propre Chrome. LeapMux exécute son navigateur sur la machine de l’agent et n’importe aucun cookie.
- Vous souhaitez voir immédiatement quel volet requiert votre attention. cmux l’entoure d’un anneau. LeapMux affiche un point sur l’onglet, et la barre latérale gauche répertorie les onglets qui attendent votre intervention.
- Vous souhaitez que l’éditeur héberge les machines qui exécutent vos agents. cmux vend des machines dans le cloud, tandis que LeapMux n’héberge rien.
- Vous souhaitez une application pour iPhone. Celle de cmux est en version bêta. LeapMux n’a pas d’application pour téléphone, mais fonctionne dans le navigateur d’un téléphone.
- Vous avez besoin d’une licence open source. L’application cmux est sous licence GPL 3.0 ou ultérieure. LeapMux est un logiciel à [code source disponible (source-available)](/docs/reference/legal/).

## Quand choisir LeapMux {#choose-leapmux-when}

- Vous travaillez sous Linux ou Windows, ou vous souhaitez l’interface complète dans un navigateur. L’application cmux nécessite un Mac. Le programme de terminal `cmux-tui` fonctionne sous macOS et Linux et dispose d’une interface web. Le site de cmux mentionne aussi Windows, mais nous n’avons trouvé aucune version de cmux pour ce système.
- Vos agents s’exécutent sur une machine située derrière un NAT, et vous souhaitez y accéder depuis n’importe quel navigateur au moyen d’un relais que vous hébergez. L’application cmux accède à vos machines via SSH ou Tailscale. Le programme distinct `cmux-tui` peut aussi utiliser Iroh, ou un relais chiffré que vous compilez et hébergez.
- Vous souhaitez héberger tous les composants serveur sans licence commerciale. La majeure partie des logiciels serveur de cmux est sous licence BUSL 1.1, qui exige une licence commerciale pour un usage en production, même lorsque vous les hébergez vous-même. LeapMux autorise l’usage interne dans une entreprise.
- Vous souhaitez que plusieurs personnes utilisent un même serveur, chacune avec ses propres identifiants et ses workspaces privés.
- Vous souhaitez que les approbations soient activées pour un nouvel agent. Dans cmux, une nouvelle discussion démarre avec un accès complet, et un paramètre permet de modifier ce comportement. LeapMux ne désactive jamais les approbations de lui-même, mais [quelques agents](/docs/agents/permissions/#what-a-new-agent-can-do), comme Pi, ne demandent jamais d’approbation.
- Vous souhaitez savoir, avant de commencer, ce qui fonctionne avec chacun des {{< agent-provider-count >}} agents pris en charge. Chaque cellule de la [Matrice des fonctionnalités des agents](/docs/reference/agent-feature-matrix/) s’appuie sur un test de bout en bout réussi.

## Utiliser les deux {#use-both}

Conservez cmux comme terminal et utilisez la commande `leapmux` dans un volet de cmux pour démarrer et contrôler des agents sur vos machines LeapMux. La commande fonctionne dans n’importe quel terminal. La page [Utiliser la ligne de commande](/docs/cli/cli-guide/) explique comment l’installer et vous connecter à votre compte.

## Migrer depuis cmux {#move-from-cmux}

LeapMux ouvre les worktrees de cmux tels quels, car ce sont des worktrees Git ordinaires. La page [Migrer depuis tmux ou un autre outil](/docs/getting-started/migrating/) décrit la procédure.
