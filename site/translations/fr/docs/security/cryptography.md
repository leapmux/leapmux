---
title: "Cryptographie"
description: "Pour évaluer le protocole : handshake Noise_NK post-quantique entre l’application et un Worker, algorithmes, limites, chiffrement des modifications en transit."
type: docs
weight: 5
llms_full: false
source_blob: 6b1abdf4c0a0e7c087d3628473d34a0cde602129
---

Cette page spécifie le canal chiffré entre un client et un Worker, ainsi que le chiffrement des [modifications qu’un Worker envoie aux autres](#a-change-on-its-way). Elle s’adresse aux personnes qui évaluent le protocole. Pour savoir ce que le canal protège en pratique, lisez d’abord la page [Modèle de confiance](/docs/security/trust-model/).

Un client est un navigateur, LeapMux Desktop, la commande `leapmux` ou un autre Worker. Le client est l’initiateur, et le Worker est le répondeur.

## Le handshake {#the-handshake}

LeapMux utilise un handshake `Noise_NK` hybride post-quantique. `NK` signifie que l’initiateur est anonyme et qu’il connaît la clé statique du répondeur. Une personne qui se contente d’enregistrer le trafic doit casser à la fois P-521 et ML-KEM-1024 pour le lire.

```mermaid
sequenceDiagram
    participant C as Client
    participant H as Hub (relais)
    participant W as Worker

    C->>H: 1. Demander les clés publiques et le mode du Worker
    H-->>C: Clés (P-521, ML-KEM-1024, SLH-DSA) et mode
    Note over C: Comparer les clés aux clés enregistrées
    C->>H: 2. OpenChannel (mode, message 1)
    Note over H: Authentifier l’appelant
    H->>W: ID utilisateur de l’appelant, message 1
    W-->>H: Mode, message 2 signé
    H-->>C: ID utilisateur, message 2
    Note over C,W: Les deux parties détiennent les clés de session
    C->>W: 3. Ping chiffré, envoyé sur le WebSocket
    W-->>C: Pong chiffré
    Note over C: Au premier contact, enregistrer les clés du Worker
```

Les étapes 1 et 2 sont des appels au Hub via HTTPS. Le canal passe ensuite par le WebSocket `/ws/channel`. Le client n’utilise le canal qu’une fois le Ping réussi. Le Ping prouve que le Worker détient les clés correspondantes.

### Algorithmes {#algorithms}

| Rôle | Classique | Post-quantique |
| --- | --- | --- |
| Accord de clés avec confidentialité persistante | P-521 ECDH, clés éphémères | ML-KEM-1024 (FIPS 203), clé éphémère |
| Authentification du Worker | Échange P-521 avec la clé statique du Worker (`es`) | Encapsulation avec la clé statique ML-KEM-1024 du Worker, et signature SLH-DSA-SHAKE-256f (FIPS 205) du hachage du handshake |
| Chiffrement des messages | ChaCha20-Poly1305 | |
| Hachage et dérivation des clés | BLAKE2b | |

Le libellé de la suite est `Noise_NKhfs+skem+sig_P521+MLKEM1024+SLHDSASHAKE256f_ChaChaPoly_BLAKE2b`. Le handshake combine deux secrets P-521 et deux secrets ML-KEM dans les clés de session. La valeur issue de P-521 est la coordonnée x partagée brute (66 octets).

### Ce que couvre la transcription du handshake {#what-the-transcript-covers}

Le hachage du handshake couvre les valeurs suivantes, de sorte que la modification de l’une d’elles fait échouer le handshake :

- Le libellé de la suite
- Un prologue qui contient l’ID du mode et l’ID exact du Worker
- Les trois clés publiques statiques du Worker
- Chaque message du handshake

Le Worker signe ce hachage dans un domaine de signature distinct. Le client vérifie la signature avant d’utiliser la session. Chaque trame ultérieure authentifie son ID de canal et ses indicateurs.

### Ce que montre une trame {#what-a-frame-shows}

Le Hub lit deux éléments de chaque trame : l’ID de canal, et un indicateur qui marque les parties d’un message fragmenté. Il en a besoin pour transmettre la trame et pour limiter la taille d’un message.

L’ID de corrélation, qui associe une requête à sa réponse, se trouve dans la partie chiffrée. Le Hub ne peut donc pas voir quelle réponse correspond à quelle requête. Il voit tout de même la taille et l’heure de chaque trame.

### Mode {#mode}

`post-quantum` est le seul mode, et le mode par défaut. Le client envoie l’ID du mode dans les quatre premiers octets du message 1 (big-endian), et le Worker doit renvoyer le même ID. Un ID manquant, inconnu ou différent met fin au handshake. Il n’existe aucun repli vers un mode plus faible.

Le paramètre est `encryption_mode`, ou `--encryption-mode` en ligne de commande. Il accepte aussi les graphies `pq` et `post_quantum`. Toute autre valeur empêche le démarrage.

### L’identité de l’appelant {#the-identity-of-the-caller}

Le handshake n’authentifie pas le client. Le Hub authentifie l’appelant et communique au Worker l’ID utilisateur et les autorisations de l’appelant. Le Worker exécute chaque requête du canal avec cette identité. C’est pourquoi le chiffrement [ne vous protège pas contre un Hub compromis](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from).

## Limites d’un canal {#limits-of-a-channel}

| Propriété | Valeur | Effet |
| --- | --- | --- |
| Données du message dans une trame | 65 511 octets | LeapMux divise un message plus grand en plusieurs trames. |
| Messages avec une même clé, limite souple | 2³¹ − 1 | Le client remplace la clé. |
| Messages avec une même clé, limite stricte | 2³² − 1 | Le chiffrement et le déchiffrement échouent. |
| Âge d’une clé | 1 heure | Le client remplace la clé. |
| Âge d’une clé, limite stricte | 70 minutes | Le client ferme le canal et commence un nouveau handshake. |
| Délai minimal entre deux remplacements de clé | 50 minutes | Le Worker refuse une demande faite avant la fin de ce délai, sauf si la limite souple du nombre de messages est atteinte. |
| Trame impossible à déchiffrer | | La partie qui la détecte ferme le canal. |
| Un message | 16 Mio par défaut, au plus 64 Mio (`max_message_size_bytes`), plus 64 Kio pour l’enveloppe | Le Hub fait respecter cette taille sans déchiffrer le message. |

Le Hub n’autorise qu’un seul message fragmenté à la fois pour chaque canal et chaque sens. Avant toute opération post-quantique coûteuse, un Worker refuse un ID de canal déjà en cours d’utilisation.

## Remplacer la clé d’un canal actif {#replacing-the-key-of-a-live-channel}

Le client remplace la clé sans fermer le canal : les discussions, les terminaux et les tunnels se poursuivent donc.

- Chaque remplacement combine trois nouveaux secrets avec la clé actuelle : un accord P-521 entre deux clés éphémères, une encapsulation avec la clé statique ML-KEM-1024 du Worker et un échange ML-KEM-1024 éphémère.
- Chaque sens dérive sa clé suivante en deux étapes HKDF.
- Le destinataire conserve la clé précédente pendant 10 secondes, pour les trames encore en transit.
- La clé actuelle authentifie le remplacement. Une personne qui obtient seulement la clé actuelle et qui écoute le trafic ne peut pas calculer la clé suivante. Une personne qui obtient la clé actuelle et qui peut aussi modifier le trafic peut forger un remplacement.

Un client vérifie l’âge de la clé pendant l’utilisation, lorsque le canal est inactif et après la sortie de veille de l’ordinateur. La fin de validité des identifiants [ferme tout de même le canal](/docs/security/end-access/).

## Une modification en transit {#a-change-on-its-way}

Chaque Worker d’un utilisateur contient les titres des espaces de travail et la [mémoire partagée](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles). Un Worker qui modifie l’un de ces éléments chiffre la modification, et le Hub la stocke jusqu’à ce que tous les autres Workers l’aient lue, et normalement pendant {{< duration account-store-retention >}} au maximum. Aucun canal n’existe entre le Worker émetteur et un Worker destinataire : ce chiffrement a donc son propre format. Il comporte deux parties :

- **`LMXC`** contient la modification, ou une page d’une copie complète destinée à un Worker qui en attend une.
- **`LMXS`** contient la clé d’un `LMXC` pour un seul Worker. Le Worker émetteur en crée un pour chaque Worker de l’utilisateur.

| | `LMXC` | `LMXS` |
| --- | --- | --- |
| En-tête | `LMXC` et la version 1 | `LMXS`, la version 1, une clé P-521 éphémère et un texte chiffré ML-KEM-1024 |
| Chiffrement | ChaCha20-Poly1305 avec une clé aléatoire de 32 octets, qui chiffre une seule modification ou une seule copie | ChaCha20-Poly1305 avec une clé que HKDF (BLAKE2b) dérive du secret P-521 et du secret ML-KEM |
| Nonce | 8 octets nuls et le numéro de la page. Pour une modification, ce numéro est 0. | 12 octets nuls, car chaque clé chiffre un seul texte |
| Données associées | L’en-tête, l’ID utilisateur, la finalité, l’ID de la modification ou de la copie, et le numéro de la page | L’en-tête, le condensat SHA-256 des clés publiques du destinataire, son ID de Worker, la finalité, et l’ID de la modification ou de la copie |
| Taille | La plus petite puissance de deux qui suffit, de 1 Kio à 2 Mio. Des zéros remplissent le reste. | Toujours 1 754 octets |

La finalité est `account-change` ou `account-copy` : une page d’une copie n’est donc jamais acceptée comme une modification. La taille d’un `LMXC` n’indique au Hub qu’une classe de taille.

Ce chiffrement offre moins de garanties que le canal, sur trois points :

- **Le premier contact n’apporte aucune preuve.** Un Worker accepte la clé d’un autre Worker lors du premier contact, telle que le Hub l’annonce. Un client qui ouvre un canal obtient au moins une signature du propriétaire de la clé et une réponse à son Ping.
- **Il n’offre aucune confidentialité persistante.** Une personne qui conserve le trafic ou une sauvegarde du Hub, et qui obtient plus tard le fichier `credentials.json` d’un Worker, peut lire toutes les modifications et toutes les copies chiffrées pour ce Worker.
- **Rien ne prouve quel Worker a écrit une modification.** Une personne qui possède les identifiants d’accès au Hub d’un Worker, mais pas ses clés privées, peut effectuer les actions suivantes : obtenir les modifications chiffrées et leurs ID (mais pas leur contenu), écrire des modifications qu’aucun Worker ne peut déchiffrer, envoyer des copies qu’aucun Worker ne peut utiliser et obliger les Workers à reconstituer l’ordre des modifications.

## Les clés d’un Worker {#the-keys-of-a-worker}

`leapmux daemon worker register` crée les trois paires de clés statiques sur la machine du Worker. LeapMux n’envoie pas les clés privées à une autre machine. Elles se trouvent dans [`credentials.json`](/docs/security/encryption-and-data/#on-a-worker), sans chiffrement.

Le Hub lie définitivement les clés publiques à l’ID du Worker, et il refuse une connexion avec d’autres clés. Un Worker ne peut donc pas changer de clés. De nouvelles clés exigent un nouvel enregistrement, qui crée un nouvel ID de Worker.

Une personne qui vole à un Worker ses identifiants d’accès au Hub, sans les clés privées, ne peut pas répondre à un handshake. Protégez néanmoins le fichier, car ces identifiants permettent toujours les actions suivantes :

- Obtenir et invalider des jetons de délégation, qui agissent au nom du propriétaire du Worker.
- Remplacer la connexion active du Worker, ce qui met le Worker hors ligne.
- Annuler l’enregistrement du Worker.
- Lire les ID des onglets du Worker et supprimer ces onglets.
- Perturber les [modifications en transit](#a-change-on-its-way) de l’utilisateur.

Si un enregistrement est interrompu, le Worker peut le terminer plus tard. Pour cela, il doit signer un défi avec sa clé privée, puis il obtient de nouveaux identifiants d’accès au Hub.

### Format de la clé publique {#format-of-the-public-key}

La clé publique complète est le texte hexadécimal en minuscules des parties suivantes, dans cet ordre :

| Partie | Taille |
| --- | --- |
| Point P-521, non compressé (SEC 1) | 133 octets |
| Clé d’encapsulation ML-KEM-1024 | 1 568 octets |
| Clé publique SLH-DSA-SHAKE-256f | 64 octets |

La forme courte est le condensat SHA-256 de ces octets, écrit en 64 chiffres hexadécimaux. `leapmux daemon worker status` affiche le condensat à la ligne `Key SHA-256`. Le journal du Worker contient les deux formes dans l’enregistrement `worker initialized`, sous les noms `public_key_hex` et `key_sha256`.

### Où les clients mémorisent les clés {#where-clients-remember-the-keys}

Un client fait confiance aux clés d’un Worker lors du premier contact, une fois la signature vérifiée et le Ping réussi, puis il les enregistre. C’est la confiance à la première utilisation (trust on first use, TOFU). À ce moment, seul le Hub affirme que les clés appartiennent au Worker, et le client ne peut pas le vérifier. Par la suite, le client ne se connecte pas lorsque les clés diffèrent.

| Client | Emplacement | Ce qui se passe lorsque la clé est différente |
| --- | --- | --- |
| Navigateur et LeapMux Desktop | La base de données `leapmux-trust` du navigateur, distincte pour chaque compte. Les entrées expirent après un an sans utilisation. | L’application affiche les deux clés et vous demande comment procéder. |
| Commande `leapmux` | `pins.json`, un fichier par Hub, dans le répertoire d’état de la commande | La commande s’arrête et affiche le nouveau condensat. |
| Un Worker qui se connecte à un autre Worker, ou qui lui envoie une modification | `cross-worker-pins.json` dans le répertoire d’état du Worker | La connexion échoue et indique le nouveau condensat. L’autre Worker ne reçoit aucune modification. |

Un tunnel de LeapMux Desktop utilise les clés de l’application. Il conserve la clé avec laquelle il a démarré, et il s’arrête lorsque le Hub en annonce une autre.

La page [Vos machines (Workers)](/docs/machines/workers/) contient les étapes pour comparer une clé modifiée et pour supprimer une clé enregistrée.

## Conformité {#conformance}

L’implémentation en Go (Worker et commande `leapmux`) et l’implémentation en TypeScript (navigateur et LeapMux Desktop) exécutent les mêmes vecteurs de test pour la transcription du handshake, la dérivation des clés et le remplacement des clés.

## Pages associées {#related}

- La page [Modèle de confiance](/docs/security/trust-model/) indique ce que le canal protège et ce qu’il ne protège pas.
- La page [Chiffrement et données](/docs/security/encryption-and-data/) décrit le chiffrement de la base de données du Hub.
