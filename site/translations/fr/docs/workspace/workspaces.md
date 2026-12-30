---
title: "Espaces de travail"
description: "Créez un espace de travail, trouvez un onglet dans la barre latérale, regroupez vos travaux par dépôt, épinglez un dossier et utilisez plusieurs appareils."
type: docs
weight: 1
source_blob: 7eee982d8486bbd0aed7d49de821ff8d8370e968
---

Un **espace de travail** contient les onglets d’un même travail, comme une fonctionnalité ou la correction d’un bug. Ses onglets peuvent utiliser n’importe quel dossier, sur n’importe laquelle de vos machines. Cette page explique comment créer un espace de travail, comment y trouver un onglet et comment garder la barre latérale en ordre.

Vous consultez un seul espace de travail à la fois. Les agents et les terminaux de vos autres espaces de travail continuent de s’exécuter. Un espace de travail appartient à votre compte, et vous ne pouvez pas le partager avec une autre personne. [Vos machines conservent son titre](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles), et le Hub ne peut pas le lire.

## Créer un espace de travail {#create-a-workspace}

Un espace de travail commence par son premier onglet. LeapMux crée l’espace de travail à l’ouverture de cet onglet.

1. Cliquez sur **New Workspace** (**+**) à côté de **Workspaces** dans la barre latérale gauche, ou appuyez sur `⌥⌘N` / `Ctrl+Alt+N`. Le lanceur s’ouvre avec un message d’accueil au-dessus du formulaire. LeapMux choisit ce message au hasard pour chaque nouveau brouillon.
2. Choisissez la machine et le dossier, puis [ouvrez le premier onglet](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-launcher" alt="Le lanceur avec les boutons pour la machine, le dossier et Scratch, un message pour l’agent et une note indiquant que le premier onglet s’ouvre dans un nouvel espace de travail" caption="Le premier onglet s’ouvre dans un nouvel espace de travail." >}}

Le nouvel espace de travail s’ouvre, et la barre latérale affiche son titre. Pour ce titre, LeapMux utilise le premier des éléments suivants qui existe :

1. Le début de votre message à l’agent.
2. La première commande d’un terminal.
3. La branche d’un nouveau worktree.
4. Le nom du dossier.

Pour changer le titre, double-cliquez dessus. L’une de vos machines doit être en ligne à ce moment-là. Si vous passez à un autre espace de travail avant d’ouvrir l’onglet, LeapMux ne crée aucun espace de travail. Il conserve le texte que vous avez saisi dans le lanceur.

Le menu **`⋯`** à côté de **Workspaces** propose d’autres façons de commencer :

- **Dans un dépôt :** choisissez un dépôt sous **New Workspace In**. Le lanceur démarre alors dans ce dossier, avec le [mode Git](/docs/workspace/worktrees-and-branches/#the-five-git-modes) que vous y avez utilisé en dernier. Le menu répertorie jusqu’à huit dépôts utilisés par vos onglets ouverts.
- **Sans projet :** choisissez **New Scratch Agent** ou **New Scratch Terminal**. Le lanceur utilise alors un [dossier Scratch](/docs/agents/start-an-agent/#work-without-a-project). À côté de **Workspaces**, le bouton dont l’icône représente une boîte a le même effet que **New Scratch Agent**. Lorsque la barre latérale est assez large, ce bouton affiche **Scratch**.
- **Selon un calendrier ou une vérification :** choisissez **New Automation…** pour créer une [automatisation](/docs/automations/) dotée de son propre espace de travail.

{{< screenshot src="workspace-section-menu" alt="Menu de la section Workspaces avec New Workspace, New Scratch Agent, New Scratch Terminal, New Automation…, des dépôts sous New Workspace In, Filter Workspaces, Compact Indentation, les options de tri pour les espaces de travail, les checkouts et dossiers, et les onglets, Collapse All, Expand All, Locate Active Tab et Memory…" caption="Le menu à côté de Workspaces." >}}

## Se repérer dans la barre latérale {#find-your-way-in-the-sidebar}

La barre latérale affiche d’abord vos espaces de travail épinglés sous **Pinned**. Une ligne les sépare des autres. Sous chaque espace de travail, la barre latérale regroupe les onglets par emplacement :

- Un **checkout** est une copie de travail d’un dépôt. Sa ligne affiche le dépôt et la branche, par exemple `payments-api · main`.
- Un **dossier** sans Git affiche son chemin.
- Un **dossier Scratch** affiche `Scratch` et le nom de sa machine.
- **Viewers** contient les onglets qui n’appartiennent à aucun dossier, comme une image.

De nombreux espaces de travail n’ont qu’un seul emplacement. La ligne de l’espace de travail affiche alors aussi cet emplacement, par exemple `Fix the login · fix-login`, et les onglets suivent directement en dessous. Si l’emplacement a le même texte que le titre, la ligne ne l’affiche qu’une fois.

{{< screenshot src="sidebar-workspaces" alt="Barre latérale gauche avec trois espaces de travail, dont un ouvert avec trois checkouts et leurs onglets, la section Archived, deux Workers et la section Usage" caption="Chaque espace de travail répertorie ses onglets sous le dépôt et la branche qu’ils utilisent." >}}

Une coche indique l’onglet que vous consultez. Le badge à droite de chaque espace de travail indique le nombre d’onglets ouverts. **No tabs** signifie qu’un checkout ou un dossier est encore épinglé dans cet espace de travail. **Empty** signifie qu’il n’y a ni onglet ouvert ni élément épinglé.

| Votre objectif | Procédure |
| --- | --- |
| Accéder à un espace de travail | Cliquez sur son titre |
| Accéder à un onglet de n’importe quel espace de travail | Cliquez sur l’onglet |
| Trouver un espace de travail ou un onglet par son nom | Ouvrez la [palette de commandes](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) avec `⇧⌘P` / `Ctrl+Shift+P` |
| Afficher l’onglet actuel dans la barre latérale | Cliquez sur le réticule à côté de **Workspaces** |
| Afficher un autre onglet de la barre d’onglets dans la barre latérale | Faites un clic droit sur l’onglet, et choisissez **Locate in Sidebar** |
| Renommer un espace de travail | Double-cliquez sur son titre |
| Garder un espace de travail en haut de la liste | Choisissez **Pin Workspace** dans son menu |
| Ouvrir le menu d’une ligne | Cliquez sur **`⋯`**, ou faites un clic droit sur la ligne |
| Masquer les espaces de travail dont vous n’avez pas besoin pour l’instant | Choisissez **Filter Workspaces** dans le menu de **Workspaces**, et saisissez une partie du titre (ou du nom du dépôt lorsque **Group by Repository** est activé) |
| Changer l’ordre | Ouvrez le menu à côté de **Workspaces** et choisissez un niveau sous **Sort By** |
| Laisser plus de place aux titres | Choisissez **Compact Indentation** dans le menu de **Workspaces**. Ce paramètre s’applique aussi à **Files**. |
| Ranger un espace de travail terminé | [Archivez-le ou supprimez-le](/docs/workspace/archive-and-delete/) |

La liste sous le titre **Workspaces** regroupe les [onglets qui ont besoin de vous](/docs/workspace/attention/) dans tous vos espaces de travail.

### Organiser les lignes {#arrange-the-rows}

Ouvrez le menu **`⋯`** à côté de **Workspaces** ou de **Archived**. Sous **Sort By**, choisissez un niveau. Chaque niveau est initialement réglé sur **Manual**.

| Niveau | Ce que vous pouvez organiser | Autres choix |
| --- | --- | --- |
| **Workspaces** | Les espaces de travail d’une même section et d’un même groupe, avec les espaces de travail épinglés en premier | **Name**, **Recently active**, **Created** |
| **Checkouts and Folders** | Les emplacements d’un même espace de travail, y compris les emplacements épinglés vides | **Checkouts first**, **Name**, **Worker** |
| **Tabs** | Les onglets d’un même emplacement ou sous un même parent, avec les onglets épinglés en premier | **Title**, **Type**, **Created** |

Par exemple, choisissez **Title** pour **Tabs** et laissez **Checkouts and Folders** sur **Manual**. Faites glisser un dossier au-dessus d’un checkout. Les onglets du dossier se déplacent avec lui et restent dans l’ordre alphabétique. Ils conservent leurs tuiles et leurs dossiers.

Sur un écran tactile, faites glisser la poignée à droite d’une ligne. Balayez le libellé pour faire défiler. Au clavier, placez le focus sur une ligne et appuyez sur `⌥↑` ou `⌥↓` / `Alt+↑` ou `Alt+↓`. Pour déplacer un espace de travail, effacez d’abord le filtre. Un filtre ne vous empêche pas d’[organiser les onglets](/docs/workspace/tabs/#move-a-tab) dans un espace de travail visible.

Tant que vous n’avez pas organisé les emplacements, LeapMux place les checkouts avant les dossiers. Une fois que vous les avez organisés, tout nouvel emplacement se place à la fin. Un changement de branche laisse le checkout à sa place. Un emplacement non épinglé disparaît lorsque son dernier onglet de premier niveau le quitte.

Dans un espace de travail archivé ouvert, vous pouvez changer l’ordre des emplacements et des onglets. Vous ne pouvez ni épingler ni désépingler un onglet, ni modifier son parent, sa tuile ou son espace de travail. Organiser les lignes laisse les agents, les terminaux et les automatisations arrêtés.

## Regrouper les espaces de travail par dépôt {#group-the-workspaces-by-repository}

Pour afficher ensemble les espaces de travail d’un même dépôt, ouvrez le menu **`⋯`** à côté de **Workspaces**, puis choisissez **Workspaces → Group by Repository** sous **Sort By**.

{{< screenshot src="workspaces-by-repository" alt="La barre latérale avec un groupe pour chaque dépôt et, en dessous, les groupes Several repositories et No repository" caption="Chaque espace de travail figure dans le groupe de son dépôt." >}}

Les dossiers des onglets d’un espace de travail et ses [dossiers épinglés](#pin-a-repository-or-a-folder) déterminent son groupe : vous ne pouvez donc pas le faire glisser vers un autre groupe. Trois autres groupes suivent les dépôts :

- **Several repositories** contient les espaces de travail dont les onglets ou les dossiers épinglés se trouvent dans plusieurs dépôts.
- **No repository** contient les espaces de travail dont les dossiers ne sont pas gérés par Git.
- **Repository not known** n’apparaît que lorsqu’une machine est hors ligne et que ce navigateur n’a jamais vu ses dossiers.

Cliquez sur l’en-tête d’un groupe pour le replier. Les espaces de travail épinglés restent sous **Pinned**, et les espaces de travail archivés ne sont pas regroupés. `leapmux workspace list --by-repository` affiche les mêmes groupes.

## Épingler un dépôt ou un dossier {#pin-a-repository-or-a-folder}

La barre latérale n’affiche un checkout que tant qu’un onglet l’utilise. Épinglez le checkout pour conserver sa ligne après la fermeture du dernier onglet.

1. Ouvrez le menu **`⋯`** du checkout ou du dossier dans la barre latérale.
2. Choisissez **Pin Checkout** ou **Pin Folder**. La ligne affiche une épingle.

{{< screenshot src="checkout-pins" alt="Menu de la barre latérale pour un checkout épinglé, avec New Tab Here, Inspect Changes, Unpin et les commandes de branche et de worktree" caption="Le menu d’un checkout épinglé." >}}

Le menu d’un checkout épinglé contient les commandes suivantes :

- **New Tab Here** ouvre le lanceur pour cet emplacement. Cette commande est disponible sur chaque ligne.
- **Inspect Changes** affiche les fichiers modifiés du checkout dans la section **Files**. Aucun onglet ouvert n’est nécessaire.
- **Unpin** retire l’épingle. Cette commande ne modifie aucun fichier et ne ferme aucun onglet.

Un checkout épinglé le reste lorsque vous changez sa branche. Une épingle ne donne pas à vos agents l’accès au dossier.

## Utiliser un espace de travail sur plusieurs appareils {#use-a-workspace-on-several-devices}

Vous voyez les mêmes espaces de travail dans chaque navigateur et chaque application LeapMux Desktop connectés au même Hub avec votre compte. Le Hub partage l’ordre manuel. Sur chaque appareil, **Workspaces** et **Archived** partagent les trois choix de tri de cet appareil. Choisissez de nouveau **Manual** pour voir les modifications qu’un autre appareil a apportées à l’ordre.

| Identique sur tous les appareils | Propre à chaque appareil |
| --- | --- |
| Les espaces de travail, leurs titres et leurs épingles | L’espace de travail, la tuile et l’onglet que vous consultez |
| Les onglets, leurs titres et l’ordre manuel aux trois niveaux | Le texte que vous avez écrit sans l’envoyer |
| Les tuiles, leurs tailles et les fenêtres flottantes | Les [brouillons](/docs/workspace/open-a-tab/#drafts) |
| Les agents, les terminaux et leur sortie | Les trois choix de tri, les filtres et les groupes de la barre latérale |
| La [mémoire partagée](/docs/workspace/shared-memory/) | La liste des onglets fermés |

Pour ouvrir les espaces de travail de votre ordinateur sur un téléphone ou sur un autre ordinateur, consultez la page [Utiliser un téléphone ou un autre ordinateur](/docs/machines/phone-and-other-devices/).

Seule la fenêtre que vous avez utilisée en dernier [émet le son de fin de tour](/docs/workspace/attention/#hear-when-a-turn-ends).

## En cas de problème {#if-something-goes-wrong}

### LeapMux n’a pas confirmé le nouvel espace de travail {#leapmux-did-not-confirm-the-new-workspace}

La connexion au Hub peut échouer pendant que LeapMux crée un espace de travail. Le lanceur affiche alors l’erreur et conserve votre texte. Relancez ensuite l’ouverture de l’onglet. Si l’espace de travail existe déjà, LeapMux l’utilise : vous n’obtenez donc pas un second espace de travail.

Si l’espace de travail s’ouvre sans disposition, cliquez sur **Retry Load**.

### Un espace de travail n’a pas de titre {#a-workspace-has-no-title}

Les titres se trouvent sur vos machines. Un navigateur qui a déjà chargé un titre continue de l’afficher hors ligne ; sinon, lorsqu’aucune machine n’est en ligne, la ligne indique à la place du titre le nombre d’onglets de chaque type, par exemple « 2 agents, 1 terminal ». Vous pouvez tout de même ouvrir l’espace de travail. Démarrez l’une de vos machines pour retrouver les titres.

### Un emplacement épinglé affiche un avertissement {#a-pinned-location-shows-a-warning}

Placez le pointeur sur la ligne pour voir le chemin enregistré et la raison. Utilisez ensuite le menu de la ligne.

| Libellé | Signification | Que faire |
| --- | --- | --- |
| **Missing** | Le dossier ne se trouve pas au chemin enregistré. | Remettez le dossier en place, et choisissez **Retry**. |
| **Inaccessible** | LeapMux ne peut pas lire le dossier. | Corrigez les autorisations, et choisissez **Retry**. |
| **Replaced** | Le chemin désigne un autre dossier ou un autre dépôt. | Ouvrez-y un onglet, épinglez la nouvelle ligne et désépinglez l’ancienne. |

Lorsque le Worker est hors ligne, **Offline** s’affiche à droite de la ligne du dossier ou du checkout épinglé. Vous pouvez toujours désépingler le dossier ou le checkout. Si cet appareil a déjà identifié l’emplacement, vous pouvez le déplacer parmi les autres emplacements connus. Une épingle qui affiche uniquement **Pinned location** n’a pas de poignée. Démarrez le Worker pour l’identifier ou pour y ouvrir un onglet.

Si un espace de travail affiche le bouton **Retry Pin Change**, le Hub n’a pas confirmé la dernière épingle que vous avez ajoutée ou retirée. Cliquez sur le bouton pour renvoyer cette modification.

### Un second appareil n’affiche pas une modification {#a-second-device-does-not-show-a-change}

1. Vérifiez que les deux appareils utilisent le même Hub et le même compte.
2. Vérifiez que les deux appareils affichent le même espace de travail.
3. Rechargez la page, ou redémarrez LeapMux Desktop, sur l’appareil qui affiche l’ancien état.

## Pages associées {#related}

- [Onglets](/docs/workspace/tabs/) : fermez, rouvrez et déplacez des onglets, ou donnez à un checkout son propre espace de travail.
- [Archiver ou supprimer un espace de travail](/docs/workspace/archive-and-delete/) : rangez vos anciens travaux.
- [Worktrees et branches](/docs/workspace/worktrees-and-branches/) : attribuez à chaque agent sa propre copie du dépôt.
- [Commandes des espaces de travail et des onglets](/docs/reference/commands/workspaces-and-tabs/) : créez, répertoriez et archivez des espaces de travail depuis un script.
