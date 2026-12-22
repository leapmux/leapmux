---
title: "Options SSH et clés d’hôte"
description: "Définissez l’utilisateur, le port, la clé, le dossier, le transport et la source du programme d’une machine SSH, et voyez quelles clés d’hôte LeapMux accepte."
type: docs
weight: 4
source_blob: 85f4100e75dce53a9e6543657f7b7f45bc963970
---

Cette page explique les options d’une machine à laquelle LeapMux [se connecte via SSH](/docs/machines/ssh-hosts/), ainsi que les règles relatives à sa clé d’hôte. La plupart des machines ne nécessitent aucune option, car LeapMux lit votre fichier `~/.ssh/config`.

Un Worker exécute `ssh` pour vous. Cette page l’appelle la passerelle. En mode Solo, la passerelle est votre propre ordinateur. Pour les autres installations, consultez la section [Choisir la machine qui exécute ssh](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh).

## Options avancées {#advanced-options}

Dans le formulaire **Connect SSH Host**, cliquez sur **Advanced Options**. Pour ouvrir le formulaire d’une machine enregistrée, choisissez **Edit SSH Host…** dans son menu, dans la section **Workers**. Un champ vide utilise la valeur de votre fichier `~/.ssh/config`.

| Option | Effet | Valeur par défaut |
| --- | --- | --- |
| **User**, **Port**, **ProxyJump** | Remplacent les valeurs de votre configuration SSH | |
| **Identity file** | La clé privée à utiliser. Elle doit se trouver dans `~/.ssh`. | |
| **Remote dir** | L’emplacement où LeapMux conserve son programme et ses données sur la machine | `~/.local/share/leapmux/ssh-worker` |
| **Binary source** | [La façon dont LeapMux transfère son programme sur la machine](#binary-source) | **Auto** |
| **Transport** | [La façon dont la machine accède au Hub](#transport) | **Auto** |
| **Auto-connect when LeapMux starts** | Connecte la machine après chaque démarrage de LeapMux | Désactivée |
| **Forward local SSH agent** | Permet aux programmes de la machine d’utiliser vos clés SSH. N’activez cette option que pour une machine à laquelle vous faites confiance. | Désactivée |
| **Require non-interactive SSH only** | Ne demande jamais de mot de passe ni de phrase secrète | Désactivée |

## Transport {#transport}

Le transport est la liaison entre la machine et le Hub, c’est-à-dire le composant de LeapMux qui transmet les messages. **Auto** utilise toujours **SSH bridge**.

| | **SSH bridge** | **Direct** |
| --- | --- | --- |
| Trajet du trafic | À travers la connexion SSH | De la machine au Hub |
| Ce à quoi la machine doit accéder | Rien | L’adresse HTTP ou HTTPS du Hub |
| Lorsque la passerelle est éteinte | Vous ne pouvez pas accéder à la machine | Vous pouvez toujours accéder à la machine |
| Après **Disconnect SSH** | La machine est hors ligne | La machine reste en ligne |

Choisissez **Direct** lorsque vous utilisez un Hub sur un serveur, que la machine peut ouvrir l’adresse de ce Hub et que vous voulez accéder à la machine lorsque la passerelle est éteinte.

### Transport Direct en mode Solo {#direct-in-solo-mode}

En mode Solo, conservez **Auto**. Le Hub s’exécute alors sur votre propre ordinateur : vous ne pouvez donc pas accéder à la machine lorsque cet ordinateur est éteint. **Direct** n’y change rien.

Si vous voulez tout de même utiliser **Direct**, donnez d’abord à votre ordinateur une adresse que la machine peut ouvrir :

1. [Ajoutez une adresse réseau](/docs/machines/phone-and-other-devices/) à laquelle la machine peut accéder. Choisissez une seule adresse, et non **All interfaces**.
2. Si vous utilisez `leapmux up`, ou si vous avez ajouté plusieurs adresses, ouvrez **Preferences → Administration → General**. Dans **Public base URL**, indiquez l’adresse destinée à la machine, par exemple `http://192.168.1.20:4327`.

Sans ces étapes, la machine ne reçoit aucune adresse, ou en reçoit une qui contient `127.0.0.1` ou `localhost`. Une telle adresse ne fonctionne que sur votre propre ordinateur : la machine n’est donc jamais en ligne.

## Source du programme {#binary-source}

LeapMux a besoin de son propre programme sur la machine. **Auto** utilise la première source qui fonctionne :

1. Une copie de la même version, que LeapMux a déjà placée sur la machine
2. Une commande `leapmux` de la même version, installée sur la machine
3. Le programme de la passerelle, si les deux machines ont le même système
4. Un téléchargement de la version publiée, par la machine elle-même ou par la passerelle

Les autres choix restreignent la provenance du programme :

| Choix | Ce que LeapMux utilise |
| --- | --- |
| **Upload** | La copie déjà présente. S’il n’y en a pas, la passerelle envoie le programme : la machine n’a donc pas besoin d’accès à Internet. |
| **Download** | La copie déjà présente. S’il n’y en a pas, la machine télécharge elle-même la version publiée. |
| **Existing** | Uniquement la commande `leapmux` installée sur la machine. Elle doit avoir la même version que LeapMux sur la passerelle. |

Après [une mise à jour](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine), LeapMux conserve le programme mis à jour pour cette machine, même si vous modifiez **Binary source**. Pour le remplacer, exécutez `leapmux ssh update <host>` dans un terminal en dehors de LeapMux.

## Clés d’hôte {#host-keys}

Une clé d’hôte prouve qu’un serveur est bien la machine attendue. Le paramètre `StrictHostKeyChecking` de la configuration SSH de la passerelle détermine ce que LeapMux fait d’une nouvelle clé et d’une clé modifiée :

| Paramètre | Nouvelle clé | Clé modifiée |
| --- | --- | --- |
| `ask` ou `yes`, y compris lorsque rien n’est défini | LeapMux vous demande confirmation | Refusée |
| `accept-new` | Acceptée | Refusée |
| `no` ou `off` | Acceptée | Acceptée, mais SSH refuse alors les mots de passe et le transfert de l’agent SSH |

Lorsque LeapMux vous demande de confirmer une nouvelle clé, [comparez l’empreinte](/docs/machines/ssh-hosts/#check-the-key-of-the-machine) avant d’accepter la clé. Lorsque LeapMux refuse une clé modifiée, suivez les étapes de la section [SSH host key changed](/docs/machines/ssh-hosts/#ssh-host-key-changed).

## Pages associées {#related}

- [Ajouter une machine via SSH](/docs/machines/ssh-hosts/) : connectez, déconnectez et mettez à jour une machine.
- [Résoudre les problèmes de machines et de réseau](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh) : les messages d’erreur d’une connexion SSH.
- [Modèle de confiance](/docs/security/trust-model/#machines-over-ssh) : ce qu’un Hub compromis peut faire à travers une passerelle.
- [Commandes pour SSH](/docs/reference/commands/workers-and-events/#leapmux-ssh) : les options de commande correspondantes.
