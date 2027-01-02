---
title: "Exécuter en tant que service"
description: "Exécutez LeapMux en arrière-plan sous macOS, Linux ou Windows : démarrage automatique, état, journaux, paramètres et déplacement des données."
type: docs
weight: 3
source_blob: 2b4cc366d328ac6bdc740b5f65fffc40d9007e1c
---

`leapmux daemon <mode> start` installe LeapMux en tant que service en arrière-plan de votre système d’exploitation, et le démarre. Vous pouvez ensuite fermer le terminal : LeapMux continue de fonctionner. Cette page indique comment démarrer, vérifier, modifier et déplacer un tel service.

Les commandes sont les mêmes pour chaque [mode](/docs/self-hosting/run-modes/) : `solo`, `hub`, `worker` et `dev`. Les exemples utilisent `hub`. Pour `solo`, `leapmux up` et `leapmux down` sont les formes courtes de `start` et de `stop`. Dans un conteneur, n’utilisez pas ces commandes. Consultez la page [Exécuter dans un conteneur](/docs/self-hosting/containers/).

## Démarrer LeapMux {#start-leapmux}

{{< callout type="warning" >}}
N’écrivez pas `sudo` devant `leapmux`, et ne travaillez pas en tant que `root`. Le service s’exécute sous le compte qui le démarre. En tant que `root`, tous les agents et tous les terminaux disposent de tous les droits sur la machine. LeapMux appelle lui-même `sudo` pour les étapes qui en ont besoin.
{{< /callout >}}

{{< callout type="warning" >}}
Lorsque vous approuvez le démarrage avec le système, Windows accorde au compte sélectionné le droit **Log on as a service**. Le compte conserve ce droit après la suppression du service.

Si vous approuvez le démarrage avec le système pour une autre personne, Windows exécute la copie de LeapMux de cette personne avec tous les droits d’administrateur pendant la configuration. N’approuvez la demande que si vous faites confiance à cette personne et à sa copie de LeapMux.
{{< /callout >}}

1. Ouvrez une session avec le compte auquel appartient votre code ou votre Hub.
2. Pour un Worker, [enregistrez-le](/docs/machines/outbound-worker/) d’abord.
3. Démarrez le mode :

   ```bash
   leapmux daemon hub start
   ```

4. Choisissez quand LeapMux démarre. La section suivante compare les deux possibilités. Appuyez sur `Enter` (Entrée) pour la première, ou saisissez `2` :

   ```text
   When should LeapMux start automatically?

     1. When you log in
        Runs as your account.
        Stops after your last applicable login session ends.

     2. When the computer starts
        Runs as your account even while you are logged out.

   Choose [1]:
   ```

   Sur un serveur Linux sans environnement de bureau, `Enter` choisit `2`, car la première possibilité n’y fonctionne pas.

5. LeapMux présente le service qu’il va installer, avec le compte, le programme, le fichier de configuration et le répertoire de données. Saisissez `y` pour l’installer. `Enter` seul ne modifie rien.

La commande attend que LeapMux soit prêt. Elle affiche ensuite `Hub started.`, l’adresse à ouvrir et les commandes de cette instance.

Un Worker est prêt avant même d’avoir atteint son Hub. `leapmux daemon worker status` affiche la connexion sur une ligne distincte.

## Choisir le démarrage à l’ouverture de session ou avec le système {#choose-login-or-boot-startup}

| | Démarrage à l’ouverture de session | Démarrage avec le système |
| --- | --- | --- |
| À choisir pour | Votre propre ordinateur | Un serveur, ou un ordinateur qui travaille sans session ouverte |
| Démarre | Lorsque vous ouvrez une session | Lorsque l’ordinateur démarre |
| S’arrête | Lorsque votre dernière session se termine | Lorsque l’ordinateur s’arrête |
| `sudo` sous macOS et Linux | Jamais | Pour `start`, `restart`, `enable` et `disable` |
| Sous Linux | Nécessite un environnement de bureau graphique. Une session ouverte via SSH ne compte pas. | Fonctionne sur toute machine équipée de systemd |

Pour éviter la question, donnez la réponse dans la commande :

```bash
leapmux daemon hub start --startup=boot
```

Avec le démarrage à l’ouverture de session, LeapMux continue de s’exécuter lorsque vous verrouillez l’écran ou fermez une connexion de bureau à distance.

Sous Windows, avec le démarrage à l’ouverture de session, LeapMux s’exécute dans votre session et s’arrête lorsque vous la fermez. Ce mode de démarrage ne nécessite ni mot de passe ni approbation d’un administrateur. Le démarrage avec le système nécessite le mot de passe de votre compte Windows et l’approbation d’un administrateur. LeapMux transmet le mot de passe à Windows et ne l’enregistre pas.

### Autorisations d’un service {#permissions-for-a-service}

Sur un Mac, choisissez un seul programme pour démarrer le mode Solo à l’ouverture de session. Si macOS rouvre LeapMux Desktop et démarre aussi le service, un seul des deux programmes peut utiliser le même répertoire de données.

Sous macOS, pour les modes `worker`, `solo` et `dev`, les commandes `enable` et `start` proposent de [configurer l’accès complet au disque (Full Disk Access) et, si vous le souhaitez, Computer Use](/docs/getting-started/operating-system-permissions/#macos). Avant l’ouverture de session, macOS ne peut pas afficher de demande d’autorisation. Si vos agents ont besoin de fichiers protégés, accordez l’accès complet au disque à **LeapMux Service** avant le démarrage avec le système. Un simple fichier exécutable, comme un Worker que LeapMux copie via SSH, peut perdre cet accès après une mise à jour qui modifie son chemin.

Pour continuer sans accorder une autorisation, appuyez sur `Enter` pendant que la commande attend votre réponse. Le service fonctionne avec les autorisations dont il dispose. Avec `--yes`, via SSH ou sans terminal, la configuration des autorisations n’ouvre aucune fenêtre. Exécutez `leapmux daemon worker status` pour afficher les autorisations manquantes. Remplacez `worker` par votre mode.

Si vous refusez d’activer Computer Use, LeapMux ne vous le propose plus. Pour l’activer, [utilisez la commande locale](/docs/workspace/computer-setup/#turn-computer-use-on). Sous Windows, choisissez le démarrage à l’ouverture de session pour Computer Use. Si LeapMux démarre avec le système, il ne peut pas contrôler votre bureau. Consultez la section sur les [autorisations sous Windows](/docs/getting-started/operating-system-permissions/#windows).

## Commandes courantes {#everyday-commands}

| Commande | Effet |
| --- | --- |
| `leapmux daemon hub status` | Indique si LeapMux est en cours d’exécution, ainsi que l’adresse et la cause du dernier échec |
| `leapmux daemon hub logs -f` | Affiche le journal et le suit |
| `leapmux daemon hub restart` | Arrête LeapMux, puis le démarre de nouveau |
| `leapmux daemon hub stop` | Arrête LeapMux jusqu’à la prochaine ouverture de session ou au prochain démarrage du système |
| `leapmux daemon hub start` | Démarre de nouveau LeapMux immédiatement, avec les mêmes paramètres |
| `leapmux daemon hub enable` | Installe ou répare le service sans le démarrer |
| `leapmux daemon hub disable` | Supprime le service et oublie ses options enregistrées. Arrêtez d’abord LeapMux. |

Pour `solo`, `worker` et `dev`, un arrêt ou un redémarrage met fin à tous les agents, shells et commandes de cette machine. Les agents redémarrent au prochain démarrage de LeapMux, mais un tour interrompu ne reprend pas. L’arrêt d’un `hub` ne met fin à aucun agent, car les agents s’exécutent sur les Workers. La page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) donne les détails.

Utilisez ces commandes plutôt que `systemctl`, `launchctl` ou les outils de gestion des services de Windows. Elles attendent que LeapMux soit prêt ou qu’il ait enregistré ses données. La [référence de `leapmux daemon`](/docs/reference/commands/daemon/) répertorie toutes les options.

Lorsque LeapMux démarre avec le système, un compte qui ne peut pas utiliser `sudo` peut tout de même exécuter `status`, `logs` et `stop`. À la place de `start` et de `restart`, redémarrez l’ordinateur avec un autre compte, par exemple avec `sudo reboot`.

## Vérifier l’état et les journaux {#check-status-and-logs}

```bash
leapmux daemon hub status
```

La première ligne affiche l’état, comme `Hub: Running` ou `Hub: Failed`. `Full log:` indique le fichier du démarrage actuel. Un script peut utiliser `status --json` et le [code de sortie](/docs/reference/cli-reference/) : `0` lorsque LeapMux est en cours d’exécution, `8` lorsqu’il est arrêté, et `1` lorsqu’il a échoué.

```bash
leapmux daemon hub logs -n 200
```

`logs` affiche les dernières lignes du démarrage actuel, 100 par défaut. Lorsque LeapMux n’est pas en cours d’exécution, la commande affiche celles du dernier démarrage. Les journaux plus anciens se trouvent dans `~/.local/state/leapmux/<mode>/logs/`, un par démarrage. LeapMux conserve les journaux du démarrage actuel et des dix démarrages précédents. Pour chacun d’eux, il conserve au maximum 12 Mio : un Hub qui s’exécute pendant des mois perd donc ses lignes les plus anciennes.

## Après un plantage {#after-a-crash}

LeapMux ne redémarre pas un service après un plantage ou un échec au démarrage. Le service reste arrêté jusqu’à la prochaine ouverture de session ou au prochain démarrage du système, ou jusqu’à ce que vous le démarriez. Par exemple, un Hub reste arrêté si son serveur PostgreSQL n’est pas prêt pendant le démarrage de la machine.

- Pour un Hub que d’autres personnes utilisent, faites vérifier [`/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints) par un outil de supervision, et démarrez vous-même le Hub lorsque la vérification échoue.
- Après une panne de courant ou un plantage, la base de données peut considérer l’ancien Hub comme étant en cours d’exécution pendant 30 secondes au maximum. Un démarrage pendant ce délai échoue avec `another Hub is already running`. Cela se produit aussi lorsque la machine redémarre en moins de 30 secondes. Attendez, puis exécutez `leapmux daemon hub start`.

Si vous avez besoin d’un redémarrage automatique, utilisez [un conteneur](/docs/self-hosting/containers/) avec une politique de redémarrage, ou votre propre superviseur. À cette fin, `leapmux daemon hub run` exécute LeapMux au premier plan, sans service.

## Modifier les paramètres d’un service {#change-the-settings-of-a-service}

Placez vos options dans le [fichier de configuration](/docs/self-hosting/configuration/), puis redémarrez :

```bash
leapmux daemon hub restart
```

Un service a aussi ses propres paramètres. LeapMux les enregistre au premier démarrage :

| Paramètre enregistré | Comment le modifier |
| --- | --- |
| Les options que vous avez passées à `start` ou à `restart`, comme `--listen` | Indiquez de nouveau l’option : `leapmux daemon hub restart --listen 127.0.0.1:4400`. Les autres options sont conservées. |
| Démarrage à l’ouverture de session ou avec le système | `leapmux daemon hub restart --startup=boot` |
| Le chemin du programme `leapmux` | Exécutez `stop`, `enable` et `start` avec l’autre programme. Après une mise à niveau, un redémarrage [suffit normalement](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path). |
| Le `PATH` de votre shell | Exécutez `stop`, `disable` et `start`. LeapMux oublie alors aussi les options. |

- Une option enregistrée l’emporte sur le fichier de configuration, y compris au prochain démarrage du système. Privilégiez le fichier de configuration, afin de retrouver toutes les options au même endroit.
- Toute nouvelle valeur de `--listen` remplace la liste enregistrée tout entière.
- LeapMux affiche chaque modification du service, et demande une confirmation avant de l’appliquer.

## Fournir des variables d’environnement au service {#give-the-service-environment-variables}

Un service ne voit aucune variable de votre shell, à l’exception de `PATH` et, si vous les avez définies, de `XDG_STATE_HOME` et `XDG_DATA_HOME`. Dans les deux cas suivants, vous n’avez besoin d’aucune autre variable :

- **Clés d’API pour les agents :** un Worker démarre les agents par l’intermédiaire de votre shell de connexion. Un agent voit donc les variables du profil de votre shell, comme `~/.zshrc` ou `~/.bashrc`.
- **Options de LeapMux :** utilisez le fichier de configuration, et non des variables `LEAPMUX_`.

Pour d’autres variables, comme celles d’un proxy réseau, créez un fichier YAML avec une chaîne pour chaque nom :

```yaml
# /home/alice/.config/leapmux/worker/environment.yaml
HTTPS_PROXY: "http://proxy.example.com:3128"
```

Indiquez une seule fois le chemin absolu du fichier. LeapMux enregistre ce chemin :

```bash
leapmux daemon worker restart --environment-file /home/alice/.config/leapmux/worker/environment.yaml
```

LeapMux lit le fichier à chaque démarrage : une modification ultérieure ne nécessite donc qu’un redémarrage. Si le fichier contient un secret, n’autorisez que votre compte à le lire.

- `--environment-file=` sans chemin retire le fichier du service.
- Si vous ajoutez `PATH` au fichier par la suite, indiquez de nouveau l’option. Sinon, le `PATH` enregistré continue de s’appliquer.
- Le fichier ne peut pas changer le compte. Il ne doit contenir ni `HOME`, ni `USER`, ni `LOGNAME`, ni `UID`, ni `EUID`, ni `SUDO_USER`, ni leurs équivalents Windows `USERNAME`, `USERPROFILE`, `HOMEDRIVE` et `HOMEPATH`.

## Utiliser les commandes dans un script {#use-the-commands-in-a-script}

Un script ne peut pas répondre aux questions de `start`. Donnez donc les réponses sous forme d’options :

```bash
leapmux daemon worker start --startup=boot --yes
```

- `--yes` confirme l’installation du service. Cette option ne peut pas fournir de mot de passe pour `sudo` ou pour le démarrage avec le système sous Windows. Une personne doit le saisir, par exemple via `ssh -t`.
- `--timeout` modifie le délai d’attente d’une commande. Par défaut, ce délai est de 1 minute pour `start`, de 3 minutes pour `stop`, de 4 minutes pour `restart` et de 3 secondes pour `status`. Passé ce délai, LeapMux peut encore poursuivre son démarrage ou son arrêt. Exécutez `status` avant de réessayer.
- Le système d’exploitation force l’arrêt de LeapMux lorsque celui-ci met plus de 3 minutes à s’arrêter.

## Déplacer le répertoire de données {#move-the-data-directory}

Vous pouvez déplacer une instance vers un autre chemin de la même machine, par exemple sur un disque plus grand. Pour une autre machine, [restaurez plutôt une sauvegarde](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub).

1. Arrêtez et supprimez le service :

   ```bash
   leapmux daemon hub stop
   leapmux daemon hub disable
   ```

2. Déplacez le répertoire. Votre compte doit être propriétaire du nouveau répertoire parent. Ne copiez pas les données : deux copies d’un Worker utiliseraient la même identité. Pour `solo` et `dev`, déplacez le répertoire complet, avec `hub/` et `worker/`.

   ```bash
   sudo install -d -m 0700 -o "$USER" /srv/leapmux
   mv ~/.local/share/leapmux/hub /srv/leapmux/hub
   ```

3. Écrivez le nouveau chemin dans le fichier de configuration, ici `~/.config/leapmux/hub/hub.yaml` :

   ```yaml
   data_dir: /srv/leapmux/hub
   ```

4. Démarrez le service. La commande pose de nouveau ses questions, car les paramètres enregistrés sont liés à l’ancien chemin :

   ```bash
   leapmux daemon hub start
   ```

Les journaux ne sont pas déplacés. Pour un Worker, les clés enregistrées de vos autres Workers ne le sont pas non plus : il fait donc confiance à la prochaine clé que chacun d’eux présente. Pour conserver les anciennes clés, notez le répertoire situé au-dessus de `logs/` sur la ligne `Full log:`, avant et après le déplacement. Arrêtez le Worker, copiez le fichier `cross-worker-pins.json` de l’ancien répertoire vers le nouveau, puis redémarrez le Worker.

## Exécuter plusieurs instances {#run-several-instances}

Le répertoire de données identifie une instance. Pour exécuter deux Hubs sur une même machine, attribuez à chacun son propre fichier de configuration, avec ses propres valeurs `data_dir` et `listen`. Indiquez ensuite le même `--config` à chaque commande :

```bash
leapmux daemon hub start --config ~/.config/leapmux/hub/test.yaml
leapmux daemon hub status --config ~/.config/leapmux/hub/test.yaml
```

## Noms des services {#names-of-the-services}

Ces noms ne servent qu’à trouver un service dans les outils de votre système d’exploitation. `<id>` comporte 16 caractères, et `start` affiche le nom complet après `Definition:`.

| Système | Démarrage à l’ouverture de session | Démarrage avec le système |
| --- | --- | --- |
| macOS (launchd) | `com.leapmux.<mode>.<id>` dans `~/Library/LaunchAgents/` | Le même nom dans `/Library/LaunchDaemons/` |
| Linux (systemd) | `leapmux-<mode>-<id>.service` dans `~/.config/systemd/user/` | Le même nom dans `/etc/systemd/system/` |
| Windows | La tâche planifiée `leapmux-<mode>-<id>` | Le service Windows `leapmux-<mode>-<id>` |

## En cas de problème {#if-something-goes-wrong}

Exécutez d’abord `leapmux daemon <mode> status`. Cette commande affiche la cause du dernier échec. La page [Résoudre les problèmes de services et de conteneurs](/docs/troubleshooting/services-and-containers/) explique les messages.

## Pages associées {#related}

- [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/) : installer une nouvelle version, sauvegarder les données ou supprimer LeapMux.
- [Vos machines (Workers)](/docs/machines/workers/) : arrêter ou redémarrer un Worker depuis l’application.
