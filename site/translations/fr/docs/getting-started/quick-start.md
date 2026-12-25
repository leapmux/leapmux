---
title: "Démarrage rapide"
description: "Installez LeapMux et exécutez deux agents côte à côte dans leurs worktrees Git en cinq minutes environ. Puis relisez une modification et terminez le travail."
type: docs
weight: 2
source_blob: 28be10180eb182b6663e308e8285a739b4351072
---

En cinq minutes environ, vous installez LeapMux et exécutez deux agents de programmation côte à côte sur un même dépôt. Vous relisez ensuite une modification et terminez le travail. Chaque agent travaille dans son propre dossier et sur sa propre branche : aucun des deux agents n’écrase donc les fichiers de l’autre.

## Avant de commencer {#before-you-begin}

Vous avez besoin des éléments suivants :

- **Un ordinateur pris en charge :** un Mac avec puce Apple, un PC Windows (x64) ou un ordinateur Linux (x64 ou ARM64).
- **Un agent de programmation qui fonctionne dans votre terminal :** ouvrez une nouvelle fenêtre de terminal et exécutez la commande de votre agent, comme `claude --version` ou `codex --version`. Depuis ce terminal, connectez-vous à votre compte dans l’agent, car LeapMux utilise cette authentification et votre abonnement. Sous Windows, utilisez PowerShell pour cette vérification. LeapMux ne trouve pas un agent que vous avez installé uniquement dans WSL. Consultez les [agents pris en charge](/agents/).
- **Un dépôt Git :** il se trouve sur cet ordinateur et contient au moins un commit.

## Exécuter deux agents {#run-two-agents}

{{% steps %}}

### Installer et ouvrir LeapMux {#install-and-open-leapmux}

Suivez les instructions de l’onglet qui correspond à votre système d’exploitation. Pour utiliser un navigateur web à la place de l’application de bureau, suivez celles du dernier onglet.

LeapMux Desktop s’ouvre sur un écran de démarrage. Laissez-y **Solo** sélectionné. Le mode Solo exécute tout sur cet ordinateur et ne nécessite aucun compte.

{{< screenshot src="launcher-view" alt="Le premier écran de LeapMux avec les cartes Solo et Distributed et le bouton Connect. L’option Solo est sélectionnée." caption="L’écran de démarrage de LeapMux Desktop." >}}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [Téléchargez LeapMux pour macOS](/download/#macos), ouvrez le fichier `.dmg` et faites glisser **LeapMux Desktop** dans le dossier Applications. Si vous utilisez Homebrew, exécutez plutôt cette commande :

   {{< install-command kind="homebrew-desktop" >}}

2. Ouvrez **LeapMux Desktop**. La première fois, l’écran de démarrage affiche aussi la carte **Full Disk Access required** (accès complet au disque requis). LeapMux a besoin de cette autorisation pour lire les dossiers de votre dossier personnel.
3. Cliquez sur **Open System Settings** et activez **LeapMux Desktop** dans la liste. LeapMux redémarre alors automatiquement.
4. Cliquez sur **Connect**.
{{< /tab >}}

{{< tab name="Windows" >}}
1. [Téléchargez LeapMux pour Windows](/download/#windows) et exécutez le fichier `.msi`. Il ne nécessite pas de droits d’administrateur.
2. Le programme d’installation ne comporte pas de signature de code. Si Windows affiche un avertissement concernant un éditeur inconnu, vous pouvez [vérifier le fichier](/docs/getting-started/installation/#install-leapmux-desktop). Cliquez ensuite sur « Informations complémentaires » (More info), puis sur « Exécuter quand même » (Run anyway).
3. Ouvrez **LeapMux Desktop** depuis le menu Démarrer (Start), puis cliquez sur **Connect**.
{{< /tab >}}

{{< tab name="Linux" >}}
1. Sous Debian ou Ubuntu, [téléchargez le paquet `.deb`](/download/#linux). Pour une autre distribution, utilisez l’[AppImage](/docs/getting-started/installation/#install-leapmux-desktop).
2. Dans le dossier du téléchargement, installez le paquet :

   ```sh
   sudo apt install ./leapmux-desktop_*.deb
   ```

3. Ouvrez **LeapMux Desktop** depuis le menu des applications de votre bureau, puis cliquez sur **Connect**.
{{< /tab >}}

{{< tab name="Navigateur web" >}}
1. Sous macOS ou Linux, installez la commande `leapmux`. Sous Windows, utilisez l’[archive](/download/#install-from-an-archive).

   {{< install-command kind="install-script" >}}

2. Démarrez LeapMux :

   ```sh
   leapmux up
   ```

   Si votre terminal ne trouve pas `leapmux`, exécutez `~/.local/bin/leapmux up`.

3. La commande demande à quel moment LeapMux démarre automatiquement. Appuyez sur Entrée pour accepter la réponse suggérée : à l’ouverture de votre session ou, sur un serveur Linux sans bureau, au démarrage de l’ordinateur.
4. À l’invite `Apply this configuration? [y/N]`, saisissez `y`. Si vous appuyez uniquement sur Entrée, LeapMux ne démarre pas. Sous Windows, LeapMux demande aussi le mot de passe de votre compte Windows.
5. Lorsque la commande affiche `Solo started.`, ouvrez `http://127.0.0.1:4327` dans votre navigateur.
6. Saisissez deux fois un nouveau mot de passe pour le compte `solo`, puis cliquez sur **Set Password**.

Sur un serveur, `sudo` peut demander votre mot de passe à l’étape 4. Avant l’étape 5, exécutez `ssh -L 4327:127.0.0.1:4327 <user>@<server>` sur votre propre ordinateur et gardez ce terminal ouvert. Ouvrez ensuite l’adresse dans votre propre navigateur.
{{< /tab >}}
{{< /tabs >}}

Vous voyez maintenant le titre **Start Working**, avec un formulaire en dessous. La documentation appelle ce formulaire le lanceur.

### Démarrer le premier agent {#start-the-first-agent}

Dans le formulaire, laissez **Agent** sélectionné. La ligne située au-dessus de la zone de saisie indique où l’agent travaille. La ligne située en dessous indique quel agent vous utilisez.

{{< screenshot src="quick-start-launcher" alt="Le formulaire avec le titre Start Working : le dépôt payments-api est sélectionné, le bouton de branche affiche Create New Worktree, le nom de la branche est explore, et la zone de saisie contient le message destiné à l’agent" caption="Le formulaire avant que vous ne cliquiez sur **Send**." >}}

1. Cliquez sur le bouton de dossier au-dessus de la zone de saisie. Il affiche le nom de votre dossier personnel.
2. Cliquez sur votre dossier personnel pour l’ouvrir, puis continuez jusqu’à votre dépôt. Vous pouvez aussi saisir le chemin dans le champ situé au-dessus de la liste. Cliquez ensuite sur **Use Folder**. Un bouton de branche apparaît, par exemple `main · Use Current State`.
3. Cliquez sur le bouton de branche et sélectionnez **Create New Worktree**.
4. Dans **Branch name**, remplacez le nom suggéré par `explore`.
5. Vérifiez l’agent indiqué sous la zone de saisie. Pour utiliser un autre agent ou un autre modèle, cliquez sur son nom.
6. Saisissez ce message, puis cliquez sur **Send** :

   ```text
   Read this repository, and tell me in five sentences what it does. Do not change any file.
   ```

Une discussion s’ouvre, et l’agent commence à lire des fichiers. La barre latérale gauche affiche un nouvel espace de travail, qui contient vos onglets. Son titre reprend le début de votre message. LeapMux choisit le nom de l’agent, par exemple `Agent Gabe`.

Un worktree est un deuxième dossier du même dépôt, sur sa propre branche. LeapMux le crée à côté de votre dépôt, dans `<repository>-worktrees/explore`.

Deux éléments peuvent vous demander une réponse :

- **Une demande d’approbation au-dessus de la zone de saisie :** un agent peut demander votre accord avant d’exécuter une commande ou de modifier un fichier. Cliquez sur **Allow** ou sur **Deny**. Consultez la page [Autorisations et approbations](/docs/agents/permissions/).
- **Une barre en haut de LeapMux Desktop :** elle propose des outils à utiliser en dehors de LeapMux. Cliquez sur **Not Now**. Vous pouvez [les configurer plus tard](/docs/cli/developer-tools/).

### Démarrer le deuxième agent {#start-the-second-agent}

1. Dans la barre d’onglets au-dessus de la discussion, cliquez sur **New Agent** (l’icône avec les étoiles). Le formulaire s’ouvre de nouveau avec le même dépôt.
2. Cliquez sur le bouton de branche et sélectionnez **Create New Worktree**.
3. Dans **Branch name**, remplacez le nom suggéré par `readme-fix`.
4. Saisissez ce message, puis cliquez sur **Send** :

   ```text
   Improve one unclear sentence in the README file. Do not change any other file, and do not commit.
   ```

La barre d’onglets contient maintenant deux onglets. Les deux agents travaillent en même temps.

### Afficher les deux agents côte à côte {#show-both-agents-side-by-side}

1. À l’extrémité droite de la barre d’onglets, cliquez sur **Split Vertically** (l’icône avec deux colonnes). Une nouvelle tuile vide s’ouvre à droite. Une tuile est une partie de la fenêtre avec sa propre barre d’onglets.
2. Faites glisser l’onglet du deuxième agent sur la barre d’onglets de la nouvelle tuile.

{{< screenshot src="quick-start-split" alt="La fenêtre de LeapMux avec deux tuiles : à gauche, le premier agent décrit le dépôt, et à droite, le deuxième agent montre sa modification du fichier README" caption="Deux agents sur un même dépôt, chacun avec sa propre tuile, son propre dossier et sa propre branche." >}}

La zone de saisie en bas de la fenêtre correspond à la dernière discussion sur laquelle vous avez cliqué. La documentation appelle cette zone de saisie le composer.

### Relire la modification {#review-the-change}

1. Attendez que la ligne « Turn ended » (tour terminé) s’affiche sous la réponse du deuxième agent, puis cliquez sur sa discussion.
2. Dans la barre latérale droite, sous **Files**, sélectionnez **Changed**. La liste affiche les fichiers qui diffèrent du dernier commit de ce worktree.
3. Cliquez sur le fichier README. Il s’ouvre dans un nouvel onglet qui recouvre la discussion, et cet onglet affiche l’ancien et le nouveau texte.

Si vous souhaitez une correction, cliquez sur l’onglet de l’agent pour revoir la discussion, puis envoyez un message. Vous pouvez aussi [envoyer des lignes du diff avec une remarque](/docs/guides/review-a-change/).

### Terminer le travail {#finish-the-work}

1. Revenez à l’onglet du deuxième agent et envoyez ce message :

   ```text
   Commit your change with a clear message.
   ```

2. Lorsque « Turn ended » s’affiche de nouveau, fermez l’onglet du fichier README, puis fermez l’onglet de l’agent. La boîte de dialogue **Close Last Tab** s’ouvre, car aucun autre onglet n’utilise ce worktree.
3. Si la boîte de dialogue affiche **Push**, cliquez sur ce bouton pour pousser la branche vers `origin`. La boîte de dialogue reste ouverte.
4. Cliquez sur l’un des boutons suivants, puis cliquez de nouveau dessus pour confirmer :
   - **Close Anyway** conserve le dossier et la branche sur votre disque.
   - **Delete Worktree** supprime le dossier et la branche. Si vous n’avez ni poussé ni fusionné la branche, vous perdez ses commits.
5. Fermez l’onglet du premier agent. Cet agent n’a rien modifié : cliquez donc sur **Delete Worktree** et confirmez.

LeapMux n’a pas de bouton pour créer une pull request. Avant de fermer l’onglet de l’agent, demandez à celui-ci d’en ouvrir une.

### Garder les agents actifs {#keep-the-agents-running}

Les agents ne travaillent que lorsque LeapMux fonctionne et que l’ordinateur n’est pas en veille.

- **Dans LeapMux Desktop :** LeapMux s’arrête lorsque vous fermez sa fenêtre, et vos agents s’arrêtent aussi. Pour les garder actifs, cliquez sur le bouton **Menu** en haut à gauche et ouvrez **Preferences → Desktop**. Activez **Menu bar icon** sous macOS, ou **Tray icon** sous Windows et Linux.
- **Dans un navigateur web :** vous pouvez fermer le navigateur, et vos agents continuent. Si vous avez choisi de démarrer LeapMux à l’ouverture de votre session, il s’arrête lorsque vous fermez votre session sur l’ordinateur.

Lorsque vous démarrez de nouveau LeapMux, vous retrouvez vos onglets et vos conversations. La page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) répertorie tous les cas.

{{% /steps %}}

## En cas de problème {#if-something-goes-wrong}

- **Votre agent n’apparaît pas, ou vous voyez « No agents available » :** vérifiez que la commande de l’agent fonctionne dans une nouvelle fenêtre de terminal. Ouvrez ensuite le menu des agents sous la zone de saisie et cliquez sur le bouton d’actualisation en haut de la liste. La page [Résoudre les problèmes d’agents et de terminaux](/docs/troubleshooting/agents-and-terminals/) propose d’autres vérifications.
- **Aucun bouton de branche n’apparaît :** le dossier que vous avez sélectionné n’est pas le dossier racine d’un dépôt Git. Sélectionnez le dossier qui contient `.git`.
- **Sur un Mac, vous ne pouvez pas cliquer sur Connect :** LeapMux ne dispose pas encore de l’« Accès complet au disque » (Full Disk Access). Effectuez de nouveau l’étape 3 de l’onglet macOS.
- **Un agent ne peut ni compiler ni tester votre projet :** un nouveau worktree ne contient que les fichiers de votre dernier commit. Il n’a donc ni dossier `node_modules` ni fichier `.env`. La section [Préparer un nouveau worktree](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) présente un message qui demande à l’agent de les ajouter.

## Étapes suivantes {#next-steps}

- [Exécuter des agents en parallèle](/docs/guides/parallel-agents/) : confiez une tâche plus importante à plusieurs agents.
- [Relire une modification et envoyer des commentaires](/docs/guides/review-a-change/) : citez des lignes d’un diff à l’agent et poussez le résultat.
- [Fonctionnement de LeapMux](/docs/getting-started/how-it-works/) : découvrez les quelques termes employés dans le reste de la documentation.
- [Choisir un type d’installation](/docs/getting-started/choose-a-setup/) : ajoutez une autre machine, un téléphone ou une équipe.
