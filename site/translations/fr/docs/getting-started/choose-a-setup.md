---
title: "Choisir un type d’installation"
description: "Comment exécuter LeapMux : application de bureau ou leapmux up, autres machines via SSH, Hub pour des machines derrière un pare-feu ou Hub pour une équipe."
type: docs
weight: 5
source_blob: 8de471dc3effadef51c87d437353706c2540bfec
---

Cette page vous aide à choisir comment exécuter LeapMux. En cas de doute, commencez par LeapMux Desktop sur un seul ordinateur. Vous pourrez ajouter d’autres machines plus tard.

| Votre situation | Installation | Ce que vous installez | Authentification |
| --- | --- | --- | --- |
| Vous travaillez sur un seul ordinateur | [LeapMux Desktop](#one-computer) avec **Solo** | L’application de bureau | Aucune |
| Des agents doivent fonctionner sans application ouverte, ou vous préférez un navigateur web | [`leapmux up`](#one-computer) | La commande `leapmux` | Un seul mot de passe |
| Votre code se trouve sur des machines auxquelles vous accédez via SSH | L’une des deux solutions ci-dessus, avec [SSH](#more-machines) en plus | Sur les autres machines, uniquement vos agents de programmation | Aucune, ou un seul mot de passe |
| Votre code se trouve sur une autre machine, qui n’a aucun port SSH ouvert ou qui fonctionne sous Windows | [Un Hub, et un Worker sur chaque machine](#more-machines) | La commande `leapmux` sur un serveur et sur chaque machine | Un compte |
| Plusieurs personnes utilisent LeapMux | [Un Hub pour l’équipe](#a-team) | La commande `leapmux` sur un serveur et sur chaque machine | Un compte par personne |

Le Hub est le serveur qui vous authentifie et transmet les messages. Un Worker est le programme qui exécute les agents sur une machine. La page [Fonctionnement de LeapMux](/docs/getting-started/how-it-works/) décrit ces deux composants. Le mode Solo exécute un Hub et un Worker ensemble : vous n’avez donc pas à les mettre en place.

## Un seul ordinateur {#one-computer}

LeapMux Desktop et `leapmux up` utilisent tous deux le mode Solo. Ils affichent la même interface, mais leur fonctionnement diffère :

| | LeapMux Desktop | `leapmux up` |
| --- | --- | --- |
| Affichage | Dans sa propre fenêtre | Dans un navigateur web |
| À la fermeture de la fenêtre | LeapMux s’arrête, sauf si vous activez l’icône de la zone de notification (sous macOS, l’icône de la barre des menus) | LeapMux continue de fonctionner |
| À la fermeture de votre session sur l’ordinateur | LeapMux s’arrête | LeapMux s’arrête, ou continue de fonctionner avec `--startup=boot` |
| Réseau | N’ouvre aucun port réseau | Écoute sur `127.0.0.1:4327`, pour cet ordinateur uniquement |
| Mot de passe | Aucun | À définir lors de la première visite |

Choisissez LeapMux Desktop pour l’ordinateur sur lequel vous travaillez. Choisissez `leapmux up` pour un ordinateur où des agents doivent fonctionner même quand personne n’a ouvert de session, comme un serveur domestique. La page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) compare en détail ces deux solutions.

Toutes deux conservent leurs données dans le même dossier. Elles contiennent donc les mêmes espaces de travail, et une seule des deux peut fonctionner à la fois. Quittez LeapMux Desktop avant d’exécuter `leapmux up`. Pour utiliser la fenêtre de l’application de bureau avec `leapmux up`, sélectionnez **Distributed** sur l’écran de démarrage, puis saisissez `http://127.0.0.1:4327`.

`leapmux up` installe un service qui redémarre à chaque ouverture de session, ou avec l’ordinateur. Si vous souhaitez utiliser de nouveau LeapMux Desktop seul, [supprimez d’abord ce service](/docs/machines/keep-agents-running/#keep-agents-running-with-leapmux-up).

Pour installer l’une ou l’autre de ces solutions, consultez la page [Installer LeapMux](/docs/getting-started/installation/).

## Plusieurs machines {#more-machines}

Un agent s’exécute sur la machine qui contient le code sur lequel il travaille. Installez vos agents de programmation sur cette machine, puis, sur cette même machine, connectez-vous à votre compte dans chacun d’eux. LeapMux ne les copie pas depuis votre ordinateur.

Vous pouvez ajouter une machine de deux façons :

| | [Via SSH](/docs/machines/ssh-hosts/) | [Avec une connexion sortante](/docs/machines/outbound-worker/) |
| --- | --- | --- |
| Ce dont vous avez besoin | Votre ordinateur accède à la machine via SSH | La machine accède à votre Hub. Une installation en mode Solo convient aussi, une fois que vous avez [ajouté une adresse réseau](/docs/machines/phone-and-other-devices/). |
| Installation de LeapMux sur la machine | LeapMux s’installe de lui-même | Vous installez la commande `leapmux` |
| Un Hub sur un serveur est-il nécessaire ? | Non | Uniquement pour utiliser la machine lorsque votre propre ordinateur est éteint |
| Systèmes | Linux (x64, ARM64), macOS sur puce Apple | Linux, macOS sur puce Apple, Windows |
| Ports ouverts sur la machine | SSH | Aucun |
| Pendant la mise en veille de votre ordinateur | Les agents continuent, et vous y accédez de nouveau à la sortie de veille | Les agents continuent. Avec un Hub sur un serveur, vous y accédez depuis n’importe quel autre appareil. |

Choisissez SSH si vous vous connectez déjà à la machine avec `ssh`. Cette solution fonctionne avec LeapMux Desktop et avec `leapmux up`.

Choisissez la connexion sortante si la machine se trouve derrière un pare-feu ou un routeur domestique, si elle fonctionne sous Windows, ou si vous devez y accéder lorsque votre propre ordinateur est éteint. La machine se connecte à l’un des Hubs suivants :

- **Un Hub sur un serveur :** vous pouvez utiliser la machine à tout moment et depuis n’importe quel appareil. La page [Héberger un Hub sur votre serveur](/docs/guides/host-a-hub/) décrit sa mise en place du début à la fin.
- **LeapMux sur votre propre ordinateur, en mode Solo :** cette solution convient si la machine peut accéder à une adresse réseau de votre ordinateur, par exemple dans le même réseau domestique ou le même VPN. [Ajoutez d’abord cette adresse](/docs/machines/phone-and-other-devices/). Vous ne pouvez utiliser la machine que lorsque LeapMux fonctionne sur votre ordinateur.

Lorsque LeapMux Desktop est connecté à un Hub, il peut aussi exécuter des agents sur votre propre ordinateur. Activez **Run local Worker on this device** dans **Preferences → Desktop**.

## Un téléphone ou un deuxième ordinateur {#a-phone-or-a-second-computer}

Tous les appareils qui ouvrent le même Hub affichent les mêmes espaces de travail.

- **Avec une installation en mode Solo :** définissez un mot de passe, et configurez LeapMux pour qu’il écoute sur une adresse réseau. La page [Utiliser un téléphone ou un autre ordinateur](/docs/machines/phone-and-other-devices/) indique la procédure et les règles de sécurité.
- **Avec un Hub sur un serveur :** ouvrez son adresse dans le navigateur de l’appareil, puis connectez-vous à votre compte.

## Une équipe {#a-team}

Exécutez un seul Hub sur un serveur. Chaque personne reçoit un compte et ajoute les machines qu’elle utilise. LeapMux sépare les comptes : personne ne voit les espaces de travail, les agents ou les terminaux d’une autre personne, et il n’existe aucun moyen de les partager.

1. Commencez par la page [Héberger un Hub sur votre serveur](/docs/guides/host-a-hub/).
2. Avant que d’autres personnes n’utilisent le Hub, parcourez la page [Liste de contrôle pour la production](/docs/self-hosting/production-checklist/).

Un Hub est vide au départ. Les espaces de travail de votre installation en mode Solo n’y sont pas transférés.

Pour des tests, ou pour un conteneur unique qui regroupe tout, le mode `dev` exécute un Hub et un Worker ensemble, avec des comptes et une authentification. Consultez la page [Modes d’exécution](/docs/self-hosting/run-modes/).

## Étapes suivantes {#next-steps}

- [Installer LeapMux](/docs/getting-started/installation/) : obtenez l’application de bureau ou la commande `leapmux`.
- [Ajouter une machine via SSH](/docs/machines/ssh-hosts/) : exécutez des agents sur une machine à laquelle vous accédez avec `ssh`.
- [Héberger un Hub sur votre serveur](/docs/guides/host-a-hub/) : exécutez un Hub pour vous-même ou pour une équipe.
