---
title: "Résoudre les problèmes de machines et de réseau"
description: "Machine hors ligne, Worker impossible à enregistrer, connexion SSH qui échoue ou Hub qui ne fonctionne pas derrière un proxy inverse : trouvez la solution."
type: docs
weight: 3
source_blob: 1d51752091f28ba7c8454146abee1de3d23904e3
---

Utilisez cette page lorsque LeapMux ne parvient pas à joindre l’une de vos machines, ou lorsqu’un Hub ne fonctionne pas derrière un proxy inverse. Chaque section commence par ce que vous voyez.

De nombreuses vérifications ne sont possibles que sur un ordinateur précis : chacune indique donc où l’effectuer. Un Worker est le programme LeapMux de la machine qui exécute vos agents. Un Hub est le serveur qui vous relie à vos Workers.

## Une machine apparaît hors ligne {#a-machine-shows-offline}

La machine est signalée par un point rouge dans la section **Workers**, ou le lanceur ne la propose pas. Son Worker n’est pas connecté au Hub.

Le Worker réessaie de lui-même, au moins toutes les quatre minutes. Ne le redémarrez pas maintenant, car ses agents travaillent peut-être encore, et un redémarrage les arrête. Effectuez ces vérifications dans l’ordre :

1. **Sur votre ordinateur :** cliquez sur **Refresh Status** sous le nom de la machine. Si vous disposez de la ligne de commande, exécutez `leapmux worker list`. Si le point devient vert, ou si la colonne `ONLINE` indique `true`, la machine fonctionne correctement.
2. **Devant la machine :** vérifiez qu’elle est allumée, sortie de veille et connectée au réseau.
3. **Sur la machine :** exécutez `leapmux daemon worker status` et lisez ces lignes :
   - `Registration: Unregistered` : consultez la section [Le Worker n’est pas enregistré](#the-worker-is-unregistered).
   - `Worker: Stopped` ou `Worker: Failed` : exécutez `leapmux daemon worker start`.
   - `Hub:` indique une adresse incorrecte : [enregistrez de nouveau le Worker](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub) avec la bonne adresse.
   - `Connection: Disconnected` : lisez `Last error`, puis passez à la vérification suivante.
4. **Sur la machine :** ouvrez l’adresse du Hub, par exemple avec `curl -sI https://hub.example.com/`. Si vous n’obtenez aucune réponse, un pare-feu, un proxy ou le DNS de la machine bloque l’accès, ou le Hub n’est pas en cours d’exécution. La machine a besoin de connexions sortantes vers le port du Hub, mais n’a besoin d’aucune connexion entrante.
5. **Sur la machine :** exécutez `leapmux daemon worker logs -n 100` et cherchez le dernier message dans ce tableau.

| Contenu du journal | Cause | Que faire |
| --- | --- | --- |
| `connection refused`, `no such host` ou un délai d’attente dépassé | La machine ne parvient pas à joindre le Hub. | Effectuez la vérification 4. Si le Hub n’écoute que sur `127.0.0.1`, les autres machines ont besoin de son [adresse de proxy](/docs/self-hosting/reverse-proxy/). |
| `no such host` ou un délai d’attente dépassé, sous Linux, lorsque l’adresse du Hub se termine par `.local` | Sous Linux, la commande `leapmux` cherche les noms uniquement dans `/etc/hosts` et dans le DNS. Un nom en `.local` provient généralement de mDNS, le système de noms du réseau local. La commande n’utilise pas mDNS. | Ajoutez l’adresse IP et le nom du Hub à `/etc/hosts` sur la machine, par exemple `192.168.1.20 nas.local`. |
| `x509: certificate …` | La machine ne fait pas confiance au certificat du Hub. | Utilisez un certificat public, ou ajoutez votre propre autorité de certification au système de la machine. |
| `HTTP 401` ou `HTTP 403` | Le Hub ne connaît pas le Worker, ou un proxy le refuse. | Consultez la section [HTTP 401 ou HTTP 403](#http-401-or-http-403). |
| `HTTP 426 Upgrade Required` | Le proxy ne transmet pas les connexions WebSocket. | Configurez-le pour qu’il les transmette sous `/ws/`. Consultez la page [Proxy inverse](/docs/self-hosting/reverse-proxy/#what-the-proxy-must-do). |
| `disconnected from hub, reconnecting...` à plusieurs reprises, toujours après la même durée | Le proxy ferme trop tôt les connexions inactives. | Réglez son délai d’expiration sur une minute ou plus. |
| `the hub refused this worker's public keys` | Le Hub possède d’autres clés pour ce Worker. | Consultez la section [Le Hub a refusé les clés d’un Worker](#the-hub-refused-the-keys-of-a-worker). |
| `the hub reports that this worker was deleted` | Quelqu’un a supprimé le Worker. | [Enregistrez-le de nouveau](/docs/machines/outbound-worker/). |

Si le journal n’affiche aucune nouvelle tentative depuis plus de quatre minutes, redémarrez le Worker avec `leapmux daemon worker restart`. Cette commande arrête les agents et les shells du Worker, puis les agents redémarrent d’eux-mêmes.

Les vérifications sur la machine diffèrent pour deux types de machines :

- **Une machine à laquelle LeapMux se connecte via SSH :** consultez la section [Une machine ne se connecte pas via SSH](#a-machine-does-not-connect-over-ssh).
- **Un Worker dans un conteneur :** exécutez `docker logs <container>` à la place de `leapmux daemon worker logs`.

### HTTP 401 ou HTTP 403 {#http-401-or-http-403}

Le Worker conserve son enregistrement et réessaie. Déterminez d’abord qui refuse le Worker.

- **Un proxy le refuse :** c’est la raison habituelle d’une erreur 403. Le proxy demande une authentification sur `/ws/worker`. Désactivez cette authentification pour `/ws/`, car le Worker envoie son propre jeton au Hub.
- **Le Hub ne connaît pas le jeton :** après cinq refus avec une erreur 401, le journal l’indique. Ce refus a l’une de ces causes :
  - Le Worker appartient à un autre Hub.
  - Quelqu’un a supprimé le Worker il y a plus de sept jours.
  - La base de données du Hub a été restaurée à partir d’une sauvegarde plus ancienne.
  - Un administrateur a modifié le pepper des jetons ou remplacé `encryption.key`. Ce changement concerne tous les Workers du Hub.

Si le Hub ne connaît plus le jeton, enregistrez de nouveau le Worker :

1. **Dans l’application :** si la liste **Workers** affiche encore la machine, choisissez **Deregister…** dans son menu.
2. **Sur la machine :** exécutez `leapmux daemon worker stop`.
3. **Sur la machine :** supprimez `credentials.json` dans le répertoire de données, `~/.local/share/leapmux/worker` par défaut.
4. [Enregistrez de nouveau la machine](/docs/machines/outbound-worker/).

Ne supprimez pas `worker.db`. Ce fichier contient les titres de vos espaces de travail et la mémoire partagée. Si LeapMux vous demande, à l’étape 1, d’accepter la suppression de l’unique copie, acceptez-la : une fois enregistrée de nouveau, la machine restitue sa copie.

### Le Worker n’est pas enregistré {#the-worker-is-unregistered}

`start` ou `run` affiche « the Worker is unregistered ». La machine ne possède aucun enregistrement dans le répertoire de données que la commande utilise.

- Si vous n’avez jamais enregistré la machine, [enregistrez-la](/docs/machines/outbound-worker/).
- Si vous avez utilisé `--data-dir` ou `--config` avec `register`, ajoutez maintenant la même option.
- Si vous avez exécuté `register` avec un autre compte, par exemple avec `sudo`, utilisez ce compte, ou enregistrez de nouveau la machine avec le bon compte.

### Le Hub a refusé les clés d’un Worker {#the-hub-refused-the-keys-of-a-worker}

Le Hub mémorise les clés d’un Worker lors de son enregistrement. Si les clés contenues dans le fichier `credentials.json` du Worker changent par la suite, le Hub refuse le Worker, et celui-ci s’arrête.

- **Un Worker que vous avez enregistré :** [enregistrez-le de nouveau](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub) auprès du même Hub.
- **Le Worker de LeapMux Desktop, de `solo` ou de `dev` :** redémarrez LeapMux. LeapMux enregistre de lui-même un nouveau Worker.

## Une machine est en ligne, mais affiche « Connection interrupted » {#a-machine-is-online-but-says-connection-interrupted}

Le Hub voit la machine, mais votre fenêtre a perdu sa propre connexion avec elle. Cette situation se produit après une mise en veille ou un changement de réseau. Cliquez sur **Retry Connection** sous le nom de la machine. Si cela ne suffit pas, rechargez la page. Pendant ce temps, les agents continuent de travailler.

## LeapMux affiche « Worker public key changed » {#leapmux-says-worker-public-key-changed}

La machine présente une autre clé qu’auparavant. LeapMux ne lui envoie rien tant que vous n’avez pas pris de décision. Choisissez d’abord **Reject**. Exécutez ensuite `leapmux daemon worker status` sur la machine et [comparez les clés](/docs/machines/workers/#when-the-key-of-a-machine-changed).

## Je ne peux pas enregistrer un Worker {#i-cannot-register-a-worker}

Lisez le message de `leapmux daemon worker register`. La section [Lorsque l’enregistrement échoue](/docs/machines/outbound-worker/#when-registration-fails) explique les messages.

## Une machine ne se connecte pas via SSH {#a-machine-does-not-connect-over-ssh}

LeapMux exécute la commande `ssh` sur l’un de vos ordinateurs. Il s’agit de votre propre ordinateur, ou du Worker que la liste indique après `via`. Effectuez cette vérification sur cet ordinateur :

```bash
ssh -o BatchMode=yes <machine> true
```

Si la commande affiche une erreur, le problème vient de votre configuration SSH, et non de LeapMux. LeapMux Desktop peut demander un mot de passe : avec cette application, une erreur relative à un mot de passe est donc sans importance. Si la commande n’affiche rien, cherchez dans cette liste le texte que LeapMux affiche sous le nom de la machine :

- **« Sign-in required » :** LeapMux a besoin de votre mot de passe ou de votre phrase secrète, et il ne les demande jamais pendant une tentative automatique. Cliquez sur **Sign In**.
- **« Permission denied » :** la machine a refusé votre clé, ou LeapMux n’a pas pu demander de mot de passe. Seul LeapMux Desktop en demande un. Avec `leapmux up` ou un autre Worker, utilisez une clé sans phrase secrète, ou chargez la clé dans `ssh-agent`.
- **« SSH host key changed » :** consultez la section [SSH host key changed](/docs/machines/ssh-hosts/#ssh-host-key-changed).
- **« OpenSSH client ('ssh') was not found on PATH » :** installez OpenSSH sur l’ordinateur qui exécute `ssh`, puis redémarrez LeapMux sur cet ordinateur.
- **« unsupported remote platform » ou « unsupported remote OS » :** via SSH, LeapMux prend en charge Linux (`amd64`, `arm64`) et macOS sur Apple Silicon. Pour Windows, [installez LeapMux sur la machine](/docs/machines/outbound-worker/).
- **« is mounted noexec » ou « is not writable » :** choisissez un autre dossier dans **Remote dir**, parmi les [options avancées](/docs/machines/ssh-options/#advanced-options).
- **« direct transport mode requires a valid http(s) Hub URL » :** LeapMux ne dispose d’aucune adresse que la machine puisse ouvrir. Réglez **Transport** sur **Auto**, ou [ajoutez une adresse](/docs/machines/ssh-options/#direct-in-solo-mode).
- **« identity_file … must reside inside … » :** déplacez la clé privée dans `~/.ssh`, ou définissez `IdentityFile` dans votre configuration SSH.

### LeapMux Desktop ne demande pas de mot de passe {#leapmux-desktop-does-not-ask-for-a-password}

Ouvrez **Preferences → Desktop → Interactive SSH authentication**. La partie **Diagnostics** indique ce que LeapMux a détecté.

- **Les demandes interactives sont désactivées :** activez **Enable interactive SSH prompts**. Vérifiez aussi que **Require non-interactive SSH only** est désactivé dans les options de la machine.
- **OpenSSH est antérieur à la version 8.5 :** mettez OpenSSH à jour et cliquez sur **Refresh**.
- **« SSH agent: Not detected » :** une application que vous lancez depuis le bureau n’a pas toujours accès à `SSH_AUTH_SOCK`. Définissez `IdentityAgent` dans `~/.ssh/config`, ou exportez `SSH_AUTH_SOCK` dans le profil de votre shell de connexion. Cliquez ensuite sur **Refresh**. Cela s’applique aussi aux agents SSH de 1Password, de Secretive et de Bitwarden.
- **Aucune option pour enregistrer un mot de passe sous Linux :** LeapMux a besoin du programme `secret-tool` et d’un trousseau de mots de passe en cours d’exécution, comme GNOME Keyring.

### LeapMux demande de nouveau un mot de passe enregistré {#leapmux-asks-again-for-a-saved-password}

LeapMux n’utilise un mot de passe enregistré que pour la même clé de serveur et la même demande. Si le serveur refuse ce mot de passe une fois, LeapMux ne l’envoie plus. Cliquez sur **Sign In** et saisissez de nouveau le mot de passe. Pour supprimer l’ancien, choisissez **Forget Saved Password** dans le menu de la machine.

### L’application web indique qu’elle ne peut pas exécuter SSH {#the-web-app-says-that-it-cannot-run-ssh}

Un navigateur ne peut pas exécuter `ssh`. La section [Choisir la machine qui exécute ssh](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh) présente trois façons d’en ajouter une.

### Mes agents distants se sont arrêtés après la suppression d’une machine {#my-remote-agents-stopped-after-i-removed-a-machine}

**Remove SSH Host…** arrête aussi les agents, sauf si vous décochez **Deregister linked LeapMux Worker**. Pour fermer uniquement la connexion, choisissez **Disconnect SSH**.

## La page se charge, mais les terminaux ne se connectent pas {#the-page-loads-but-terminals-do-not-connect}

L’application s’ouvre à l’adresse de votre proxy, mais les terminaux restent vides, et les modifications effectuées dans d’autres fenêtres n’apparaissent pas. Le proxy ne transmet pas correctement les connexions WebSocket.

Sur le serveur, consultez le journal du Hub avec `leapmux daemon hub logs` :

- **`websocket upgrade failed` avec `is not authorized for Host` :** le proxy modifie l’en-tête `Host`, ou il supprime le port. Transmettez l’en-tête sans modification. Pour nginx sur un autre port que 443, utilisez `$http_host` à la place de `$host`.
- **Aucun message :** le proxy ne transmet pas la connexion. Comparez votre fichier avec les [fichiers testés](/docs/self-hosting/reverse-proxy/).

## Je dois sans cesse me reconnecter à mon compte derrière un proxy {#i-must-sign-in-again-and-again-behind-a-proxy}

1. Regardez l’adresse dans votre navigateur. Si **Secure cookies** est activé, ou si **Public base URL** contient le même hôte avec `https://`, l’authentification ne fonctionne qu’à une adresse en `https://`. Avec `http://`, le navigateur refuse le cookie.
2. Effectuez [l’étape relative aux trois paramètres du Hub](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies). Respectez l’ordre indiqué dans cette étape. Tout le monde doit ensuite se connecter une nouvelle fois à son compte.
3. Si l’authentification n’expire qu’après plusieurs jours sans utilisation, augmentez la [durée de session](/docs/self-hosting/configuration-reference/#hub-settings).

## Toutes les sessions affichent l’adresse du proxy {#all-sessions-show-the-address-of-the-proxy}

La liste des sessions affiche une seule adresse pour tout le monde, ou un mot de passe incorrect saisi par un utilisateur bloque les autres. Le Hub ne fait pas encore confiance à votre proxy.

1. Ajoutez l’adresse du proxy dans **Preferences → Administration → Network Access → Trusted reverse proxies**. Pour un Hub dans un conteneur, il s’agit de [la passerelle du réseau Docker](/docs/self-hosting/reverse-proxy/#other-setups). Si **Secure cookies** est désactivé et que **Public base URL** ne contient pas `https://`, toutes les personnes qui utilisent LeapMux par l’intermédiaire de ce proxy doivent se reconnecter à leur compte après cette modification.
2. Si rien ne change, vérifiez quel en-tête le proxy définit. Le Hub lit `X-Forwarded-For`, sauf si vous sélectionnez `Forwarded` dans **Header of the trusted proxies** sur la même page. Si le proxy ne définit que l’autre en-tête, le Hub ne connaît l’adresse d’aucun utilisateur.

## Pages associées {#related}

- [Vos machines (Workers)](/docs/machines/workers/) : la signification de chaque état et de chaque bouton.
- [Résoudre les problèmes de services et de conteneurs](/docs/troubleshooting/services-and-containers/) : un Hub ou un Worker qui ne démarre pas.
- [Résoudre les problèmes d’authentification et de données](/docs/troubleshooting/auth-and-data/) : les comptes, les clés d’accès et la base de données.
