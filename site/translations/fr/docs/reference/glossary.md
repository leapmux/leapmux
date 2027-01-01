---
title: "Glossaire"
description: "La signification des termes de LeapMux et de sa documentation, d’agent à worktree. Chaque entrée contient une courte définition et un lien vers la page dédiée."
type: docs
weight: 6
source_blob: 77e500fe005979cffe5ae28f3ea00e374b21d50b
---

Cette page définit les termes employés dans LeapMux et dans sa documentation. Chaque entrée renvoie à la page qui donne les détails.

## A {#a}

### Active client (client actif) {#active-client}

La dernière fenêtre ou le dernier onglet du navigateur que vous avez utilisé, tous appareils confondus. Seul le client actif émet le son lorsqu’un agent termine un tour. Consultez la section [Entendre un son à la fin d’un tour](/docs/workspace/attention/#hear-when-a-turn-ends).

### Agent {#agent}

Un programme qui écrit du code et exécute des commandes pour vous, comme Claude Code ou Codex. LeapMux exécute {{< agent-provider-count >}} agents différents, chacun dans son propre onglet d’agent, et utilise la commande que vous avez installée sur la machine. Consultez la page [Discuter avec un agent](/docs/agents/chat/).

### Agent Skill {#agent-skill}

Un fichier d’instructions qui apprend à un agent une tâche précise, par exemple comment répartir un travail entre plusieurs agents. LeapMux comprend un ensemble d’Agent Skills. Consultez la page [Agent Skills](/docs/cli/agent-skills/).

### App (application) {#app}

Un programme qui demande l’accès à votre compte LeapMux, comme la commande `leapmux` ou un outil que vous avez écrit. Vous accordez ou refusez ses autorisations sur une [page de consentement](#consent-page). Consultez la page [Compte et applications connectées](/docs/preferences/account/).

### App registration (enregistrement d’une application) {#app-registration}

L’entrée qui, sur un Hub, décrit une [application](#app) : son nom, les adresses vers lesquelles l’utilisateur peut être renvoyé et les autorisations qu’elle peut demander. Une application que vous enregistrez vous-même n’est visible que par vous, et une application disponible sur tout le Hub, enregistrée par un administrateur, est visible par tout le monde. Consultez la page [Autorisation des applications](/docs/self-hosting/app-authorization/).

### Approval prompt (demande d’approbation) {#approval-prompt}

Le message, situé au-dessus du composer, par lequel un agent demande s’il peut effectuer une action, comme exécuter une commande. L’agent attend votre réponse. Consultez la page [Autorisations et approbations](/docs/agents/permissions/#answer-an-approval-prompt).

### Artifact (artefact) {#artifact}

Un document qu’un agent ou un script enregistre dans LeapMux, comme un rapport, un diagramme, un tableau, une image ou une page web. Chaque modification crée une nouvelle version. Consultez la page [Artefacts](/docs/workspace/artifacts/).

### Artifact group (groupe d’artefacts) {#artifact-group}

Un dossier d’[artefacts](#artifact) liés, comme les captures d’écran et le rapport d’une exécution de tests. Il peut contenir des sous-groupes, et chacun de ses artefacts conserve ses propres versions. Consultez la page [Groupes d’artefacts](/docs/workspace/artifact-groups/).

### Automation (automatisation) {#automation}

Une tâche récurrente sur l’un de vos Workers qui démarre un agent de programmation selon un calendrier ou lorsqu’une commande de vérification échoue. Chaque automatisation dispose de son propre espace de travail et conserve la liste de ses exécutions. Consultez la page [Automatisations](/docs/automations/).

## B {#b}

### Branch prefix (préfixe de branche) {#branch-prefix}

Le début fixe des noms de branche qu’une [automatisation](#automation) génère pour chaque exécution lors de l’utilisation de **Create New Worktree** ou **Create New Branch**, comme `automation/ci`. Consultez la page [Créer une automatisation](/docs/automations/create-an-automation/).

### Browser tab (onglet de navigateur) {#browser-tab}

Un onglet qui affiche une page web. Le navigateur s’exécute sur l’une de vos machines : la page peut donc provenir du `localhost` de cette machine, et elle peut être utilisée aussi bien par vous que par un agent. Consultez la page [Onglets de navigateur](/docs/workspace/browser/).

## C {#c}

### Channel (canal) {#channel}

La connexion chiffrée entre votre application et un Worker. Le Hub transmet les données du canal, mais ne peut pas les lire. Consultez la page [Cryptographie](/docs/security/cryptography/).

### Checkout {#checkout}

Un répertoire qui contient une copie de travail d’un dépôt Git. Il s’agit soit du checkout principal, créé par `git clone`, soit d’un [worktree](#worktree) lié. Consultez la page [Worktrees et branches](/docs/workspace/worktrees-and-branches/).

### Child tab (onglet enfant) {#child-tab}

Un onglet qui appartient à un autre onglet, par exemple un deuxième agent que le premier agent a ouvert. La barre latérale l’affiche sous son onglet parent, et la fermeture de l’onglet parent entraîne celle de l’onglet enfant. Consultez la page [Ouvrir un onglet](/docs/workspace/open-a-tab/#open-a-child-tab).

### Composer {#composer}

La zone de saisie des messages située sous une discussion, avec son menu **+**, son bouton **Send** et la barre d’état. Consultez la page [Discuter avec un agent](/docs/agents/chat/).

### Condition {#condition}

Une commande shell facultative **Only if** sur une [automatisation](#automation) qui s’exécute avant chaque exécution planifiée ou déclenchée par une vérification. Le code de sortie `0` autorise l’exécution, `1` l’ignore, et `2` ou plus constitue une erreur. Consultez la page [Vérifications et conditions](/docs/automations/checks/).

### Connected app (application connectée) {#connected-app}

Une [application](#app) que vous avez autorisée à utiliser votre compte. Elle détient des identifiants distincts pour chaque machine sur laquelle elle s’exécute : vous pouvez donc mettre fin à l’accès d’une seule machine. Consultez la page [Compte et applications connectées](/docs/preferences/account/#connected-apps).

### Consent page (page de consentement) {#consent-page}

La page sur laquelle votre Hub affiche ce qu’une [application](#app) demande, avec les boutons **Deny** et **Allow**. Consultez la page [Compte et applications connectées](/docs/preferences/account/#decide-whether-to-allow-an-app).

## D {#d}

### Delegation token (jeton de délégation) {#delegation-token}

Les identifiants qui permettent à la commande `leapmux` de fonctionner sans authentification dans les onglets d’un Worker. Le Worker détient un seul jeton pour tous ses agents et terminaux. Ce jeton agit en votre nom sur tous vos Workers et espaces de travail, mais il ne permet ni de modifier votre compte, ni d’administrer le Hub ou un Worker. Il perd sa validité lorsque le dernier agent ou terminal du Worker se ferme. Consultez la page [Authentification et élévation de privilèges](/docs/security/authentication/).

### Distributed mode (mode Distributed) {#distributed-mode}

La manière d’exécuter LeapMux avec un Hub sur un ordinateur et des Workers sur d’autres. L’inverse est le [mode Solo](#solo-mode). Consultez la page [Choisir un type d’installation](/docs/getting-started/choose-a-setup/).

### Draft (brouillon) {#draft}

Un nouvel onglet que vous n’avez pas encore démarré. LeapMux conserve le texte saisi et les options choisies dans ce navigateur, pendant 30 jours au maximum. Consultez la page [Ouvrir un onglet](/docs/workspace/open-a-tab/#drafts).

## E {#e}

### Effort (niveau d’effort) {#effort}

Le paramètre qui détermine à quel point un agent réfléchit avant d’agir. Les niveaux possibles dépendent du modèle. Consultez la page [Discuter avec un agent](/docs/agents/chat/#effort).

### Elevation (élévation de privilèges) {#elevation}

Les {{< duration elevation-window >}} qui suivent la confirmation de votre identité, pendant lesquelles LeapMux autorise des modifications sensibles, comme un nouveau mot de passe. Vous confirmez votre identité avec votre mot de passe ou votre clé d’accès. Si votre compte n’a ni l’un ni l’autre, vous vous connectez à nouveau auprès du fournisseur d’identité lié à ce compte. Cette confirmation est aussi appelée « step-up ». Consultez la page [Authentification et élévation de privilèges](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).

### End-to-end encryption (chiffrement de bout en bout) {#end-to-end-encryption}

Le chiffrement entre votre application et votre Worker, grâce auquel le Hub situé entre les deux ne peut lire ni vos discussions, ni vos terminaux, ni vos fichiers. Il utilise des algorithmes qui résistent aussi aux ordinateurs quantiques. Consultez la page [Modèle de confiance](/docs/security/trust-model/).

### Event (événement) {#event}

Un calendrier ou une commande de vérification sous **Starts on** qui démarre une [exécution](#run) d’une [automatisation](#automation). Plusieurs événements sur une même automatisation fonctionnent comme un OU logique (OR). Consultez la page [Créer une automatisation](/docs/automations/create-an-automation/).

## F {#f}

### Floating window (fenêtre flottante) {#floating-window}

Une fenêtre à l’intérieur de LeapMux, placée au-dessus des tuiles, que vous pouvez déplacer et redimensionner. Elle contient des onglets et peut avoir ses propres tuiles. Consultez la page [Tuiles et fenêtres flottantes](/docs/workspace/layout/#float-a-tab-above-the-tiles).

### Frontend {#frontend}

La partie de LeapMux que vous voyez : la page web dans votre navigateur ou la fenêtre de LeapMux Desktop. Consultez la page [Fonctionnement de LeapMux](/docs/getting-started/how-it-works/).

## G {#g}

### Gateway Worker (Worker passerelle) {#gateway-worker}

Le Worker qui ouvre la connexion SSH vers une autre machine. Il utilise les clés SSH et la configuration SSH de son propre ordinateur. Consultez la page [Ajouter une machine via SSH](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh).

### Git mode (mode Git) {#git-mode}

Le choix, dans le lanceur, qui détermine où travaille un nouvel onglet : dans le dossier que vous avez sélectionné, sur une autre branche ou dans un [worktree](#worktree). **Use Current State** est la valeur par défaut. Consultez la page [Worktrees et branches](/docs/workspace/worktrees-and-branches/#the-five-git-modes).

### Grid (grille) {#grid}

Une tuile divisée en lignes et en colonnes, jusqu’à 20 × 20. Consultez la page [Tuiles et fenêtres flottantes](/docs/workspace/layout/#make-a-grid).

## H {#h}

### Hub {#hub}

Le serveur qui relie vos navigateurs à vos Workers. Il contient les comptes, les espaces de travail et la disposition. Il ne voit vos discussions, vos fichiers, les titres de vos espaces de travail et la mémoire partagée que sous forme chiffrée. Consultez la page [Fonctionnement de LeapMux](/docs/getting-started/how-it-works/).

## I {#i}

### Input queue (file d’attente des messages) {#input-queue}

La liste des messages en attente pour un agent. Vous pouvez en changer l’ordre, les modifier, les planifier et mettre la file d’attente en pause. Consultez la page [File d’attente, envois planifiés et réorientation](/docs/agents/input-queue/).

## L {#l}

### Landmark (repère) {#landmark}

Un endroit d’une discussion auquel vous pouvez accéder directement, comme l’un de vos messages, une erreur ou la fin d’un tour. Consultez la page [Se repérer dans une longue discussion](/docs/agents/transcript-navigation/).

### Launch defaults (paramètres par défaut au démarrage) {#launch-defaults}

Vos paramètres initiaux d’agent, de modèle, de niveau d’effort et d’autorisation à l’échelle du compte dans **Preferences → Agents** pour les nouveaux onglets d’agent, les agents ouverts par d’autres agents et les nouvelles automatisations. Consultez la section [Paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults).

### Launcher (lanceur) {#launcher}

Le formulaire qui ouvre un agent, un terminal ou un onglet de navigateur. Vous y choisissez la machine, le dossier et les options. Consultez la page [Démarrer un agent](/docs/agents/start-an-agent/).

### `leapmux` command (commande) {#leapmux-command}

La ligne de commande de LeapMux. Elle fait dans un shell ce que vous faites dans l’application, et `lmx` est son nom court. Un onglet de LeapMux en dispose déjà, sauf avec le fichier `.AppImage` de LeapMux Desktop. Consultez la page [Utiliser la ligne de commande](/docs/cli/cli-guide/).

### LeapMux Desktop {#leapmux-desktop}

L’application pour macOS, Windows et Linux. Elle peut tout exécuter sur votre ordinateur ou se connecter à un Hub situé sur un autre ordinateur. Consultez la page [Installer LeapMux](/docs/getting-started/installation/).

### Local Worker (Worker local) {#local-worker}

Le Worker que LeapMux Desktop peut exécuter sur votre ordinateur pendant que vous utilisez un Hub distant. Vous l’activez avec **Run local Worker on this device**. Consultez la page [Préférences](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub).

## N {#n}

### Network Worker (Worker réseau) {#network-worker}

Un deuxième Worker dont un onglet de navigateur utilise le réseau, alors que le navigateur lui-même s’exécute sur un autre Worker. Consultez la page [Onglets de navigateur](/docs/workspace/browser/#use-the-network-of-another-machine).

## P {#p}

### Permission (autorisation) {#permission}

Une action qu’une [application](#app) peut effectuer avec votre compte, comme `file:read` ou `terminal:write`. Le terme technique est « scope ». Une autorisation ne donne jamais à une application plus de droits que vous n’en avez. Consultez la page [Autorisation des applications](/docs/self-hosting/app-authorization/#permissions).

### Permission mode (mode d’autorisation) {#permission-mode}

Le paramètre d’un agent qui détermine quand il demande votre accord avant d’agir. Chaque agent a ses propres modes. Consultez la page [Autorisations et approbations](/docs/agents/permissions/).

### Permission preset (préréglage d’autorisations) {#permission-preset}

Un choix qui définit en une seule étape tous les paramètres d’autorisation d’un agent, quel que soit le nom que l’agent leur donne. **Smart permissions** et **Bypass permissions** en sont des exemples. Consultez la page [Autorisations et approbations](/docs/agents/permissions/).

### Pin (épinglage) {#pin}

Une marque qui maintient un élément en place. Un onglet épinglé reste en tête de sa liste, et vous ne pouvez pas le fermer avant de l’avoir désépinglé : consultez la page [Onglets](/docs/workspace/tabs/#pin-a-tab). Un espace de travail épinglé s’affiche au-dessus des autres espaces de travail : consultez la page [Espaces de travail](/docs/workspace/workspaces/#find-your-way-in-the-sidebar). Un checkout épinglé reste dans la barre latérale après la fermeture de son dernier onglet : consultez la page [Espaces de travail](/docs/workspace/workspaces/#pin-a-repository-or-a-folder). Une clé épinglée est la clé d’un Worker à laquelle votre appareil fait confiance : consultez la page [Vos machines (Workers)](/docs/machines/workers/).

### Primary folder (dossier principal) {#primary-folder}

Le dossier dans lequel un agent démarre, lorsque vous lui en donnez plusieurs. Le mode Git ne s’applique qu’à ce dossier. Consultez la page [Démarrer un agent](/docs/agents/start-an-agent/#give-the-agent-more-folders).

### Provider (fournisseur) {#provider}

Le type d’un agent, comme Claude Code ou Codex. Un fournisseur d’identité est autre chose : un service comme GitHub, dont vous utilisez le compte pour vous connecter à un Hub. Consultez les pages [Matrice des fonctionnalités des agents](/docs/reference/agent-feature-matrix/) et [Fournisseurs d’identité](/docs/self-hosting/sign-in-providers/).

### PTY {#pty}

Un pseudo-terminal, c’est-à-dire la partie du système d’exploitation qui permet à un programme comme LeapMux d’exécuter un véritable shell. Chaque onglet de terminal en utilise un. Consultez la page [Terminaux](/docs/workspace/terminals/).

## Q {#q}

### Quake terminal (terminal Quake) {#quake-terminal}

Un shell que vous ouvrez et fermez par-dessus n’importe quel onglet avec ``⌃` `` / ``Ctrl+` ``. Tous les onglets qui travaillent dans le même dossier d’une machine en partagent un seul. Consultez la page [Terminaux](/docs/workspace/terminals/#quake-terminal).

## R {#r}

### Random delay (délai aléatoire) {#random-delay}

Une fenêtre facultative après l’heure prévue d’un événement d’[automatisation](#automation), durant laquelle LeapMux choisit un instant aléatoire de démarrage pour chaque exécution. Consultez la section [Étaler les exécutions avec Start (délai aléatoire)](/docs/automations/create-an-automation/#spread-runs-with-start-random-delay).

### Registration key (clé d’enregistrement) {#registration-key}

Une clé qui permet à une seule machine de rejoindre un Hub sans approbation dans le navigateur. Elle est destinée aux scripts. Elle ne fonctionne qu’une fois et reste valable {{< duration registration-key-ttl >}}. Consultez la section [Enregistrer un Worker à l’aide d’un script](/docs/self-hosting/managing-workers/#register-from-a-script).

### Role (rôle) {#role}

Un type de mission que vous définissez pour des agents, comme « Reviewer », dans votre compte ou dans `.leapmux/conf/roles.yaml` au sein d’un dépôt. Il contient des instructions, une description facultative **When to use it** et une liste ordonnée d’agents (programme, modèle, niveau d’effort, autorisations, options, machines et systèmes d’exploitation). Les rôles du compte disposent aussi d’une mémoire partagée de portée rôle ; les rôles de dépôt n’en ont pas. Consultez la section [Attribuer un rôle à un agent](/docs/workspace/shared-memory/#give-an-agent-a-role).

### Run (exécution) {#run}

Une exécution d’une [automatisation](#automation), qui comprend son onglet d’agent principal, les onglets enfants qu’elle ouvre sur le même Worker et le worktree ou le dossier Scratch temporaire qu’elle crée. Consultez la page [Exécutions, nettoyage et modifications par les agents](/docs/automations/runs/).

## S {#s}

### Scratch folder (dossier Scratch) {#scratch-folder}

Un nouveau dossier que LeapMux crée pour un essai en dehors d’un dépôt. Ses fichiers restent sur la machine après la fermeture de l’onglet, jusqu’à ce que vous décidiez de supprimer le dossier. Consultez la page [Démarrer un agent](/docs/agents/start-an-agent/#work-without-a-project).

### Scroll rail (rail de défilement) {#scroll-rail}

Le bord droit d’une longue discussion, avec de petites marques pour les [repères](#landmark). Consultez la page [Se repérer dans une longue discussion](/docs/agents/transcript-navigation/#jump-with-the-scroll-rail).

### Service {#service}

Un programme que le système d’exploitation démarre de lui-même, à l’ouverture de votre session ou au démarrage de l’ordinateur. LeapMux peut s’exécuter en tant que service. Consultez la page [Exécuter en tant que service](/docs/self-hosting/services/).

### Session {#session}

La conversation enregistrée d’un agent. Elle reste sur la machine de l’agent, et vous pouvez la poursuivre après un redémarrage. Consultez la page [Redémarrage, reprise et fork](/docs/agents/restart-and-fork/).

Pour votre compte, une session correspond à l’authentification d’un navigateur, ou de LeapMux Desktop sur un ordinateur. Consultez la section [Déconnecter un autre appareil](/docs/preferences/account/#sign-out-another-device).

### Shared memory (mémoire partagée) {#shared-memory}

Les faits et les instructions que tous vos agents lisent, quel que soit leur fournisseur. Chaque fait est une entrée. Chacune de vos machines contient la totalité de la mémoire. Consultez la page [Mémoire partagée et rôles](/docs/workspace/shared-memory/).

### Side chat (discussion parallèle) {#side-chat}

Une question posée à un agent en dehors de sa conversation, avec la réponse et les questions complémentaires. Consultez la section [Poser une question dans une discussion parallèle](/docs/agents/chat/#ask-in-a-side-chat).

### Snapshot (instantané) {#snapshot}

Un état enregistré à un moment donné. Pour les worktrees, il s’agit du résultat combiné de plusieurs branches que vous souhaitez tester : consultez la page [Vérifier le travail mené en parallèle avant de fusionner](/docs/guides/verify-parallel-work/). Pour un onglet de navigateur, il s’agit de la description textuelle de la page que lit un agent : consultez la page [Laisser un agent utiliser le navigateur](/docs/cli/agent-browser/).

### Solo mode (mode Solo) {#solo-mode}

La manière d’exécuter LeapMux pour une seule personne, avec le Hub et un Worker réunis dans un même programme sur un seul ordinateur. LeapMux Desktop et `leapmux up` le permettent tous les deux. Consultez la page [Choisir un type d’installation](/docs/getting-started/choose-a-setup/).

### SSH bridge (pont SSH) {#ssh-bridge}

La connexion par laquelle une machine que vous avez ajoutée via SSH accède au Hub. Elle passe à l’intérieur de la connexion SSH : la machine n’a donc pas besoin de sa propre connexion au Hub. Consultez la page [Options SSH et clés d’hôte](/docs/machines/ssh-options/#transport).

### SSH host (hôte SSH) {#ssh-host}

Une machine à laquelle LeapMux accède via SSH. LeapMux y installe lui-même son Worker. Consultez la page [Ajouter une machine via SSH](/docs/machines/ssh-hosts/).

### Start screen (écran de démarrage) {#start-screen}

Le premier écran de LeapMux Desktop, sur lequel vous choisissez **Solo** ou **Distributed**. Consultez la page [Installer LeapMux](/docs/getting-started/installation/).

### Steer (réorienter) {#steer}

Envoyer un message dans le tour en cours d’un agent, afin que l’agent le lise avant la fin du tour. Consultez la page [File d’attente, envois planifiés et réorientation](/docs/agents/input-queue/).

### Subagent (sous-agent) {#subagent}

Un assistant qu’un agent démarre de lui-même pour une partie de son travail. Il s’exécute à l’intérieur de l’agent. Vous pouvez lire sa discussion et, avec certains agents, lui envoyer aussi un message. Consultez la page [Discuter avec un agent](/docs/agents/chat/#follow-goals-to-dos-and-subagents).

## T {#t}

### Tab (onglet) {#tab}

Un élément d’une tuile, qui appartient à l’un des neuf types suivants : Agent, Terminal, Browser, File, Image, Artifact, Artifact Group, Artifacts Library ou Usage. Consultez la page [Onglets](/docs/workspace/tabs/).

### Tile (tuile) {#tile}

Une zone de la fenêtre, avec sa propre barre d’onglets. Elle affiche un seul onglet à la fois. Vous pouvez diviser une tuile en deux tuiles ou en une [grille](#grid). Consultez la page [Tuiles et fenêtres flottantes](/docs/workspace/layout/).

### Trust on first use (confiance à la première utilisation) {#trust-on-first-use}

La règle selon laquelle votre appareil fait confiance à la clé d’une machine lors de la première connexion et refuse ensuite toute clé différente. Elle est souvent désignée par le sigle TOFU. LeapMux l’applique aux Workers, et SSH l’applique aux hôtes SSH. Consultez la page [Vos machines (Workers)](/docs/machines/workers/#when-the-key-of-a-machine-changed).

### Tunnel {#tunnel}

Une connexion qui permet à un programme de votre ordinateur d’accéder à un service réseau d’une autre machine, comme une base de données ou un serveur de développement. Consultez la page [Accéder à un service d’une autre machine](/docs/machines/tunnels/).

### Turn (tour) {#turn}

Le travail d’un agent, depuis votre message jusqu’à sa dernière réponse. Consultez la page [Discuter avec un agent](/docs/agents/chat/).

## W {#w}

### Worker {#worker}

Le programme qui exécute vos agents et vos terminaux sur une machine. Il conserve les discussions et lit les fichiers de cette machine. Consultez la page [Vos machines (Workers)](/docs/machines/workers/).

### Working folder (dossier de travail) {#working-folder}

Le dossier dans lequel un agent ou un terminal travaille. Chaque onglet a le sien : un même espace de travail peut donc utiliser plusieurs dossiers. Consultez la page [Ouvrir un onglet](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab).

### Workspace (espace de travail) {#workspace}

Un ensemble d’onglets consacré à un même travail, avec son propre titre et sa propre disposition. Ses onglets peuvent utiliser n’importe quel dossier, sur n’importe laquelle de vos machines. Vos Workers conservent son titre, et le Hub ne peut pas le lire. Vos espaces de travail ont le même aspect sur chaque appareil où vous vous connectez à votre compte. Consultez la page [Espaces de travail](/docs/workspace/workspaces/).

### Worktree {#worktree}

Un deuxième répertoire de travail du même dépôt Git, avec sa propre branche. Avec un worktree par agent, plusieurs agents peuvent modifier le même projet sans modifier les fichiers des autres. Consultez la page [Worktrees et branches](/docs/workspace/worktrees-and-branches/).
