---
title: "Questions fréquentes"
description: "Des réponses courtes sur LeapMux : coût, abonnements, télémétrie, ordinateurs et agents pris en charge, worktrees, téléphones, autres machines et données."
type: docs
weight: 5
source_blob: 05dda64ec972fcbce79b75706a9f100e90b42e3f
---

Cette page donne des réponses courtes aux questions courantes. Chaque réponse renvoie à la page qui donne les détails.

## Coût, licence et confidentialité {#cost-license-and-privacy}

### LeapMux utilise-t-il mon abonnement Claude ou ChatGPT ? {#does-leapmux-use-my-claude-or-chatgpt-subscription}

Oui. LeapMux exécute le programme de l’agent que vous avez installé et dans lequel vous vous êtes connecté à votre compte : un abonnement ou une clé d’API fonctionne donc comme avant. LeapMux lui-même ne propose aucun abonnement et ne vend aucun token. La page [Démarrer un agent](/docs/agents/start-an-agent/) indique ce dont vous avez besoin.

### LeapMux est-il gratuit, et quelle est sa licence ? {#is-leapmux-free-and-what-is-its-license}

LeapMux est gratuit, y compris pour un usage au sein de votre entreprise. Sa licence, FSL-1.1-ALv2, est de type « code source disponible » (source-available) et non open source. Vous n’avez pas le droit de proposer LeapMux à des tiers dans un produit commercial qui lui fait concurrence. Chaque version passe sous licence Apache 2.0 après deux ans. La page [Mentions légales](/docs/reference/legal/) explique la licence.

### LeapMux envoie-t-il des données de télémétrie ? {#does-leapmux-send-telemetry}

Non. Le logiciel n’envoie au projet aucun rapport d’utilisation, aucune donnée analytique et aucun rapport de plantage. La page [Confidentialité](/privacy/) répertorie les quelques requêtes que certaines fonctionnalités adressent à d’autres entreprises.

### Le Hub peut-il lire mon code ou mes discussions ? {#can-the-hub-read-my-code-or-my-chats}

Le Hub est le serveur qui transmet les messages entre votre application et la machine de l’agent. Un Hub qui se contente d’observer ces messages ne peut pas les lire, car ils sont chiffrés de bout en bout. Un Hub dont quelqu’un a pris le contrôle peut agir en votre nom, et la page [Modèle de confiance](/docs/security/trust-model/) explique pourquoi.

## Installation et configuration {#install-and-set-up}

### Ai-je besoin d’un serveur ? {#do-i-need-a-server}

Non. LeapMux Desktop exécute tous les composants sur un seul ordinateur. Un serveur est utile lorsque plusieurs personnes utilisent LeapMux, ou lorsque vous devez utiliser une machine sans accès SSH alors que votre propre ordinateur est éteint : consultez la page [Choisir un type d’installation](/docs/getting-started/choose-a-setup/).

### Quels ordinateurs peuvent exécuter LeapMux ? {#which-computers-can-run-leapmux}

LeapMux fonctionne sur les Mac équipés d’une puce Apple, sous Windows et sous Linux. Il n’existe pas de version à télécharger pour un Mac équipé d’un processeur Intel. La page [Installer LeapMux](/docs/getting-started/installation/) répertorie les systèmes et les processeurs.

### Faut-il utiliser l’application de bureau ou un navigateur ? {#should-i-use-the-desktop-app-or-a-browser}

Les deux affichent la même interface. L’application de bureau ne nécessite aucune authentification sur votre propre ordinateur, et un navigateur fonctionne sur n’importe quel appareil. Si une autre personne gère votre Hub, l’application de bureau est plus sûre, car [elle n’exécute aucun code provenant de ce Hub](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from).

### Comment LeapMux se positionne-t-il par rapport à tmux et à d’autres outils ? {#how-does-leapmux-compare-with-tmux-and-other-tools}

`tmux` affiche le terminal de chaque agent. LeapMux affiche une discussion avec le diff de chaque modification, et peut attribuer à chaque agent son propre worktree Git. La page [Comparaison](/compare/) traite de six outils et indique dans quels cas chacun est le meilleur choix.

### Quels agents de programmation fonctionnent avec LeapMux ? {#which-coding-agents-work-with-leapmux}

LeapMux propose une vue de discussion pour {{< agent-provider-count >}} agents. Tout autre agent s’exécute dans un onglet de terminal. La page [Matrice des fonctionnalités des agents](/docs/reference/agent-feature-matrix/) indique quelles fonctionnalités sont disponibles avec chaque agent.

{{< agent-logos >}}

### Comment installer un agent et me connecter à mon compte ? {#how-do-i-install-an-agent-and-sign-in}

Installez le programme de l’agent sur la machine qui l’exécute. Démarrez-le une fois dans un terminal, et connectez-vous à votre compte dans ce programme ; LeapMux utilise cette authentification. La rubrique [Agents pris en charge](/agents/) contient une page pour chaque agent.

### Pourquoi mon agent n’apparaît-il pas dans le lanceur ? {#why-does-my-agent-not-appear-in-the-launcher}

LeapMux n’a pas trouvé le programme de l’agent sur la machine que vous avez sélectionnée. Vérifiez que sa commande, par exemple `claude`, fonctionne dans un nouveau terminal de cette machine (sous Windows, dans PowerShell et non dans WSL), puis cliquez sur le bouton d’actualisation situé à côté du champ de recherche de la liste des agents. La page [Résoudre les problèmes d’agents et de terminaux](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) explique les autres causes.

### Où définir une clé d’API ou une autre variable d’environnement ? {#where-do-i-put-an-api-key-or-another-environment-variable}

Ajoutez-la au fichier de démarrage de votre shell, comme `~/.zshrc`, sur la machine qui exécute l’agent. LeapMux démarre chaque agent via votre shell : un nouvel agent reçoit donc la variable, et un agent en cours d’exécution la reçoit après **Restart Agent…**. Si ce n’est pas le cas, consultez la page [Résoudre les problèmes d’agents et de terminaux](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent).

### Puis-je utiliser deux comptes ou un autre point de terminaison d’API pour un même agent ? {#can-i-use-two-accounts-or-another-api-endpoint-for-one-agent}

LeapMux n’a pas de paramètre pour cela, car chaque agent utilise le compte et le point de terminaison de son propre programme. Définissez un autre point de terminaison dans la configuration de ce programme, ou avec une variable dans le fichier de démarrage de votre shell. Pour utiliser un deuxième compte en même temps, exécutez l’agent sur une [deuxième machine](/docs/machines/ssh-hosts/).

### Comment mettre à jour ou désinstaller LeapMux ? {#how-do-i-update-or-remove-leapmux}

LeapMux Desktop ne se met pas à jour automatiquement. Installez la nouvelle version par-dessus l’ancienne, ou exécutez `brew upgrade` si vous l’avez installé avec Homebrew. La page [Installer LeapMux](/docs/getting-started/installation/) décrit les étapes pour chaque système, y compris pour la désinstallation.

## Travailler avec des agents {#work-with-agents}

### Que peut faire un agent sans me demander mon accord ? {#what-can-an-agent-do-without-asking-me}

Cela dépend de l’agent et de son mode, que le lanceur affiche avant le démarrage. LeapMux ne désactive jamais les approbations de lui-même, mais certains agents, comme Pi, n’ont pas de demandes d’approbation. La page [Autorisations et approbations](/docs/agents/permissions/) explique les modes.

### Mes agents écrasent-ils les fichiers les uns des autres ? {#do-my-agents-overwrite-each-others-files}

C’est possible lorsqu’ils travaillent dans le même dossier. Sélectionnez **Create New Worktree** dans le lanceur pour attribuer à un agent ses propres fichiers et sa propre branche. La page [Worktrees et branches](/docs/workspace/worktrees-and-branches/) explique comment procéder.

### Pourquoi mon nouveau worktree ne contient-il ni `.env` ni `node_modules` ? {#why-does-my-new-worktree-have-no-env-and-no-node_modules}

Un nouveau worktree ne contient que les fichiers que vous avez validés dans un commit, et LeapMux ne copie pas les fichiers ignorés. Demandez à l’agent de commencer par copier `.env` et installer les dépendances. La section [Préparer un nouveau worktree](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) contient un message que vous pouvez coller.

### Comment envoyer à l’agent des commentaires sur une modification ? {#how-do-i-send-comments-on-a-change-to-the-agent}

Ouvrez le diff, sélectionnez les lignes, cliquez sur **Comment** et écrivez votre commentaire. Un seul bouton envoie tous vos commentaires à l’agent. La page [Relire une modification et envoyer des commentaires](/docs/guides/review-a-change/) décrit chaque étape.

### Comment montrer à l’agent un bouton qui ne fonctionne pas ? {#how-do-i-show-the-agent-a-broken-button}

Ouvrez la page dans un onglet de navigateur de LeapMux, désignez le bouton et envoyez-le à l’agent avec une remarque. La page [Désigner un élément de page pour le corriger](/docs/guides/fix-a-page-element/) décrit chaque étape.

### Comment ouvrir une pull request ? {#how-do-i-open-a-pull-request}

LeapMux n’a pas de fonctionnalité de pull request. Demandez à l’agent de l’ouvrir, ou exécutez un outil comme `gh pr create` dans un onglet de terminal. La page [Relire une modification et envoyer des commentaires](/docs/guides/review-a-change/) décrit le parcours du diff à la pull request.

### Comment savoir qu’un agent a besoin de moi ? {#how-do-i-know-that-an-agent-needs-me}

La barre latérale gauche répertorie chaque onglet qui vous attend, et `⇧⌘A` / `Ctrl+Shift+A` vous amène au suivant. LeapMux émet aussi un son lorsqu’un agent termine son tour ou vous pose une question. Il n’envoie aucune notification push sur téléphone. Consultez la page [Onglets qui ont besoin de vous](/docs/workspace/attention/).

### Comment supprimer les anciens worktrees qui remplissent mon disque ? {#how-do-i-remove-old-worktrees-that-fill-my-disk}

Dans un terminal LeapMux, `leapmux worktree list` affiche les worktrees d’un dépôt, et `leapmux worktree remove <path>` en supprime un avec sa branche. La commande refuse de supprimer des modifications non validées, ainsi que des commits qui n’existent nulle part ailleurs. La section [Nettoyer les anciens worktrees](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees) montre comment procéder dans l’application.

## Autres appareils, machines et personnes {#other-devices-machines-and-people}

### Mes agents continuent-ils de fonctionner lorsque je ferme LeapMux ou que mon ordinateur portable se met en veille ? {#do-my-agents-keep-running-when-i-close-leapmux-or-when-my-laptop-sleeps}

Lorsque vous fermez la fenêtre de LeapMux Desktop, ses agents s’arrêtent, sauf si vous activez **Tray icon** (**Menu bar icon** sur un Mac). Lorsque l’ordinateur qui exécute un agent est en veille, l’agent attend que l’ordinateur sorte de veille. La page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) traite tous les cas.

### Qu’est-ce qui est rétabli après un redémarrage de l’ordinateur ? {#what-comes-back-after-i-restart-the-computer}

Vous retrouvez vos espaces de travail, vos onglets et vos discussions, et chaque agent poursuit sa conversation. Un shell et les programmes qui s’y exécutent s’arrêtent lors du redémarrage, mais l’onglet conserve le dernier écran. La page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) donne les détails.

### Puis-je utiliser LeapMux depuis mon téléphone ? {#can-i-use-leapmux-from-my-phone}

Oui, dans le navigateur web du téléphone. Le téléphone doit pouvoir accéder à l’ordinateur qui exécute LeapMux, et vous devez d’abord définir un mot de passe. La page [Utiliser un téléphone ou un autre ordinateur](/docs/machines/phone-and-other-devices/) décrit les étapes.

### Puis-je utiliser une machine située derrière un NAT ou un pare-feu ? {#can-i-use-a-machine-behind-nat-or-a-firewall}

Oui. La machine établit une connexion sortante vers un Hub que vous hébergez : vous n’ouvrez donc aucun port sur cette machine. La page [Ajouter une machine sans accès SSH](/docs/machines/outbound-worker/) décrit les étapes.

### D’autres personnes peuvent-elles utiliser mon installation de LeapMux ? {#can-other-people-use-my-leapmux}

LeapMux Desktop et `leapmux up` comportent un seul compte, destiné à une seule personne. Pour plusieurs personnes, exécutez un Hub et créez un compte pour chacune d’elles. Elles ne peuvent pas voir les espaces de travail des autres : consultez la page [Héberger un Hub sur votre serveur](/docs/guides/host-a-hub/).

## Données et problèmes {#data-and-problems}

### Où LeapMux conserve-t-il mes données ? {#where-does-leapmux-keep-my-data}

Sur vos propres machines, dans `~/.local/share/leapmux` sous macOS et Linux, et dans `%LOCALAPPDATA%\leapmux\data` sous Windows. La machine qui exécute vos agents contient les discussions et la sortie des terminaux. La page [Chiffrement et données](/docs/security/encryption-and-data/) indique l’emplacement de chaque élément.

### LeapMux est-il prêt pour un usage quotidien ? {#is-leapmux-ready-for-daily-work}

LeapMux est un logiciel en préversion, et une nouvelle version peut modifier des commandes et des paramètres. Sauvegardez vos données avant une mise à jour. La page [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/) explique comment procéder.

### Que faire en cas de dysfonctionnement ? {#what-do-i-do-when-something-does-not-work}

Recherchez le symptôme dans la page [Dépannage](/docs/troubleshooting/), qui indique aussi où se trouvent les journaux. Si cette page ne vous aide pas, signalez le bug dans [GitHub Issues](https://github.com/leapmux/leapmux/issues) ou posez une question dans [GitHub Discussions](https://github.com/leapmux/leapmux/discussions).
