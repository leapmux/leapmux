---
title: "Se repérer dans une longue discussion"
description: "Retrouvez vos prompts, les erreurs et le premier nouveau message d’une longue discussion : en-tête, plan, rail de défilement et raccourcis clavier."
type: docs
weight: 6
source_blob: 67830f5eed1132d9766cb66a1cff778487a7629e
---

Cette page explique comment trouver un endroit précis dans une longue discussion : l’un de vos prompts, une erreur ou le premier message que vous n’avez pas encore lu. Toutes ces méthodes fonctionnent pour l’ensemble de la discussion, y compris pour les anciens messages que le navigateur n’a pas encore chargés.

LeapMux marque les endroits importants d’une discussion. Un endroit marqué est un *repère* : vos prompts et vos réponses, la fin de chaque tour, les erreurs, les rapports des sous-agents et les compactages du contexte.

{{< video-clip src="transcript-navigation" alt="Le pointeur survole le rail de défilement et ouvre la liste des endroits proches, clique sur l’un d’eux pour y accéder, passe d’un prompt à l’autre avec les flèches de l’en-tête, ouvre le plan, le filtre sur Needs you et revient avec le bouton Back" caption="Déplacez-vous avec le rail de défilement, passez d’un prompt à l’autre avec l’en-tête, filtrez le plan et revenez en arrière." >}}

## Passer d’un prompt à l’autre {#move-between-your-prompts}

L’en-tête au-dessus de la discussion affiche le prompt auquel correspondent les messages à l’écran. Lorsque plusieurs tours ont suivi un même prompt, il affiche aussi le tour, comme `turn 2 of 3`. Trois boutons se trouvent à son extrémité droite :

- **Previous Prompt** (flèche vers le haut) et **Next Prompt** (flèche vers le bas) mènent au prompt précédent ou au prompt suivant. Les raccourcis sont `⌥⌘↑` / `Ctrl+Alt+↑` et `⌥⌘↓` / `Ctrl+Alt+↓`. Après le dernier prompt, la flèche vers le bas mène à la fin de la discussion.
- **Go Back in Chat** (flèche courbe, `⌥⌘B` / `Ctrl+Alt+B`) revient à l’endroit où vous étiez avant de commencer à vous déplacer dans la discussion, tandis que la commande globale **Go Back** (`⌘[` / `Alt+←`) recule d’un déplacement à la fois. Le bouton **Go Back in Chat** est bleu-vert lorsqu’il existe un endroit auquel revenir.

Avec `⌥⌘E` / `Ctrl+Alt+E`, vous passez à l’erreur suivante. La page [Raccourcis clavier](/docs/preferences/keyboard-shortcuts/) répertorie tous les raccourcis utilisables dans une discussion et explique comment les modifier.

## Rechercher et filtrer avec le plan {#search-and-filter-with-the-outline}

Cliquez sur l’en-tête, ou appuyez sur `⌥⌘O` / `Ctrl+Alt+O`, pour ouvrir le plan (**Outline**). Il répertorie vos prompts, du plus récent au plus ancien. Cliquez sur une ligne pour y accéder.

{{< screenshot src="transcript-outline-panel" alt="Le plan sur la partie droite d’une discussion, avec 21 prompts, les filtres All, Needs you, Errors et Reports, le champ Filter prompts et une liste de prompts avec leur heure, leur durée et leur nombre de tours" caption="Le plan, qui répertorie chaque prompt avec son heure, sa durée et ses tours." >}}

- Pour trouver un prompt d’après son texte, utilisez le champ **Filter prompts**.
- Pour voir ce qui s’est passé après un prompt, cliquez sur la flèche à côté de celui-ci.
- Pour n’afficher que certains repères, choisissez un filtre :
  - **Needs you** affiche les tours terminés, interrompus et en échec, ainsi que les erreurs de l’agent.
  - **Errors** affiche ce qui a échoué : des tours, des étapes isolées et des erreurs de l’agent.
  - **Reports** affiche les rapports des sous-agents.

Un compactage du contexte apparaît sous **All**, en dessous du prompt qui le précède.

Sur un téléphone et dans une tuile étroite, le plan s’ouvre sur toute la largeur de la discussion. Appuyez en dehors du plan pour le fermer.

## Naviguer entre les titres d’un message {#jump-between-headings-in-a-message}

Un long message Markdown, un plan, un rapport ou un artefact Markdown intégré comportant au moins deux titres affiche un bouton flottant **Show Table of Contents** en haut à droite. Cliquez dessus pour ouvrir le panneau **Contents**, suivre le titre actif pendant le défilement de ce message et accéder directement à n’importe quelle section. Cliquez sur **Minimize Table of Contents** ou appuyez sur `Escape` pour le replier.

## Se déplacer avec le rail de défilement {#jump-with-the-scroll-rail}

Le rail de défilement est le bord droit d’une discussion plus longue que la tuile. LeapMux masque le rail tant que la discussion ne bouge pas. Il apparaît lorsque vous faites défiler la discussion, ou lorsque vous placez le pointeur sur le bord droit. Le rail représente toute la discussion par de petites marques :

| Marque | Ce qu’elle indique |
| --- | --- |
| Carrés à droite (bleu-vert) | Vos prompts et vos réponses. |
| Carrés à gauche | Les tours terminés (vert), interrompus (ambre) ou en échec (rouge), et les erreurs de l’agent (rouge). |
| Zone ombrée au milieu | Les autres événements, comme les rapports des sous-agents et les étapes en échec. |
| Trait court | Le début d’une nouvelle journée. |
| Trait bleu-vert avec un point | L’endroit où vous avez arrêté de lire. |
| Bloc gris | La partie de la discussion qui est à l’écran. |

{{< screenshot src="transcript-scroll-rail-lens" alt="Une longue discussion avec des marques le long de son bord droit, et une liste à côté du pointeur qui affiche deux prompts et deux tours terminés avec leur heure" caption="La liste des repères proches du pointeur, qui s’ouvre à côté du rail de défilement." >}}

Avec une souris :

1. Placez le pointeur sur le bord droit de la discussion. Le rail de défilement apparaît, et une liste affiche les repères proches du pointeur.
2. Cliquez sur une ligne de la liste pour accéder au repère. Lorsque le pointeur se trouve sur la liste, la molette de la souris la parcourt ligne par ligne.

Sur un écran tactile, ou avec le bouton de la souris maintenu enfoncé :

1. Sur un écran tactile, faites légèrement défiler la discussion. Le rail de défilement apparaît alors pendant environ une seconde.
2. Appuyez sur le rail sans relâcher, puis faites glisser vers le haut ou vers le bas. La discussion ne bouge pas encore.
3. Lorsque de nombreux repères sont proches les uns des autres, faites glisser latéralement pour vous éloigner du rail. La liste affiche alors **Fine steps**, et chaque mouvement parcourt une distance plus courte.
4. Relâchez pour accéder à la ligne sélectionnée. Pour rester où vous êtes, relâchez sur **Stay here**.

Faites glisser le bloc gris pour faire défiler la discussion comme avec une barre de défilement ordinaire.

## Reprendre la lecture là où vous l’avez arrêtée {#continue-where-you-stopped-reading}

LeapMux mémorise jusqu’où vous avez lu dans chaque onglet d’agent. Lorsque vous revenez après 10 minutes ou plus et que de nouveaux messages sont arrivés, l’en-tête affiche **New since** suivi de l’heure. Cliquez dessus pour accéder au premier nouveau message. Le **×** à côté supprime la marque.

{{< screenshot src="transcript-read-position" alt="Une discussion avec un bouton dans l’en-tête qui affiche New since suivi de l’heure, un trait bleu-vert sur le rail de défilement et un séparateur avec le même texte au-dessus du premier nouveau prompt" caption="La même marque dans l’en-tête, dans la discussion et sur le rail de défilement." >}}

Une ligne avec le même texte sépare les anciens messages des nouveaux, dans la discussion et dans le plan. Un espace de travail archivé n’affiche pas ces marques.

## Utiliser la ligne de commande {#use-the-command-line}

[`leapmux agent landmarks`](/docs/reference/commands/agents/#leapmux-agent-landmarks) répertorie les mêmes repères pour un script. [`leapmux agent search`](/docs/reference/commands/agents/#leapmux-agent-search) effectue une recherche dans le texte des discussions.

## Pages associées {#related}

- [Discuter avec un agent](/docs/agents/chat/) : les appels d’outils, les images et les sous-agents dans la discussion.
- [Artefacts](/docs/workspace/artifacts/) : revenez d’un artefact enregistré au message correspondant.
- [Onglets qui ont besoin de vous](/docs/workspace/attention/) : trouvez l’agent qui attend, quel que soit l’espace de travail.
