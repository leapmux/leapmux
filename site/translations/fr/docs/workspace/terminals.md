---
title: "Terminaux"
description: "Ouvrez un shell dans un onglet, affichez le terminal Quake au-dessus de vos onglets d’un seul raccourci, relancez un shell et choisissez les shells proposés."
type: docs
weight: 9
source_blob: 0cfa45752272b95fe2f2c92b44c3fc95f853e81e
---

Un onglet de terminal exécute un shell sur la même machine que vos agents. Cette page explique comment en ouvrir un, comment afficher un shell au-dessus de vos onglets d’un seul raccourci, et ce qui se passe lorsqu’un shell se termine.

Le shell lit vos fichiers de profil : il dispose donc de l’invite de commande, des alias et du `PATH` que vous connaissez. Les programmes qui utilisent tout l’écran fonctionnent aussi, comme `vim`, `htop` et `tmux`.

## Ouvrir un terminal {#open-a-terminal}

1. Cliquez sur **New Terminal** dans la [barre d’onglets](/docs/workspace/open-a-tab/), ou appuyez sur `⌘T` / `Ctrl+T`. Le lanceur s’ouvre.
2. Vérifiez le dossier, et changez-le si nécessaire. Par défaut, le lanceur propose [le dossier de l’onglet actuel](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab).
3. Saisissez une première commande, ou laissez la zone de saisie vide.
4. Appuyez sur `Enter`, ou cliquez sur **Open Terminal** ou **Run in Terminal**.

Le terminal s’ouvre à la place du lanceur. Si vous avez saisi une commande, le shell l’exécute après avoir lu vos fichiers de profil. Le shell reste ouvert lorsque la commande se termine.

{{< screenshot src="new-terminal-dialog" alt="Lanceur d’un terminal avec des boutons pour le Worker, le shell, le dossier, Scratch, le mode Git et Options, la commande git status -sb, la case à cocher Keep Draft et le bouton Run in Terminal" caption="Vérifiez le shell et le dossier au-dessus de la zone de la première commande." >}}

Les boutons au-dessus de la zone de saisie ont les usages suivants :

| Bouton | Usage |
| --- | --- |
| Worker | La machine qui exécute le shell |
| Shell | Un autre shell, comme `bash` |
| Dossier | Le dossier dans lequel le shell démarre |
| **Scratch** | [Un nouveau dossier vide](/docs/agents/start-an-agent/#work-without-a-project) pour le shell |
| Mode Git | Une autre branche ou [un worktree](/docs/workspace/worktrees-and-branches/) |
| **Options** | Un titre, ou un parent pour un [onglet enfant](/docs/workspace/open-a-tab/#open-a-child-tab) |

Appuyez sur `Shift+Enter` pour écrire une commande de plusieurs lignes. Cochez **Keep Draft** pour ouvrir le terminal en arrière-plan et garder le formulaire ouvert pour le suivant.

Pour ouvrir un shell sans le formulaire, ouvrez le menu de la flèche de la barre d’onglets et choisissez un shell sous **Terminals**. Ce shell démarre lui aussi dans le dossier de l’onglet actuel.

## Terminal Quake {#quake-terminal}

Le terminal Quake est un shell dans un panneau qui glisse au-dessus de vos onglets. Utilisez-le pour une commande courte, comme `git status`, sans ouvrir de nouvel onglet. Son nom vient de la console du jeu Quake.

1. Sélectionnez un onglet. Le shell démarre dans le dossier de cet onglet.
2. Appuyez sur ``⌃` `` / ``Ctrl+` ``. Utilisez la touche située sous `Esc` et, sur un Mac, la touche Contrôle (Control), et non la touche Commande (Command). Le panneau s’ouvre.
3. Appuyez de nouveau sur les mêmes touches pour masquer le panneau.

{{< screenshot src="quake-terminal" alt="Panneau de terminal transparent qui couvre la partie supérieure de trois tuiles et affiche la sortie de git diff --stat" caption="Le terminal Quake couvre une partie de vos tuiles pendant que vous l’utilisez." >}}

Chaque dossier a son propre terminal Quake. Tous les onglets qui travaillent dans un même dossier affichent le même shell, sur tous vos appareils. Le raccourci n’affiche ou ne masque le panneau que sur l’appareil que vous utilisez. Les commandes `leapmux terminal quake open`, `close` et `toggle` agissent dans chaque fenêtre LeapMux ouverte qui a un onglet dans ce dossier.

Le shell continue de s’exécuter lorsque le panneau est masqué. Il se termine lorsque vous saisissez `exit`, ou lorsque vous fermez ou archivez le dernier onglet qui utilise le dossier. L’appui suivant sur le raccourci démarre un nouveau shell.

Vous pouvez définir la position, la taille et la vitesse du panneau dans **Preferences → Terminal**.

## Copier, coller et faire défiler {#copy-paste-and-scroll}

- **Copier :** sélectionnez le texte. LeapMux le copie immédiatement.
- **Coller :** appuyez sur `⌘V` / `Ctrl+Shift+V`.
- **Faire défiler :** utilisez la molette de la souris, ou appuyez sur `⌥PageUp` et `⌥PageDown` / `Alt+PageUp` et `Alt+PageDown`. Un terminal conserve les 1 000 dernières lignes.
- **Renommer l’onglet :** double-cliquez sur son nom. Lorsqu’un programme définit un titre de fenêtre, seule l’infobulle de l’onglet l’affiche.
- **Police et couleurs :** définissez la taille du texte et l’arrière-plan dans **Preferences → Terminal**, et le thème de couleurs dans **Preferences → Appearance**.

Lorsque vous sélectionnez du texte avec une souris, une petite barre d’outils s’ouvre à côté de la sélection :

- **Quote** et **Paste into Chat** ajoutent le texte à votre brouillon de message destiné à un agent, sous forme de bloc de code.
- **Comment** permet d’écrire un [brouillon de commentaire](/docs/guides/review-a-change/) sur le texte. Envoyez-le avec vos autres commentaires.
- **Ask in Side Chat…** permet de poser une question sur le texte dans une [discussion parallèle](/docs/agents/side-chats/).

{{< screenshot src="terminal-selection" alt="Un onglet de terminal avec la sortie d’un test en échec. Une ligne est sélectionnée, et la petite barre d’outils à côté d’elle comporte cinq boutons. Le dernier est Ask in Side Chat." >}}

La barre d’outils nécessite une souris, car un terminal n’accepte pas de sélection au doigt. Certains programmes, comme `vim`, peuvent capturer eux-mêmes les actions de la souris. Sous Windows et Linux, maintenez la touche `Shift` enfoncée pour sélectionner du texte dans un tel programme. Sous macOS, vous ne pouvez pas sélectionner de texte pendant que le programme capture les actions de la souris.

{{< screenshot src="terminal-pane" alt="Onglet de terminal avec la sortie en couleurs de git status et de go test" caption="Un onglet de terminal à côté du diff d’un fichier." >}}

Un point sur un onglet de terminal vous indique qu’un événement s’est produit pendant que vous consultiez un autre onglet :

- Un programme a émis un signal sonore ou envoyé une notification.
- Le shell s’est terminé.
- Le shell n’a pas démarré.

## Quand le shell se termine {#when-the-shell-ends}

Un shell continue de s’exécuter lorsque vous fermez le navigateur, changez d’espace de travail ou perdez la connexion. LeapMux affiche l’écran actuel à votre retour. Pour connaître les événements qui mettent fin à un shell, comme un redémarrage du Worker, consultez la page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/).

Une fois le shell terminé, l’onglet reste ouvert et affiche la dernière sortie avec le code de sortie. Le nom de l’onglet est barré.

- Appuyez sur `Enter` pour démarrer un nouveau shell dans le même dossier. LeapMux conserve l’ancienne sortie au-dessus, et n’exécute pas de nouveau la première commande.
- Appuyez sur `Ctrl+D` pour fermer l’onglet.

Lorsque vous fermez un onglet de terminal, LeapMux arrête le shell et tous les programmes que ce shell a démarrés. LeapMux [vous demande d’abord confirmation](/docs/workspace/tabs/#close-a-tab) lorsqu’un programme est encore en cours d’exécution.

## Utiliser la commande leapmux dans un terminal {#use-the-leapmux-command-in-a-terminal}

La commande `leapmux` vous permet de contrôler vos espaces de travail depuis le shell. Chaque terminal en dispose avec sa propre authentification, sauf dans la version `.AppImage` de LeapMux Desktop. Avec cette version, [installez d’abord la commande](/docs/getting-started/installation/#install-the-leapmux-command). Par exemple, cette commande affiche l’état de l’onglet :

```sh
leapmux tab get
```

Un terminal Quake appartient à un dossier et non à un onglet. Dans un terminal Quake, une commande comme `leapmux tab get` a donc besoin d’une cible. Consultez la page [Commandes dans un onglet](/docs/cli/inside-a-tab/).

Pour ouvrir des terminaux, y exécuter des commandes et lire leur sortie depuis un script, consultez la page [Attendre des agents, des terminaux et des événements](/docs/cli/waits-and-events/) et [les commandes des terminaux](/docs/reference/commands/terminals/).

## Choisir les shells que LeapMux propose {#choose-the-shells-that-leapmux-offers}

Le [Worker](/docs/machines/workers/), c’est-à-dire le programme qui exécute vos terminaux, recherche les shells à son démarrage. Il propose d’abord votre shell par défaut, puis chacun des shells suivants qu’il trouve dans son `PATH` : `sh`, `bash`, `zsh`, `fish`, `nu`, `elvish`, `pwsh` et `powershell`.

Le shell par défaut est le premier de la liste suivante qui existe :

1. La valeur de `LEAPMUX_DEFAULT_SHELL`
2. La valeur de `SHELL`
3. Le shell de connexion de votre compte, ou PowerShell sous Windows

Pour proposer une autre liste, définissez `LEAPMUX_SHELLS` dans l’environnement du Worker. Séparez les shells par `:`, ou par `;` sous Windows. Chacun est un nom ou un chemin complet. Par exemple, avec `LEAPMUX_SHELLS=/bin/bash:fish`, le Worker propose le shell par défaut, `/bin/bash` et `fish`.

Le Worker ne lit ces variables qu’à son démarrage. Un Worker exécuté en tant que service ne voit pas les variables de votre shell. La page [Exécuter en tant que service](/docs/self-hosting/services/) explique comment lui fournir des variables.

## En cas de problème {#if-something-goes-wrong}

### Un shell ne figure pas dans la liste {#a-shell-is-missing-from-the-list}

Le Worker ne recherche les shells qu’à son démarrage, et uniquement dans son propre `PATH`. Jusqu’à son prochain démarrage, ouvrez un terminal et saisissez le nom du nouveau shell. Pour que le Worker effectue immédiatement une nouvelle recherche, [redémarrez-le](/docs/machines/workers/). Le redémarrage met fin à tous les shells et à tous les tours en cours sur cette machine : attendez donc que leur travail soit terminé.

### Le raccourci du terminal Quake n’a aucun effet {#the-key-for-the-quake-terminal-does-nothing}

Sur un clavier japonais, ce raccourci peut changer la méthode de saisie. Choisissez un autre raccourci pour **Toggle Quake Terminal** dans **Preferences → Keyboard Shortcuts**.

### Le nom de l’onglet est estompé {#the-name-of-the-tab-is-faded}

La machine est hors ligne, ou votre appareil a perdu la connexion. Le shell peut être encore en cours d’exécution. LeapMux affiche de nouveau sa sortie lorsque la connexion est rétablie.

## Pages associées {#related}

- [Démarrer un agent](/docs/agents/start-an-agent/) : le choix d’un dossier et les autres champs du lanceur.
- [Raccourcis clavier](/docs/preferences/keyboard-shortcuts/) : tous les raccourcis qui fonctionnent dans un terminal.
- [Préférences](/docs/preferences/settings/) : les polices, les couleurs et le terminal Quake.
