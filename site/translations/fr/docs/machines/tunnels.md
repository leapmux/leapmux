---
title: "Accéder à un service d’une autre machine"
description: "Accédez à la base de données, au serveur de développement ou au service SSH d’une autre machine par un port local, avec LeapMux Desktop ou leapmux tunnel."
type: docs
weight: 7
source_blob: 124823e34a27269d61b9b7dddd6af498589a83ed
---

Un tunnel rend un port d’une autre machine disponible sur votre propre ordinateur. Utilisez-le pour connecter un client de base de données, un script ou `ssh` à un service auquel seule l’autre machine peut accéder. Le trafic passe par LeapMux avec un chiffrement de bout en bout : vous n’ouvrez donc aucun port sur l’autre machine.

Pour consulter une page web servie par une autre machine, vous n’avez pas besoin de tunnel. Ouvrez un [onglet de navigateur](/docs/workspace/browser/) sur cette machine, puis saisissez le port dans le champ d’adresse, par exemple `5173`.

## Choisir une méthode {#choose-a-way}

| Votre objectif | Méthode |
| --- | --- |
| Cliquer au lieu de saisir une commande | [**Add Tunnel…** dans LeapMux Desktop](#in-leapmux-desktop) |
| Ouvrir un port depuis un shell ou un script de votre ordinateur | [`leapmux tunnel forward`](#from-a-shell) |
| Utiliser `ssh` avec une machine derrière un pare-feu | [`leapmux tunnel connect`](#use-ssh-through-leapmux) |
| Donner à un agent accès à un port d’une autre machine | [Les mêmes commandes dans un onglet](#from-a-tab-in-leapmux) |

Dans un navigateur web, le menu ne contient pas **Add Tunnel…**, car une page web ne peut pas ouvrir de port sur votre ordinateur. Utilisez alors la commande.

## Dans LeapMux Desktop {#in-leapmux-desktop}

1. Dans la section **Workers** de la barre latérale gauche, cliquez avec le bouton droit sur la machine, puis choisissez **Add Tunnel…**.
2. Laissez **Port forwarding** sélectionné.
3. Saisissez le port du service dans **Target port**, par exemple `5432`.
4. Laissez `127.0.0.1` dans **Target address** si le service s’exécute sur cette machine. Pour un service situé sur un autre ordinateur de son réseau, saisissez l’adresse de cet ordinateur.
5. Cliquez sur **Create**. Le tunnel apparaît sous la machine, par exemple `127.0.0.1:5432 → 127.0.0.1:5432`.
6. Connectez votre programme à `127.0.0.1:5432` sur votre propre ordinateur.

Si votre ordinateur utilise déjà ce port, saisissez un port libre dans **Bind port**. **Bind address** n’accepte que votre propre ordinateur, car un tunnel n’a pas de mot de passe. Pour ouvrir le port à votre réseau, utilisez la [commande](#from-a-shell).

Pour mettre fin au tunnel, cliquez dessus avec le bouton droit, puis choisissez **Delete…**. **Delete All Desktop Tunnels…**, dans le menu de la machine, met fin à tous ses tunnels. Ils prennent aussi fin lorsque vous vous déconnectez de votre compte ou quittez LeapMux Desktop.

La liste peut contenir un tunnel que vous n’avez pas ajouté. **Open in System Browser**, dans un [onglet de navigateur](/docs/workspace/browser/), en ajoute un pour afficher une page `localhost` d’une autre machine. Il subsiste jusqu’à ce que vous le supprimiez.

### Accéder à tout un réseau avec SOCKS5 {#reach-a-whole-network-with-socks5}

Choisissez **SOCKS5** pour accéder à de nombreuses adresses du réseau de la machine avec un seul tunnel. LeapMux ouvre un proxy SOCKS5 à l’adresse `127.0.0.1:1080`. Configurez ce proxy dans votre programme, par exemple :

```bash
curl --proxy socks5h://127.0.0.1:1080 http://intranet.example.com/
```

## Depuis un shell {#from-a-shell}

La commande `leapmux` doit être disponible sur votre ordinateur, et vous devez être connecté à votre compte. Consultez la page [Utiliser la ligne de commande](/docs/cli/cli-guide/). Remplacez `db-box` par le nom de votre machine :

```bash
leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:db-box
```

Les trois parties sont le port sur votre ordinateur, l’adresse à laquelle la machine se connecte et le port de cette adresse. Le tunnel reste ouvert jusqu’à ce que vous appuyiez sur `Ctrl+C`. Si le premier port est `0`, LeapMux choisit un port libre et l’affiche.

Pour une machine de votre configuration SSH, utilisez `--ssh <host>` à la place de `--worker`.

Le port n’est ouvert qu’aux programmes de votre ordinateur. Pour l’ouvrir à tout votre réseau, placez une adresse au début, par exemple `0.0.0.0:8080:127.0.0.1:3000`. Le tunnel n’a pas de mot de passe : toute personne présente sur le réseau peut alors utiliser le service.

### Utiliser SSH via LeapMux {#use-ssh-through-leapmux}

`leapmux tunnel connect` connecte directement un programme à un port, sans en ouvrir sur votre ordinateur. Cette commande vous connecte au serveur SSH de `build-box`, bien que vous ne puissiez pas accéder vous-même à cette machine :

```bash
ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:build-box" alice@127.0.0.1
```

Ici, `127.0.0.1` désigne la machine elle-même, car c’est `build-box` qui ouvre la connexion.

## Depuis un onglet de LeapMux {#from-a-tab-in-leapmux}

Un agent ou un script dans un onglet peut exécuter les mêmes commandes. Le port s’ouvre alors sur la machine qui exécute l’onglet, et non sur votre ordinateur. Pour ouvrir un port sur votre propre ordinateur, exécutez la commande dans un shell en dehors de LeapMux.

- Seuls les programmes de cette machine peuvent utiliser le port. LeapMux refuse une adresse comme `0.0.0.0`.
- Sans `--worker`, le tunnel mène à la machine de l’onglet.
- Le tunnel prend fin lorsque la commande se termine ou que l’onglet se ferme.

La section **Workers** affiche le tunnel sous la machine à laquelle il donne accès. Pour mettre fin au tunnel depuis cette section, cliquez sur le tunnel avec le bouton droit, puis choisissez **Stop…**.

## En cas de problème {#if-something-goes-wrong}

- **LeapMux ne parvient pas à ouvrir le port :** un autre programme de votre ordinateur l’utilise. Choisissez une autre valeur pour **Bind port**, ou changez le premier nombre dans la commande.
- **Le tunnel s’ouvre, mais votre programme n’obtient aucune réponse :** le service ne s’exécute pas, ou il utilise une autre adresse. Vérifiez-le dans un terminal sur cette machine.
- **« Stopped. Worker key changed. » :** cliquez sur **Verify Worker Key**, puis [vérifiez la clé de la machine](/docs/machines/workers/#when-the-key-of-a-machine-changed) avant de l’accepter.

## Pages associées {#related}

- [Ajouter une machine via SSH](/docs/machines/ssh-hosts/) : connectez d’abord l’autre machine.
- [Commandes pour les tunnels](/docs/reference/commands/workers-and-events/#leapmux-tunnel) : toutes les options.
- [Cryptographie](/docs/security/cryptography/) : la façon dont un tunnel vérifie la clé de l’autre machine.
