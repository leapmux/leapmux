---
title: "Modèle de confiance"
description: "Ce qu’un Hub LeapMux peut voir ou non, pourquoi le chiffrement ne protège pas d’un Hub compromis, et à quoi un agent, un onglet et une machine SSH ont accès."
type: docs
weight: 1
source_blob: e296ddcfcc2ba4b60bb1c0dfb629d849deed47c9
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

Dans ce tableau, « le Hub » désigne toute personne qui peut lire sa mémoire vive, ses journaux, ou sa base de données avec son fichier de clés.

| Le Hub **peut** voir | Le Hub **ne peut pas** voir |
| --- | --- |
| Votre nom d’utilisateur, votre nom d’affichage, votre adresse e-mail et le hachage de votre mot de passe | Vos discussions avec les agents : les prompts, les réponses, les appels d’outils et leurs résultats |
| Vos authentifications : l’heure, l’adresse IP, et le navigateur ou l’application | Ce que vous saisissez dans un terminal, et sa sortie |
| Vos clés d’accès (partie publique), les fournisseurs d’identité associés, les applications connectées et leurs autorisations | Le contenu des fichiers et des diffs |
| L’ID, le numéro de version, l’heure et la classe de taille de chaque modification d’un titre d’espace de travail ou de la mémoire partagée, ainsi que la machine qui l’a effectuée | Les titres des espaces de travail et des onglets, ainsi que les noms, les chemins et les branches de vos dépôts |
| L’objet d’une telle modification : un titre ou la mémoire partagée | Les entrées, les instructions et les rôles de la [mémoire partagée](/docs/workspace/shared-memory/) |
| Votre disposition : le type, l’emplacement et le Worker de chaque onglet, ainsi que la taille des tuiles et des fenêtres | Les pages de vos onglets de navigateur |
| La vue qu’affiche un onglet de fichier ou d’artefact, par exemple un diff | Vos artefacts et leurs titres |
| Vos Workers : ID, clés publiques, adresse IP, état de connexion et heure de la dernière connexion | Le nom, le nom d’hôte et le système d’exploitation d’un Worker |
| L’ordre des emplacements, les modifications de cet ordre, ainsi que le Worker et l’ID de chaque emplacement | Le checkout ou le dossier correspondant à l’ID. Pour chaque espace de travail, le Worker fournit à l’application un ID d’emplacement distinct par le canal chiffré. |
| Le fait qu’un espace de travail possède un dossier épinglé, et sur quel Worker | Le chemin de ce dossier |
| Les préférences de votre compte, et lequel de vos clients est actif | Votre consommation de tokens et vos coûts |
| Le moment où un client demande au Hub de fermer un rappel d’installation sur vos autres appareils | Quels fichiers doivent être réparés sur un Worker |
| Les métadonnées de réception des webhooks (Worker cible, ID d’événement, horodatage et taille du texte chiffré) et quel Worker détient un bail d’écoute de messagerie | Les charges utiles des webhooks Sealed Mailbox, le texte des notifications Web Push, ainsi que les jetons, les cibles et les listes d’autorisation des canaux de messagerie |
| L’heure et la taille de chaque message chiffré | Le contenu des messages chiffrés |
| Rien concernant vos requêtes de recherche ou vos fichiers d’index locaux | Vos requêtes de recherche, vos résultats de recherche et les index de recherche locaux du Worker |

### Comment LeapMux protège les titres des espaces de travail {#how-leapmux-protects-workspace-titles}

Chacune de vos machines conserve les titres de tous vos espaces de travail et la totalité de la [mémoire partagée](/docs/workspace/shared-memory/). Le Hub ne conserve ni les uns ni l’autre. Il se contente de transmettre les modifications : la machine qui effectue une modification la chiffre pour vos autres machines, et elles seules peuvent la déchiffrer. Le Hub supprime la modification chiffrée lorsque toutes les machines l’ont reçue, ou au bout de {{< duration account-store-retention >}}. Le Hub conserve une modification plus longtemps lorsqu’aucune des machines actuellement enregistrées ne la possède, car une machine qui se reconnecte peut encore en avoir besoin.

Ce chiffrement protège les titres et la mémoire partagée contre un Hub qui se contente de lire sa propre mémoire vive, sa base de données et son trafic. Il a les limites suivantes :

- **Un Hub qui agit contre vous peut se faire passer pour vous,** et donc lire, modifier et supprimer toutes ces données. Certaines méthodes ne laissent aucune trace : une fausse heure, une fausse liste d’espaces de travail supprimés, un ancien texte qui réapparaît et une copie incomplète.
- **Il peut donner à vos machines une fausse clé** pour une machine qu’elles n’ont encore jamais vue, puis lire ce qu’elles envoient à cette machine. Il peut aussi enregistrer en votre nom une machine qui lui appartient et qui reçoit alors toutes les données. L’application ne peut pas vous signaler qu’une clé est fausse. Pour vérifier une nouvelle machine, comparez sa ligne `Key SHA-256` dans `leapmux daemon worker status` avec la sortie de `leapmux daemon worker cross-worker-pins list` sur une autre machine.
- **Une machine que vous avez supprimée** conserve la copie qu’elle possède. Elle ne reçoit aucune modification ultérieure.
- **Chaque machine contient tout.** LeapMux conserve une discussion uniquement sur la machine de son agent, et une [discussion parallèle](/docs/agents/side-chats/#find-a-side-chat-again), avec le texte que vous avez sélectionné, uniquement sur la machine de l’agent qui a répondu à la première question de cette discussion parallèle. En revanche, il conserve les titres et la mémoire partagée sur toutes vos machines. L’option qui [refuse les commandes de vos autres Workers](/docs/self-hosting/managing-workers/#refuse-your-other-workers) n’y change rien.

### Index de recherche locaux sur un Worker {#local-search-indexes-on-a-worker}

Chaque Worker gère deux fichiers d’index SQLite locaux et jetables dans son répertoire de données avec le mode de fichier `0600` : `search.db` (discussions et artefacts) et `search-code.db` (code des espaces de travail). La recherche dans la mémoire partagée, les brouillons de commentaires de relecture et les automatisations s’effectue directement sur chaque Worker, sans que leur contenu soit écrit dans `search.db`. Le Hub ne reçoit jamais de requêtes de recherche, de résultats ni de contenus d’index en clair ; chaque RPC de recherche transite par le canal chiffré de bout en bout entre l’application ou la CLI et chaque Worker.

- **Effacement physique :** lorsque vous supprimez ou purgez une discussion ou un artefact, ou lorsque vous exécutez **Clear Search Data…**, le Worker supprime les lignes indexées, vide les tables de vocabulaire, optimise l’index FTS5 et effectue un point de contrôle du WAL afin qu’aucun octet supprimé ne subsiste dans `search.db` ou `search.db-wal`.
- **Réinitialisation en cas de changement de propriétaire :** si un Worker est réenregistré sur un autre compte, le Worker détecte le changement de propriétaire, supprime les deux fichiers d’index locaux et les reconstruit pour le nouveau propriétaire.

## Ce contre quoi le chiffrement ne vous protège pas {#what-the-encryption-does-not-protect-you-from}

Le Worker ne peut pas vérifier qui ouvre un canal. C’est le Hub qui vous authentifie et qui indique au Worker qui vous êtes. Le chiffrement n’offre donc aucune protection dans les cas suivants :

- **Un Hub compromis ou malveillant.** Il peut ouvrir son propre canal vers votre Worker en votre nom, puis lire des fichiers et exécuter des commandes. Il peut aussi envoyer du code modifié à votre navigateur web.
- **Un administrateur du Hub.** Un administrateur peut réinitialiser votre mot de passe et se connecter sous votre identité, ou émettre un jeton pour votre compte.
- **Votre fournisseur d’identité.** Toute personne qui contrôle votre compte chez GitHub, Google ou un autre fournisseur associé peut se connecter sous votre identité.
- **Une session ou des identifiants volés.** Une personne qui copie le cookie de session de votre navigateur, ou le fichier d’identifiants de la commande `leapmux`, peut agir en votre nom jusqu’à ce que vous [mettiez fin à cet accès](/docs/security/end-access/).
- **Une personne qui a accès à la machine du Worker.** Le Worker conserve vos conversations et la sortie de vos terminaux dans un [fichier non chiffré](/docs/security/encryption-and-data/#on-a-worker). Ce fichier contient aussi les titres de tous vos espaces de travail et la mémoire partagée.

LeapMux Desktop et la commande `leapmux` éliminent l’un de ces risques. Ils exécutent le code que vous avez installé : un Hub ne peut donc pas leur envoyer de code modifié. Les autres risques subsistent.

### Ce que prouve la clé d’un Worker {#what-the-key-of-a-worker-proves}

Chaque Worker a sa propre clé. Votre application mémorise la clé lors de la première connexion. Si la clé est différente par la suite, LeapMux ne se connecte pas et vous demande de la vérifier. La page [Vos machines (Workers)](/docs/machines/workers/) présente les étapes.

La clé a des limites :

- **Lors de la première connexion,** LeapMux ne dispose d’aucune clé antérieure pour la comparaison. Il accepte la clé que le Hub annonce : un Hub compromis peut donc lui donner une fausse clé. Pour vérifier la clé, comparez la valeur SHA-256 sous **Preferences → Advanced → Trusted Worker keys** à la ligne `Key SHA-256` de `leapmux daemon worker status` sur la machine. La page [Vos machines (Workers)](/docs/machines/workers/#when-the-key-of-a-machine-changed) contient la commande pour chaque type de machine.
- **Dans un navigateur web,** le code qui compare les clés provient du Hub.
- **Un Hub compromis** peut toujours agir en votre nom sur le véritable Worker, sans autre clé.

## Ce à quoi un agent peut accéder {#what-an-agent-can-reach}

Les [autorisations du système d’exploitation](/docs/getting-started/operating-system-permissions/) s’appliquent aux programmes qui exécutent vos agents. Sous macOS, un shell ou un agent peut hériter de l’accès complet au disque (Full Disk Access) du programme qui le démarre.

Un agent est un programme sur la machine du Worker. Il s’exécute avec le compte du système d’exploitation du Worker :

- Il peut lire et modifier tous les fichiers de ce compte, y compris en dehors des dossiers que vous avez sélectionnés. Les [autorisations](/docs/agents/permissions/) déterminent quand il vous demande d’abord votre accord.
- Il peut lire les identifiants de ce compte : les clés SSH, les jetons Git, le fichier de clés du Worker et les identifiants de connexion enregistrés de la commande `leapmux`.
- Il peut lire la base de données du Worker. Cette base de données contient aussi les titres de tous vos espaces de travail et la totalité de la mémoire partagée, y compris les entrées que vos agents ont enregistrées sur d’autres machines.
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

- **Il donne accès à** tous les espaces de travail du propriétaire, ainsi qu’aux agents, aux terminaux, aux fichiers et aux onglets de navigateur de **tous** les Workers du propriétaire. Un onglet peut aussi [lire des artefacts sur un autre Worker](/docs/workspace/artifacts/#read-from-another-worker), les masquer, les réafficher et modifier le titre ou le résumé d’un groupe.
- **Il ne peut pas** administrer le Hub, modifier le mot de passe ou le profil du compte, enregistrer un Worker ou annuler son enregistrement, configurer les outils de développement, ni créer, renommer, archiver ou supprimer vos espaces de travail ordinaires. Par l’intermédiaire du Worker, un agent **peut** créer, renommer et supprimer l’espace de travail d’une [automatisation](/docs/automations/).
- **Il ne permet pas à un agent de décider de ses propres autorisations.** Un agent ne peut ni répondre à ses propres demandes, ni modifier ses autorisations, ni s’envoyer une commande slash que son fournisseur exécute. Un terminal, un agent ou une automatisation qu’il a ouvert ou modifié ne peut pas non plus le faire à sa place, quel que soit le Worker. En revanche, un agent peut décider pour tous les autres agents, sauf pour ceux qui l’ont ouvert, directement ou par l’intermédiaire d’un autre agent : il peut répondre aux demandes d’un agent qu’il a ouvert et modifier les autorisations de cet agent, et il peut faire de même pour un agent que vous avez ouvert vous-même.
- **Il permet à un agent de modifier immédiatement les rôles, les instructions, les paramètres de la mémoire et les paramètres par défaut au démarrage, avec examen après modification et restauration.** LeapMux n’autorise pas ces commandes automatiquement : un agent en mode **Smart** demande donc d’abord l’autorisation d’exécuter la commande shell, tandis qu’un agent disposant de **Bypass permissions** les applique immédiatement. Chaque modification publie une carte d’examen dans [Onglets qui ont besoin de vous](/docs/workspace/attention/) (même lorsque la mémoire partagée est désactivée), avec les diffs cumulés, les versions antérieures récupérables pendant {{< duration account-store-retention >}} et un bouton **Restore** en un clic (qui restaure aussi les entrées supprimées avec un rôle). Un agent ne peut ni retirer ni reporter une carte d’examen.
- **Il permet à un agent de créer ou de modifier des automatisations immédiatement.** Un agent peut créer, modifier, mettre en pause ou supprimer n’importe quelle automatisation sur vos Workers — y compris des automatisations que vous avez créées — et peut doter une automatisation d’une commande de vérification ou de **Bypass permissions**. Une commande de vérification s’exécute avec votre compte du système d’exploitation et sans demande d’approbation, même lorsqu’un agent l’a créée ; une vérification qui appelle `gh` utilise votre authentification habituelle de `gh` sur cette machine. Une telle modification prend effet avant que vous ne la relisiez. La page [Onglets qui ont besoin de vous](/docs/workspace/attention/) affiche chaque **New Automation**, **Changed Automation** et **Deleted Automation** avec ses versions antérieures, afin que vous puissiez voir ce qu’un agent a fait et restaurer une version antérieure.
- **Une automatisation de nettoyage de la mémoire** a le droit d’exécuter `leapmux memory check` et `leapmux memory tidy-next`, et d’examiner les entrées de tous les dépôts sur ce Worker. Un agent peut aussi créer une telle automatisation. Un message provenant d’un autre agent peut parvenir à une exécution de nettoyage en cours de travail, qui détient ces droits.
- **Il permet à un agent d’ouvrir un autre agent avec des autorisations plus étendues que les siennes,** par exemple **Bypass permissions**. La demande d’approbation de la commande `leapmux` est votre seule occasion de le refuser : ne choisissez donc pas une autorisation qui laisse toutes les commandes `leapmux` s’exécuter sans demande d’approbation. Vous n’avez pas besoin d’une telle autorisation pour la mémoire partagée : lorsqu’elle est activée, LeapMux autorise lui-même les commandes `leapmux memory` simples, comme `leapmux memory list`. Une demande d’approbation apparaît tout de même pour une commande qui contient un pipe, une variable, l’option `--file` ou une seconde commande. Pour un agent sur une machine Windows, toutes les demandes d’approbation apparaissent.
- **Il perd sa validité** lorsque le dernier agent ou terminal du Worker se ferme, ou {{< duration access-token >}} après son dernier renouvellement par le Worker. Une fois l’enregistrement de ce Worker annulé, le jeton ne donne accès à aucun autre Worker, et personne ne peut le renouveler.

Ces limites évitent les accidents. Elles n’arrêtent pas un programme hostile, car un tel programme peut utiliser des identifiants que vous avez enregistrés sur la machine, ou saisir du texte dans un terminal que vous avez ouvert. N’exécutez donc pas `leapmux auth login` avec des autorisations `admin:` sous un compte du système d’exploitation qui exécute aussi des agents.

Pour empêcher les agents de vos autres Workers d’accéder à une machine, [désactivez leur accès](/docs/self-hosting/managing-workers/#refuse-your-other-workers) sur cette machine.

Si deux projets ne doivent pas pouvoir accéder l’un à l’autre, attribuez à chacun son propre compte LeapMux et son propre Worker, exécuté avec son propre compte du système d’exploitation. Deux Workers d’un même compte ne suffisent pas, car chacun d’eux contient les titres et la mémoire partagée des deux projets.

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
- **Mémoire partagée.** Un agent qui suit le texte d’un inconnu, comme une issue ou une page web, peut enregistrer ce texte sous forme d’entrée, que d’autres agents lisent ensuite. Les modifications à fort impact (comme les entrées **You**, **Role** et **Confirmed**) publient une carte d’examen dans [Onglets qui ont besoin de vous](/docs/workspace/attention/). Les portées de la mémoire n’isolent pas vos agents les uns des autres : un agent qui peut exécuter des commandes peut aussi lire et modifier les entrées d’un autre dépôt. Chaque entrée indique quel agent l’a écrite, et vous pouvez annuler ou restaurer chaque modification pendant {{< duration account-store-retention >}}. Consultez la section [Examiner ce que les agents modifient](/docs/workspace/shared-memory/#review-what-agents-change).
- **Rôles de dépôt (`.leapmux/conf/roles.yaml`).**
  - Un rôle défini dans `.leapmux/conf/roles.yaml` peut démarrer un agent avec **Bypass permissions**, même si quelqu’un d’autre a écrit le fichier. LeapMux ne demande aucune confirmation supplémentaire.
  - Le lanceur affiche les autorisations avant le démarrage, et `leapmux role get` les affiche aussi. `leapmux agent open --role <role>` n’affiche sa note qu’après le démarrage de l’agent ; les démarrages effectués depuis `leapmux workspace apply`, un fork ou une automatisation n’affichent aucune note.
  - Un agent peut écrire `.leapmux/conf/roles.yaml`, puis démarrer un autre agent avec un rôle issu de ce fichier. La demande d’approbation de cette commande affiche le nom du rôle, et non ses autorisations.
- **Automatisations.** La sortie d’une commande de vérification et le texte de **Run Now with Text…** parviennent à l’agent marqués comme données. Cette marque ne protège pas l’agent contre une instruction dissimulée dans un texte non fiable : une vérification ne doit donc pas afficher de texte provenant d’inconnus. Consultez la page [Vérifications et conditions](/docs/automations/checks/).
- **Pages web et profils persistants.** Un onglet de navigateur s’exécute sur la machine du Worker et a accès au réseau de cette machine. Lorsque vous vous y connectez à un compte, un agent peut lire ce que vous envoyez, y compris [le mot de passe](/docs/workspace/browser/#sign-in-for-an-agent). Un agent ne peut ni observer ni contrôler un onglet de navigateur qui utilise un profil persistant tant que vous ne lui en avez pas cédé le contrôle ; une fois que vous lui avez rendu l’onglet, l’agent peut accéder aux pages et aux cookies de ce profil jusqu’à ce que vous repreniez le contrôle ou fermiez l’onglet.
- **Intégrations de notifications externes.** Lorsque vous abonnez un appareil à **Web Push**, chaque Worker abonné envoie directement au point de terminaison push du fournisseur de votre navigateur des charges utiles push chiffrées selon la norme RFC 8291 ; le Hub ne voit pas le texte de la notification. Lorsque vous activez un **Messaging channel** pour Slack, Discord ou Telegram, chaque Worker en ligne envoie directement à cette plateforme externe par HTTPS REST ses propres éléments configurés (titres d’alerte, résumés, ainsi que les demandes d’approbation et les questions ne portant pas sur un secret), tandis que l’unique Worker d’écoute actif reçoit les réponses entrantes des ID d’utilisateurs inscrits sur la liste d’autorisation de cette plateforme et les achemine vers le Worker propriétaire de la demande. Les demandes qui réclament un secret n’incluent jamais de boutons d’approbation et envoient uniquement un lien.

## Pages associées {#related}

- La page [Authentification et élévation de privilèges](/docs/security/authentication/) indique la durée de validité de chaque type d’identifiants et contient la liste de contrôle pour les administrateurs.
- La page [Chiffrement et données](/docs/security/encryption-and-data/) répertorie l’emplacement de stockage de chaque secret.
- La page [Cryptographie](/docs/security/cryptography/) spécifie le handshake et ses limites.
