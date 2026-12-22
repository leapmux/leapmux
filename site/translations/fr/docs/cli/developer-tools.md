---
title: "Configurer les outils de développement"
description: "Installez, réparez ou supprimez la commande leapmux, sa complétion et les Agent Skills sur chaque machine, dans l’application ou avec leapmux setup."
type: docs
weight: 2
source_blob: 23bf60929a366f5b6e42f668112e24c7eb4f3ec8
---

Les outils de développement comprennent la commande `leapmux`, destinée à votre propre terminal, et les Agent Skills, destinés à vos agents. Cette page indique comment les installer, les réparer et les supprimer. LeapMux les installe pour votre compte utilisateur sur une machine :

| Interrupteur | Éléments installés | Emplacement |
| --- | --- | --- |
| **Terminal** | `leapmux`, `lmx` et la complétion pour Bash, Zsh, Fish, PowerShell, Nushell et Elvish | `~/.local/bin`. Sous Windows : `%LOCALAPPDATA%\leapmux\data\bin` |
| **Coding agents** | Les [Agent Skills](/docs/cli/agent-skills/) | `~/.agents/skills` et les dossiers des agents que LeapMux trouve, comme `~/.claude/skills` |

## Installer les outils dans l’application {#install-them-in-the-app}

1. Ouvrez **Preferences → Developer Tools**. La liste affiche vos Workers, c’est-à-dire les machines qui exécutent des agents pour vous. LeapMux Desktop affiche aussi l’ordinateur que vous utilisez.
2. Activez **Terminal**, **Coding agents** ou les deux pour une machine. Si vous avez plusieurs machines, **Turn On Terminal for All** et **Turn On Coding Agents for All** effectuent cette opération pour toutes les machines.
3. Ouvrez une nouvelle fenêtre de terminal sur cette machine et exécutez `leapmux --version`.

{{< screenshot src="preferences-devtools" alt="La page Developer Tools avec une ligne pour une machine Linux et une ligne pour une machine Windows. Chaque ligne comporte les interrupteurs Terminal et Coding agents, et la ligne Windows affiche 1 issue et le bouton Fix (1)." caption="Une ligne par machine. Le bouton Fix apparaît lorsqu’un interrupteur est activé et qu’un élément doit être réparé." >}}

- **Réparation :** **Fix** répare ce qui dépend d’un seul interrupteur, et **Fix All** répare tout. Un nombre sur le bouton vous indique combien de fichiers LeapMux remplace. LeapMux enregistre d’abord une copie de chacun d’eux, et **Changes** répertorie ces copies.
- **Mise à jour :** LeapMux met à jour ses fichiers à chaque démarrage. Si vous installez un autre agent par la suite, cliquez sur **Fix** pour ajouter les skills au dossier de cet agent.
- **Suppression :** désactivez un interrupteur. LeapMux supprime ses fichiers et conserve ceux que vous avez modifiés.
- **Démarrage du shell :** LeapMux ajoute une ligne au fichier de démarrage de votre shell. Pour la voir, ouvrez la ligne d’une machine, puis choisissez **Show Startup Line**. Si vous supprimez cette ligne, LeapMux ne l’ajoute de nouveau que lorsque vous choisissez **Add It Back**. Pour Fish, LeapMux ajoute des fichiers à la place.

## Installer les outils depuis un shell {#install-them-from-a-shell}

`leapmux setup` effectue la même opération sur l’ordinateur où vous l’exécutez. La commande affiche son plan et vous demande confirmation avant toute modification :

```sh
leapmux setup
```

- Ajoutez `terminal` ou `agents` pour ne configurer que l’un des deux, et `--off` pour les supprimer.
- `--dry-run` affiche uniquement le plan, et `--yes` supprime la demande de confirmation.
- `--force` remplace aussi les fichiers que vous avez modifiés, après en avoir enregistré des copies.
- `leapmux setup status` indique ce qui est activé et ce qui doit être réparé.

Pour configurer d’autres Workers, utilisez les interrupteurs de l’application. `leapmux setup --worker name:build-box` permet de le faire depuis un shell, mais cette commande exige une authentification distincte avec `--scope "worker:setup"`. Cette authentification remplace votre authentification habituelle : connectez-vous donc de nouveau sans `--scope` par la suite.

La [référence des commandes](/docs/reference/commands/devtools/) répertorie toutes les options. Pour charger vous-même la complétion, utilisez le script qu’affiche `leapmux completion <shell>`.

## En cas de problème {#if-something-goes-wrong}

- **Sous Windows, l’interrupteur Terminal signale un autre programme `leapmux` :** LeapMux ne remplace pas un programme qu’il n’a pas installé. Déplacez ce programme ailleurs, puis réactivez l’interrupteur.
- **Votre shell ne trouve pas `leapmux` :** ouvrez une nouvelle fenêtre de terminal. Si le shell ne trouve toujours pas la commande, exécutez `leapmux setup status` dans un onglet de terminal de LeapMux.

## Pages associées {#related}

- [Utiliser la ligne de commande](/docs/cli/cli-guide/) : connectez-vous et exécutez vos premières commandes.
- [Agent Skills](/docs/cli/agent-skills/) : ce que vos agents peuvent faire grâce aux skills.
