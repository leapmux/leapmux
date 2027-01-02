---
title: "Installer LeapMux"
description: "Installez LeapMux Desktop ou la commande leapmux sous macOS, Windows et Linux : prérequis, première ouverture, mise à jour et désinstallation."
type: docs
weight: 3
source_blob: 9cf69debdc6eccdd683d890207253298ae5b447b
---

Cette page présente toutes les façons d’installer LeapMux sur un ordinateur. Pour l’installer et démarrer immédiatement vos premiers agents, suivez les instructions de la page [Démarrage rapide](/docs/getting-started/quick-start/).

- **LeapMux Desktop :** une application dotée de sa propre fenêtre. Choisissez-la pour l’ordinateur sur lequel vous travaillez.
- **La commande `leapmux` :** LeapMux fonctionne en arrière-plan, et vous l’utilisez dans un navigateur web. Choisissez-la pour un serveur, ou pour un ordinateur où des agents doivent fonctionner sans application ouverte.

Toutes deux affichent la même interface. La page [Choisir un type d’installation](/docs/getting-started/choose-a-setup/) les compare.

## Prérequis {#requirements}

| Système | LeapMux Desktop | La commande `leapmux` |
| --- | --- | --- |
| macOS sur puce Apple | Oui | Oui |
| macOS sur processeur Intel | Non | Uniquement par [compilation à partir des sources](#other-ways-to-install) |
| Windows sur x64 | Oui | Oui |
| Linux sur x64 ou ARM64 | Oui | Oui |

Il vous faut aussi :

- Au moins un [agent de programmation pris en charge](/agents/), installé sur l’ordinateur qui l’exécute et connecté à votre compte. LeapMux n’installe aucun agent. Sous Windows, installez l’agent directement dans Windows, car LeapMux ne trouve pas un agent présent uniquement dans WSL.
- Git, si vous souhaitez attribuer à chaque agent son propre worktree.

## Installer LeapMux Desktop {#install-leapmux-desktop}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [Téléchargez le fichier `.dmg`](/download/#macos) et ouvrez-le.
2. Faites glisser **LeapMux Desktop** dans le dossier Applications.

Avec [Homebrew](https://brew.sh/), exécutez plutôt cette commande :

{{< install-command kind="homebrew-desktop" >}}
{{< /tab >}}

{{< tab name="Windows" >}}
1. [Téléchargez le fichier `.msi`](/download/#windows).
2. Le programme d’installation ne comporte pas de signature de code. Pour vérifier le fichier avant de l’exécuter, ouvrez PowerShell dans le dossier du téléchargement et calculez sa somme de contrôle SHA-256 :

   ```powershell
   Get-FileHash .\LeapMuxDesktop_*_x64.msi
   ```

   La valeur affichée sous `Hash` doit être identique à la somme de contrôle indiquée sur la [page de téléchargement](/download/#windows). La différence entre majuscules et minuscules n’a pas d’importance.
3. Exécutez le fichier. Il installe LeapMux pour votre compte, sans droits d’administrateur. Si Windows affiche un avertissement concernant un éditeur inconnu, cliquez sur « Informations complémentaires » (More info), puis sur « Exécuter quand même » (Run anyway).

Le programme d’installation ajoute aussi la commande `leapmux` à votre `PATH`.
{{< /tab >}}

{{< tab name="Linux" >}}
LeapMux Desktop nécessite la version 2.39 ou ultérieure de glibc, la bibliothèque C du système. Ubuntu 24.04, Debian 13 et les versions ultérieures remplissent cette condition. Pour connaître la version de glibc de votre système, exécutez `ldd --version`. Sur un système plus ancien, [installez plutôt la commande `leapmux`](#install-the-leapmux-command) et utilisez LeapMux dans votre navigateur web. La commande n’a pas besoin de glibc.

Il existe deux paquets, et vous pouvez [télécharger l’un ou l’autre](/download/#linux) :

- **`.deb`, pour Debian et Ubuntu :** ce paquet installe aussi la commande `leapmux`. Dans le dossier du téléchargement, exécutez :

  ```sh
  sudo apt install ./leapmux-desktop_*.deb
  ```

- **`.AppImage`, pour les autres distributions :** un fichier unique qui s’exécute sans installation. Dans le dossier du téléchargement, exécutez :

  ```sh
  chmod +x leapmux-desktop_*.AppImage
  ./leapmux-desktop_*.AppImage
  ```

  Si l’AppImage signale qu’elle ne trouve pas `fusermount`, ajoutez l’option `--appimage-extract-and-run` à la deuxième commande.

L’AppImage ne contient pas la commande `leapmux`. Vos agents fonctionnent, mais ils ne peuvent ni démarrer d’autres agents ni leur envoyer de messages, et les [Agent Skills](/docs/cli/agent-skills/) ne fonctionnent pas. Pour disposer de ces fonctionnalités, [installez aussi la commande `leapmux`](#install-the-leapmux-command).
{{< /tab >}}
{{< /tabs >}}

## Ouvrir LeapMux Desktop pour la première fois {#open-leapmux-desktop-for-the-first-time}

{{< screenshot src="launcher-view" alt="L’écran de démarrage de LeapMux Desktop avec les cartes Solo et Distributed" caption="L’écran de démarrage. L’option Solo exécute tout sur cet ordinateur." >}}

Cliquez sur **Solo** pour démarrer sur cet ordinateur. Sous macOS, si l’application vous demande une autorisation, [accordez l’accès complet au disque](/docs/getting-started/operating-system-permissions/#full-disk-access) (Full Disk Access) à **LeapMux Desktop**. Vous pouvez aussi activer **Computer Use**. Cliquez sur **Launch** pour redémarrer l’application une fois.

Pour utiliser le Hub de votre équipe, cliquez sur **Distributed**. Saisissez l’adresse du Hub dans **Hub URL** et cliquez sur **Connect**. Pour modifier votre choix, cliquez sur **Back** ou appuyez sur `Escape`.

LeapMux mémorise votre choix. Pour le modifier plus tard, cliquez sur le bouton **Menu** en haut à gauche et sélectionnez **Switch Mode…**.

Sous macOS, l’application n’installe pas la commande `leapmux` pour votre propre terminal. Pour l’ajouter, ouvrez **Preferences → Developer Tools** et activez l’interrupteur **Terminal**. La page [Configurer les outils de développement](/docs/cli/developer-tools/) présente ces outils.

## Installer la commande `leapmux` {#install-the-leapmux-command}

Sous macOS et Linux, le script d’installation télécharge le programme, vérifie sa somme de contrôle SHA-256, puis installe `leapmux` et son nom court `lmx` dans `~/.local/bin`. Sous macOS, les deux commandes renvoient au même exécutable dans `LeapMux Service.app`, qui se trouve dans ce dossier. Lors d’une mise à jour, le script remplace toute commande installée sous forme de fichier exécutable par un lien. L’application comprend LeapMux Computer Use. Sous Linux, le programme d’installation place `leapmux-computer-use` à côté des commandes :

{{< install-command kind="install-script" >}}

Vous pouvez [lire le script](/install.sh) avant de l’exécuter. Trois variables modifient son comportement. Définissez-les pour `sh`, comme dans `curl … | LEAPMUX_CHANNEL=prerelease sh` :

- `LEAPMUX_INSTALL_DIR` indique un autre dossier pour le programme.
- `LEAPMUX_CHANNEL` sélectionne `stable` ou `prerelease`. Sans cette variable, le script installe la version stable la plus récente, ou la préversion la plus récente tant qu’il n’existe aucune version stable.
- `LEAPMUX_VERSION` installe une version précise : un numéro de version comme `1.2.3`, ou le tag d’une préversion comme `prerelease-20261222-083440`. Recherchez cette valeur dans la [liste des versions](https://github.com/leapmux/leapmux/releases). Seules les trois préversions les plus récentes restent disponibles. Ne combinez pas cette variable avec `LEAPMUX_CHANNEL`.

Avec [Homebrew](https://brew.sh/), exécutez plutôt cette commande :

{{< install-command kind="homebrew-cli" >}}

Sous Windows, ou sans script, [utilisez une archive](/download/#install-from-an-archive).

Vérifiez l’installation :

```sh
leapmux --version
```

Démarrez ensuite LeapMux et répondez à ses deux questions :

```sh
leapmux up
```

La page [Démarrage rapide](/docs/getting-started/quick-start/#install-and-open-leapmux) explique ces questions et la première visite dans le navigateur. Pour un serveur que plusieurs personnes utilisent, poursuivez avec la page [Choisir un type d’installation](/docs/getting-started/choose-a-setup/#a-team).

## Mettre à jour {#update}

LeapMux ne se met pas à jour automatiquement. Une mise à jour arrête les agents qui travaillent à ce moment-là. Vos espaces de travail et vos conversations sont normalement conservés.

{{< callout type="warning" >}}
LeapMux est un logiciel en préversion, et une nouvelle version peut ne pas réussir à lire la base de données de l’ancienne. Si vous avez besoin de vos conversations, quittez LeapMux ou exécutez `leapmux down`, puis copiez le dossier `~/.local/share/leapmux/solo` avant la mise à jour. Sous Windows, il s’agit du dossier `%LOCALAPPDATA%\leapmux\data\solo`.
{{< /callout >}}

- **LeapMux Desktop :** quittez l’application, téléchargez le programme d’installation le plus récent et installez la nouvelle version par-dessus l’ancienne. Avec Homebrew, exécutez `brew upgrade`.
- **La commande `leapmux` :** exécutez de nouveau le script d’installation, ou exécutez `brew upgrade`. Redémarrez ensuite LeapMux, car l’ancienne version est toujours en cours d’exécution :

  ```sh
  leapmux down
  leapmux up
  ```

Pour un serveur, lisez d’abord la page [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/). Elle décrit la sauvegarde, l’ordre de mise à niveau des machines et le retour à l’ancienne version.

Un paquet Homebrew appartient à un seul canal de publication. Un paquet dont le nom se termine par `@prerelease` ne reçoit que des préversions. Pour passer au canal stable, désinstallez ce paquet avant d’installer l’autre.

## Désinstaller {#remove}

1. Supprimez ce que LeapMux a enregistré en dehors de ses propres dossiers :
   - **Developer Tools :** dans **Preferences → Developer Tools**, désactivez **Terminal** et **Coding agents**.
   - **Start at login :** dans LeapMux Desktop, ouvrez **Preferences → Desktop** et désactivez **Start at login**. Si vous utilisez le même compte sur d’autres ordinateurs, choisissez d’abord **Override on This Device** à côté du paramètre. Le paramètre reste alors actif sur les autres ordinateurs.
   - **Mots de passe et phrases secrètes SSH enregistrés :** dans le trousseau de mots de passe de votre système d’exploitation, comme le trousseau de macOS (Keychain), supprimez les entrées de `LeapMux SSH Credentials`.
2. Si vous utilisez `leapmux up`, arrêtez LeapMux et supprimez son service en arrière-plan :

   ```sh
   leapmux down
   leapmux daemon solo disable
   ```

3. Quittez LeapMux Desktop et supprimez le programme :
   - **macOS :** placez **LeapMux Desktop** dans la Corbeille (Trash). Si vous avez activé Computer Use, chaque Worker conserve sa copie de **LeapMux Computer Use** dans son répertoire de données. Pour supprimer uniquement cette copie, supprimez `LeapMux Computer Use.app` dans ce répertoire. En mode Solo, le répertoire par défaut du Worker est `~/.local/share/leapmux/solo/worker`. Pour révoquer l’accès, désactivez [les deux autorisations](/docs/getting-started/operating-system-permissions/#computer-use) dans Réglages Système (System Settings).
   - **Windows :** désinstallez **LeapMux Desktop** dans les Paramètres (Settings) de Windows.
   - **Debian et Ubuntu :** exécutez `sudo apt remove leapmux-desktop`.
   - **`.AppImage` :** supprimez le fichier.
   - **Script d’installation :** dans `~/.local/bin`, supprimez `leapmux` et `lmx`. Sous macOS, supprimez aussi `LeapMux Service.app`. Sous Linux, supprimez aussi `leapmux-computer-use`.
   - **Homebrew :** exécutez `brew uninstall` avec le nom du paquet. Sur un Mac, la suppression d’un paquet laisse en place l’autre paquet et les données qu’ils partagent.
4. Pour supprimer aussi vos espaces de travail, vos conversations et vos journaux, supprimez les dossiers de données. Vous ne pouvez pas annuler cette étape.
   - **macOS et Linux :** `~/.config/leapmux`, `~/.local/share/leapmux`, `~/.local/state/leapmux` et `~/.cache/leapmux`
   - **Windows :** `%APPDATA%\leapmux` et `%LOCALAPPDATA%\leapmux`

   Pour supprimer uniquement les journaux de LeapMux Desktop, supprimez le dossier `desktop/logs` dans `~/.local/state/leapmux`, ou dans `%LOCALAPPDATA%\leapmux\state` sous Windows.
5. La fenêtre de LeapMux Desktop conserve une copie des messages et du code que vous avez consultés. Supprimez aussi ces dossiers :
   - **macOS :** `~/Library/WebKit/dev.leapmux.desktop` et `~/Library/Caches/dev.leapmux.desktop`
   - **Linux :** `~/.local/share/dev.leapmux.desktop`
   - **Windows :** `%LOCALAPPDATA%\dev.leapmux.desktop`

Si vous avez utilisé LeapMux dans un navigateur web, effacez dans ce navigateur les données de site associées à l’adresse de LeapMux.

Les worktrees que LeapMux a créés sont des worktrees Git ordinaires. Ils restent sur votre disque jusqu’à ce que vous les supprimiez.

## Autres méthodes d’installation {#other-ways-to-install}

- **Conteneur :** la page [Exécuter dans un conteneur](/docs/self-hosting/containers/) présente les images destinées à un serveur. Une image ne contient aucun agent de programmation : vous devez donc en ajouter un.
- **Compilation à partir des sources :** le fichier [CONTRIBUTING.md](https://github.com/leapmux/leapmux/blob/main/CONTRIBUTING.md) répertorie les outils et les commandes de compilation.

## En cas de problème {#if-something-goes-wrong}

- **L’écran de démarrage ne vous permet pas de continuer, ou l’application ne s’ouvre pas :** consultez la page [Résoudre les problèmes de LeapMux Desktop](/docs/troubleshooting/desktop-app/).
- **Votre terminal ne trouve pas `leapmux` :** ouvrez une nouvelle fenêtre de terminal. Si le problème persiste, ajoutez à votre `PATH` le dossier que le script d’installation a affiché.
- **`leapmux up` ne démarre pas :** consultez la page [Résoudre les problèmes de services et de conteneurs](/docs/troubleshooting/services-and-containers/).
