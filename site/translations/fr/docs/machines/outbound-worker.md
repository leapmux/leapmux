---
title: "Ajouter une machine sans accès SSH"
description: "Exécutez des agents sur une machine derrière un pare-feu, sous Windows ou toujours en service : enregistrez-la auprès de votre Hub, puis démarrez-y LeapMux."
type: docs
weight: 5
source_blob: 33109230b5b24f4e5ce2c64132cc4b5665a398ac
---

Ajoutez une machine à laquelle vous ne pouvez pas accéder avec `ssh`, par exemple un poste de travail au bureau ou un ordinateur Windows. Vous installez LeapMux sur la machine, qui se connecte d’elle-même à votre Hub. Vous n’y ouvrez aucun port.

Utilisez aussi cette méthode pour un serveur qui doit rester accessible lorsque votre propre ordinateur est éteint. Si vous pouvez accéder à la machine avec `ssh`, [l’ajouter via SSH](/docs/machines/ssh-hosts/) demande moins de travail.

```mermaid
flowchart LR
  You["Votre ordinateur ou votre téléphone"]
  Hub["Votre Hub"]
  Machine["La nouvelle machine"]

  You -->|"HTTPS"| Hub
  Machine -->|"HTTPS"| Hub
```

Les deux côtés se connectent au Hub, et le Hub transmet entre eux le trafic chiffré. La machine appartient au compte LeapMux qui l’ajoute. Aucun autre utilisateur ne peut s’en servir, pas même un administrateur : chaque personne ajoute donc ses propres machines.

## Avant de commencer {#before-you-start}

- **Un Hub auquel la machine peut accéder.** Il s’agit de l’un des deux cas suivants :
  - **Un Hub sur un serveur,** où vous avez un compte. Vous pouvez alors utiliser la nouvelle machine même lorsque votre propre ordinateur est éteint. La page [Héberger un Hub sur votre serveur](/docs/guides/host-a-hub/) indique comment en mettre un en place.
  - **LeapMux sur votre propre ordinateur,** en mode Solo. [Ajoutez d’abord une adresse réseau](/docs/machines/phone-and-other-devices/) à laquelle la nouvelle machine peut accéder. Vous ne pouvez utiliser la nouvelle machine que lorsque LeapMux s’exécute sur votre ordinateur.
- **La commande `leapmux`** sur la nouvelle machine. Consultez la page [Installer LeapMux](/docs/getting-started/installation/). Le script d’installation vous invite à exécuter `leapmux up`. Ne le faites pas sur cette machine, car cette commande y démarre un second LeapMux.
- **Votre agent de programmation** sur la nouvelle machine, par exemple `claude` ou `codex`. Vous y avez déjà connecté cet agent à votre compte.
- **Un compte du système d’exploitation qui n’est pas `root`,** et qui ne peut pas utiliser `sudo` sans mot de passe. Un agent peut faire tout ce que ce compte peut faire. La section [Ce à quoi un agent peut accéder](/docs/security/trust-model/#what-an-agent-can-reach) indique comment vérifier le compte.

Vérifiez depuis la nouvelle machine que le Hub répond. Indiquez l’adresse de votre propre Hub. Sous Windows, écrivez `curl.exe` à la place de `curl` :

```bash
curl -sI https://hub.example.com/
```

## Ajouter la machine {#add-the-machine}

{{% steps %}}

### Obtenir les commandes {#get-the-commands}

Dans LeapMux, cliquez sur **+** dans la section **Workers** de la barre latérale gauche. **Register Worker** s’ouvre. Saisissez un nom dans **Worker name**, par exemple `gpu-box`. Pour Windows, choisissez **PowerShell**.

{{< screenshot src="register-worker-dialog" alt="La boîte de dialogue Register Worker avec un champ pour le nom du Worker, un choix entre POSIX et PowerShell, une commande pour enregistrer la machine, un champ pour le code que cette commande affiche et une commande pour démarrer le Worker" caption="La boîte de dialogue affiche les trois étapes pour la nouvelle machine." >}}

La première commande ne contient aucun secret : vous pouvez donc la transmettre à la machine par n’importe quel moyen.

### Exécuter la commande sur la machine {#run-the-command-on-the-machine}

Copiez la première commande et exécutez-la sur la nouvelle machine. Pour PowerShell, la commande est plus longue. Pour les autres shells, elle ressemble à ceci :

```bash
leapmux daemon worker register --hub 'https://hub.example.com' --name 'gpu-box'
```

En mode Solo, vérifiez l’adresse qui suit `--hub`. Si elle contient `127.0.0.1` ou `localhost`, remplacez-la par l’adresse réseau de votre ordinateur, par exemple `http://192.168.1.20:4327`.

La commande affiche une adresse et un code de six caractères, puis elle attend. Si elle ne parvient pas à joindre le Hub, elle réessaie pendant cinq minutes au maximum.

### Approuver le code {#approve-the-code}

Saisissez le code dans la boîte de dialogue, ou ouvrez l’adresse dans un navigateur où vous êtes connecté à votre compte. LeapMux affiche l’adresse IP de la machine et l’heure de la demande. Vérifiez que ces informations correspondent à votre machine, puis cliquez sur **Approve**. LeapMux peut d’abord vous demander de [prouver votre identité](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).

{{< callout type="warning" >}}
N’approuvez que les commandes que vous avez exécutées vous-même. N’approuvez jamais un code qu’une autre personne vous a envoyé. La machine devient votre Worker, et elle peut accéder à vos espaces de travail et à vos autres machines.
{{< /callout >}}

La commande affiche ensuite `Approved by` avec votre nom d’utilisateur, puis `Worker registered.` Si elle affiche un autre nom d’utilisateur, le Worker appartient désormais à cette personne. Exécutez `leapmux daemon worker deregister` sur la machine, et ne démarrez pas le Worker.

Le code est valable {{< duration registration-code-ttl >}}. Lorsque le Hub peut envoyer des e-mails et que votre adresse est vérifiée, il vous en envoie aussi un pour chaque nouveau Worker.

### Démarrer LeapMux sur la machine {#start-leapmux-on-the-machine}

Exécutez la seconde commande sur la machine :

```bash
leapmux daemon worker start
```

La commande pose deux questions :

1. **Quand démarrer LeapMux :** appuyez sur `Enter` pour accepter la réponse proposée. Sur un ordinateur personnel, LeapMux démarre alors lorsque vous ouvrez une session. Sur un serveur Linux sans bureau graphique, il démarre avec la machine et s’exécute même si personne n’a ouvert de session. Si vous voulez obtenir ce comportement sur une autre machine, saisissez `2`.
2. **Installer ou non le service :** saisissez `y`. `Enter` seul ne modifie rien.

Sous Windows, la commande demande ensuite le mot de passe de votre compte. Sous macOS et Linux, `sudo` peut demander votre mot de passe si LeapMux doit démarrer avec la machine.

{{< callout type="warning" >}}
Ne placez pas `sudo` devant la commande. LeapMux et tous ses agents s’exécuteraient alors en tant que `root`.
{{< /callout >}}

### Vérifier que la machine est en ligne {#check-that-it-is-online}

La boîte de dialogue de LeapMux affiche maintenant « gpu-box is online ». Cliquez sur **Close**. La machine affiche un point vert dans **Workers**.

### Ouvrir un agent sur cette machine {#open-an-agent-there}

Démarrez un nouvel agent. Dans le lanceur, cliquez sur le bouton qui affiche le nom d’une machine, puis choisissez la nouvelle machine dans le menu **Worker**. Choisissez ensuite un dossier sur cette machine, saisissez un message et cliquez sur **Send**.

{{% /steps %}}

La machine se reconnecte d’elle-même après une panne de réseau ou un redémarrage.

Une nouvelle machine reçoit [les titres de vos espaces de travail et la mémoire partagée](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles) d’une autre de vos machines. Gardez une autre machine en ligne jusqu’à ce que **Preferences → Memory** affiche **Up to date** pour la nouvelle machine.

## Depuis la ligne de commande {#from-the-command-line}

Vous n’avez pas besoin de la boîte de dialogue. Exécutez les deux commandes des étapes ci-dessus sur la nouvelle machine, et ouvrez l’adresse que la première affiche.

Vérifiez ensuite la connexion depuis votre propre ordinateur et démarrez un agent. Remplacez le dossier par un dépôt de la nouvelle machine. Si vous avez plusieurs espaces de travail, ajoutez `--workspace <title>`. En mode Solo, omettez la première commande :

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:gpu-box
leapmux agent open --worker name:gpu-box --provider claude --dir /home/dev/my-project \
  --worktree fix-login --message "Find out why the login test fails, and fix it."
```

Pour préparer un grand nombre de machines sans avoir à approuver chacune d’elles, consultez la section [Enregistrer un Worker à l’aide d’un script](/docs/self-hosting/managing-workers/#register-from-a-script).

## En cas de problème {#if-something-goes-wrong}

### Lorsque l’enregistrement échoue {#when-registration-fails}

Si la première commande s’est arrêtée avant d’afficher un résultat, par exemple après `Ctrl+C` ou une panne de réseau, exécutez-la de nouveau. Si le Hub a déjà enregistré la machine, LeapMux termine cet enregistrement. Sinon, il affiche un nouveau code.

| Texte du message | Cause | Que faire |
| --- | --- | --- |
| « no machine waits with this code » (dans la boîte de dialogue) | Le code contient une faute de frappe, ou il a expiré. | Vérifiez le code, ou exécutez de nouveau la commande. |
| « A machine at an unknown address asked » (dans la boîte de dialogue) | Le Hub se trouve derrière un proxy inverse et ne parvient pas à lire l’adresse de la machine. | Vérifiez que la demande est arrivée au moment où vous avez exécuté votre commande, et n’approuvez que les commandes que vous avez exécutées vous-même. L’administrateur peut corriger [les en-têtes du proxy](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers). |
| « This LeapMux Hub has no owner yet » | Le Hub n’a pas encore d’administrateur ou, en mode Solo, pas encore de mot de passe. Jusque-là, il ne répond qu’aux adresses indiquées dans le message. | Effectuez l’une des actions indiquées dans le message, puis exécutez de nouveau la commande. |
| « nobody approved the registration before its code expired » | Le code n’est valable que {{< duration registration-code-ttl >}}. | Exécutez de nouveau la commande et approuvez le nouveau code. |
| « registration key invalid or already consumed » | Une clé d’enregistrement, que seuls les scripts utilisent, ne fonctionne qu’une fois et reste valable {{< duration registration-key-ttl >}}. | Créez une nouvelle clé et exécutez la commande avec celle-ci. |
| « a pending registration for Hub … exists » | Une tentative antérieure auprès d’un autre Hub ne s’est pas terminée. | Pour l’abandonner, supprimez le fichier indiqué dans le message et exécutez de nouveau la commande. Pour la terminer, exécutez la commande avec l’adresse de l’autre Hub. |
| « this worker is already registered » | La machine est déjà enregistrée. | Démarrez LeapMux sur la machine, ou [enregistrez-la de nouveau](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub). |
| « this account already has … workers registered » | Vous avez atteint la limite de votre Hub. | [Supprimez une ancienne machine](/docs/machines/workers/#remove-a-machine), ou demandez à l’administrateur d’augmenter [la limite](/docs/self-hosting/configuration/#limits-for-each-user). |

### Lorsque la machine ne démarre pas ou reste hors ligne {#when-the-machine-does-not-start-or-stays-offline}

- **La commande de démarrage refuse le démarrage à l’ouverture de session sous Linux :** ce type de démarrage exige une session de bureau active. Exécutez de nouveau la commande et choisissez `2`.
- **La commande de démarrage affiche « the Worker is unregistered » :** vous avez enregistré la machine avec un autre compte, ou avec `sudo`. Consultez la section [Le Worker n’est pas enregistré](/docs/troubleshooting/workers-and-network/#the-worker-is-unregistered).
- **La machine reste hors ligne :** exécutez-y `leapmux daemon worker status` et suivez [les vérifications pour une machine hors ligne](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline).

## Pages associées {#related}

- [Vos machines (Workers)](/docs/machines/workers/) : l’état de chaque machine, et comment l’arrêter, la redémarrer ou la supprimer.
- [Gérer les Workers](/docs/self-hosting/managing-workers/) : les fichiers présents sur la machine, et comment la rattacher à un autre Hub.
- [Exécuter en tant que service](/docs/self-hosting/services/) : démarrage, état et journaux sur la machine.
- [Accéder à un service d’une autre machine](/docs/machines/tunnels/) : ouvrez une base de données ou un serveur de développement de cette machine.
