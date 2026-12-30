---
title: "Tuiles et fenêtres flottantes"
description: "Placez un agent, son diff et un terminal côte à côte : divisez une tuile, créez une grille, faites flotter un onglet et masquez les barres latérales."
type: docs
weight: 5
source_blob: b3ec1d1c847e1f8af8ef275596b2049a1ac17476
---

Une tuile est une zone de la fenêtre dotée de sa propre barre d’onglets, et elle affiche un seul onglet à la fois. Cette page explique comment diviser la fenêtre en plusieurs tuiles et comment faire flotter un onglet au-dessus d’elles, afin de voir plusieurs onglets en même temps.

LeapMux conserve la disposition de chaque espace de travail. Il affiche la même disposition sur [tous vos appareils](/docs/workspace/workspaces/#use-a-workspace-on-several-devices), sauf sur un téléphone, qui affiche une tuile à la fois.

{{< screenshot src="tabs-tiling-layout" alt="Un espace de travail avec trois tuiles : un agent de programmation à gauche, le diff d’un fichier en haut à droite et un terminal en bas à droite" caption="Un agent, le diff de sa modification et un terminal dans trois tuiles." >}}

## Placer deux onglets côte à côte {#put-two-tabs-side-by-side}

1. Cliquez sur **Split Vertically** à l’extrémité droite de la barre d’onglets. Une nouvelle tuile s’ouvre à droite, avec le texte « No tabs in this tile. » (aucun onglet dans cette tuile).
2. Faites un clic droit sur un onglet et choisissez **Move to Tile**. Sélectionnez la tuile vide. Pour y ouvrir plutôt un nouvel onglet, cliquez sur la tuile. Elle affiche alors le lanceur, le formulaire qui permet d’ouvrir un onglet.

Le nom d’une division décrit la ligne de séparation :

| Bouton | Résultat | Raccourci |
| --- | --- | --- |
| **Split Vertically** | Deux tuiles côte à côte | `⇧⌘\` / `Ctrl+Shift+\` |
| **Split Horizontally** | Deux tuiles l’une au-dessus de l’autre | `⌘\` / `Ctrl+\` |

Les onglets de l’ancienne tuile restent dans la tuile de gauche ou du haut. Vous pouvez diviser de nouveau une tuile, jusqu’à trois niveaux d’imbrication. Au-delà, la tuile n’a plus de boutons de division. Une fenêtre flottante n’a pas cette limite.

{{< video-clip src="tiling-floating-layout" alt="Démonstration animée : une tuile est divisée en deux tuiles côte à côte, puis en deux tuiles l’une au-dessus de l’autre ; Move to Tile est choisi pour deux onglets de fichier ; l’onglet de l’agent est détaché dans une fenêtre flottante, qui est déplacée en bas à droite et rendue translucide ; l’onglet est remis en place avec Move to Tile, et les tests sont exécutés dans le terminal Quake" caption="Divisez les tuiles, déplacez-y des onglets et faites flotter l’agent au-dessus." >}}

Une tuile de moins de 172 pixels de large n’a qu’un bouton **`…`** à la place des autres. Son menu permet d’ouvrir un nouvel onglet, de diviser ou de fermer la tuile, et contient **Make a 2×2 Grid**. Il ne propose aucune commande pour détacher un onglet. Pour cela, appuyez sur `⇧⌘O` / `Ctrl+Shift+O`.

## Changer la taille d’une tuile {#change-the-size-of-a-tile}

Faites glisser la ligne entre deux tuiles. Une tuile conserve au moins 5 % de l’espace qu’elle partage avec ses voisines.

## Créer une grille {#make-a-grid}

Une grille divise une tuile en lignes et en colonnes en une seule étape.

1. Cliquez sur **Make Grid** à l’extrémité droite de la barre d’onglets.
2. Cliquez sur la cellule qui correspond à la taille voulue, par exemple 2 × 2. Pour une grille plus grande, saisissez le nombre de lignes et de colonnes, jusqu’à 20 de chaque, et cliquez sur **Create**.

{{< screenshot src="tile-grid-popover" alt="Sélecteur de grille de 6 × 9 cellules, dont 3 × 4 sont sélectionnées, et deux champs pour les lignes et les colonnes avec un bouton Create" caption="Sélectionnez la taille avec la souris, ou saisissez le nombre de lignes et de colonnes." >}}

Les onglets de l’ancienne tuile sont déplacés dans la cellule en haut à gauche. Les autres cellules sont vides.

## Fermer une tuile {#close-a-tile}

1. Cliquez sur **Close Tile** à l’extrémité droite de la barre d’onglets. Une grille a un seul bouton **Close Grid**, dans sa cellule en haut à droite. Il ferme toute la grille.
2. Si la tuile contient des onglets, la boîte de dialogue **Close Tabs** s’ouvre. Choisissez ce qu’ils deviennent :
   - **Move Tabs** conserve les onglets. Ils sont déplacés vers la tuile voisine, ou vers l’unique tuile qui remplace la grille.
   - **Close N Tabs** ferme les onglets. Leurs agents et leurs shells s’arrêtent alors.

Vous ne pouvez pas fermer la dernière tuile d’un espace de travail.

## Faire flotter un onglet au-dessus des tuiles {#float-a-tab-above-the-tiles}

Une fenêtre flottante affiche un onglet au-dessus des tuiles, à l’intérieur de la fenêtre de LeapMux.

{{< screenshot src="floating-window" alt="Un espace de travail avec trois tuiles et une fenêtre de terminal flottante et transparente au-dessus de l’angle inférieur droit" caption="Un terminal flottant au-dessus des tuiles. Vous pouvez lire le texte situé derrière." >}}

1. Sélectionnez l’onglet.
2. Cliquez sur **Pop Out to Floating Window** à l’extrémité droite de la barre d’onglets, ou appuyez sur `⇧⌘O` / `Ctrl+Shift+O`.

Pour remettre l’onglet en place, cliquez sur **Pop In to Main Window**, ou appuyez de nouveau sur les mêmes touches lorsque la fenêtre flottante est active.

| Votre objectif | Procédure |
| --- | --- |
| Déplacer la fenêtre | Faites glisser sa barre de titre. La fenêtre s’aimante à un bord proche. |
| Changer sa taille | Faites glisser un bord ou un angle |
| La rendre transparente | Tournez la molette de la souris sur sa barre de titre, jusqu’à une opacité minimale de 20 % |
| Y afficher plusieurs onglets | Choisissez **Move to Tile** dans le menu de chaque onglet et sélectionnez la fenêtre, ou divisez la fenêtre |
| La fermer | Cliquez sur **×** dans sa barre de titre. Si elle contient des onglets, vous choisissez entre **Move Tabs** et **Close N Tabs**. |

Lorsque vous déplacez le dernier onglet hors d’une fenêtre à une seule tuile, LeapMux ferme cette fenêtre si elle reste vide et ne contient aucun brouillon. Si un autre onglet y arrive pendant le déplacement, la fenêtre reste ouverte.

## Utiliser le lanceur dans une petite tuile {#use-the-launcher-in-a-small-tile}

Une tuile vide affiche le lanceur lorsque vous cliquez dessus. Une petite tuile n’a pas assez de place pour le formulaire : elle n’affiche que les boutons **Agent**, **Terminal** et **Browser**. Une très petite tuile, ou une tuile dont vous avez déjà commencé à remplir le formulaire, affiche un seul bouton : **New Tab** ou **Resume Draft**. Cliquez sur un bouton, et LeapMux ouvre le formulaire au-dessus de toutes les tuiles. Appuyez sur `Esc` ou cliquez sur **Exit Full View** pour revenir à la tuile.

Pour utiliser le grand formulaire dans n’importe quelle tuile, appuyez sur `⇧⌘F` / `Ctrl+Shift+F`.

## Afficher ou masquer les barres latérales {#show-or-hide-the-sidebars}

La barre latérale gauche contient vos espaces de travail et vos Workers. La barre latérale droite contient les fichiers, les artefacts et les tâches en arrière-plan de l’onglet actuel.

- **Masquer ou afficher :** appuyez sur `⇧⌘[` / `Ctrl+Shift+[` pour la barre latérale gauche, et sur `⇧⌘]` / `Ctrl+Shift+]` pour celle de droite. Les deux boutons de barre latérale dans la barre de titre ont le même effet.
- **Changer la largeur :** faites glisser la bordure de la barre latérale.

LeapMux masque aussi les barres latérales lorsqu’elles occupent plus de la moitié de la fenêtre. Elles réapparaissent lorsque la fenêtre est assez large.

## Disposition sur un téléphone {#layout-on-a-phone}

Une fenêtre de moins de 768 pixels de large affiche une tuile à la fois. Elle n’a ni divisions, ni grilles, ni fenêtres flottantes. La disposition de l’espace de travail ne change pas : une fenêtre plus grande affiche donc toujours toutes les tuiles.

Balayez vers la droite pour ouvrir la barre latérale gauche, et vers la gauche pour ouvrir celle de droite. Consultez la page [Utiliser un téléphone ou un autre ordinateur](/docs/machines/phone-and-other-devices/).

{{< video-clip src="phone-agent" alt="Démonstration animée de LeapMux dans le navigateur d’un téléphone : un agent demande quelle stratégie de jitter utiliser, l’utilisateur répond en deux appuis, puis l’agent modifie le code, compile le module et termine sa réponse par un diagramme du backoff" caption="Répondez à un agent en deux appuis sur un téléphone." >}}

## Pages associées {#related}

- [Onglets](/docs/workspace/tabs/) : déplacez, fermez et rouvrez un onglet.
- [Terminaux](/docs/workspace/terminals/#quake-terminal) : affichez un shell au-dessus de vos tuiles d’un seul raccourci.
- [Commandes de disposition](/docs/reference/commands/layout-and-windows/) : divisez des tuiles et déplacez des fenêtres depuis un script.
