---
title: "Worktrees et branches"
description: "Attribuez à chaque agent son propre worktree Git, préparez ce worktree, changez de branche ou créez-en une, puis validez et poussez le résultat."
type: docs
weight: 6
source_blob: f5c95fe26b11ecc63e531e559457159f073246e5
---

Deux agents qui travaillent dans le même dossier écrasent les fichiers l’un de l’autre. Cette page explique comment attribuer à chaque agent son propre worktree Git, comment changer de branche et comment pousser le travail. Une fois le travail terminé, consultez la page [Fermer et supprimer des worktrees](/docs/workspace/close-and-delete-worktrees/).

Un **worktree** est un second dossier qui contient sa propre copie des fichiers d’un dépôt, sur sa propre branche. Tous les worktrees d’un dépôt partagent le même historique : vous pouvez donc fusionner les branches comme d’habitude. Le dossier que vous avez cloné est le **checkout principal**.

## Attribuer à un agent son propre worktree {#give-an-agent-its-own-worktree}

Vous avez besoin d’un dépôt Git contenant au moins un commit.

1. Cliquez sur **New Agent** dans la [barre d’onglets](/docs/workspace/open-a-tab/). Cela ouvre le lanceur, le formulaire de création d’un onglet.
2. Choisissez le dossier racine du dépôt. Par défaut, le lanceur propose [le dossier de l’onglet actuel](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). Pour un sous-dossier, il n’affiche aucun bouton Git.
3. Cliquez sur le bouton qui affiche la branche et **Use Current State**, et choisissez **Create New Worktree**.
4. Conservez le nom suggéré dans **Branch name**, ou saisissez le vôtre. La nouvelle branche part du dernier commit de la branche indiquée dans **Base branch**.
5. Écrivez votre message, et démarrez l’agent.

La barre latérale gauche affiche une nouvelle ligne avec le dépôt et la nouvelle branche. L’onglet de l’agent se trouve en dessous.

{{< screenshot src="launcher-git-options" alt="Lanceur d’un agent avec le bouton Git main, Use Current State, et son menu ouvert, qui répertorie les cinq modes Git" caption="Le bouton Git du lanceur affiche la branche et le mode Git." >}}

{{< callout type="warning" >}}
Par défaut, le lanceur propose **Use Current State**, qui ne crée aucun worktree. Deux agents que vous démarrez ainsi dans un même dossier partagent les fichiers, la branche et les modifications indexées. C’est également le cas d’un second agent que vous démarrez depuis l’onglet d’un agent situé dans un worktree.
{{< /callout >}}

LeapMux place le worktree à côté du dépôt, dans un dossier dont le nom se termine par `-worktrees` :

```text
~/code/shop/                      the main checkout
~/code/shop-worktrees/fix-login/  the worktree of the branch fix-login
```

Un worktree sépare les fichiers. Il ne limite pas ce qu’un agent peut faire sur la machine. Pour cela, consultez la page [Autorisations et approbations](/docs/agents/permissions/).

## Préparer un nouveau worktree {#prepare-a-new-worktree}

Un nouveau worktree ne contient que les fichiers présents dans le dernier commit de la branche de base. Vos modifications non validées n’y figurent pas, pas plus que les fichiers ignorés par Git, comme `.env`, `node_modules` et les fichiers générés par la compilation.

LeapMux ne copie pas ces fichiers et n’exécute aucune commande de préparation. Avant d’exécuter le projet, copiez les fichiers et installez les dépendances dans un terminal, ou envoyez d’abord ce message à l’agent :

{{< copy-prompt label="Premier message à un agent dans un nouveau worktree" >}}
Ce dossier est un nouveau worktree Git. Copiez le fichier .env depuis le checkout principal, que vous trouverez avec « git worktree list ». Installez ensuite les dépendances du projet.
{{< /copy-prompt >}}

## Les cinq modes Git {#the-five-git-modes}

Le lanceur d’un agent et celui d’un terminal proposent les mêmes modes Git :

| Mode | Où l’onglet s’ouvre | Ce que deviennent vos modifications non validées |
| --- | --- | --- |
| **Use Current State** | Dans le dossier, sur sa branche actuelle | Le nouvel onglet les voit. |
| **Switch to Branch** | Dans le dossier, sur une autre branche | Git les conserve, ou refuse le changement de branche. |
| **Create New Branch** | Dans le dossier, sur une nouvelle branche | Elles passent sur la nouvelle branche. |
| **Create New Worktree** | Dans un nouveau dossier, sur une nouvelle branche | Elles restent dans l’ancien dossier. |
| **Use Existing Worktree** | Dans un worktree que vous avez déjà | Elles restent dans l’ancien dossier. Le nouvel onglet voit les modifications de ce worktree. |

**Switch to Branch** et **Create New Branch** changent la branche pour tous les onglets de ce dossier. Un agent qui y travaille continue avec les fichiers de la nouvelle branche.

Si vous attribuez plusieurs dossiers à un agent, le mode ne s’applique qu’au premier.

## Changer la branche d’un checkout {#change-the-branch-of-a-checkout}

Vous pouvez changer la branche d’un dossier alors que ses onglets sont ouverts.

1. Ouvrez le menu **`⋯`** du checkout dans la barre latérale gauche. Le nom de la branche, sous la zone de saisie des messages d’un agent, ouvre le même menu.
2. Choisissez **Switch to Branch…**, **Create New Branch…** ou **Create New Worktree…**.
3. Choisissez la branche, et cliquez sur **Apply**.

{{< screenshot src="branch-context-menu" alt="Menu d’un checkout dans la barre latérale avec New Tab Here, Pin Checkout, Switch to Branch, Create New Branch, Create New Worktree, Mention in Chat, Move Checkout to New Workspace, Archive Checkout Tabs, Delete Worktree et les listes d’agents et de shells" caption="Le menu d’un checkout dans la barre latérale gauche." >}}

Validez vos modifications avant de passer à une autre branche. Sinon, Git refuse le changement de branche ou transfère les modifications sur l’autre branche.

**Create New Worktree…** ne modifie pas les onglets ouverts. Cette commande ouvre un nouvel agent ou un nouveau terminal dans le worktree. Choisissez lequel sous **Open as**.

## Valider et pousser le travail {#commit-and-push-the-work}

Demandez à l’agent de créer un commit, ou exécutez `git` dans un onglet de terminal. LeapMux n’a pas de commande pour les pull requests. Demandez à l’agent d’en ouvrir une, ou exécutez un outil comme `gh` dans un onglet de terminal.

Les boîtes de dialogue qui ferment le dernier onglet ou suppriment un worktree ont un bouton qui enregistre d’abord le travail :

- **Commit and Push** ajoute toutes les modifications, les valide avec le message `WIP` et pousse la branche vers `origin`.
- **Push** s’affiche lorsqu’il n’y a rien à valider. Ce bouton pousse la branche vers `origin`.

La boîte de dialogue n’a aucun de ces boutons dans les cas suivants :

- Il n’y a rien à valider, et `origin` contient déjà tous les commits de la branche.
- Aucun dépôt distant nommé `origin` n’est configuré dans le dépôt.
- Aucun onglet n’est ouvert dans le checkout.

Git s’exécute sur la machine du checkout et ne peut pas vous demander de mot de passe. Pour un dépôt distant privé, configurez sur cette machine un agent SSH ou un gestionnaire d’identifiants Git (credential helper). LeapMux interrompt un push qui dure plus de 60 secondes. Exécutez `git push` dans un onglet de terminal pour un push volumineux ou un dépôt distant lent.

## Supprimer une branche du checkout principal {#delete-a-branch-of-the-main-checkout}

Lorsque vous supprimez la branche du checkout principal, le dossier est conservé et passe à une autre branche. Vos onglets restent ouverts et continuent sur cette branche.

1. Ouvrez le menu **`⋯`** du checkout principal dans la barre latérale gauche, et choisissez **Delete Branch…**.
2. Sous **Switch this working directory to:**, choisissez la branche que le dossier utilisera ensuite.
3. Cliquez sur **Delete Branch**, puis cliquez de nouveau dessus pour confirmer.

La suppression peut faire perdre des commits que ne contient aucune autre branche locale, aucun tag ni aucune branche de suivi à distance. La boîte de dialogue en indique alors le nombre, et le bouton affiche **Force Delete Branch**. Poussez d’abord la branche, ou cochez la case pour supprimer ces commits. Pour restaurer la branche plus tard, consultez la section [Récupérer une branche supprimée](/docs/workspace/close-and-delete-worktrees/#get-a-deleted-branch-back).

## Si LeapMux ne peut pas créer le worktree {#if-leapmux-cannot-create-the-worktree}

- **Le chemin existe :** un dossier portant ce nom existe déjà. Choisissez un autre nom de branche, ou choisissez **Use Existing Worktree**.
- **La branche existe :** choisissez un autre nom. Pour utiliser une branche qui a déjà un worktree, choisissez **Use Existing Worktree**.

## Pages associées {#related}

- [Fermer et supprimer des worktrees](/docs/workspace/close-and-delete-worktrees/) : fermez le dernier onglet, supprimez un worktree et trouvez les anciens.
- [Fichiers et diffs](/docs/workspace/files-and-diffs/) : lisez les modifications d’un checkout avant de les valider.
- [Exécuter des agents en parallèle](/docs/guides/parallel-agents/) : un exemple complet avec un worktree par agent.
- [Commandes Git et de fichiers](/docs/reference/commands/git-and-files/) : créez et inspectez des worktrees depuis un script.
