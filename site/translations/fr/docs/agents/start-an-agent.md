---
title: "Démarrer un agent"
description: "Démarrez un ou plusieurs agents dans LeapMux : choisissez le dossier, le worktree Git, le modèle et les autorisations, puis envoyez le premier message."
type: docs
weight: 1
source_blob: 4900dfb9417f3dabd0bda37dcb403cc3a4c7aba6
---

Démarrez un agent de programmation dans le dossier de votre choix, avec ou sans premier message.

## Avant de commencer {#before-you-begin}

Vous avez besoin des éléments suivants :

- Le programme en ligne de commande de l’agent, sur la machine qui l’exécute. Démarrez le programme une fois dans un terminal et connectez-vous à votre compte. LeapMux utilise cette authentification. Les [pages des agents](/agents/) décrivent l’installation de chaque agent.
- Un dossier pour l’agent, comme un dépôt Git. Pour une tâche sans projet, utilisez un [dossier Scratch](#work-without-a-project).

## Démarrer un seul agent {#start-one-agent}

{{< screenshot src="new-agent-dialog" alt="Le lanceur avec les modes Agent, Terminal et Browser, une rangée de boutons pour la machine, le dossier, le mode Git et les options, une zone de saisie contenant une première tâche, et un pied de page avec l’agent, le niveau d’effort, le mode d’autorisation, Keep Draft et Send" caption="Le lanceur : au-dessus de la zone de saisie, l’endroit où l’agent s’exécute ; en dessous, la façon dont il s’exécute." >}}

1. Cliquez sur **New Agent** dans la barre d’onglets. Dans une tuile étroite et sur un téléphone, un seul bouton **+** le remplace. Dans LeapMux Desktop, vous pouvez aussi appuyer sur `⌘N` / `Ctrl+N`. Le lanceur s’ouvre. Une tuile vide qui a le focus l’affiche déjà.
2. Regardez la rangée de boutons au-dessus de la zone de saisie. Le premier bouton affiche le nom de la machine qui exécute l’agent. Pour votre propre ordinateur, il s’agit de son nom d’hôte. Cliquez sur le bouton pour choisir une autre machine.
3. Le deuxième bouton affiche [le dossier de l’onglet actuel](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). Pour le changer, cliquez sur le bouton et sélectionnez un dossier. Cliquez sur un dossier sous **Pinned** ou **Recent**, ou trouvez-le dans l’arborescence et cliquez sur **Use Folder**.
4. Pour un dépôt Git, le bouton suivant affiche la branche et le mode Git, comme `main · Use Current State`. Cliquez dessus et choisissez l’endroit où l’agent travaille :
   - **Use Current State** utilise le dossier que vous avez sélectionné.
   - **Create New Worktree** crée une copie distincte du dépôt sur une nouvelle branche. Utilisez ce mode lorsque deux agents travaillent sur un même dépôt. La page [Worktrees et branches](/docs/workspace/worktrees-and-branches/) décrit tous les modes Git.
5. Sous la zone de saisie, cliquez sur le bouton qui affiche un agent et un modèle, comme `Claude Code · Sonnet`. Sélectionnez l’agent et son modèle.
6. Saisissez la tâche, puis cliquez sur **Send**. Pour ajouter des fichiers, cliquez sur le bouton en forme de trombone, ou collez-les dans la zone de saisie. Pour démarrer l’agent sans tâche, laissez la zone de saisie vide et cliquez sur **Open Without Sending**.

Le lanceur devient une discussion. Votre message s’affiche, et l’agent commence à travailler.

Si la liste de l’étape 5 ne contient pas votre agent, installez son programme sur cette machine et cliquez sur le bouton d’actualisation à côté du champ de recherche de la liste. La page [Résoudre les problèmes d’agents et de terminaux](/docs/troubleshooting/agents-and-terminals/) explique les autres raisons pour lesquelles un agent peut être masqué.

{{< screenshot src="launcher-model-picker" alt="La liste ouverte sous la zone de saisie du lanceur. Elle contient le champ Search agent or model, avec un bouton d’actualisation à côté, et une ligne pour chaque agent. La ligne de Claude Code est ouverte et affiche cinq modèles, et une coche indique que Sonnet est sélectionné." caption="Le bouton à côté du champ de recherche relance la détection des agents sur la machine et demande à chaque agent quels modèles il propose actuellement." >}}

À l’étape 3, l’icône en forme d’œil au-dessus de l’arborescence des dossiers affiche les fichiers cachés, et l’icône en forme de maison ouvre votre dossier personnel. Sous Windows, un menu à côté du chemin permet de sélectionner le lecteur.

Pour démarrer immédiatement un agent avec ses paramètres par défaut, cliquez sur la flèche à côté de **New Agent** (**More Options**), puis sur l’icône de l’agent. Il démarre lui aussi dans le dossier de l’onglet actuel.

## Choisir le modèle, le niveau d’effort et les autorisations {#choose-the-model-the-effort-and-the-permissions}

Les réglages situés sous la zone de saisie déterminent la façon dont l’agent s’exécute. Ils dépendent de l’agent et du modèle :

- **Agent et modèle :** effectuez une recherche dans la liste, ou sélectionnez un modèle récent en haut de la liste. Si vous définissez un agent et un modèle par défaut dans les [paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults), un nouveau lanceur les sélectionne automatiquement lorsqu’ils sont installés sur le Worker cible.
- **Niveau d’effort :** à quel point le modèle réfléchit avant de répondre. Un nouvel agent utilise le niveau d’effort défini dans vos paramètres par défaut au démarrage lorsqu’il est renseigné, ou sa propre configuration sinon. Consultez la section [Niveau d’effort](/docs/agents/chat/#effort).
- **Mode :** la façon dont l’agent travaille, par exemple un mode Plan. Pour la plupart des agents, le mode détermine aussi ce que l’agent fait sans demander votre accord. Un nouvel agent démarre avec les autorisations de vos [paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults).
- **More Agent Options** (le bouton **…**) : **Smart permissions**, **Bypass permissions** et les autres paramètres de l’agent. Dans une tuile étroite, et pour certains agents, le mode s’y trouve aussi.

Le bouton **No Role**, au-dessus de la zone de saisie, attribue à l’agent un [rôle](/docs/workspace/shared-memory/#give-an-agent-a-role), comme « Reviewer », provenant de votre compte ou de `.leapmux/conf/roles.yaml` dans le dépôt. Ce bouton apparaît lorsqu’il existe au moins un rôle ou que la mémoire partagée est activée. Un rôle contient des instructions pour l’agent et sélectionne le premier agent de sa liste qui fonctionne sur la machine ; cliquez sur un élément sous **Agents of** `<role>` dans le menu des rôles pour choisir un autre agent du rôle.

Vous pouvez modifier tous ces éléments plus tard, sauf l’agent lui-même. Le rôle se trouve dans le menu de l’onglet, et les autres paramètres dans la discussion.

## Démarrer plusieurs agents à partir d’un même brouillon {#start-several-agents-from-one-draft}

**Keep Draft** nécessite un espace de travail. Le lanceur intitulé **Start Working**, qui crée un espace de travail, n’affiche pas cette option. Le lanceur d’un [fork](/docs/agents/restart-and-fork/#fork-a-conversation) ne l’affiche pas non plus.

1. Sélectionnez **Keep Draft** avant l’envoi.
2. Saisissez la première tâche, puis cliquez sur **Send**. L’agent démarre dans un onglet en arrière-plan. Le lanceur reste ouvert avec une zone de saisie vide, et il conserve le dossier, l’agent et les paramètres.
3. Saisissez la tâche suivante, puis envoyez-la.

Avec **Create New Worktree**, le lanceur propose un nouveau nom de branche pour chaque agent : chacun obtient donc son propre worktree. Pour conserver le brouillon pour un seul lancement, appuyez sur `⌥⌘Enter` / `Ctrl+Alt+Enter`.

## Donner d’autres dossiers à l’agent {#give-the-agent-more-folders}

Un agent peut travailler dans plusieurs dossiers, par exemple dans une API et dans son client.

1. Cliquez sur le **+** à côté du dossier (**Add Folder**), sélectionnez un second dossier, puis cliquez sur **Use Folder**.
2. Vérifiez le chemin complet dans la nouvelle ligne. **Remove** retire le dossier de la liste.

{{< screenshot src="agent-directories" alt="Le lanceur avec le dossier payments-api et, sur une ligne en dessous, un second dossier telemetry-store avec les boutons Make Primary et Remove" caption="Le dossier de la première ligne est le dossier principal. Les lignes en dessous affichent les autres dossiers." >}}

Le dossier de la première ligne est le dossier principal. L’agent y démarre, et le mode Git s’applique à ce dossier. **Make Primary** échange les deux dossiers. Vous pouvez ajouter jusqu’à 32 dossiers.

Les autorisations de l’agent s’appliquent toujours : il peut donc demander votre accord avant de lire ou de modifier un fichier dans un dossier ajouté.

Hermes, Pi et Grok Build ne travaillent que dans un seul dossier. Lorsque vous sélectionnez Hermes ou Pi après avoir ajouté un dossier, cliquez sur **Use Primary Only**. Grok Build ne parvient pas à démarrer avec plusieurs dossiers.

## Travailler sans projet {#work-without-a-project}

Un dossier Scratch est un nouveau dossier que LeapMux crée pour un seul agent ou un seul terminal. Cliquez sur **Scratch** à côté du dossier dans le lanceur. Cette action annule votre sélection de dossiers. Si vous aviez ajouté des dossiers ou modifié le mode Git, un message propose **Undo**. Pour utiliser de nouveau l’un de vos propres dossiers, cliquez une seconde fois sur **Scratch**.

Les fichiers restent sur cette machine après la fermeture de l’onglet. Pour les retrouver, cliquez sur **View Folders** dans le message qui apparaît lorsque vous fermez l’onglet, ou choisissez **Previous Scratch Folders** dans la liste des dossiers. La liste affiche l’ancienneté de chaque dossier.

Pour les onglets que vous ouvrez vous-même, LeapMux ne supprime un dossier Scratch que lorsque vous le demandez. Cliquez sur **Delete** à côté du dossier dans **Previous Scratch Folders**, ou cochez la case prévue à cet effet lorsque vous [supprimez l’espace de travail](/docs/workspace/archive-and-delete/#decide-what-a-deletion-takes-with-it). Dans les deux cas, tous les fichiers du dossier sont supprimés, et vous ne pouvez pas annuler cette suppression. Pour un dossier Scratch créé par une [exécution d’automatisation](/docs/automations/runs/#cleanup-of-old-runs), le nettoyage automatique supprime le dossier avec l’exécution, sauf si vous avez repris la main sur l’onglet ou si vous l’avez épinglé.

Le nouveau dossier contient un dossier `.leapmux`. LeapMux s’en sert pour reconnaître le dossier Scratch lorsque vous le rouvrez. Si un outil a besoin d’un dossier vide, créez un sous-dossier pour cet outil.

**Conservez le sous-dossier `.leapmux` si vous souhaitez rouvrir le dossier Scratch.** Si vous supprimez ce sous-dossier, vous supprimez aussi les plans et les fichiers téléversés qui s’y trouvent. Pour effacer les fichiers temporaires, supprimez uniquement `.leapmux/tmp`.

Un dossier Scratch n’a pas de mode Git, et vous ne pouvez pas y reprendre une conversation ni y créer un fork.

## Définir le titre, ou ouvrir l’agent sous un autre onglet {#set-the-title-or-open-the-agent-under-another-tab}

Cliquez sur **Options** dans la rangée au-dessus de la zone de saisie pour accéder aux paramètres dont la plupart des lancements n’ont pas besoin :

- **Placement :** **Top-level**, ou **Child tab** pour ouvrir l’agent sous un autre onglet.
- **Title :** le nom de l’onglet. LeapMux en propose un.
- **Resume an existing session :** poursuivre une conversation antérieure. Consultez la section [Reprendre une ancienne session](/docs/agents/restart-and-fork/#resume-an-old-session).
- **Start without the memory of the workspace :** l’agent ne reçoit ni les instructions ni les entrées de cet espace de travail. Utilisez cette option pour obtenir un avis indépendant. L’agent reçoit tout de même celles du dépôt, de son rôle et de la portée **You**, et il peut lire les autres avec une commande. La case à cocher apparaît lorsque la [mémoire partagée](/docs/workspace/shared-memory/) est activée, mais pas dans le lanceur d’un nouvel espace de travail.

Muse Code ajoute ici **Folder trust**, qui détermine s’il charge la configuration du projet.

## Démarrer un agent depuis la ligne de commande {#start-an-agent-from-the-command-line}

Pour voir quels agents une machine propose, ainsi que leurs modèles, leurs fournisseurs et les valeurs par défaut de leurs options, exécutez :

```sh
leapmux agent providers --options
```

Indiquez un nom de fournisseur (par exemple `leapmux agent providers claude --options`) pour inspecter un seul agent, ou ajoutez `--refresh` pour interroger l’agent en direct.

Cette commande crée un worktree du dépôt `~/src/shop` pour la branche `fix-login`, y démarre Claude Code et envoie le premier message :

```sh
leapmux agent open --provider claude --dir ~/src/shop --worktree fix-login --message "Fix the failing login test"
```

Ajoutez `--role <role>` pour attribuer un rôle à l’agent, et `--role-agent <number>` pour choisir un agent précis dans la liste du rôle. `leapmux agent open --role <role>` affiche une note sur la sortie d’erreur indiquant le programme, le modèle, le niveau d’effort, les autorisations, les options et la machine utilisés au démarrage. Le résultat affiche l’ID de l’agent. D’autres commandes, comme `leapmux agent send`, acceptent cet ID. Consultez [`leapmux agent open`](/docs/reference/commands/agents/#leapmux-agent-open) pour connaître toutes les options.

## Pages associées {#related}

- [Discuter avec un agent](/docs/agents/chat/) : ce que vous pouvez faire une fois l’agent démarré.
- [Autorisations et approbations](/docs/agents/permissions/) : ce que l’agent fait sans demander votre accord.
- [Exécuter des agents en parallèle](/docs/guides/parallel-agents/) : répartissez une tâche entre plusieurs agents.
- [Ouvrir un onglet](/docs/workspace/open-a-tab/) : les brouillons, les onglets enfants et un lancement inachevé.
