---
title: "Résoudre les problèmes d’agents et de terminaux"
description: "Agent absent, qui ne démarre pas ou ne répond pas, terminal arrêté, shell manquant ou erreur « no Hub selected » dans un onglet : trouvez la solution."
type: docs
weight: 2
source_blob: d4a80b4954a4f33a01d6009e3dffa59fd8a6275d
---

Cette page vous aide lorsqu’un agent ou un terminal ne démarre pas, ne répond pas ou se comporte autrement que dans votre propre shell. Effectuez chaque vérification sur la machine qui exécute l’agent. Le moyen le plus rapide est d’utiliser un onglet de terminal de LeapMux sur cette machine, sauf lorsqu’une étape vous demande d’utiliser votre propre terminal.

## Mon agent n’apparaît pas dans le lanceur {#my-agent-does-not-appear-in-the-launcher}

Le menu de l’agent et du modèle affiche **No agents available**, ou il ne répertorie pas un agent que vous avez installé. S’il affiche **Agents unavailable**, LeapMux n’a pas pu interroger la machine : vérifiez que la machine est en ligne.

LeapMux ne répertorie un agent que lorsque le shell de connexion de la machine trouve la commande de cet agent. Sous Windows, ce shell est PowerShell par défaut : LeapMux ne trouve donc pas un agent que vous avez installé uniquement dans WSL. Installez également cet agent sous Windows. La [matrice des fonctionnalités des agents](/docs/reference/agent-feature-matrix/#commands-that-leapmux-looks-for) indique la commande de chaque agent.

1. Ouvrez **Preferences → Agents** (ou choisissez **Check Agents…** dans le menu de la machine dans **Workers**) et dépliez la machine pour voir son shell de connexion, sa variable `PATH`, les exécutables trouvés et l’indication. Depuis la ligne de commande, exécutez `leapmux doctor --provider <provider>` (ou `leapmux doctor --provider all`).
2. Dans le lanceur, regardez le premier bouton au-dessus de la zone de saisie. Il doit indiquer la machine où vous avez installé l’agent.
3. Ouvrez un onglet de terminal sur cette machine et exécutez la commande de l’agent, par exemple `claude --version`.
4. Si le shell ne trouve pas la commande, installez l’agent sur cette machine. Si l’agent est installé, ajoutez son répertoire à `PATH` dans le profil de votre shell, par exemple `~/.zshrc` ou `~/.bashrc`.
5. Dans le lanceur, ouvrez le menu de l’agent et du modèle, puis cliquez sur **Refresh Agents and Models**.

Le menu répertorie maintenant l’agent. `leapmux agent providers` affiche la même liste.

Si ce n’est pas le cas, examinez les causes suivantes :

- **Un alias ou un wrapper :** un alias, une fonction ou un script peut remplacer la commande. Il doit exécuter l’agent au premier plan, transmettre tous les arguments, laisser l’entrée et la sortie standard à l’agent et renvoyer le code de sortie de celui-ci.
- **L’Invite de commandes (Command Prompt) sous Windows :** LeapMux ne peut pas démarrer un agent via l’Invite de commandes. Si `LEAPMUX_DEFAULT_SHELL` la désigne, supprimez la variable ou faites-la pointer vers PowerShell, dans l’environnement du processus qui exécute LeapMux.
- **Un shell peu courant :** LeapMux lit les profils de Bash, Zsh, Fish, POSIX sh, Dash, BusyBox ash, posh, Ksh 93, mksh, Csh, Tcsh, Elvish, Nushell, Xonsh, Yash, Windows PowerShell 5.1 et PowerShell 7. Utilisez une version actuelle de Nushell.
- **Aucun shell de connexion :** le paramètre `use_login_shell` est activé par défaut. Lorsqu’il est désactivé, LeapMux ne lit aucun profil de connexion. La page [Référence de configuration](/docs/self-hosting/configuration-reference/) décrit ce paramètre.
- **ZCode :** LeapMux recherche aussi l’application de bureau ZCode. La page [ZCode dans LeapMux](/agents/zcode/) explique comment définir un autre emplacement.

## L’agent ne démarre pas {#the-agent-fails-to-start}

L’onglet affiche un message comme **Claude Code failed to start**, avec une erreur en dessous.

1. Ouvrez **Preferences → Agents** (ou choisissez **Check Agents…** dans le menu de la machine dans **Workers**), ou exécutez `leapmux doctor --provider <provider>` depuis la ligne de commande, pour voir l’état de disponibilité, l’état d’authentification, l’erreur et l’indication.
2. Lisez l’erreur. Dans la plupart des cas, elle provient de l’agent lui-même.
3. Ouvrez un onglet de terminal sur la même machine et dans le même dossier, puis démarrez-y l’agent, par exemple avec `claude`.
4. Corrigez ce que l’agent signale. Les causes habituelles sont une authentification expirée et un dossier qui n’existe plus.
5. Revenez à l’onglet de l’agent et choisissez **Restart Agent…** sous l’erreur.

L’onglet conserve sa discussion et ses paramètres. La page [Redémarrage, reprise et fork](/docs/agents/restart-and-fork/) indique ce qu’il faut faire lorsque l’agent ne peut pas poursuivre la conversation.

Si le Worker signale que le worktree Git sélectionné a changé, conservez vos fichiers. Vérifiez le chemin du checkout et la branche que vous avez sélectionnée. Le Worker vérifie le fichier `leapmux/worktree-id` dans le répertoire d’administration Git du worktree. Si le fichier manque ou si son contenu a changé, le Worker refuse de redémarrer l’onglet. Après avoir vérifié le checkout, ouvrez-le dans un nouvel onglet.

Si un dossier Scratch disparaît de la liste, conservez l’ancien dossier. Si un marqueur manque ou a changé, le Worker ne peut pas vérifier le dossier. Créez un [nouveau dossier Scratch](/docs/agents/start-an-agent/#work-without-a-project). Copiez vos fichiers, y compris les plans et les fichiers téléversés dont vous avez besoin, sans remplacer le fichier `.leapmux/scratch-token` du nouveau dossier. Si vous supprimez uniquement `.leapmux/tmp`, le jeton reste intact.

Si le fichier [`scratch-base-id`](/docs/self-hosting/managing-workers/#files-of-a-worker) manque, les dossiers Scratch enregistrés peuvent disparaître de la liste. Une liste vide ne suffit pas à déterminer si des dossiers ont été enregistrés.

Ne déplacez le répertoire de base que si vous savez que le Worker s’est arrêté avant d’écrire le marqueur lors de la première tentative de création d’un dossier Scratch et qu’aucune tentative ultérieure n’a abouti. Arrêtez le Worker. Déplacez le répertoire `scratch` en entier et conservez son contenu. Démarrez le Worker et réessayez de créer un dossier Scratch.

### Le démarrage dure plus de cinq minutes {#the-start-takes-longer-than-five-minutes}

LeapMux arrête un agent qui n’est pas prêt au bout de cinq minutes. Accordez plus de temps à une machine lente. La nouvelle limite s’applique après un redémarrage, et **un redémarrage met fin à tous les shells et à tous les tours d’agents sur cette machine**.

Pour LeapMux Desktop et `leapmux up`, ouvrez **Preferences → Administration → Limits & Timeouts** et réglez **Agent startup timeout** sur `600` secondes. Redémarrez ensuite LeapMux.

Pour un Worker qui s’exécute en tant que service distinct, exécutez cette commande sur sa machine, dans votre propre terminal :

```sh
leapmux daemon worker restart --agent-startup-timeout 10m
```

## Le premier message envoyé à ZCode échoue {#the-first-message-to-zcode-fails}

ZCode signale qu’aucun fournisseur de modèles n’est configuré, ou que LeapMux ne détient pas d’identifiants. Dans ce cas, ZCode ne dispose sur cette machine d’aucune authentification que LeapMux puisse utiliser.

1. Ouvrez l’application de bureau ZCode sur la machine qui exécute l’agent.
2. Connectez-vous à votre compte et envoyez un message dans cette application.
3. Dans LeapMux, choisissez **Restart Agent…** dans le menu de l’onglet.

## Une commande ou une clé d’API fonctionne dans mon terminal, mais pas dans un agent {#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent}

LeapMux démarre chaque agent via votre shell de connexion. L’agent reçoit donc les variables du profil de votre shell. Il ne reçoit pas une variable que vous avez définie dans une seule fenêtre de terminal.

1. Placez la variable dans le profil de votre shell, par exemple `export MY_API_KEY=...` dans `~/.zshrc`.
2. Ouvrez un nouvel onglet de terminal dans LeapMux et exécutez `printenv MY_API_KEY`. Le shell affiche la valeur.
3. Choisissez **Restart Agent…** dans le menu de l’onglet de l’agent. Le nouveau processus relit le profil.

## Mon message est en attente, et l’agent ne fait rien {#my-message-waits-and-the-agent-does-nothing}

Regardez au-dessus du composer. L’une des raisons suivantes s’y affiche :

- **Une demande d’approbation ou une question est en attente.** L’agent attend votre réponse. Le message suivant est envoyé après la fin du tour.
- **Queue paused because the agent was interrupted.** (La file d’attente est en pause, car l’agent a été interrompu.) Vous ou un autre agent l’avez interrompu, et LeapMux met la file d’attente en pause après chaque interruption. Cliquez sur **Resume** pour envoyer les messages en attente.
- **Queue paused because LeapMux restarted while the agent worked.** (La file d’attente est en pause, car LeapMux a redémarré pendant que l’agent travaillait.) L’agent ne relance pas le tour auquel le redémarrage a mis fin. Cliquez sur **Resume** et envoyez un message comme « Reprenez là où vous vous êtes arrêté ».
- **Queue paused because the agent stopped.** (La file d’attente est en pause, car l’agent s’est arrêté.) Lisez l’erreur dans la discussion, redémarrez l’agent et cliquez sur **Resume**.
- **Queue paused because an input may not have reached the agent.** (La file d’attente est en pause, car un message n’est peut-être pas parvenu à l’agent.) Lisez les derniers messages de la discussion avant de cliquer sur **Retry**, car une nouvelle tentative peut envoyer le message deux fois.

La page [File d’attente, envois planifiés et réorientation](/docs/agents/input-queue/) explique chaque état de la file d’attente.

## L’agent redémarre après la modification d’un paramètre {#the-agent-restarts-after-i-change-a-setting}

Ce comportement est normal. La plupart des paramètres s’appliquent à l’agent en cours d’exécution, mais chaque agent en possède quelques-uns qui nécessitent un nouveau processus. LeapMux redémarre alors l’agent dans le même onglet, et la conversation se poursuit. Si le nouveau processus ne démarre pas, consultez la section [L’agent ne démarre pas](#the-agent-fails-to-start).

## Je ne peux pas copier une image depuis la discussion {#i-cannot-copy-an-image-from-the-chat}

Ouvrez LeapMux en HTTPS ou sur localhost. Autorisez le navigateur à écrire dans le presse-papiers. Si le navigateur ne peut pas copier l’image, cliquez sur **Download Image**. Si le téléchargement échoue, vérifiez que le navigateur autorise les téléchargements et qu’il reste assez d’espace libre à l’emplacement choisi.

## Un terminal n’accepte aucune saisie et affiche « Press Enter to restart » {#a-terminal-takes-no-input-and-shows-press-enter-to-restart}

La dernière ligne du terminal est l’une des suivantes :

```text
[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]
[Worker disconnected - Press Enter to restart or Ctrl+D to close]
```

La première ligne signifie que le shell s’est terminé, par exemple après `exit`. La seconde signifie que LeapMux s’est arrêté ou a redémarré sur cette machine. L’ancienne sortie reste à l’écran.

Appuyez sur **Enter** (Entrée) pour démarrer un nouveau shell dans le même répertoire. Appuyez sur `Ctrl+D` pour fermer l’onglet.

## Mon shell n’apparaît pas dans le lanceur {#my-shell-does-not-appear-in-the-launcher}

Le lanceur ne répertorie pas un shell que vous avez installé, ou il affiche **No shells available**.

LeapMux recherche `sh`, `bash`, `zsh`, `fish`, `nu`, `elvish`, `pwsh` et `powershell` dans le `PATH`, et il ajoute votre shell par défaut. Il effectue cette recherche une seule fois et conserve le résultat jusqu’à son redémarrage.

- **Un shell que vous venez d’installer :** redémarrez LeapMux sur cette machine. Le redémarrage met fin aux shells et aux tours d’agents en cours sur cette machine.
- **Un autre shell :** attribuez à `LEAPMUX_DEFAULT_SHELL` le nom ou le chemin du shell dans l’environnement du processus qui exécute LeapMux.
- **Votre propre liste :** définissez `LEAPMUX_SHELLS` dans ce même environnement. LeapMux propose alors les shells de cette liste et votre shell par défaut. Séparez les entrées comme dans `PATH`.

## `leapmux` affiche « no Hub selected » {#leapmux-says-no-hub-selected}

La commande affiche cette erreur :

```text
error: not_logged_in: no Hub selected
```

**Dans un onglet de LeapMux**, la commande obtient sa connexion à partir de deux variables, `LEAPMUX_CONTROL_SOCK` et `LEAPMUX_CONTROL_TOKEN`. L’erreur signifie que ces variables sont absentes.

1. Exécutez `env | grep LEAPMUX_CONTROL`. La commande affiche plusieurs lignes lorsque les variables sont présentes.
2. Si elle n’affiche rien, un script ou un shell imbriqué a supprimé les variables. Ouvrez un nouvel onglet de terminal et exécutez-y la commande.
3. Si les variables sont également absentes du nouvel onglet, LeapMux n’a pas pu créer la connexion pour ses onglets. La page [Dépannage](/docs/troubleshooting/) indique où se trouve le journal de cette machine, et le journal précise la raison. Sous macOS et Linux, les raisons habituelles sont les droits d’accès au répertoire de données et un chemin trop long.

**Dans votre propre terminal**, connectez-vous une fois à votre compte :

```sh
leapmux auth login --hub https://hub.example.com
```

Remplacez l’adresse par celle que vous ouvrez dans votre navigateur. Ajoutez `--device-code` sur une machine sans navigateur. La page [Utiliser la ligne de commande](/docs/cli/cli-guide/) donne les détails.

## Pages associées {#related}

- [Agents pris en charge](/agents/) : les étapes d’installation et les limites de chaque agent.
- [Autorisations et approbations](/docs/agents/permissions/) : pourquoi un agent demande votre accord, ou pourquoi il ne le demande pas.
- [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) : ce qu’un redémarrage, une mise en veille ou une fermeture de session interrompt.
- [Dépannage](/docs/troubleshooting/) : les autres symptômes et les informations à joindre à un signalement.
