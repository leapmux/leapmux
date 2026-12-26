---
title: "Ajouter une machine via SSH"
description: "Exécutez des agents et des terminaux sur une machine Linux ou un Mac accessible avec ssh. LeapMux s’y copie automatiquement, sans installation préalable."
type: docs
weight: 3
source_blob: 6a61665159b802cc2b7229b8beb7938cf0502cb6
---

Connectez une machine accessible avec `ssh`, et exécutez-y des agents et des terminaux. Vous n’avez pas besoin d’y installer LeapMux au préalable, car LeapMux se copie automatiquement sur la machine.

LeapMux utilise la commande `ssh`, le fichier `~/.ssh/config` et les clés SSH de votre propre ordinateur. Les agents, les terminaux, les fichiers et les worktrees Git fonctionnent ensuite sur la machine comme sur votre propre ordinateur. Les agents continuent de s’y exécuter pendant que votre ordinateur est en veille.

{{< video-clip src="remote-workers-ssh" alt="Démonstration animée : un Worker existant avec connexion sortante dans la barre latérale, l’ouverture de Connect SSH Host, le choix d’une machine Linux dans la configuration SSH, la vérification de son empreinte SHA-256, le téléversement de LeapMux et le démarrage d’un Worker sur cette machine, puis l’ouverture d’un terminal qui y exécute uname et git status" caption="Choisissez une machine dans votre configuration SSH, vérifiez sa clé et ouvrez-y un terminal." >}}

## Avant de commencer {#before-you-start}

- LeapMux s’exécute sur votre ordinateur, avec LeapMux Desktop en mode Solo ou avec `leapmux up`. Pour une autre installation, consultez la section [Choisir la machine qui exécute ssh](#choose-the-machine-that-runs-ssh).
- `ssh <machine>` fonctionne dans un terminal de votre ordinateur. Un hôte de rebond défini dans votre `~/.ssh/config` fonctionne aussi.
- La machine fonctionne sous Linux (`amd64` ou `arm64`), ou sous macOS sur Apple Silicon. Pour Windows, ou pour une machine à laquelle vous ne pouvez pas accéder avec `ssh`, consultez la page [Ajouter une machine sans accès SSH](/docs/machines/outbound-worker/).
- Votre agent de programmation, par exemple `claude` ou `codex`, est installé sur la machine, et vous l’y avez déjà connecté à votre compte.

## Connecter la machine {#connect-the-machine}

{{% steps %}}

### Ouvrir le formulaire {#open-the-form}

Dans la section **Workers** de la barre latérale gauche, cliquez sur `>_` (**Connect SSH Host**).

### Choisir la machine {#choose-the-machine}

Cliquez sur un nom sous **From ~/.ssh/config**. Si la machine ne figure pas dans la liste, saisissez son nom ou son adresse dans **SSH host**, par exemple `gpu-box`, `alice@10.0.0.42` ou `alice@10.0.0.42:2222`.

### Tester la connexion {#test-the-connection}

Cliquez sur **Test Connection**. LeapMux affiche le système d’exploitation de la machine et les agents de programmation qu’il a trouvés.

{{< screenshot src="ssh-host-dialog" alt="La boîte de dialogue Connect SSH Host avec deux machines de la configuration SSH, la machine ml-train sélectionnée et un résultat de test vert qui indique linux amd64 et les agents détectés agy, claude et codex" caption="Le test affiche le système d’exploitation et les agents que LeapMux a trouvés." >}}

### Vérifier la clé de la machine {#check-the-key-of-the-machine}

Si votre ordinateur ne s’est jamais connecté à cette machine, **Verify SSH Host Key** s’ouvre. Comparez l’empreinte avec celle que fournit l’administrateur de votre serveur ou votre console cloud. Si elles sont identiques, cliquez sur **Trust & Test**. Si elles diffèrent, cliquez sur **Cancel**, car un autre serveur peut répondre à la place du vôtre. LeapMux ajoute les clés approuvées au fichier `known_hosts` de votre ordinateur.

### Établir la connexion {#connect}

Cliquez sur **Save & Connect**. LeapMux peut d’abord vous demander de [prouver votre identité](/docs/security/authentication/#why-leapmux-asks-for-your-password-again). Il copie ensuite son programme sur la machine et le démarre. La machine apparaît dans **Workers** avec un point vert et un badge **SSH**.

### Ouvrir un agent sur cette machine {#open-an-agent-there}

Démarrez un nouvel agent ou un nouveau terminal. Dans le lanceur, cliquez sur le bouton qui affiche le nom d’une machine, puis choisissez la nouvelle machine dans le menu **Worker**. Choisissez ensuite un dossier sur cette machine.

{{% /steps %}}

**Save** enregistre la machine sans la connecter. Elle apparaît alors dans **Workers**, où un clic la connecte.

## Mots de passe, phrases secrètes et clés de sécurité {#passwords-passphrases-and-security-keys}

Lorsque SSH a besoin d’un mot de passe, d’une phrase secrète, d’un code à usage unique ou d’un appui sur une clé de sécurité, LeapMux Desktop vous le demande. OpenSSH 8.5 ou une version ultérieure doit être installé sur votre ordinateur. Vous choisissez combien de temps LeapMux conserve un mot de passe ou une phrase secrète :

- **Use once :** LeapMux l’oublie immédiatement.
- **Until LeapMux quits** pour une phrase secrète, ou **This session** pour un mot de passe : LeapMux conserve ce secret en mémoire. Par défaut, il l’oublie au bout de 12 heures, ou après 4 heures sans utilisation.
- **Le trousseau de mots de passe de votre système d’exploitation**, par exemple le trousseau de macOS (Keychain) : LeapMux y conserve ce secret jusqu’à ce que vous le supprimiez. Pour supprimer un mot de passe, choisissez **Forget Saved Password** dans le menu de la machine. Cette action ne supprime pas les phrases secrètes enregistrées. Pour en supprimer une, ouvrez le trousseau de mots de passe et retirez l’entrée de `LeapMux SSH Credentials` dont le compte commence par `key-v1`.

LeapMux ne propose jamais d’enregistrer un code à usage unique ou un code PIN. Pour modifier ces deux durées, ou pour désactiver les demandes, ouvrez [**Preferences → Desktop → Interactive SSH authentication**](/docs/preferences/settings/#choose-how-long-leapmux-keeps-an-ssh-key-unlocked).

Avec `leapmux up` et avec la commande `leapmux`, LeapMux ne demande jamais rien. Vous avez alors besoin d’une clé qui ne déclenche aucune demande, par exemple grâce à `ssh-agent`. Cette commande doit réussir sur l’ordinateur qui exécute `ssh` :

```bash
ssh -o BatchMode=yes <machine> true
```

LeapMux utilise aussi l’agent SSH de votre système ou de votre gestionnaire de mots de passe. La page [Modèle de confiance](/docs/security/trust-model/) explique comment LeapMux protège ces secrets.

## Reconnecter la machine {#reconnect}

Après une mise en veille ou une panne de réseau, LeapMux se reconnecte de lui-même. Il attend plus longtemps après chaque échec, mais jamais beaucoup plus d’une minute. Pour réessayer immédiatement, cliquez sur **Retry Now** ou **Reconnect** sous le nom de la machine.

- **Sign-in required :** une tentative automatique ne demande jamais de mot de passe. Cliquez sur **Sign In**.
- **La machine a redémarré :** LeapMux se reconnecte et y démarre son programme. Les agents redémarrent et conservent leurs conversations, mais [un tour que le redémarrage a interrompu ne reprend pas](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop). Si la machine conserve un point vert mais ne répond pas, choisissez **Reconnect SSH** dans son menu.
- **LeapMux a redémarré sur votre ordinateur :** cliquez sur **Reconnect**. Pour connecter la machine après chaque démarrage de LeapMux, activez **Auto-connect when LeapMux starts** dans ses [options avancées](/docs/machines/ssh-options/#advanced-options).

## Déconnecter, arrêter ou supprimer {#disconnect-stop-or-remove}

Choisissez l’action dans le menu de la machine :

| Action | Agents et terminaux de la machine | La machine dans LeapMux |
| --- | --- | --- |
| **Disconnect SSH** | Continuent de s’exécuter | Reste présente, mais hors ligne. Avec le [transport **Direct**](/docs/machines/ssh-options/#transport), elle reste en ligne. |
| **Restart Worker…** | S’arrêtent, et les agents redémarrent | Reste présente |
| **Stop Worker…** | S’arrêtent | Reste présente. LeapMux ne se reconnecte que lorsque vous le demandez. |
| **Remove SSH Host…** | S’arrêtent | Disparaît |

{{< callout type="warning" >}}
**Remove SSH Host…** met fin aux agents et aux terminaux d’une machine connectée. Pour les conserver, décochez **Deregister linked LeapMux Worker** dans la boîte de dialogue. Si la machine n’est pas connectée, ses agents continuent de s’exécuter sans que vous puissiez les voir. Cochez **Stop remote Worker daemon** pour y mettre fin.

S’il s’agit de votre seule machine, sa suppression entraîne aussi la perte [des titres de vos espaces de travail et de la mémoire partagée](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles).
{{< /callout >}}

## Mettre à jour LeapMux sur la machine {#update-leapmux-on-the-machine}

LeapMux affiche **Update available** lorsqu’il peut installer une version plus récente sur la machine. La mise à jour met fin aux agents et aux shells de la machine, puis les agents redémarrent.

1. Cliquez sur **Update** sous le nom de la machine.
2. Laissez **Refresh remote LeapMux binary before restarting** coché.
3. Comparez les versions, puis cliquez sur **Update & Restart**. Lorsqu’un travail est en cours, le bouton affiche **Stop Work, Update and Restart**.

Si le bouton affiche **Downgrade & Restart**, vous vous apprêtez à installer une version plus ancienne que celle qui se trouve actuellement sur la machine. Pour certaines versions de développement, LeapMux ne peut pas déterminer quelle version est la plus ancienne. La boîte de dialogue vous en avertit alors.

## Choisir la machine qui exécute `ssh` {#choose-the-machine-that-runs-ssh}

Un navigateur web ne peut pas exécuter `ssh`, et le Hub ne l’exécute jamais. Un Worker l’exécute pour vous. LeapMux appelle ce Worker la passerelle SSH. La passerelle a besoin des clés SSH, et elle doit être en ligne pendant que vous utilisez la machine distante.

| Votre utilisation de LeapMux | Ce qui exécute `ssh` |
| --- | --- |
| LeapMux Desktop en mode Solo, ou `leapmux up` | Votre ordinateur. Vous n’avez rien à faire. |
| LeapMux Desktop, connecté à un Hub sur une autre machine | Votre ordinateur, une fois que vous avez cliqué sur **Run Local Worker on This Device** dans **Connect SSH Host** |
| Un navigateur web, connecté à un Hub sur une autre machine | [Un autre Worker](/docs/machines/outbound-worker/) qui possède vos clés SSH |

Si plusieurs Workers peuvent exécuter `ssh`, choisissez-en un dans **Connect via Worker**. La liste **Workers** affiche alors `via <gateway>` sous chaque machine SSH.

Si vous n’avez aucun autre Worker, utilisez la commande `leapmux` sur votre ordinateur. La machine reste connectée jusqu’à ce que vous appuyiez sur `Ctrl+C` :

```bash
leapmux auth login --hub https://hub.example.com
leapmux ssh bridge <host>
```

## Depuis la ligne de commande {#from-the-command-line}

Ces commandes effectuent les mêmes opérations. Exécutez-les dans un terminal en dehors de LeapMux. Dans un onglet de LeapMux, seules les commandes `leapmux ssh list` et `leapmux ssh get` fonctionnent.

```bash
leapmux ssh config list
leapmux ssh test gpu-box
leapmux ssh connect gpu-box --auto-connect
leapmux ssh list
leapmux ssh disconnect gpu-box
```

Pour exécuter une seule commande sur la machine, ajoutez `--ssh <host>` à cette commande. Consultez la page [Exécuter des commandes sur une autre machine](/docs/cli/remote-commands/).

## En cas de problème {#if-something-goes-wrong}

### SSH host key changed (la clé d’hôte SSH a changé) {#ssh-host-key-changed}

La machine présente une autre clé qu’auparavant. Quelqu’un a réinstallé le serveur, ou un autre serveur répond à sa place. LeapMux refuse la connexion, et aucun bouton ne permet d’ignorer ce contrôle.

1. Comparez l’empreinte affichée sous **Presented** avec celle que fournit l’administrateur de votre serveur ou votre console cloud.
2. Si elles sont identiques, exécutez la commande `ssh-keygen -R` indiquée dans la boîte de dialogue, sur l’ordinateur qui exécute `ssh`.
3. Connectez de nouveau la machine et vérifiez la nouvelle clé.

### Le bouton qui permet d’approuver la clé est désactivé {#the-button-to-trust-the-key-is-disabled}

Le bouton affiche **Trust & Test** ou **Trust & Connect**. Il est désactivé lorsque la clé de l’hôte de rebond est inconnue, car LeapMux ne peut ajouter que la clé de la dernière machine. Exécutez une fois `ssh <jump-host>` dans un terminal de l’ordinateur qui exécute `ssh`, et acceptez-y la clé.

### La machine ne peut pas exécuter le programme {#the-machine-cannot-run-the-program}

Certaines machines bloquent les programmes du dossier personnel avec l’option de montage `noexec`. Choisissez un autre dossier dans **Remote dir**, parmi les [options avancées](/docs/machines/ssh-options/#advanced-options). Vous pouvez aussi installer vous-même `leapmux` sur la machine, puis choisir **Existing** comme [source du programme](/docs/machines/ssh-options/#binary-source) avant la première connexion.

### Reset SSH Worker registration? (réinitialiser l’enregistrement du Worker SSH) {#reset-ssh-worker-registration}

LeapMux a pu joindre la machine, mais le Hub ne la connaît plus. Cela se produit, par exemple, après la restauration du Hub à partir d’une ancienne sauvegarde.

Une réinitialisation met fin aux agents et aux shells de la machine, supprime son ancien enregistrement, puis enregistre de nouveau la machine. Vérifiez d’abord que la boîte de dialogue affiche la bonne machine et que vous utilisez le bon Hub. Cliquez ensuite sur **Reset Registration**, puis confirmez. En cas de doute, cliquez sur **Cancel**.

Pour d’autres erreurs, consultez la page [Résoudre les problèmes de machines et de réseau](/docs/troubleshooting/workers-and-network/).

## Pages associées {#related}

- [Options SSH et clés d’hôte](/docs/machines/ssh-options/) : un autre port, une autre clé ou un autre dossier, et la façon dont la machine accède à LeapMux.
- [Vos machines (Workers)](/docs/machines/workers/) : la signification des points et du menu d’une machine.
- [Accéder à un service d’une autre machine](/docs/machines/tunnels/) : ouvrez une base de données ou un serveur de développement de cette machine.
- [Commandes pour SSH](/docs/reference/commands/workers-and-events/#leapmux-ssh) : toutes les options de `leapmux ssh`.
