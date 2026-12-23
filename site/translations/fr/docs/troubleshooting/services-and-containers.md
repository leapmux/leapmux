---
title: "Résoudre les problèmes de services et de conteneurs"
description: "Un service ou un conteneur LeapMux ne démarre pas, ne se relance pas après un redémarrage ou reste inaccessible ? Repérez le message et suivez les étapes."
type: docs
weight: 5
source_blob: bcd27c3ccf72c29341fe37c16e760c29428b1f55
---

Cette page vous aide lorsque LeapMux s’exécute en tant que service en arrière-plan ou dans un conteneur, et qu’il ne démarre pas, ne s’arrête pas ou reste inaccessible. Pour l’application installée sur votre ordinateur, consultez la page [Résoudre les problèmes de LeapMux Desktop](/docs/troubleshooting/desktop-app/).

## Commencer par lire la raison de l’échec {#read-the-reason-first}

Exécutez cette commande sur la machine du service, avec le compte qui exécute LeapMux. Remplacez `hub` par `solo`, `worker` ou `dev` pour un autre [mode](/docs/self-hosting/run-modes/) :

```bash
leapmux daemon hub status
```

Après un échec, la première ligne est `Hub: Failed`, et `Reason:` indique le message. Recherchez ce message ci-dessous. Si vous avez démarré LeapMux avec `--config` ou `--data-dir`, ajoutez ici la même option. Sans elle, la commande examine une autre instance.

Pour un conteneur, lisez son journal :

```bash
docker logs <container>
```

## Un service ne démarre pas {#a-service-does-not-start}

### « Startup wait expired » {#startup-wait-expired}

LeapMux n’était pas prêt au bout d’une minute. Il se peut que son démarrage se poursuive, par exemple pendant la mise à jour d’une base de données volumineuse.

1. Exécutez `leapmux daemon hub status` jusqu’à ce que la commande affiche `ready` ou un échec.
2. Si la machine est toujours aussi lente, attendez plus longtemps la prochaine fois : `leapmux daemon hub start --timeout 5m`.

### « login startup requires an active desktop session » ou « Failed to connect to bus » {#login-startup-requires-an-active-desktop-session-or-failed-to-connect-to-bus}

Vous avez choisi le démarrage à l’ouverture de session sur une machine Linux, et votre compte n’y possède aucune session de bureau graphique. Une ouverture de session via SSH ne compte pas. Utilisez le démarrage avec le système, qui fonctionne aussi lorsque personne n’a ouvert de session :

```bash
leapmux daemon hub start --startup=boot
```

Si le compte possède une session de bureau, « Failed to connect to bus » apparaît dans un shell ouvert avec `sudo` ou `su`. Ouvrez directement une session avec ce compte, par exemple avec `ssh`, et exécutez de nouveau la commande.

### « noninteractive setup requires » ou « interactive prompts are disabled » {#noninteractive-setup-requires-or-interactive-prompts-are-disabled}

Le premier démarrage pose deux questions. Un script, un job de CI ou un agent de programmation ne peut pas y répondre. Donnez les réponses dans la commande :

```bash
leapmux daemon worker start --startup=boot --yes
```

Sous macOS et Linux, le démarrage avec le système nécessite aussi `sudo`. Un script ne peut l’utiliser que lorsque `sudo` ne demande aucun mot de passe. N’autorisez pas `sudo` sans mot de passe pour le compte d’un Worker, car tous les agents pourraient alors devenir `root`. Exécutez la commande avec `ssh -t` et saisissez le mot de passe.

### « address already in use » {#address-already-in-use}

Un autre programme utilise le port 4327. Il s’agit souvent d’une instance de LeapMux déjà en cours d’exécution.

1. Trouvez le programme :
   - macOS et Linux : `sudo lsof -nP -iTCP:4327 -sTCP:LISTEN`
   - Windows : `netstat -ano | findstr 4327`
2. S’il s’agit de LeapMux dans un autre mode, arrêtez l’instance dont vous n’avez pas besoin, par exemple avec `leapmux down`. Son service redémarre à la prochaine ouverture de session ou au prochain démarrage de l’ordinateur. Pour éviter cela, exécutez aussi `leapmux daemon solo disable`.
3. Si vous avez besoin des deux programmes, attribuez un autre port à LeapMux dans son [fichier de configuration](/docs/self-hosting/configuration/). Conservez l’adresse devant le port. Sans elle, LeapMux écoute sur tous les réseaux :

   ```yaml
   listen:
     - "127.0.0.1:4400"
   ```

4. Démarrez de nouveau LeapMux. Si un proxy inverse pointe vers le Hub, modifiez-y aussi le port.

Dans Docker, modifiez uniquement le port de l’hôte : `-p 127.0.0.1:4400:4327`.

### « another Hub is already running » {#another-hub-is-already-running}

La base de données n’autorise qu’un seul Hub à la fois. Après un plantage ou une coupure de courant, elle considère que l’ancien Hub est encore en cours d’exécution pendant 30 secondes au maximum.

1. Attendez 30 secondes, puis démarrez de nouveau le Hub.
2. Si le message réapparaît, un second Hub utilise la même base de données. Trouvez-le et arrêtez-le.

### « the data directory is in use by another instance » {#the-data-directory-is-in-use-by-another-instance}

Une instance de LeapMux utilise déjà ces fichiers. Sur votre propre ordinateur, LeapMux Desktop en mode Solo et `leapmux up` utilisent les mêmes fichiers. Quittez l’application avant d’exécuter `leapmux up`. La page [Résoudre les problèmes de LeapMux Desktop](/docs/troubleshooting/desktop-app/) décrit le cas inverse.

### « the data directory … belongs to … » {#the-data-directory--belongs-to-}

Chaque répertoire de données appartient à un seul mode et à un seul compte du système d’exploitation. Le message a l’une de ces causes :

- **Vous avez utilisé un autre compte,** par exemple `root` avec `sudo`. Exécutez la commande avec le compte qui a créé le répertoire.
- **Vous avez utilisé un autre mode,** par exemple `hub` avec le répertoire de `solo`. Attribuez à chaque mode son propre répertoire avec `--data-dir`.
- **Vous n’avez déplacé qu’une partie d’un répertoire.** Pour `solo` et `dev`, conservez `hub/` et `worker/` ensemble dans leur répertoire parent.

Vous pouvez [déplacer un répertoire complet](/docs/self-hosting/services/#move-the-data-directory) vers un autre chemin. Pour utiliser les données avec un autre compte, [restaurez une sauvegarde](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub).

### « The program of the service … does not exist any more » ou « The service runs …, not … » {#the-program-of-the-service--does-not-exist-any-more-or-the-service-runs--not-}

Le service mémorise le chemin complet de son programme, et vous en exécutez maintenant un autre, généralement après une mise à niveau.

- **Le programme enregistré n’existe plus :** saisissez `y`. Le service exécute alors le programme que vous avez utilisé pour cette commande.
- **Le programme enregistré existe toujours :** le service continue de l’utiliser. Pour en changer, arrêtez le service, exécutez la commande que LeapMux affiche et démarrez de nouveau le service.

Consultez la section [Lorsque le chemin du programme change](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path).

### « boot startup needs sudo » ou « is not in the sudoers file » {#boot-startup-needs-sudo-or-is-not-in-the-sudoers-file}

Le démarrage avec le système nécessite `sudo` pour installer et démarrer le service, et votre compte ne peut pas utiliser cette commande. `sudo` lui-même peut aussi afficher « Sorry, user … may not run sudo ».

- **Un compte sans ce droit :** demandez à un administrateur de le lui accorder. Sous Debian et Ubuntu, `sudo usermod -aG sudo alice` donne ce droit au compte `alice`. Ouvrez ensuite une nouvelle session en tant que `alice`.
- **Le compte d’un Hub auquel ce droit a été volontairement retiré,** comme sur la page [Héberger un Hub sur votre serveur](/docs/guides/host-a-hub/) : ne lui rendez pas ce droit. Utilisez plutôt un autre compte pour [redémarrer l’ordinateur](/docs/self-hosting/services/#everyday-commands).

N’exécutez pas `sudo leapmux`, car le service s’exécuterait alors en tant que `root`.

### Windows refuse le mot de passe {#windows-refuses-the-password}

Windows conserve le mot de passe que vous avez donné au service. Lorsque vous modifiez le mot de passe de votre compte, Windows ne peut plus démarrer LeapMux. Indiquez le nouveau mot de passe :

```powershell
leapmux daemon worker stop
leapmux daemon worker enable
leapmux daemon worker start
```

`enable` demande le mot de passe. Si Windows vous demande l’autorisation d’accorder à votre compte un droit d’ouverture de session, approuvez cette demande.

### « The native definition is missing » ou « differs from the saved configuration » {#the-native-definition-is-missing-or-differs-from-the-saved-configuration}

Un autre programme ou une intervention manuelle a supprimé ou modifié le service dans le système d’exploitation. Installez-le de nouveau avec ces commandes :

```bash
leapmux daemon hub stop
leapmux daemon hub enable
leapmux daemon hub start
```

## LeapMux ne s’exécute pas après un redémarrage de l’ordinateur ou un plantage {#leapmux-does-not-run-after-a-reboot-or-a-crash}

1. Exécutez `leapmux daemon hub status` et lisez ces lignes :
   - `Startup: Login` signifie que LeapMux attend que vous ouvriez votre session. Pour changer ce comportement, exécutez `leapmux daemon hub restart --startup=boot`.
   - `Configured: false` signifie qu’aucun service n’est installé. Exécutez `leapmux daemon hub start`.
   - `Hub: Failed` signifie que le démarrage a échoué ou que LeapMux a planté. La raison figure en dessous.
2. Corrigez le problème, puis exécutez `leapmux daemon hub start`.

LeapMux [ne redémarre pas de lui-même](/docs/self-hosting/services/#after-a-crash) après un plantage ou un échec du démarrage.

## Une commande est refusée parce que LeapMux est en cours d’exécution {#a-command-refuses-because-leapmux-runs}

`start` ne fonctionne que lorsque LeapMux est arrêté. Pour redémarrer une instance en cours d’exécution, utilisez `leapmux daemon hub restart`. `disable` et `leapmux daemon worker deregister` nécessitent aussi une instance arrêtée : exécutez donc d’abord `stop`.

## « Shutdown could not be confirmed. » {#shutdown-could-not-be-confirmed}

LeapMux ne s’est pas arrêté en trois minutes. Il se peut que l’arrêt se poursuive.

1. Exécutez `leapmux daemon hub status`. Lorsque la commande affiche `Stopped`, démarrez de nouveau LeapMux.
2. Si LeapMux est toujours en cours d’exécution, lisez la fin du journal avec `leapmux daemon hub logs` et exécutez `stop` une nouvelle fois.

## Un autre ordinateur ne peut pas ouvrir LeapMux {#another-computer-cannot-open-leapmux}

Le navigateur de l’autre ordinateur affiche « connection refused » (connexion refusée), ou il attend sans recevoir de réponse.

1. Vérifiez que `leapmux daemon <mode> status` affiche `Running`.
2. Vérifiez l’adresse. `solo`, ainsi que chaque Hub configuré avec `listen: 127.0.0.1:4327`, ne répond que sur la même machine :
   - Pour `solo`, [ajoutez une adresse réseau](/docs/machines/phone-and-other-devices/).
   - Pour un Hub situé derrière un proxy, ouvrez plutôt l’adresse HTTPS du proxy.
3. Vérifiez que le pare-feu de la machine autorise le port.

## Un conteneur s’arrête immédiatement {#a-container-stops-immediately}

### « LEAPMUX_MODE must be one of: hub, worker, dev, solo » {#leapmux_mode-must-be-one-of-hub-worker-dev-solo}

Le conteneur ne sait pas quoi exécuter. Ajoutez `-e LEAPMUX_MODE=hub` ou un autre mode. La page [Exécuter dans un conteneur](/docs/self-hosting/containers/) contient les commandes complètes.

### « The Worker is unregistered » {#the-worker-is-unregistered}

Le volume ne contient aucun enregistrement de ce Worker. Soit vous ne l’avez pas enregistré, soit le conteneur utilise un autre volume. [Enregistrez-le](/docs/self-hosting/containers/#run-a-worker) avec le même volume, puis démarrez de nouveau le conteneur.

### « UID … cannot write … » {#uid--cannot-write-}

Le conteneur s’exécute avec un autre compte que celui du propriétaire du répertoire indiqué dans le message.

- **Un répertoire de votre hôte :** démarrez le conteneur avec `--user root`, `LEAPMUX_UID` et `LEAPMUX_GID`, et indiquez-lui l’UID et le GID du propriétaire. Consultez la section [Choisir l’utilisateur du conteneur](/docs/self-hosting/containers/#choose-the-user-of-the-container).
- **Un volume déjà utilisé par un autre UID :** utilisez de nouveau cet UID, ou démarrez avec un nouveau volume. Changer le propriétaire avec `chown` ne résout pas le problème, car LeapMux lie ses données à l’UID qui les a créées.

Pour un répertoire vide de votre hôte, il existe une troisième solution : `sudo chown -R 1000:1000 <directory>`.

### « unable to setgid to root », « Operation not permitted » ou « Read-only file system » {#unable-to-setgid-to-root-operation-not-permitted-or-read-only-file-system}

Votre plateforme a retiré des droits nécessaires au démarrage du conteneur. La section [Restreindre les droits du conteneur](/docs/self-hosting/containers/#restrict-the-container) répertorie les options pour chaque cas.

## Un conteneur s’exécute, mais ne fonctionne pas {#a-container-runs-but-it-does-not-work}

### Le port ne répond pas {#the-port-does-not-answer}

Le mode `solo` n’écoute qu’à l’intérieur du conteneur. Utilisez `LEAPMUX_MODE=dev` pour exécuter un Hub et un Worker dans un seul conteneur. Si le mode est `hub` ou `dev`, vérifiez avec `docker ps` que le port est publié, par exemple `127.0.0.1:4327->4327/tcp`. Dans cet exemple, le port n’est accessible que depuis la même machine.

### Le lanceur affiche « No agents available » {#the-launcher-shows-no-agents-available}

Les images officielles ne contiennent aucun agent de programmation. [Créez une image qui en ajoute un](/docs/self-hosting/containers/#add-a-coding-agent).

### Le Hub utilise SQLite au lieu de ma base de données {#the-hub-uses-sqlite-instead-of-my-database}

Une variable comme `LEAPMUX_HUB_STORAGE_TYPE` n’a aucun effet. Définissez les options de `storage` dans le fichier de configuration `/home/leapmux/.config/leapmux/hub/hub.yaml` :

```yaml
storage:
  type: postgres
  postgres:
    dsn: "postgres://leapmux:<password>@db:5432/leapmux?sslmode=require"
```

### `docker exec` ne peut pas accéder à LeapMux {#docker-exec-cannot-reach-leapmux}

Si le conteneur change d’utilisateur avec `LEAPMUX_UID`, `docker exec` s’exécute en tant que `root`, et LeapMux refuse la commande. Précisez le compte dans la commande :

```bash
docker exec --user leapmux <container> leapmux daemon worker status
```

### Les comptes et les espaces de travail ont disparu dans le nouveau conteneur {#the-accounts-and-workspaces-are-gone-in-the-new-container}

Le nouveau conteneur utilise un autre volume, ou n’en utilise aucun. `docker inspect <container>` affiche le volume sous `Mounts`. Démarrez de nouveau le conteneur avec l’ancien volume monté sur `/home/leapmux`.

## Pages associées {#related}

- [Exécuter en tant que service](/docs/self-hosting/services/) : démarrage, paramètres et journaux.
- [Résoudre les problèmes de machines et de réseau](/docs/troubleshooting/workers-and-network/) : une machine est hors ligne, ou un proxy provoque des problèmes.
- [Résoudre les problèmes d’authentification et de données](/docs/troubleshooting/auth-and-data/) : le Hub ne démarre pas après une restauration, ou personne ne peut se connecter à son compte.
