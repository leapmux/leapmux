---
title: "Résoudre les problèmes de LeapMux Desktop"
description: "Que faire si Connect reste désactivé, si l’écran de démarrage affiche une erreur, si les agents s’arrêtent avec la fenêtre ou si leapmux est introuvable."
type: docs
weight: 1
source_blob: 4e3e5fc670d8ecc6278343ab4fced998ed59a90e
---

Cette page vous aide lorsque LeapMux Desktop ne démarre pas, ne se connecte pas ou arrête vos agents. Effectuez toutes les vérifications sur l’ordinateur qui présente le problème.

L’**écran de démarrage** est le premier écran de LeapMux Desktop, avec les cartes **Solo** et **Distributed**.

## L’écran de démarrage demande l’accès complet au disque (macOS) {#the-start-screen-asks-for-full-disk-access-macos}

L’écran de démarrage affiche la carte **Full Disk Access required** (accès complet au disque requis), et vous ne pouvez pas cliquer sur **Connect**.

En mode Solo, LeapMux Desktop exécute vos agents sur ce Mac et affiche les dossiers de votre dossier personnel. macOS bloque certains de ces dossiers tant que vous n’avez pas accordé l’accès à LeapMux Desktop.

1. Sur la carte, cliquez sur **Open System Settings**. La page Accès complet au disque (Full Disk Access) s’ouvre.
2. Activez **LeapMux Desktop** dans la liste.
3. Revenez à LeapMux Desktop. L’application redémarre d’elle-même un instant plus tard, et **Connect** fonctionne.

Cet accès n’est pas nécessaire pour **Distributed**, car vos agents s’exécutent alors sur d’autres machines. Le paramètre **Run local Worker on this device** fait exception, car il exécute aussi des agents sur ce Mac. Si cet accès n’est pas accordé, **Preferences → Desktop** affiche un avertissement avec le bouton **Open Settings**. Après avoir accordé l’accès, quittez LeapMux Desktop et ouvrez-le de nouveau.

## L’écran de démarrage affiche « the data directory is in use by another instance » {#the-start-screen-says-the-data-directory-is-in-use-by-another-instance}

LeapMux est déjà en cours d’exécution sur cet ordinateur, généralement parce que vous l’avez démarré avec `leapmux up`. LeapMux Desktop en mode Solo utilise les mêmes données que `leapmux up` : un seul des deux peut donc s’exécuter à la fois.

Pour voir l’instance en cours d’exécution, saisissez cette commande dans un terminal :

```sh
leapmux daemon solo status
```

Choisissez ensuite l’une de ces options :

- **Conserver l’instance en cours d’exécution.** Sélectionnez **Distributed** sur l’écran de démarrage, saisissez `http://127.0.0.1:4327`, cliquez sur **Connect** et connectez-vous à votre compte. Vous pouvez aussi ouvrir cette adresse dans un navigateur web. Vous voyez les mêmes espaces de travail.
- **Utiliser LeapMux Desktop.** Cette option arrête les agents et les terminaux de l’instance en cours d’exécution. Exécutez ces deux commandes, puis cliquez de nouveau sur **Connect** :

  ```sh
  leapmux down
  leapmux daemon solo disable
  ```

  La seconde commande supprime le service en arrière-plan. Sans elle, le service redémarre lorsque vous ouvrez votre session ou lorsque l’ordinateur démarre, et cette erreur réapparaît.

Si `leapmux daemon solo status` n’affiche aucune instance en cours d’exécution, ou si vous n’avez jamais installé la commande `leapmux`, un composant d’une exécution précédente de LeapMux Desktop est toujours actif. Redémarrez l’ordinateur.

## L’écran de démarrage affiche « cannot reach Hub » {#the-start-screen-says-cannot-reach-hub}

LeapMux Desktop n’a trouvé aucun Hub à l’adresse que vous avez saisie pour **Distributed**.

1. Ouvrez la même adresse dans un navigateur web sur cet ordinateur.
2. Si le navigateur n’affiche aucune page de LeapMux, le Hub n’est pas en cours d’exécution, ou votre réseau ne permet pas de le joindre. Vérifiez votre VPN et adressez-vous à la personne qui gère le Hub.
3. Si le navigateur affiche la page, comparez les deux adresses. LeapMux Desktop utilise `https://` lorsque vous omettez le début de l’adresse. Pour un Hub sans HTTPS, saisissez l’adresse complète, par exemple `http://192.168.1.20:4327`.

## L’application s’ouvre dans le mauvais mode ou avec le mauvais Hub {#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub}

Au démarrage, LeapMux Desktop se connecte selon votre dernier choix. Pour choisir de nouveau, cliquez sur le bouton **Menu** (☰), puis sur **Switch Mode…**. Si vous voyez la page d’authentification d’un Hub, cliquez sur **Switch Mode…** en bas de cette page. L’écran de démarrage s’affiche alors.

Le changement de mode arrête les agents et les terminaux que LeapMux Desktop exécute sur cet ordinateur. LeapMux demande d’abord une confirmation lorsque l’un d’eux travaille encore.

## Mes agents se sont arrêtés lorsque j’ai fermé la fenêtre {#my-agents-stopped-when-i-closed-the-window}

Lorsque vous fermez la fenêtre, LeapMux Desktop se ferme aussi, et les agents que l’application exécute s’arrêtent avec elle. Pour éviter cela :

1. Ouvrez **Preferences → Desktop**.
2. Activez **Menu bar icon** sous macOS, ou **Tray icon** sous Windows et Linux.

Désormais, la fermeture de la fenêtre ne fait que la masquer. Pour l’afficher de nouveau, choisissez **Show LeapMux** dans le menu de l’icône.

Vos conversations ne sont pas perdues. Ouvrez LeapMux Desktop et sélectionnez l’onglet de l’agent. LeapMux ne relance pas un tour interrompu. Si **Resume** apparaît au-dessus du composer, la zone de saisie de la discussion, cliquez dessus. Envoyez ensuite un message comme « Reprenez là où vous vous êtes arrêté ». La page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) répertorie tous les autres cas, comme la mise en veille et la fermeture de session.

## L’icône de la zone de notification n’apparaît pas sous Linux {#the-tray-icon-does-not-appear-on-linux}

**Preferences → Desktop** affiche « LeapMux could not create a tray icon on this desktop » (LeapMux n’a pas pu créer d’icône dans la zone de notification de ce bureau) sous **Tray icon**. Votre système ne dispose d’aucune bibliothèque pour ces icônes.

1. Installez la bibliothèque. Sous Debian et Ubuntu, exécutez `sudo apt install libayatana-appindicator3-1`.
2. Dans **Preferences → Desktop**, désactivez **Tray icon**, puis réactivez ce paramètre.

Tant que l’icône n’apparaît pas, LeapMux Desktop se ferme lorsque vous fermez la fenêtre.

## Le lanceur affiche « No agents available » {#the-launcher-shows-no-agents-available}

Le lanceur est le formulaire qui permet d’ouvrir un onglet. LeapMux Desktop n’installe pas d’agents. Il trouve les agents qui fonctionnent dans votre propre shell sur cet ordinateur. Sous Windows, ce shell est PowerShell : LeapMux ne trouve donc pas un agent que vous avez installé uniquement dans WSL.

Ouvrez un onglet de terminal dans LeapMux et démarrez-y votre agent, par exemple avec `claude`. Si l’agent démarre, cliquez sur **Refresh Agents and Models** dans le menu des agents du lanceur. Si le shell ne trouve pas la commande, consultez la page [Résoudre les problèmes d’agents et de terminaux](/docs/troubleshooting/agents-and-terminals/).

## Un terminal indique que `leapmux` est introuvable {#a-terminal-says-that-leapmux-is-not-found}

Cette section concerne votre propre terminal, en dehors de LeapMux. La marche à suivre dépend de la façon dont vous avez installé LeapMux Desktop :

- **macOS :** ouvrez **Preferences → Developer Tools**. Sur la ligne de cet ordinateur, activez l’interrupteur de la colonne **Terminal**. Ouvrez ensuite une nouvelle fenêtre de terminal.
- **Windows, et le paquet `.deb` sous Linux :** le programme d’installation ajoute la commande. Ouvrez une nouvelle fenêtre de terminal.
- **Le fichier `.AppImage` sous Linux :** il ne contient pas la commande, qui est donc également absente des onglets de terminal de LeapMux. [Installez la commande `leapmux`](/docs/getting-started/installation/#install-the-leapmux-command) en complément.

## LeapMux Desktop ne s’ouvre pas {#leapmux-desktop-does-not-open}

Lancez l’application depuis un terminal. Sous macOS et Linux, elle y affiche alors ses erreurs.

{{< tabs >}}
{{< tab name="macOS" >}}
```sh
"/Applications/LeapMux Desktop.app/Contents/MacOS/LeapMux Desktop"
```
{{< /tab >}}
{{< tab name="Linux" >}}
```sh
leapmux-desktop
```

Pour le fichier `.AppImage`, exécutez le fichier lui-même. S’il indique qu’il ne trouve pas `fusermount`, ajoutez l’option `--appimage-extract-and-run`.

Si la sortie contient ``version `GLIBC_2.39' not found``, votre système est trop ancien pour LeapMux Desktop. La page [Installer LeapMux](/docs/getting-started/installation/#install-leapmux-desktop) indique quels systèmes sont pris en charge et ce que vous pouvez utiliser sur un système plus ancien.
{{< /tab >}}
{{< tab name="Windows" >}}
Sous Windows, l’application n’affiche rien dans un terminal. Lisez plutôt son [fichier journal](#where-the-log-of-leapmux-desktop-is). Exécutez ensuite de nouveau le [programme d’installation](/download/#windows). L’application nécessite Microsoft Edge WebView2, que le programme d’installation ajoute s’il est absent.
{{< /tab >}}
{{< /tabs >}}

Joignez la sortie et le [fichier journal](#where-the-log-of-leapmux-desktop-is) à votre [signalement](/docs/troubleshooting/#report-a-problem).

## Emplacement du journal de LeapMux Desktop {#where-the-log-of-leapmux-desktop-is}

LeapMux Desktop écrit un fichier journal à chaque démarrage. En mode Solo, ce fichier contient aussi les messages du Hub et du Worker qui s’exécutent dans l’application.

Pour ouvrir le dossier, cliquez sur le bouton **Menu** (☰), choisissez **About LeapMux Desktop…**, puis cliquez sur **Open Log Folder**. La boîte de dialogue affiche aussi le chemin du fichier actuel. En cas d’erreur, l’écran de démarrage affiche le même chemin et le même bouton sous le message d’erreur.

Si l’application ne s’ouvre pas, ouvrez le dossier vous-même :

| Système | Dossier |
| --- | --- |
| macOS et Linux | `~/.local/state/leapmux/desktop/logs` |
| Windows | `%LOCALAPPDATA%\leapmux\state\desktop\logs` |

Lorsque vous triez les fichiers par nom, le plus récent est le dernier. LeapMux Desktop conserve les fichiers du démarrage actuel et des dix démarrages précédents. Pour chaque démarrage, il conserve environ 12 Mio, dans des fichiers dont le nom se termine par `.log`, `.log.1` et `.log.2`. Le fichier `.log` est le plus récent des trois.

LeapMux n’écrit dans ce fichier aucun mot de passe, aucun jeton et aucun texte de vos discussions. Le fichier contient en revanche les noms des dossiers et des branches, ainsi que les adresses de votre Hub et de vos tunnels. Il contient aussi des messages d’erreur des agents et de Git, et LeapMux ne peut pas vérifier ce qu’un autre programme écrit. Lisez le fichier avant de l’envoyer à quelqu’un.

### Messages de la fenêtre {#messages-of-the-window}

Le fichier journal ne contient pas les messages de la fenêtre elle-même, par exemple une erreur survenue pendant l’affichage d’une discussion. L’inspecteur web les affiche, mais uniquement tant que l’application est en cours d’exécution.

1. Cliquez sur le bouton **Menu** (☰) et choisissez **Open Web Inspector**. Vous pouvez aussi appuyer sur `⌥⌘I` / `Ctrl+Alt+I`.
2. Sélectionnez l’onglet **Console** de l’inspecteur.
3. Pour obtenir plus de détails, activez **Debug logging** dans **Preferences → Advanced**.
4. Répétez les étapes qui provoquent le problème, puis copiez les messages.

Si vous exécutez LeapMux avec `leapmux up` au lieu de l’application, affichez le journal avec `leapmux daemon solo logs`.
