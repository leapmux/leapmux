---
title: "Espaces de travail"
description: "Créez, épinglez, archivez ou supprimez un espace de travail, trouvez un onglet dans la barre latérale, épinglez un dossier et utilisez plusieurs appareils."
type: docs
weight: 1
source_blob: 4a20132d64bcd1e250c2cd20ca33e906d27292d6
---

Un **espace de travail** contient les onglets d’un même travail, comme une fonctionnalité ou la correction d’un bug. Ses onglets peuvent utiliser n’importe quel dossier, sur n’importe laquelle de vos machines. Cette page explique comment créer un espace de travail, comment y trouver un onglet et comment archiver ou supprimer un espace de travail dont vous n’avez plus besoin.

Vous consultez un seul espace de travail à la fois. Les agents et les terminaux de vos autres espaces de travail continuent de s’exécuter. Un espace de travail appartient à votre compte, et vous ne pouvez pas le partager avec une autre personne. Seuls vos appareils et vos Workers possèdent la clé de son titre. La page [Modèle de confiance](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) indique l’étendue de cette protection.

## Créer un espace de travail {#create-a-workspace}

Un espace de travail commence par son premier onglet. LeapMux crée l’espace de travail à l’ouverture de cet onglet.

1. Cliquez sur **New Workspace** (**+**) à côté de **In Progress** dans la barre latérale gauche, ou appuyez sur `⌥⌘N` / `Ctrl+Alt+N`. Le lanceur s’ouvre sous le titre **Start Working**. Le lanceur est le formulaire qui permet d’ouvrir un onglet.
2. Choisissez la machine et le dossier, puis [ouvrez le premier onglet](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-launcher" alt="Le lanceur sous le titre Start Working, avec les boutons pour la machine, le dossier et Scratch, un message pour l’agent et une note indiquant que le premier onglet s’ouvre dans un nouvel espace de travail" caption="Le premier onglet s’ouvre dans un nouvel espace de travail." >}}

Le nouvel espace de travail s’ouvre, et la barre latérale affiche son titre. Pour ce titre, LeapMux utilise le premier des éléments suivants qui existe :

1. Le début de votre message à l’agent.
2. La première commande d’un terminal.
3. La branche d’un nouveau worktree.
4. Le nom du dossier.

Pour changer le titre, double-cliquez dessus. Si vous passez à un autre espace de travail avant d’ouvrir l’onglet, LeapMux ne crée aucun espace de travail. Il conserve le texte que vous avez saisi dans le lanceur.

Le menu **`⋯`** à côté de **Workspaces** propose d’autres façons de commencer :

- **Dans un dépôt :** choisissez un dépôt sous **New Workspace In**. Le lanceur démarre alors dans ce dossier, avec le [mode Git](/docs/workspace/worktrees-and-branches/#the-five-git-modes) que vous y avez utilisé en dernier. Le menu répertorie jusqu’à huit dépôts utilisés par vos onglets ouverts.
- **Sans projet :** choisissez **New Scratch Agent** ou **New Scratch Terminal**. Le lanceur utilise alors un [dossier Scratch](/docs/agents/start-an-agent/#work-without-a-project). Le bouton avec une boîte à côté de **In Progress** a le même effet que **New Scratch Agent**. Dans une barre latérale large, comme sur un téléphone, ce bouton affiche **+ Scratch**.

{{< screenshot src="workspace-section-menu" alt="Menu de la section Workspaces avec New Workspace, New Scratch Agent, New Scratch Terminal, quatre dépôts sous New Workspace In, Filter Workspaces, Sort By, Collapse All, Expand All et Locate Active Tab" caption="Le menu à côté de Workspaces." >}}

## Se repérer dans la barre latérale {#find-your-way-in-the-sidebar}

La barre latérale affiche vos espaces de travail épinglés sous **Pinned**, et les autres sous **In Progress**. Sous chaque espace de travail, elle regroupe les onglets par emplacement :

- Un **checkout** est une copie de travail d’un dépôt. Sa ligne affiche le dépôt et la branche, par exemple `payments-api · main`.
- Un **dossier** sans Git affiche son chemin.
- Un **dossier Scratch** affiche `Scratch` et le nom de sa machine.
- **Viewers** contient les onglets qui n’appartiennent à aucun dossier, comme une image.

De nombreux espaces de travail n’ont qu’un seul emplacement. La ligne de l’espace de travail affiche alors aussi cet emplacement, par exemple `Fix the login · fix-login`, et les onglets suivent directement en dessous. Si l’emplacement a le même texte que le titre, la ligne ne l’affiche qu’une fois.

{{< screenshot src="sidebar-workspaces" alt="Barre latérale gauche avec trois espaces de travail, dont un ouvert avec trois checkouts et leurs onglets, la section Archived, deux Workers et la section Usage" caption="Chaque espace de travail répertorie ses onglets sous le dépôt et la branche qu’ils utilisent." >}}

Une coche indique l’onglet que vous consultez. Le nombre à la fin de la ligne d’un espace de travail indique combien d’onglets y sont ouverts.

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
| Masquer les espaces de travail dont vous n’avez pas besoin pour l’instant | Choisissez **Filter Workspaces** dans le menu de **Workspaces**, et saisissez une partie du titre |
| Changer l’ordre | Choisissez **Sort By** dans le menu de **Workspaces** |

La liste sous le titre **Workspaces** regroupe les [onglets qui ont besoin de vous](/docs/workspace/attention/) dans tous vos espaces de travail.

Pour ranger les espaces de travail dans l’ordre de votre choix, conservez **Sort By → Manual** et faites glisser une ligne. Vous ne pouvez pas faire glisser une ligne vers une autre position lorsqu’un filtre ou un autre ordre de tri est actif. Un espace de travail épinglé reste au-dessus des autres.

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

## Déplacer un checkout dans son propre espace de travail {#move-a-checkout-to-its-own-workspace}

Attribuez à un checkout son propre espace de travail lorsqu’un même espace de travail contient deux travaux distincts. Ouvrez le menu **`⋯`** du checkout dans la barre latérale, puis choisissez l’une des commandes suivantes :

- **Move Checkout to New Workspace** déplace tous les onglets du checkout dans un nouvel espace de travail et ouvre celui-ci. Le titre est le nom de la branche, ou celui du dossier du dépôt si le checkout est sur la branche par défaut ou n’est sur aucune branche.
- **Archive Checkout Tabs…** déplace aussi les onglets, puis archive le nouvel espace de travail. Les agents et les terminaux de ces onglets s’arrêtent.

Le menu ne contient ces commandes que lorsque l’espace de travail a aussi des onglets à un autre emplacement. Si LeapMux ne peut pas déplacer un onglet, un message indique combien d’onglets n’ont pas été déplacés. Le nouvel espace de travail s’ouvre alors, et LeapMux ne l’archive pas.

En ligne de commande, `leapmux workspace move-checkout <workspace> <path>` déplace les onglets d’un checkout. Ajoutez `--archive` pour archiver le nouvel espace de travail.

## Archiver ou supprimer un espace de travail {#archive-or-delete-a-workspace}

Archivez un espace de travail lorsque vous souhaitez conserver l’historique de ses discussions. Supprimez l’espace de travail lorsque vous n’avez pas besoin de cet historique.

| | **Archive** | **Delete** |
| --- | --- | --- |
| Agents et terminaux en cours d’exécution | S’arrêtent | S’arrêtent |
| Onglets, historique des discussions et disposition | Conservés, en lecture seule | Supprimés |
| Fichiers, branches et worktrees | Restent sur le disque | Restent sur le disque, sauf un dossier Scratch que vous choisissez de supprimer |
| Retour en arrière | **Unarchive** | Aucun |

{{< callout type="warning" >}}
Vous ne pouvez pas annuler la suppression d’un espace de travail.
{{< /callout >}}

1. Ouvrez le menu **`⋯`** de l’espace de travail.
2. Choisissez **Archive** ou **Delete**.
3. Confirmez dans la boîte de dialogue.

Lorsque vous supprimez un espace de travail qui utilise un [dossier Scratch](/docs/agents/start-an-agent/#work-without-a-project), la boîte de dialogue contient une case à cocher pour supprimer aussi le dossier. Tous les fichiers du dossier sont alors supprimés, et vous ne pouvez pas annuler cette suppression. La case à cocher n’apparaît pas lorsque la machine est hors ligne.

Vous pouvez aussi faire glisser l’espace de travail sur la section **Archived**. La même boîte de dialogue s’ouvre alors.

Si une machine est hors ligne à ce moment, ses agents et ses terminaux s’arrêtent lorsqu’elle se connecte de nouveau.

Un espace de travail archivé est déplacé dans la section **Archived**. Vous pouvez lire l’historique de ses discussions, mais vous ne pouvez pas envoyer de message, ouvrir d’onglet ni changer de branche.

Pour poursuivre le travail, choisissez **Unarchive** dans le menu de l’espace de travail. LeapMux redémarre les agents de l’espace de travail et reprend le traitement de leurs files d’attente. Le tour que l’archivage a arrêté ne se poursuit pas : demandez donc à l’agent de continuer. Pour démarrer un nouveau shell dans un terminal, appuyez sur `Enter` dans celui-ci.

Le menu **`⋯`** à côté de **Archived** contient deux autres commandes. **Unarchive All** rétablit tous les espaces de travail archivés. **Empty Archive…** supprime tous les espaces de travail archivés.

Un espace de travail supprimé laisse ses worktrees sur le disque. Pour les supprimer, consultez la section [Nettoyer les anciens worktrees](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees). Pour connaître les autres événements qui arrêtent un agent, consultez la page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/).

## Utiliser un espace de travail sur plusieurs appareils {#use-a-workspace-on-several-devices}

Vous voyez les mêmes espaces de travail dans chaque navigateur et chaque application LeapMux Desktop connectés au même Hub avec votre compte. Une modification faite sur un appareil apparaît immédiatement sur les autres. Si deux appareils modifient le même élément au même moment, la modification la plus récente est conservée.

| Identique sur tous les appareils | Propre à chaque appareil |
| --- | --- |
| Les espaces de travail, leurs titres, leur ordre et leurs épingles | L’espace de travail, la tuile et l’onglet que vous consultez |
| Les onglets et leurs titres | Le texte que vous avez écrit sans l’envoyer |
| Les tuiles, leurs tailles et les fenêtres flottantes | Les [brouillons](/docs/workspace/open-a-tab/#drafts) et la liste des onglets fermés |
| Les agents, les terminaux et leur sortie | L’ordre de tri, les filtres et les groupes repliés de la barre latérale |

Pour ouvrir les espaces de travail de votre ordinateur sur un téléphone ou sur un autre ordinateur, consultez la page [Utiliser un téléphone ou un autre ordinateur](/docs/machines/phone-and-other-devices/).

Seule la fenêtre que vous avez utilisée en dernier [émet le son de fin de tour](/docs/workspace/attention/#hear-when-a-turn-ends).

## En cas de problème {#if-something-goes-wrong}

### LeapMux n’a pas confirmé le nouvel espace de travail {#leapmux-did-not-confirm-the-new-workspace}

La connexion au Hub peut échouer pendant que LeapMux crée un espace de travail. Le lanceur affiche alors l’erreur et conserve votre texte. Relancez ensuite l’ouverture de l’onglet. Si l’espace de travail existe déjà, LeapMux l’utilise : vous n’obtenez donc pas un second espace de travail.

Si l’espace de travail s’ouvre sans disposition, cliquez sur **Retry Load**.

### Une ligne affiche « Locked workspace » {#a-row-shows-locked-workspace}

Cet appareil ne possède pas la clé qui donne accès au titre. Vous pouvez tout de même ouvrir l’espace de travail et utiliser ses onglets. La section [Un appareil ne peut pas lire les titres](/docs/preferences/account/#a-device-cannot-read-the-titles) explique comment obtenir la clé.

### Un emplacement épinglé affiche un avertissement {#a-pinned-location-shows-a-warning}

Placez le pointeur sur la ligne pour voir le chemin enregistré et la raison. Utilisez ensuite le menu de la ligne.

| Libellé | Signification | Que faire |
| --- | --- | --- |
| **Missing** | Le dossier ne se trouve pas au chemin enregistré. | Remettez le dossier en place, et choisissez **Retry**. |
| **Inaccessible** | LeapMux ne peut pas lire le dossier. | Corrigez les autorisations, et choisissez **Retry**. |
| **Replaced** | Le chemin désigne un autre dossier ou un autre dépôt. | Ouvrez-y un onglet, épinglez la nouvelle ligne et désépinglez l’ancienne. |

Vous pouvez désépingler une ligne même lorsque sa machine est hors ligne. Si un espace de travail affiche le bouton **Retry Pin Change**, le Hub n’a pas confirmé la dernière épingle que vous avez ajoutée ou retirée. Cliquez sur le bouton pour renvoyer cette modification.

### Un second appareil n’affiche pas une modification {#a-second-device-does-not-show-a-change}

1. Vérifiez que les deux appareils utilisent le même Hub et le même compte.
2. Vérifiez que les deux appareils affichent le même espace de travail.
3. Rechargez la page, ou redémarrez LeapMux Desktop, sur l’appareil qui affiche l’ancien état.

## Pages associées {#related}

- [Onglets](/docs/workspace/tabs/) : fermez, rouvrez et déplacez les onglets d’un espace de travail.
- [Worktrees et branches](/docs/workspace/worktrees-and-branches/) : attribuez à chaque agent sa propre copie du dépôt.
- [Commandes des espaces de travail et des onglets](/docs/reference/commands/workspaces-and-tabs/) : créez, archivez et exportez des espaces de travail depuis un script.
