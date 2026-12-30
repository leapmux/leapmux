---
title: "Gérer les Workers"
description: "Enregistrez un Worker par script, protégez ses fichiers, déplacez-le ou supprimez-le, contrôlez ses connexions SSH et listez tous les Workers (administrateur)."
type: docs
weight: 7
source_blob: 2e755c7e88789a4cb168115acccdf6bc81e8a9d9
---

Cette page s’adresse à la personne qui gère un Hub, ou qui prépare des machines à l’aide d’un script. Elle explique comment enregistrer une machine depuis un script, quels fichiers un Worker conserve, comment déplacer ou supprimer un Worker, et ce qu’un administrateur peut voir.

Un Worker est le programme LeapMux présent sur une machine. Il y exécute les agents et les terminaux. Deux autres pages s’adressent à l’utilisateur d’une machine : la page [Ajouter une machine sans accès SSH](/docs/machines/outbound-worker/) indique comment l’enregistrer dans l’application, et la page [Vos machines (Workers)](/docs/machines/workers/) décrit la liste **Workers**.

Trois points vous aident à planifier votre installation :

- **Le Worker se connecte au Hub.** Rien ne se connecte au Worker : la machine n’a donc besoin d’aucun port ouvert. Il fonctionne derrière un pare-feu et dans un réseau privé.
- **Un Worker appartient à un seul compte.** Il s’agit du compte qui a approuvé son code, ou qui a créé sa clé d’enregistrement. Aucun autre utilisateur ne peut utiliser le Worker, pas même un administrateur. Dans une équipe, chaque personne enregistre ses propres Workers.
- **Les agents s’exécutent sous le compte du système d’exploitation du Worker.** Ils peuvent lire et modifier tout ce que ce compte peut lire et modifier. Utilisez un compte distinct, qui n’est pas `root` et qui ne peut pas utiliser `sudo` sans mot de passe. La page [Modèle de confiance](/docs/security/trust-model/#what-an-agent-can-reach) indique comment le vérifier.

LeapMux Desktop et `leapmux up` fournissent leur propre Worker, qui ne nécessite aucun enregistrement.

## Enregistrer un Worker à l’aide d’un script {#register-from-a-script}

Une personne approuve une nouvelle machine dans le navigateur, tandis qu’un script utilise une clé d’enregistrement. La commande `leapmux` doit être [installée](/docs/getting-started/installation/) sur la machine, ici `build-box`. Exécutez ces commandes sur votre propre ordinateur. Commencez par vous connecter à LeapMux, sur cet ordinateur, avec le compte qui utilisera le Worker :

```bash
leapmux worker key create --json | jq -r .data.key \
  | ssh build-box leapmux daemon worker register --hub https://hub.example.com \
      --name build-box --registration-key-stdin
ssh -t build-box leapmux daemon worker start --startup=boot --yes
```

- **La première commande** vous demande de prouver votre identité dans le navigateur si vous ne l’avez pas fait récemment. Avant qu’un script s’exécute sans vous, exécutez une fois `leapmux worker key create` et prouvez votre identité. Cette preuve est valable pendant {{< duration elevation-window >}} : un script qui s’exécute plus tard en nécessite donc une nouvelle. Consultez la section consacrée à l’[élévation de privilèges](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).
- **La clé** ne fonctionne qu’une fois, et reste valide pendant {{< duration registration-key-ttl >}}. `--registration-key-stdin` la lit sur l’entrée standard : elle n’apparaît donc ni dans la liste des processus ni dans l’historique du shell. Aucune option n’accepte la clé elle-même.
- **La dernière commande** installe le service et le démarre. `--yes` confirme l’installation du service. Sous macOS et Linux, `sudo` peut tout de même demander un mot de passe, et `ssh -t` vous permet de le saisir.
- **Si `ssh` ne trouve pas `leapmux`** sur la machine, écrivez le chemin complet du programme.

Vérifiez ensuite la connexion avec `leapmux worker ping name:build-box`. Si la première commande affiche une erreur, consultez la section [Lorsque l’enregistrement échoue](/docs/machines/outbound-worker/#when-registration-fails).

## Adresses pour `--hub` {#addresses-for---hub}

| Forme | Exemple | Usage |
| --- | --- | --- |
| `https://` ou `http://` | `https://hub.example.com` | Un Hub sur une autre machine |
| `unix:<path>` | `unix:/run/leapmux/hub.sock` | Un Hub sur le même Mac ou la même machine Linux |
| `npipe:<name>` | `npipe:leapmux-hub` | Un Hub sur la même machine Windows |

Seule la commande `register` accepte cette option. Pour utiliser une autre adresse par la suite, [enregistrez de nouveau le Worker](#move-a-worker-to-another-hub).

## Fichiers d’un Worker {#files-of-a-worker}

Le Worker conserve ces fichiers dans son répertoire de données, `~/.local/share/leapmux/worker` par défaut :

| Fichier | Contenu | À protéger | À sauvegarder |
| --- | --- | --- | --- |
| `credentials.json` | L’adresse du Hub, le jeton du Worker et ses clés privées | Oui. Une copie permet de se faire passer pour ce Worker. | Oui |
| `worker.db` | Les conversations, la sortie des terminaux, les titres de tous les espaces de travail et la mémoire partagée, sans chiffrement | Oui. Ces données peuvent contenir du code source et des mots de passe. | Pour conserver l’historique. Si vous n’avez qu’une seule machine, ce fichier est aussi l’unique copie des titres et de la mémoire partagée. |
| `scratch/` | Les dossiers Scratch conservés et leurs marqueurs | Oui. Les dossiers peuvent contenir des fichiers personnels. | Avec `worker.db` et les deux marqueurs |
| `lifecycle/` | Des verrous | Ne modifiez pas ce répertoire | Non |

Sauvegardez et restaurez l’intégralité du répertoire `scratch/` en même temps que `worker.db`. Conservez le nom que le Worker génère pour chaque dossier Scratch. Le Worker utilise ce nom pour retrouver le dossier dans la base de données. Il vérifie le fichier commun `scratch-base-id` et un jeton propre à chaque dossier, stocké dans le fichier `.leapmux/scratch-token` de ce dossier.

Par exemple, un Worker autonome lancé avec `--data-dir /srv/leapmux/worker` conserve les fichiers suivants pour un dossier Scratch. Dans le dernier chemin, le nom de dossier généré par le Worker commence par `Ab12`.

```text
/srv/leapmux/worker/worker.db
/srv/leapmux/worker/scratch/scratch-base-id
/srv/leapmux/worker/scratch/Ab12Cd34Ef56Gh78Ij90Kl12Mn34Op56Qr78St90Uv12Wx34/.leapmux/scratch-token
```

Si vous initialisez un dépôt Git par la suite, le jeton reste dans le dossier Scratch. Git peut afficher `.leapmux/scratch-token` comme fichier non suivi. Vérifiez les fichiers indexés avant de valider vos modifications.

Le répertoire d’état, `~/.local/state/leapmux/worker` par défaut, contient les journaux, les options enregistrées du service et les clés des autres Workers auxquels ce Worker fait confiance. Tant qu’un enregistrement n’est pas terminé, il contient aussi `pending-registration.json`, qui comporte des clés privées.

Si vous utilisez un autre répertoire de données, le répertoire d’état est `~/.local/state/leapmux/instances/<hash>`. `leapmux daemon worker status` affiche le chemin du journal, ce qui vous permet de trouver ce répertoire.

La page [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/) indique comment effectuer une sauvegarde.

## Déplacer un Worker vers un autre Hub {#move-a-worker-to-another-hub}

Suivez les mêmes étapes pour changer l’adresse du Hub, ou pour attribuer de nouvelles clés à un Worker. Le Worker devient un nouveau Worker, et ses anciens onglets ne le suivent pas. Ses agents et ses shells s’arrêtent.

Exécutez ces commandes sur la machine. La troisième affiche une adresse. Ouvrez cette adresse et suivez les indications de la section [Approuver le code](/docs/machines/outbound-worker/#approve-the-code) avant de démarrer le Worker :

```bash
leapmux daemon worker stop
leapmux daemon worker deregister
leapmux daemon worker register --hub https://new-hub.example.com
leapmux daemon worker start
```

Pour transférer votre mémoire partagée vers un autre Hub, commencez par l’[enregistrer dans un fichier](/docs/workspace/shared-memory/#keep-a-backup), puis importez ce fichier sur le nouveau Hub.

`deregister` doit pouvoir joindre l’ancien Hub. Si l’ancien Hub n’existe plus, ou s’il ne connaît pas le Worker, supprimez `credentials.json` dans le répertoire de données au lieu d’exécuter la deuxième commande. Si l’ancien Hub affiche encore le Worker, supprimez-le également de ce Hub.

## Supprimer un Worker {#remove-a-worker}

Lorsque vous annulez l’enregistrement d’un Worker, le Hub met fin à tout ce qui s’y exécute et coupe immédiatement son accès. Cette action est irréversible. Le fichier `worker.db` reste sur la machine, avec sa copie des titres des espaces de travail et de la [mémoire partagée](/docs/workspace/shared-memory/). La machine n’en reçoit plus aucune modification.

- **Dans l’application :** ouvrez le menu du Worker dans la section **Workers**, puis choisissez **Deregister…**.
- **En ligne de commande,** pour l’un de vos Workers : exécutez `leapmux worker deregister <worker>`.
- **Sur la machine :** exécutez `leapmux daemon worker stop`, puis `leapmux daemon worker deregister`.
- **En tant qu’administrateur,** pour le Worker de n’importe quel utilisateur : exécutez `leapmux admin worker deregister <worker>`.

Un Worker en ligne supprime son enregistrement et s’arrête. Un Worker hors ligne fait de même à sa prochaine connexion, s’il se connecte dans un délai de sept jours. Passé ce délai, le Hub ne le connaît plus, et le Worker [continue d’essayer de se connecter](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) jusqu’à ce que vous l’arrêtiez.

Pour supprimer aussi le service en arrière-plan, exécutez `leapmux daemon worker disable` sur la machine.

{{< callout type="warning" >}}
Lorsque vous supprimez la seule machine d’un compte, celui-ci perd les titres de ses espaces de travail et sa mémoire partagée. LeapMux vous demande donc d’accepter cette perte. En ligne de commande, ajoutez `--remove-only-copy`.
{{< /callout >}}

Vous pouvez les récupérer tant que `worker.db` existe : enregistrez de nouveau la même machine avec le même compte, et elle restitue sa copie. L’application et les commandes indiquent aussi si la machine a des modifications qu’elle n’a pas encore envoyées.

Deux types de Workers font exception :

- **Une machine à laquelle LeapMux se connecte via SSH** propose [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove) à la place de **Deregister…**.
- **Le Worker de LeapMux Desktop ou de `leapmux up`** ne propose pas **Deregister…** tant qu’il est en ligne. LeapMux l’enregistre lui-même.

## Contrôler les connexions SSH {#control-ssh-connections}

Un Worker peut se connecter à d’autres machines [via SSH](/docs/machines/ssh-hosts/). Il utilise alors les clés SSH et la configuration SSH de son propre compte du système d’exploitation. Le Hub n’exécute jamais `ssh`, et ne stocke ni clés SSH ni liste de ces machines.

Pour interdire ces connexions sur un Worker, démarrez-le avec `--ssh-enabled=false`, ou ajoutez `ssh_enabled: false` à son fichier de configuration.

| Worker | Se connecte à d’autres machines | Modifiable |
| --- | --- | --- |
| Un Worker que vous avez enregistré | Oui | Oui, avec `ssh_enabled` |
| Le Worker de `solo` ou de `dev`, et celui de LeapMux Desktop | Oui | Non |
| Un Worker que LeapMux a démarré via SSH | Non | Non |

Définissez les variables `LEAPMUX_SSH_CONFIG` et `LEAPMUX_SSH_KNOWN_HOSTS` pour utiliser d’autres fichiers SSH. Dans un réseau sans accès à Internet, `LEAPMUX_SSH_WORKER_BINARY` indique le programme que LeapMux copie sur l’autre machine. La page [Référence de la CLI](/docs/reference/cli-reference/) répertorie ces variables. Pour un service en arrière-plan, placez-les dans son [fichier d’environnement](/docs/self-hosting/services/).

## Refuser les commandes de vos autres Workers {#refuse-your-other-workers}

Les agents et les terminaux de l’un de vos Workers peuvent utiliser tous les autres Workers de votre compte. Ils peuvent y lire des fichiers, y ouvrir des terminaux et y démarrer des agents. Si une machine doit rester hors de leur portée, désactivez cet accès sur cette machine :

```bash
leapmux daemon worker start --accept-worker-calls=false
```

Vous pouvez aussi ajouter `accept_worker_calls: false` au fichier de configuration du Worker, ou à `solo.yaml` pour [le Worker du mode `solo`](/docs/self-hosting/configuration-reference/#the-worker-of-solo-and-dev).

Pour le Worker que LeapMux Desktop [exécute sur votre ordinateur pour un Hub distant](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub), désactivez **Preferences → Desktop → Let agents on your other machines use this computer**. LeapMux applique cette modification sans redémarrage : les agents de votre ordinateur restent donc actifs. Lorsque vous désactivez ce paramètre, LeapMux met immédiatement fin aux tunnels et aux connexions que vos autres Workers ont ouverts.

Lorsque l’option est désactivée, le Worker refuse toutes les commandes que lui envoie un agent ou un terminal d’un autre Worker, y compris l’ouverture d’un tunnel. Il refuse aussi les onglets de navigateur d’un autre Worker qui [utilisent le réseau de ce Worker-ci](/docs/workspace/browser/#use-the-network-of-another-machine), même si vous les avez ouverts vous-même. L’option n’empêche pas ce qui suit :

- **Votre propre utilisation :** vous pouvez toujours utiliser ce Worker dans l’application, et avec la commande `leapmux` en dehors de LeapMux.
- **Un programme qui utilise votre propre authentification :** ce Worker ne peut pas distinguer un tel programme de vous. N’exécutez donc pas `leapmux auth login` sur une machine dont les agents ne doivent pas accéder à ce Worker.
- **La fermeture d’un onglet :** le Hub se charge de fermer les onglets. Un agent ou un terminal d’un autre Worker peut donc toujours fermer un onglet de ce Worker. L’agent ou le shell de cet onglet s’arrête alors.
- **Les titres et la mémoire partagée :** la machine continue de les recevoir, car toutes les machines du compte les contiennent. Un agent d’une autre machine peut donc enregistrer une entrée que les agents de cette machine-ci lisent et suivent.
- **L’autre sens :** les agents de ce Worker peuvent toujours utiliser vos autres Workers. Pour empêcher cela aussi, désactivez l’option sur ces autres Workers.

Un Worker que LeapMux a démarré via SSH ne dispose pas de cette option.

## Comment un Worker maintient sa connexion {#how-a-worker-keeps-its-connection}

Le Hub envoie un ping à chaque Worker toutes les 10 secondes. Il ferme la connexion après deux pings sans réponse. Le Worker la ferme lorsqu’il ne reçoit aucun ping pendant 30 secondes.

Le Worker tente ensuite de se reconnecter de lui-même, tant qu’il s’exécute. Il attend 1 seconde avant la première tentative, et double ce délai après chaque échec, jusqu’à 3 minutes. Chaque délai peut être réduit ou allongé de 20 % au maximum, afin d’éviter que de nombreux Workers se connectent au même moment. Pendant ce temps, ses agents continuent de travailler.

## Voir les Workers de tous les utilisateurs {#see-the-workers-of-all-users}

Un administrateur peut voir et supprimer tous les Workers. Exécutez ces commandes dans un shell en dehors de LeapMux, après [une authentification avec des autorisations d’administrateur](/docs/self-hosting/admin-cli/) :

| Commande | Effet |
| --- | --- |
| `leapmux admin worker list` | Répertorie les Workers. Ajoutez `--user alice` pour un seul utilisateur, ou `--status all` pour inclure les Workers supprimés. |
| `leapmux admin worker get <worker>` | Affiche un Worker, même supprimé. |
| `leapmux admin worker deregister <worker>` | Supprime un Worker. |
| `leapmux admin worker reg-key list` | Répertorie les clés d’enregistrement valides. Ajoutez `--include-expired` pour les autres. |
| `leapmux admin worker reg-key revoke <reg-key>` | Rend une clé inutilisable. |
| `leapmux admin worker reg-key purge-expired` | Supprime les clés expirées et les clés révoquées. |

Dans la liste, l’état `active` signifie que le Worker est enregistré. La colonne `ONLINE` indique s’il est actuellement connecté, et `LAST SEEN` indique l’heure de sa dernière connexion.

Un administrateur ne peut pas créer de clé pour un autre utilisateur. Chaque utilisateur crée ses propres clés.

## Pages associées {#related}

- [Vos machines (Workers)](/docs/machines/workers/) : les états d’une machine, l’arrêt et le redémarrage, et une clé qui a changé.
- [Résoudre les problèmes de machines et de réseau](/docs/troubleshooting/workers-and-network/) : pourquoi une machine est hors ligne.
- [Navigateur sur un Worker](/docs/self-hosting/worker-browser/) : préparer une machine pour les onglets de navigateur.
- [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/) : sauvegarder les fichiers d’un Worker et installer une nouvelle version.
