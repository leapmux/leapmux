---
title: "Modèle de confiance"
description: "Ce qu’un Hub LeapMux peut voir ou non, pourquoi le chiffrement ne protège pas d’un Hub compromis, et à quoi un agent, un onglet et une machine SSH ont accès."
type: docs
weight: 1
source_blob: 5a22748c9a5169cf9f0c3c0b39730ad1fd3c4ab9
---

Cette page indique ce que le Hub peut voir, ce contre quoi le chiffrement ne vous protège pas et ce à quoi un agent peut accéder. Le Hub est le serveur situé entre votre application et vos machines. La page d’accueil de LeapMux l’appelle le serveur relais.

En bref :

- **Un Hub qui se contente de transmettre les messages ne peut pas lire votre travail.** L’application et le Worker, c’est-à-dire le programme qui exécute vos agents, chiffrent de bout en bout les discussions, les terminaux et les fichiers.
- **Le chiffrement ne vous protège pas contre un Hub compromis.** C’est le Hub qui établit votre identité. Un Hub contrôlé par un attaquant peut agir en votre nom sur vos machines.
- **Un agent peut faire tout ce que peut faire le compte de son Worker.** Un worktree sépare les fichiers. Ce n’est pas une sandbox.

Utilisez donc un Hub que vous exploitez vous-même, ou un Hub dont l’exploitant a toute votre confiance pour l’accès à vos machines.

```mermaid
flowchart LR
    Frontend["Frontend (navigateur ou LeapMux Desktop)"]
    Hub["Hub (comptes, dispositions, relais)"]
    Worker["Worker (agents, terminaux, fichiers)"]

    Frontend <-->|"HTTPS"| Hub
    Hub <-->|"HTTPS et WebSocket"| Worker
    Frontend -.->|"Canal chiffré de bout en bout, relayé par le Hub"| Worker
```

La ligne en pointillés représente le canal chiffré. Il passe par le Hub, mais le Hub ne peut pas le lire. Le Hub peut lire le reste du trafic sur les lignes continues, comme votre authentification et la disposition de vos espaces de travail.

## Ce que le Hub peut voir ou non {#what-the-hub-can-and-cannot-see}

Dans ce tableau, « le Hub » désigne toute personne qui peut lire sa mémoire, ses journaux, ou sa base de données avec son fichier de clés.

| Le Hub **peut** voir | Le Hub **ne peut pas** voir |
| --- | --- |
| Votre nom d’utilisateur, votre nom d’affichage, votre adresse e-mail et le hachage de votre mot de passe | Vos discussions avec les agents : les prompts, les réponses, les appels d’outils et leurs résultats |
| Vos authentifications : l’heure, l’adresse IP, et le navigateur ou l’application | Ce que vous saisissez dans un terminal, et sa sortie |
| Vos clés d’accès (partie publique), les fournisseurs d’identité associés, les applications connectées et leurs autorisations | Le contenu des fichiers et des diffs |
| La taille de chaque titre chiffré d’espace de travail, parmi trois tailles possibles | Les titres des espaces de travail et des onglets, ainsi que les noms, les chemins et les branches de vos dépôts |
| Votre disposition : le type, l’emplacement et le Worker de chaque onglet, ainsi que la taille des tuiles et des fenêtres | Les pages de vos onglets de navigateur |
| La vue qu’affiche un onglet de fichier ou d’artefact, par exemple un diff | Vos artefacts et leurs titres |
| Vos Workers : ID, clés publiques, adresse IP, état de connexion et heure de la dernière connexion | Le nom, le nom d’hôte et le système d’exploitation d’un Worker |
| Le fait qu’un espace de travail possède un dossier épinglé, et sur quel Worker | Le chemin de ce dossier |
| Les préférences de votre compte, et lequel de vos clients est actif | Votre consommation de tokens et vos coûts |
| L’heure et la taille de chaque message chiffré | Le contenu des messages chiffrés |

### Comment LeapMux protège les titres des espaces de travail {#how-leapmux-protects-workspace-titles}

Le Hub stocke les titres de vos espaces de travail, car chacun de vos appareils en a besoin. Vos appareils chiffrent chaque titre avant de l’envoyer. Vos appareils et vos Workers conservent la clé des titres, et le Hub ne reçoit que le titre chiffré. Un titre chiffré occupe toujours 256, 512 ou 1 024 octets : le Hub apprend donc uniquement laquelle de ces trois tailles est nécessaire pour un titre.

La clé protège les titres contre un Hub qui lit sa mémoire, sa base de données et son trafic. Cette protection a deux limites :

- **Un Hub qui agit contre vous peut obtenir les titres.** Il peut donner à votre application une fausse clé, en la présentant comme celle d’un Worker que l’application n’a encore jamais vu. L’application envoie alors la clé des titres au Hub, et non au Worker. Le Hub peut aussi créer lui-même une clé des titres et la donner à un Worker. Un nouvel appareil qui reçoit cette clé du Worker chiffre alors les titres sous une forme que le Hub peut lire.
- **Un Worker que vous avez supprimé conserve l’ancienne clé des titres.** Si vous avez un autre Worker, l’un de vos appareils crée une [nouvelle clé des titres](/docs/self-hosting/managing-workers/#remove-a-worker) après la suppression, et le Worker supprimé ne peut donc pas lire les titres que vous écrivez à partir de ce moment. Sans autre Worker, l’ancienne clé des titres reste utilisée jusqu’à ce que vous en ajoutiez un. Le Worker supprimé peut toujours lire les titres plus anciens qu’il a enregistrés.

La section [Sauvegarder votre clé de récupération](/docs/preferences/account/#save-your-recovery-key) explique comment conserver une copie de la clé des titres.

## Ce contre quoi le chiffrement ne vous protège pas {#what-the-encryption-does-not-protect-you-from}

Le Worker ne peut pas vérifier qui ouvre un canal. C’est le Hub qui vous authentifie et qui indique au Worker qui vous êtes. Le chiffrement n’offre donc aucune protection dans les cas suivants :

- **Un Hub compromis ou malveillant.** Il peut ouvrir son propre canal vers votre Worker en votre nom, puis lire des fichiers et exécuter des commandes. Il peut aussi envoyer du code modifié à votre navigateur web.
- **Un administrateur du Hub.** Un administrateur peut réinitialiser votre mot de passe et se connecter sous votre identité, ou émettre un jeton pour votre compte.
- **Votre fournisseur d’identité.** Toute personne qui contrôle votre compte chez GitHub, Google ou un autre fournisseur associé peut se connecter sous votre identité.
- **Une session ou des identifiants volés.** Une personne qui copie le cookie de session de votre navigateur, ou le fichier d’identifiants de la commande `leapmux`, peut agir en votre nom jusqu’à ce que vous [mettiez fin à cet accès](/docs/security/end-access/).
- **Une personne qui a accès à la machine du Worker.** Le Worker conserve vos conversations et la sortie de vos terminaux dans un [fichier non chiffré](/docs/security/encryption-and-data/#on-a-worker).

LeapMux Desktop et la commande `leapmux` éliminent l’un de ces risques. Ils exécutent le code que vous avez installé : un Hub ne peut donc pas leur envoyer de code modifié. Les autres risques subsistent.

### Ce que prouve la clé d’un Worker {#what-the-key-of-a-worker-proves}

Chaque Worker a sa propre clé. Votre application mémorise la clé lors de la première connexion. Si la clé est différente par la suite, LeapMux ne se connecte pas et vous demande de la vérifier. La page [Vos machines (Workers)](/docs/machines/workers/) présente les étapes.

La clé a des limites :

- **Lors de la première connexion,** LeapMux ne dispose d’aucune clé antérieure pour la comparaison. Il accepte la clé que le Hub annonce : un Hub compromis peut donc lui donner une fausse clé. Pour vérifier la clé, comparez la valeur SHA-256 sous **Preferences → Advanced → Trusted Worker keys** à la ligne `Key SHA-256` de `leapmux daemon worker status` sur la machine. La page [Vos machines (Workers)](/docs/machines/workers/#when-the-key-of-a-machine-changed) contient la commande pour chaque type de machine.
- **Dans un navigateur web,** le code qui compare les clés provient du Hub.
- **Un Hub compromis** peut toujours agir en votre nom sur le véritable Worker, sans autre clé.

## Ce à quoi un agent peut accéder {#what-an-agent-can-reach}

Un agent est un programme sur la machine du Worker. Il s’exécute avec le compte du système d’exploitation du Worker :

- Il peut lire et modifier tous les fichiers de ce compte, y compris en dehors des dossiers que vous avez sélectionnés. Les [autorisations](/docs/agents/permissions/) déterminent quand il vous demande d’abord votre accord.
- Il peut lire les identifiants de ce compte : les clés SSH, les jetons Git, le fichier de clés du Worker, la clé des titres de vos espaces de travail et les identifiants de connexion enregistrés de la commande `leapmux`.
- Il peut devenir `root` lorsque ce compte peut utiliser `sudo` sans mot de passe, ou lorsque ce compte appartient au groupe `docker`.
- En [mode Solo](#solo-mode), il peut aussi se connecter au socket local de LeapMux sans authentification, et il est alors administrateur.

Seul le système d’exploitation peut empêcher cela. Exécutez le Worker avec un compte qui lui est propre, ou dans un conteneur ou une machine virtuelle.

Le premier compte d’un serveur cloud peut souvent utiliser `sudo` sans mot de passe. Pour vérifier un compte, exécutez ces commandes dans son shell :

```bash
sudo -k
sudo -n true
```

Avec la première commande, `sudo` oublie un mot de passe que vous avez saisi auparavant. Si la seconde affiche une erreur, ce compte ne peut pas utiliser `sudo` sans mot de passe. Si elle n’affiche rien, il le peut. Utilisez alors un autre compte pour le Worker.

Dans un onglet d’agent ou de terminal, la commande `leapmux` ne nécessite aucune authentification. Le Worker détient les mêmes identifiants pour tous ses onglets, sous la forme d’un jeton de délégation, et les utilise pour ces commandes. Ce jeton agit au nom du propriétaire du Worker :

- **Il donne accès à** tous les espaces de travail du propriétaire, ainsi qu’aux agents, aux terminaux, aux fichiers et aux onglets de navigateur de **tous** les Workers du propriétaire.
- **Il ne peut pas** administrer le Hub, modifier le mot de passe ou le profil du compte, enregistrer un Worker ou annuler son enregistrement, configurer les outils de développement, ni créer, renommer, archiver ou supprimer un espace de travail. Il ne peut pas non plus lire la clé des titres de vos espaces de travail.
- **Il ne permet pas à un agent de décider de ses propres autorisations.** Un agent ne peut ni répondre à ses propres demandes, ni modifier ses autorisations, ni s’envoyer une commande slash que son fournisseur exécute. Un terminal ou un agent qu’il a ouvert ne peut pas non plus le faire à sa place, quel que soit le Worker. En revanche, un agent peut décider pour tous les autres agents, sauf pour ceux qui l’ont ouvert, directement ou par l’intermédiaire d’un autre agent : il peut répondre aux demandes d’un agent qu’il a ouvert et modifier les autorisations de cet agent, et il peut faire de même pour un agent que vous avez ouvert vous-même.
- **Il permet à un agent d’ouvrir un autre agent avec des autorisations plus étendues que les siennes,** par exemple **Bypass permissions**. La demande d’approbation de la commande `leapmux` est votre seule occasion de le refuser : ne choisissez donc pas une autorisation qui laisse toutes les commandes `leapmux` s’exécuter sans demande d’approbation.
- **Il perd sa validité** lorsque le dernier agent ou terminal du Worker se ferme, ou {{< duration access-token >}} après son dernier renouvellement par le Worker. Une fois l’enregistrement de ce Worker annulé, le jeton ne donne accès à aucun autre Worker, et personne ne peut le renouveler.

Ces limites évitent les accidents. Elles n’arrêtent pas un programme hostile, car un tel programme peut utiliser des identifiants que vous avez enregistrés sur la machine, ou saisir du texte dans un terminal que vous avez ouvert. N’exécutez donc pas `leapmux auth login` avec des autorisations `admin:` sous un compte du système d’exploitation qui exécute aussi des agents.

Pour empêcher les agents de vos autres Workers d’accéder à une machine, [désactivez leur accès](/docs/self-hosting/managing-workers/#refuse-your-other-workers) sur cette machine.

Si deux projets ne doivent pas pouvoir accéder l’un à l’autre, attribuez à chacun son propre compte LeapMux et son propre Worker, exécuté avec son propre compte du système d’exploitation.

## Mode Solo {#solo-mode}

En mode Solo, le Hub et un Worker s’exécutent sur votre ordinateur, et un seul compte, nommé `solo`, possède tout.

- **Les programmes de votre compte du système d’exploitation n’ont pas besoin de s’authentifier.** Ils se connectent par un socket local, et LeapMux vérifie que le programme à l’autre extrémité s’exécute avec le même compte. Chacun de ces programmes est un administrateur de LeapMux à part entière.
- **Personne ne peut accéder à LeapMux Desktop par le réseau** tant que vous n’avez pas ajouté d’adresse sous **Preferences → Administration → Network Access**. `leapmux up` écoute sur `127.0.0.1:4327`, une adresse que seuls les programmes du même ordinateur peuvent atteindre.
- **Un navigateur web a toujours besoin du mot de passe.** C’est également le cas sur le même ordinateur.

{{< callout type="warning" >}}
Tant que le compte `solo` n’a pas de mot de passe, toute personne qui peut atteindre le port peut choisir ce mot de passe et prendre le contrôle de votre LeapMux. Définissez le mot de passe avant d’ajouter une adresse que d’autres ordinateurs peuvent atteindre.

Une page web que vous ouvrez ne peut pas en profiter : tant que le compte n’a pas de mot de passe, LeapMux ne répond qu’aux requêtes adressées à `localhost`, à une adresse IP ou aux adresses que vous avez configurées.
{{< /callout >}}

Si une autre personne a défini le mot de passe avant vous, remplacez-le sur l’ordinateur qui exécute LeapMux. Cette opération déconnecte tous les navigateurs. Dans LeapMux Desktop, ouvrez **Preferences → Account** et cliquez sur **Change Password**. Avec `leapmux up`, utilisez [`leapmux recover reset-password solo`](/docs/self-hosting/recover/#reset-a-password).

Dans les modes `hub` et `dev`, le socket local ne donne pas un tel accès. Dans ces modes, tout le monde doit s’authentifier.

## Machines via SSH {#machines-over-ssh}

Lorsque vous [ajoutez une machine via SSH](/docs/machines/ssh-hosts/), un Worker qui vous appartient exécute le programme `ssh` et démarre LeapMux sur l’autre machine. Ce Worker est la passerelle. Le Hub n’exécute jamais `ssh`, et il ne reçoit jamais votre liste de machines SSH, vos clés ni votre configuration SSH.

LeapMux vérifie deux identités, et l’une ne remplace pas l’autre :

- **La clé d’hôte SSH** prouve que la passerelle communique avec la bonne machine. OpenSSH la vérifie à l’aide de `known_hosts`. LeapMux vous présente d’abord toute nouvelle clé, et il refuse une clé modifiée. La configuration SSH du compte de la passerelle peut désactiver cette vérification. Consultez la section [Clés d’hôte](/docs/machines/ssh-options/#host-keys).
- **La clé du Worker** prouve que votre application communique avec le bon Worker par l’intermédiaire du Hub.

Une passerelle ajoute un risque. Un Hub compromis peut agir en votre nom : il peut donc aussi demander à votre passerelle de se connecter à d’autres machines avec les clés SSH de son compte. LeapMux lui-même n’accepte aucune option SSH qui exécute une commande, et il ne transfère pas votre agent SSH, sauf si vous activez ce transfert. Toutefois, OpenSSH lit toujours le fichier `~/.ssh/config` du compte, et ce fichier peut exécuter des commandes, par exemple avec `ProxyCommand`.

Sur un Worker qui ne se connecte à aucune autre machine, désactivez la passerelle avec `--ssh-enabled=false`. Consultez la section [Contrôler les connexions SSH](/docs/self-hosting/managing-workers/#control-ssh-connections).

## Contenu dont vous n’êtes pas l’auteur {#content-that-you-did-not-write}

- **Dépôts Git.** Git peut exécuter des programmes définis dans le fichier `.git/config` d’un dépôt. Lorsque LeapMux lit un dépôt, il désactive le moniteur du système de fichiers et les programmes de diff externes. Il ne désactive pas les filtres, et les agents et les terminaux exécutent Git sans cette protection. N’ouvrez donc pas un dossier de dépôt que vous avez reçu sous forme d’archive d’une personne à laquelle vous ne faites pas confiance. Un `git clone` normal ne copie pas ce fichier.
- **Artefacts HTML.** LeapMux affiche un artefact HTML sans ses scripts. Lorsque vous cliquez sur **Run Preview**, le script s’exécute de manière isolée, sans accès au réseau, à vos fichiers ni à LeapMux. La page [Artefacts](/docs/workspace/artifacts/) décrit l’aperçu.
- **Pages web.** Un onglet de navigateur s’exécute sur la machine du Worker et a accès au réseau de cette machine. Lorsque vous vous y connectez à un compte, un agent peut lire ce que vous envoyez, y compris [le mot de passe](/docs/workspace/browser/#sign-in-for-an-agent).

## Pages associées {#related}

- La page [Authentification et élévation de privilèges](/docs/security/authentication/) indique la durée de validité de chaque type d’identifiants et contient la liste de contrôle pour les administrateurs.
- La page [Chiffrement et données](/docs/security/encryption-and-data/) répertorie l’emplacement de stockage de chaque secret.
- La page [Cryptographie](/docs/security/cryptography/) spécifie le handshake et ses limites.
