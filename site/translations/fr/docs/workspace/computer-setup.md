---
title: "Configurer Computer Use"
description: "Installez l’application compagnon, accordez les autorisations et activez Computer Use sur un Worker, pour ouvrir son bureau dans un onglet avec vos agents."
type: docs
weight: 11
source_blob: 5b11e3630653a4cc753eeb38e2e6549c6ac7efce
---

Cette page indique comment préparer la machine d’un Worker pour les [onglets Computer](/docs/workspace/computer/). Effectuez ces étapes une seule fois sur chaque machine qui exécute un Worker.

Computer Use est désactivé par défaut sur chaque Worker. Vous ne pouvez l’activer qu’en exécutant une commande sur la machine du Worker ou en modifiant un paramètre dans LeapMux Desktop.

## Ce dont vous avez besoin {#what-you-need}

Computer Use nécessite un second programme sur la machine du Worker, **LeapMux Computer Use**. Cette application compagnon capture l’écran et effectue les saisies. Elle est fournie avec l’application de bureau et avec la commande. L’image de conteneur ne la contient pas.

- **macOS :** vous avez besoin de macOS 14 ou d’une version ultérieure, et de [deux autorisations](/docs/getting-started/operating-system-permissions/#computer-use) pour LeapMux Computer Use.
- **Windows :** exécutez le Worker dans la session de bureau de l’utilisateur connecté. Pour un Worker en arrière-plan, choisissez le [démarrage à l’ouverture de session](/docs/getting-started/operating-system-permissions/#windows).
- **Linux :** pour un bureau isolé, installez `sway` ou `Xvfb`. Pour le bureau de l’utilisateur connecté, vous avez besoin d’une session X11 et de Pango avec Cairo pour dessiner l’indicateur de contrôle. Le [raccourci d’arrêt](/docs/getting-started/operating-system-permissions/#linux) nécessite l’autorisation de lire les frappes d’un clavier. LeapMux Computer Use nécessite glibc 2.39 ou une version ultérieure, comme dans Ubuntu 24.04 et Debian 13.

LeapMux n’installe jamais de service doté de droits plus élevés et ne passe jamais à la session d’un autre utilisateur.

Un Worker que LeapMux démarre via SSH ne reçoit que le programme `leapmux`. Pour utiliser Computer Use sur un Mac sans LeapMux Desktop, installez le [paquet complet de la commande](/docs/getting-started/installation/#install-the-leapmux-command) et exécutez le Worker de ce paquet. Sous Linux, installez le paquet sur cette machine et exécutez la commande suivante :

```bash
leapmux daemon worker computer install --source ~/.local/bin/leapmux-computer-use
```

### Autorisations pour macOS {#permissions-for-macos}

Pour **LeapMux Computer Use**, suivez les [étapes pour macOS](/docs/getting-started/operating-system-permissions/#computer-use). Exécutez ensuite `leapmux daemon worker computer check` pendant que le Worker est en cours d’exécution.

### Programmes pour Linux {#programs-for-linux}

Chacun de ces programmes ajoute une fonction. Le reste de l’onglet Computer fonctionne aussi sans lui.

| Programme | Bureau | Fonction |
| --- | --- | --- |
| `wmctrl` | X11 et `Xvfb` | Déplace, redimensionne, active et ferme les fenêtres |
| `xclip` | X11 et `Xvfb` | Utilise le presse-papiers |
| `parec` | X11 | Lit le son du bureau |
| `wl-copy`, `wl-paste` | `sway` | Utilise le presse-papiers |
| `Xwayland` | `sway` | Exécute des applications X11 |
| `gtk-launch` | Tous les bureaux | Ouvre une application installée |
| `dbus-daemon` et le paquet `at-spi2-core` | `sway` et `Xvfb` | Lit les boutons et les champs des applications |

Un snap ne démarre pas sur un bureau virtuel. Sous Ubuntu, Firefox et Chromium sont des snaps : pour un bureau virtuel, installez donc le paquet d’un autre navigateur, comme Google Chrome.

Sur un bureau physique, démarrez les applications Qt avec la variable `QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1`. Sans elle, les agents ne peuvent lire les boutons et les champs de ces applications que pendant qu’un lecteur d’écran s’exécute.

## Activer Computer Use {#turn-computer-use-on}

Computer Use a deux modes. En mode `observe`, vous et vos agents pouvez voir le bureau, faire des captures d’écran et lire son texte. En mode `control`, vous et vos agents pouvez aussi utiliser la souris et le clavier.

{{< callout type="warning" >}}
**Le mode `control` donne le bureau à vos agents.** Un agent qui a le contrôle peut utiliser chaque application ouverte avec les comptes auxquels vous y êtes connecté. Il peut aussi répondre aux demandes de mot de passe et de droits d’administrateur du système. Lorsqu’il connaît votre mot de passe, il peut déverrouiller l’écran. Activez ce mode uniquement sur une machine où vous l’acceptez.
{{< /callout >}}

Dans le lanceur ou dans l’onglet Computer, examinez la commande. Cliquez sur **Run in Terminal** pour l’exécuter sur ce Worker, ou cliquez sur **Copy** pour l’exécuter vous-même. Le terminal s’ouvre dans une fenêtre flottante à côté de la page, et la page relance automatiquement la vérification lorsque la commande se termine. Sur un téléphone, le terminal s’ouvre dans la même tuile.

Pour choisir un mode dans un shell sur la machine du Worker, exécutez l’une de ces commandes :

```bash
# Voir et contrôler le bureau
leapmux daemon worker computer enable --mode control

# Ou seulement le voir, faire des captures d’écran et lire son texte
leapmux daemon worker computer enable --mode observe
```

La commande modifie la politique du Worker qui s’exécute sur cette machine et affiche le répertoire de données de ce Worker. Si plusieurs Workers s’exécutent, la commande ne modifie rien et les énumère. Exécutez-la à nouveau avec le `--data-dir` du Worker voulu.

Ajoutez `--data-dir` à chaque commande `leapmux daemon worker computer` de cette page, pour un Worker arrêté qui a son propre répertoire de données, ou pour un Worker qui s’exécute avec un autre `XDG_STATE_HOME`. Sans cette option, la commande peut modifier un autre Worker.

Vérifiez la politique, l’application compagnon et ce qui manque :

```bash
leapmux daemon worker computer check
```

Si le Worker est en cours d’exécution, cette commande affiche ce qu’il indique. Sinon, elle affiche ce que trouverait un Worker démarré depuis ce shell. Le résultat peut être différent pour un Worker démarré d’une autre manière.

Vérifiez les autorisations et les encodeurs vidéo de vos Workers connectés, depuis n’importe quelle machine :

```bash
leapmux doctor --computer
```

Vous pouvez maintenant [ouvrir un onglet Computer](/docs/workspace/computer/#open-a-computer-tab). S’il manque encore quelque chose, l’onglet l’indique :

{{< screenshot src="computer-setup-card" alt="La carte macOS Computer Use setup dans un onglet Computer. LeapMux Computer Use est installé et en cours d’exécution, et dispose de l’autorisation d’enregistrer l’écran. L’autorisation de contrôler toutes les applications est marquée d’une croix, et le texte en dessous indique les étapes." caption="Corrigez chaque ligne marquée d’une croix, puis cliquez sur Check Again." >}}

## Désactiver Computer Use {#turn-computer-use-off}

Cette commande désactive Computer Use dans chaque Worker qu’elle trouve sur cette machine, et met fin immédiatement aux sessions :

```bash
leapmux daemon worker computer disable
```

Avec `--data-dir`, elle ne modifie que le Worker indiqué.

Sous macOS, lorsque vous désactivez Computer Use, la copie de LeapMux Computer Use reste dans le répertoire de données du Worker. Les autorisations restent aussi actives dans Réglages Système (System Settings). Désactivez-les dans ces réglages pour révoquer l’accès.

Lorsqu’un Worker n’accepte pas la modification, ou lorsque la commande ne peut pas déterminer quels Workers s’exécutent, elle modifie tout de même les autres Workers. Elle affiche ensuite chaque problème et se termine avec le code de sortie `1`. Dans ce cas, Computer Use peut être encore activé. Redémarrez le Worker en échec. Pour un Worker qui ne figure pas dans la sortie de la commande, exécutez-la de nouveau avec le `--data-dir` de ce Worker.

## Vidéo sur un Worker Linux {#video-on-a-linux-worker}

LeapMux utilise l’encodeur matériel de la machine (VA-API ou NVENC). Lorsque la machine n’en a pas, le Worker télécharge une version fixée de la bibliothèque OpenH264 de Cisco. Pour conserver plutôt le format JPEG, interdisez le téléchargement :

```bash
leapmux daemon worker computer enable --allow-openh264-download=false
```

Pour autoriser à nouveau le téléchargement, utilisez `--allow-openh264-download=true`. Sans `--mode`, la commande conserve le mode que vous avez choisi auparavant.

## Pages associées {#related}

- [Onglets Computer](/docs/workspace/computer/) : ouvrez le bureau, partagez le contrôle et faites des enregistrements.
- [Vos machines (Workers)](/docs/machines/workers/) : ajoutez une autre machine.
