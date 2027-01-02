---
title: "Navigateur sur un Worker"
description: "Préparez un Worker pour les onglets de navigateur : navigateur utilisé, besoins de chaque plateforme, accès réseau d’une page et limites à définir."
type: docs
weight: 8
source_blob: 360ed08422231d592e1cd8270ea38cab47bfef9c
---

Un [onglet de navigateur](/docs/workspace/browser/) a besoin d’un navigateur sur son Worker. Le Worker en télécharge un lorsque quelqu’un ouvre le premier onglet de navigateur : sous macOS et sous Windows (x64), vous n’avez donc rien à faire. Sous Linux, le navigateur nécessite aussi des bibliothèques système, et un conteneur nécessite une image avec un navigateur. Cette page indique comment préparer une telle machine, ce à quoi une page peut accéder et comment définir des limites.

## Quel navigateur s’exécute {#which-browser-runs}

Le Worker exécute l’un des navigateurs suivants :

1. Le navigateur que vous avez défini avec `--browser-executable <path>`.
2. À défaut, une version précise de Chrome for Testing. Le Worker la télécharge (environ 200 Mo), la vérifie à l’aide d’une somme de contrôle SHA-256 connue, et la conserve dans `~/.cache/leapmux/browser/chrome/`. Sous Windows, le répertoire est `%LOCALAPPDATA%\leapmux\cache\browser\chrome`.

Le Worker ne choisit jamais automatiquement une version installée de Chrome, Chromium ou Edge. Chrome for Testing est une application distincte, et les règles que votre organisation définit pour Chrome ne s’y appliquent pas.

## Préparer la machine {#prepare-the-machine}

| Plateforme | Préparation |
| --- | --- |
| macOS, et Windows sur x64 | Rien |
| Debian et Ubuntu (x64 ou arm64) | Suivez les étapes ci-dessous |
| Un autre Linux avec glibc, comme Fedora | Installez les dépendances du paquet Chromium de la distribution |
| Alpine Linux | Exécutez `apk add chromium`, puis définissez `--browser-executable /usr/bin/chromium` |
| Un conteneur | Utilisez une image `-browser` (voir la section [Conteneurs](#containers)) |
| Toute autre plateforme | Installez Chromium ou Chrome, puis définissez `--browser-executable <path>` |

Sous Debian et Ubuntu, ouvrez un terminal sur la machine du Worker avec le compte qui exécute le Worker. Exécutez cette commande pour télécharger Chrome for Testing, installer les bibliothèques manquantes, configurer sa sandbox et vérifier que le navigateur démarre.

```sh
leapmux daemon worker browser setup
```

Lorsque l’onglet de navigateur affiche une commande de configuration, cliquez sur **Run in Terminal** pour l’exécuter sur le Worker, ou cliquez sur **Copy** pour l’exécuter vous-même. Le terminal s’ouvre dans une fenêtre flottante à côté de l’onglet, et l’onglet relance automatiquement la vérification lorsque la commande se termine. Sur un téléphone, le terminal s’ouvre dans la même tuile et l’onglet relance la vérification lorsque vous y revenez.

Examinez les modifications du système avant de répondre **Yes**. Si vous refusez ou si vous lancez la configuration sans terminal, LeapMux affiche les commandes à exécuter. Relancez la configuration pour vérifier le résultat. Si la vérification réussit, la commande affiche la version du navigateur.

Si vous avez utilisé `browser install --dir <path>`, indiquez le même répertoire à `browser setup --dir`. Donnez à `--browser-executable` le chemin du fichier exécutable qu’affiche la commande de configuration. Sans `--dir`, cette commande vérifie le navigateur que vous avez explicitement configuré sans le remplacer.

### La sandbox sous Ubuntu 23.10 et versions ultérieures {#the-sandbox-on-ubuntu-2310-and-later}

Ubuntu peut restreindre les espaces de noms utilisateur dont Chrome a besoin pour sa sandbox. Sur les systèmes qui appliquent cette restriction, le paquet `.deb` de LeapMux Desktop installe le profil AppArmor par défaut. Pour les autres installations ou si vous utilisez un cache personnalisé, exécutez `leapmux daemon worker browser setup` sur la machine du Worker.

Le profil autorise Chrome for Testing à créer des espaces de noms utilisateur. Cette autorisation s’étend à tout autre programme du répertoire du navigateur de LeapMux dont le chemin correspond au motif du profil. La section [Onglets de navigateur sous Ubuntu](/docs/getting-started/operating-system-permissions/#browser-tabs-on-ubuntu) indique les commandes de suppression du profil et explique ce qui se passe lorsque vous supprimez le paquet `.deb`.

### Autres façons d’exécuter le navigateur {#other-ways-to-run-the-browser}

**Essayez d’abord une version de Google Chrome ou de Chromium déjà installée.** La sandbox reste ainsi activée. LeapMux teste une version précise de Chrome for Testing. La version installée sur votre machine peut être différente. LeapMux nécessite Chrome ou Chromium. Firefox ne fonctionne donc pas. Nous n’avons pas testé le paquet Snap de Chromium.

1. Repérez le fichier exécutable sur la machine du Worker. Sous Ubuntu 24.04 et 26.04, nous recommandons d’installer Google Chrome à partir de son paquet. Sa sandbox fonctionne sans le profil AppArmor de LeapMux.
2. Ajoutez le chemin au fichier de configuration indiqué dans le tableau ci-dessous. Par exemple, utilisez `browser_executable: /opt/google/chrome/chrome`.
3. Redémarrez le Worker comme indiqué dans le tableau, puis ouvrez à nouveau l’onglet de navigateur.

**Sans la sandbox**

{{< callout type="warning" >}}
Sans la sandbox, une page malveillante peut exploiter un bug du navigateur pour exécuter des commandes sous le compte du Worker. Elle peut alors lire le code et les identifiants de ce compte. Ne désactivez la sandbox que dans un conteneur ou là où elle ne peut pas fonctionner.
{{< /callout >}}

Ajoutez `browser_no_sandbox: true` au fichier correspondant à votre installation. Pour un conteneur, utilisez plutôt la variable d’environnement.

| Installation | Fichier de configuration ou variable d’environnement | Procédure de redémarrage |
| --- | --- | --- |
| Worker exécuté en tant que service | `~/.config/leapmux/worker/worker.yaml` | Exécutez `leapmux daemon worker restart`. |
| Service en mode Solo démarré avec `leapmux up` | `~/.config/leapmux/solo/solo.yaml` | Exécutez `leapmux daemon solo restart`. |
| LeapMux Desktop en mode Solo | `~/.config/leapmux/solo/solo.yaml` | Choisissez **Quit LeapMux** dans le menu de l’icône de la zone de notification ou de la barre des menus, puis rouvrez LeapMux Desktop. Si vous fermez la fenêtre, le Worker peut continuer à s’exécuter. |
| Conteneur | `LEAPMUX_WORKER_BROWSER_NO_SANDBOX=true` pour un Worker ou `LEAPMUX_HUB_BROWSER_NO_SANDBOX=true` pour le mode Solo | Recréez le conteneur avec la nouvelle variable. |

Sous Windows, remplacez `~/.config` par `%APPDATA%`. Pour les chemins personnalisés, consultez la page [Configuration](/docs/self-hosting/configuration/).

Pour un service, vous pouvez exécuter `leapmux daemon worker restart --browser-no-sandbox` ou `leapmux daemon solo restart --browser-no-sandbox` sans modifier le fichier. Le service enregistre cette option, qui l’emporte sur le fichier. Pour réactiver la sandbox, redémarrez le service avec `--browser-no-sandbox=false`.

Le Worker local de LeapMux Desktop en mode Distributed ne dispose d’aucun de ces deux paramètres. Sous Ubuntu, exécutez `leapmux daemon worker browser setup` sur cette machine, puis revenez à l’onglet de navigateur.

### Conteneurs {#containers}

Utilisez une image de LeapMux dont le tag se termine par `-browser`. Elle contient un navigateur, ses bibliothèques, et des polices pour le chinois, le japonais, le coréen et les emojis. Par défaut, un conteneur ne peut pas exécuter la sandbox d’un navigateur : cette image désactive donc la sandbox. Une page malveillante peut alors accéder à tout ce qui se trouve dans le conteneur. Consultez la page [Exécuter dans un conteneur](/docs/self-hosting/containers/).

Dans votre propre image, installez un navigateur, et exécutez le Worker avec `--browser-no-sandbox`.

## Définir une option {#set-an-option}

Définissez chaque option en ligne de commande avec `leapmux daemon worker start`, comme clé du fichier de configuration ou comme variable d’environnement. Redémarrez ensuite le Worker. Le Worker intégré au mode Solo lit les mêmes clés dans `solo.yaml`. La page [Référence de configuration](/docs/self-hosting/configuration-reference/) répertorie toutes les formes et toutes les valeurs par défaut.

| Votre objectif | Option |
| --- | --- |
| Désactiver les onglets de navigateur sur ce Worker | `--browser-enabled=false` |
| Interdire le téléchargement du navigateur | `--browser-download=false` |
| Exécuter un autre navigateur | `--browser-executable <path>` |
| Garder un navigateur inutilisé actif pendant plus de 15 minutes | `--browser-idle-timeout 4h` |
| Autoriser plus de 16 onglets de navigateur, ou moins | `--browser-max-sessions 32` |
| Ne jamais proposer de fenêtre de navigateur sur ce Mac | `--browser-window off` |

En mode Distributed, le Worker que LeapMux Desktop exécute sur votre ordinateur utilise les valeurs par défaut. Il ne dispose d’aucune option pour le navigateur.

## Ce à quoi une page peut accéder {#what-a-page-can-reach}

Une page peut atteindre ce que son Worker peut atteindre, car chaque connexion part du Worker :

- **Autorisé :** `localhost` du Worker, le réseau privé du Worker et Internet.
- **Refusé :** les adresses de lien local, dont l’adresse de métadonnées des fournisseurs de cloud (`169.254.169.254`), les noms de ces services de métadonnées, et les adresses de multidiffusion (multicast).

Une page peut donc ouvrir un service interne qui n’exige aucune authentification. Placez un Worker dans un réseau où les agents et leurs pages ont le droit d’utiliser tout ce qu’ils peuvent atteindre.

Trois autres règles s’appliquent à chaque onglet de navigateur :

- **Un nom conserve son type d’adresse.** Si un nom public désigne plus tard `localhost` ou le réseau privé, le Worker refuse la connexion. Cette règle bloque une attaque connue sous le nom de DNS rebinding.
- **Pas d’UDP :** le navigateur n’utilise ni QUIC ni les connexions UDP de WebRTC.
- **Aucun trafic spontané :** le Worker désactive les requêtes que Chrome for Testing envoie de lui-même à Google.

### Derrière un proxy HTTP {#behind-an-http-proxy}

Le navigateur utilise le proxy indiqué dans la variable `HTTPS_PROXY` ou `HTTP_PROXY` du Worker. Il utilise ce proxy pour tous les hôtes, sauf `localhost` et les adresses du Worker lui-même. Pour atteindre directement les hôtes de votre réseau privé, répertoriez-les dans `NO_PROXY`.

C’est le proxy, et non le Worker, qui résout l’adresse de chaque nom. Le Worker ne peut pas vérifier ces adresses : configurez donc le proxy pour qu’il refuse les hôtes qu’une page ne doit pas atteindre.

### Le réseau d’un autre Worker {#the-network-of-another-worker}

Un utilisateur peut exécuter le navigateur sur un Worker et faire partir ses connexions d’un autre Worker qui lui appartient. L’autre Worker applique alors les règles de cette section. Il n’a pas besoin de navigateur, et `--browser-enabled=false` sur ce Worker n’empêche pas cette utilisation. Pour l’empêcher, [désactivez l’accès de vos autres Workers](/docs/self-hosting/managing-workers/#refuse-your-other-workers) sur ce Worker.

## Ce qu’un navigateur consomme {#what-a-browser-uses}

Un seul navigateur partagé sert tous les onglets de navigateur éphémères d’un Worker. Chaque profil persistant actif exécute son propre processus Chromium isolé avec un répertoire `--user-data-dir` dédié sous le répertoire de données du Worker. Un processus de navigateur démarre lorsque quelqu’un ouvre un onglet, et s’arrête après 15 minutes sans onglet utilisé. À titre indicatif, 16 onglets utilisent environ 1,3 Go de mémoire.

- **Nombre d’onglets :** le Worker autorise 16 onglets de navigateur. Il compte un onglet depuis sa première utilisation après le démarrage du Worker jusqu’à sa fermeture, même lorsque son navigateur s’est arrêté.
- **Profils persistants :** les répertoires de profil se trouvent sous le répertoire de données du Worker et sont conservés après les arrêts pour inactivité du navigateur, les plantages et les redémarrages du Worker. LeapMux ne supprime un répertoire de profil que lorsque vous supprimez le profil. Les onglets utilisant un profil persistant conservent exactement les mêmes protections que les onglets éphémères en matière de réseau, de téléversement, de navigation et de partage du contrôle.
- **Enregistrements d’onglets :** l’ensemble des enregistrements d’onglets d’un Worker occupe au maximum 500 Mo. Vous ne pouvez pas modifier cette limite.
- **Fichiers d’un onglet :** les téléchargements et les enregistrements d’un onglet restent dans le répertoire de données du Worker jusqu’à la fermeture de l’onglet, même après un redémarrage.

Après un plantage, le navigateur ne redémarre que lorsque quelqu’un utilise un onglet.

## La fenêtre du navigateur sur un Mac {#the-browser-window-on-a-mac}

Sous macOS, un utilisateur peut afficher une page dans une fenêtre sur l’écran de la machine. Le paramètre `--browser-window` a trois valeurs :

- `auto`, la valeur par défaut, propose la fenêtre pour LeapMux Desktop et pour les modes Solo et dev, mais pas pour un Worker autonome.
- `on` la propose pour chaque Worker.
- `off` ne la propose jamais.

Sous Linux et Windows, le navigateur n’a pas de fenêtre, quelle que soit la valeur. Sur un Mac sans session ouverte à l’écran, comme un Mac auquel vous n’accédez que via SSH, le navigateur s’exécute sans fenêtre.

## En cas de problème {#if-something-goes-wrong}

Un onglet de navigateur affiche **This Worker cannot run a browser** (ce Worker ne peut pas exécuter de navigateur) avec la raison. Les raisons les plus fréquentes sont les suivantes :

- **« Chrome for Testing needs libraries that this system lacks » :** exécutez la commande affichée dans l’onglet ou suivez les instructions de la section [Préparer la machine](#prepare-the-machine).
- **Un texte à propos d’AppArmor et de `kernel.apparmor_restrict_unprivileged_userns=1` :** consultez la section [La sandbox sous Ubuntu 23.10 et versions ultérieures](#the-sandbox-on-ubuntu-2310-and-later).
- **« The browser refuses to run as root with its sandbox » :** exécutez le Worker sous un autre compte que `root`.
- **« No browser is installed » :** exécutez `leapmux daemon worker browser install`, ou définissez `--browser-executable`.
- **Le bouton New Browser est désactivé :** placez le pointeur sur le bouton pour lire la raison. LeapMux ne le désactive que lorsqu’aucun Worker en ligne ne peut exécuter de navigateur.

L’onglet de navigateur relance la vérification lorsque vous y revenez. Si vous l’avez gardé ouvert, cliquez sur **Check Again**.

## Pages associées {#related}

- [Onglets de navigateur](/docs/workspace/browser/) : la manière dont une personne les utilise.
- [Laisser un agent utiliser le navigateur](/docs/cli/agent-browser/) : ce qu’un agent peut lire et faire.
- [Modèle de confiance](/docs/security/trust-model/) : ce à quoi un agent peut accéder sur une machine.
