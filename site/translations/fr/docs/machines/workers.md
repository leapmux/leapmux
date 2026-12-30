---
title: "Vos machines (Workers)"
description: "Lisez la liste Workers : voyez quelle machine est en ligne, reconnectez-la, arrêtez-la, redémarrez-la ou mettez-la à jour, et vérifiez une clé qui a changé."
type: docs
weight: 2
source_blob: 9c41bac13184e5849a3b9d7adb97f0f737246c50
---

Cette page présente la section **Workers** de la barre latérale gauche. Cette section affiche les machines qui exécutent vos agents et vous permet de gérer chacune d’elles.

Un Worker est le composant de LeapMux qui s’exécute sur une machine et y démarre les agents, les terminaux et les onglets de navigateur. En mode Solo, LeapMux en démarre un de lui-même sur votre propre ordinateur. Chaque machine que vous ajoutez possède sa propre ligne.

## Lire la liste {#read-the-list}

{{< screenshot src="workers-sidebar-ssh" alt="La section Workers avec quatre machines : ml-train avec une icône de processeur bleue et un badge SSH, gpu-devbox avec une icône Linux orange, Local avec une icône macOS sarcelle (chacune avec un point vert), et staging-box avec un point orange, le texte Unknown host key et le bouton Verify Key" caption="Chaque ligne correspond à une machine. Son icône colorée l’identifie dans toute l’application, et le point indique son état." >}}

- **Point vert :** la machine est en ligne.
- **Point rouge :** la machine est hors ligne. Ses onglets affichent leur dernier contenu, et vous ne pouvez pas les utiliser.
- **Point orange :** la machine requiert votre attention. La ligne située sous le nom en indique la raison.
- **Badge SSH :** LeapMux se connecte à cette machine [via SSH](/docs/machines/ssh-hosts/).

Chaque machine reçoit une icône correspondant à son système d’exploitation (Linux, macOS ou Windows) et une couleur de la palette du thème actif lors de son enregistrement ou de son premier démarrage. Lorsque vous disposez de plusieurs machines, LeapMux affiche l’icône colorée de la machine sur les checkouts, les dossiers et les onglets afin que vous puissiez identifier la machine à laquelle appartient chaque élément. Sur la ligne d’un espace de travail qui n’a qu’un seul emplacement, l’icône précède le titre. Les onglets situés dans un checkout ou un dossier n’affichent pas à nouveau l’icône de la machine, sauf si un onglet enfant s’exécute sur une autre machine.

Cliquez sur une ligne pour voir les [tunnels](/docs/machines/tunnels/) vers cette machine. Ouvrez son menu `⋯`, ou cliquez sur la ligne avec le bouton droit, pour voir sa version, son système d’exploitation et toutes les actions — y compris **Check Agents…** (qui ouvre **Preferences → Agents** avec cette machine dépliée) et **Automation Runs…** (qui définit combien d’[exécutions d’automatisation](/docs/automations/runs/#cleanup-of-old-runs) terminées sont conservées sur cette machine). Double-cliquez sur le nom pour le modifier.

### Modifier l’icône et la couleur d’une machine {#change-a-machines-icon-and-color}

{{< screenshot src="worker-appearance-dialog" alt="La boîte de dialogue Customize Worker pour gpu-devbox affichant un aperçu en direct avec un exemple de ligne de checkout, treize pastilles de couleur du thème avec l’orange sélectionné, un bouton Random, des onglets de catégories d’icônes, un champ de recherche et une grille d’icônes" caption="Choix d’une couleur du thème et d’une icône pour une machine." >}}

1. Cliquez sur l’icône de la machine dans **Workers**, ou ouvrez son menu `⋯` et choisissez **Change Icon & Color…**.
2. Choisissez une couleur dans la palette du thème, ou cliquez sur **Random** pour en obtenir une autre.
3. Choisissez une icône, puis cliquez sur **Save**. La catégorie **OS & Devices** comprend des distributions Linux comme Ubuntu, Debian et Fedora. La catégorie **Server & Cloud** comprend des plateformes comme Docker et Kubernetes. Utilisez le champ de recherche pour trouver une icône dans toutes les catégories, y compris dans la collection complète de Lucide.

Ce choix est enregistré sur la machine et s’adapte automatiquement lorsque vous changez de thème. Vous pouvez également passer `--icon` et `--icon-color` à `leapmux daemon worker register`. Utilisez par exemple `--icon os:ubuntu`, `--icon platform:docker` ou `--icon lucide:rocket`.

Lorsque vous démarrez un agent, un terminal ou un onglet de navigateur, c’est le menu **Worker** du lanceur qui détermine la machine.

## Ajouter une machine {#add-a-machine}

| Votre situation | Que faire |
| --- | --- |
| Vous pouvez accéder à la machine avec `ssh` | Cliquez sur `>_` dans l’en-tête de la section. Consultez la page [Ajouter une machine via SSH](/docs/machines/ssh-hosts/). |
| Vous ne pouvez pas y accéder avec `ssh`, elle fonctionne sous Windows ou elle doit rester accessible lorsque votre ordinateur est éteint | Cliquez sur **+** dans l’en-tête de la section. Consultez la page [Ajouter une machine sans accès SSH](/docs/machines/outbound-worker/). |
| Il s’agit de cet ordinateur, et LeapMux Desktop est connecté à un Hub sur une autre machine | Activez **Preferences → Desktop → Run local Worker on this device** |

Le Worker local de la dernière ligne s’exécute tant que LeapMux Desktop est ouvert et que vous êtes connecté à votre compte. Ses agents s’arrêtent lorsque vous vous déconnectez, choisissez **Switch Mode…** ou quittez l’application.

## Lorsqu’une machine est hors ligne {#when-a-machine-is-offline}

Un Worker se reconnecte de lui-même. Il attend plus longtemps après chaque échec, mais jamais plus d’environ quatre minutes. Ne redémarrez pas le Worker pour accélérer la reconnexion, car un redémarrage met fin à ses agents et à ses shells.

La ligne située sous le nom vous indique le problème :

| Texte | Signification | Bouton |
| --- | --- | --- |
| **Worker offline** | La machine n’a aucune connexion au Hub | **Refresh Status** actualise l’état |
| **Connection interrupted** | La machine est en ligne, mais cette fenêtre a perdu sa connexion avec elle | **Retry Connection** relance immédiatement la connexion |
| **Reconnecting…** | Le Worker local de cet ordinateur attend sa prochaine tentative | **Reconnect** relance immédiatement la connexion |
| **Local Worker failed** | Le Worker local de cet ordinateur n’a pas démarré | **Retry Local Worker** le démarre de nouveau |
| **SSH disconnected** ou **Sign-in required** | LeapMux a perdu la connexion SSH | Consultez la section [Se reconnecter](/docs/machines/ssh-hosts/#reconnect) |
| **Unknown host key** | L’ordinateur qui exécute `ssh` ne connaît pas la clé de cette machine SSH | **Verify Key** affiche la clé, afin que vous puissiez [la comparer](/docs/machines/ssh-hosts/#check-the-key-of-the-machine) |
| **Host key changed** | La machine SSH présente une autre clé qu’auparavant | **Verify Key** affiche la nouvelle clé et [les étapes à suivre](/docs/machines/ssh-hosts/#ssh-host-key-changed) |

Si la ligne indique qu’une passerelle est hors ligne, démarrez la machine que cette ligne mentionne. C’est elle qui établit la [connexion SSH](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh) avec la machine concernée.

Si une machine reste hors ligne, vérifiez qu’elle est allumée, qu’elle n’est pas en veille et qu’elle est connectée au réseau. Exécutez-y ensuite `leapmux daemon worker status`. Pour d’autres causes, consultez la page [Résoudre les problèmes de machines et de réseau](/docs/troubleshooting/workers-and-network/).

## Arrêter ou redémarrer une machine {#stop-or-restart-a-machine}

L’arrêt comme le redémarrage mettent fin à tous les agents, shells, onglets de navigateur et tunnels de cette machine, dans tous les espaces de travail. La machine reste enregistrée, et LeapMux conserve les conversations ainsi que le dernier écran de chaque terminal. Si cette machine connecte d’autres machines via SSH, ces connexions prennent fin elles aussi, mais les agents de ces autres machines continuent de s’exécuter.

1. Ouvrez le menu de la machine, puis choisissez **Restart Worker…** ou **Stop Worker…**.
2. Ouvrez **View Affected Tabs** et vérifiez que rien d’important n’est en cours d’exécution.
3. Cliquez sur **Restart Worker** ou **Stop Worker**. Lorsque des tâches sont en cours, le bouton de redémarrage affiche **Stop Work and Restart**. Si vous attendez plus de 60 secondes, cliquez d’abord sur **Check Again**, car la liste peut ne plus être à jour.

Après un redémarrage, les agents redémarrent d’eux-mêmes et conservent leurs conversations. Un tour que le redémarrage a interrompu ne reprend pas. Consultez la section [Ce que vous retrouvez après un arrêt](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop).

Après un arrêt, la façon de redémarrer dépend du mode d’exécution du Worker :

| Mode d’exécution du Worker | Comment le démarrer de nouveau |
| --- | --- |
| Service en arrière-plan | Exécutez `leapmux daemon worker start` sur la machine. Il démarre aussi à la prochaine ouverture de session ou au prochain démarrage du système. |
| Via SSH | Choisissez **Connect SSH** ou **Reconnect SSH** dans le menu de la machine |
| Worker local de LeapMux Desktop | Réactivez **Run local Worker on this device** |
| Dans un terminal avec `leapmux daemon worker run` | Exécutez de nouveau la commande |

LeapMux désactive les actions qui ne fonctionnent pas pour la machine concernée :

- **Votre propre ordinateur en mode Solo :** le Worker fait partie de LeapMux lui-même. Quittez LeapMux Desktop et rouvrez-le, ou exécutez `leapmux daemon solo restart`.
- **Worker local de LeapMux Desktop :** vous ne pouvez l’arrêter que depuis cet ordinateur. Pour redémarrer le Worker, redémarrez l’application.
- **Conteneur :** vous pouvez redémarrer le Worker, mais seul votre outil de gestion de conteneurs peut l’arrêter.
- **Une machine hors ligne, ou un Worker qui s’exécute avec des droits d’administrateur :** utilisez les commandes sur la machine elle-même.

Si la boîte de dialogue affiche **Restart unconfirmed** ou **Stop unconfirmed**, LeapMux a perdu la connexion avant de constater le résultat. Vérifiez la machine avant de réessayer.

**Restart Hermes Gateway…**, dans le même menu, contrôle un autre service. Consultez la page [Redémarrer la passerelle Hermes](/docs/agents/hermes-gateway/).

## Lorsqu’une machine a une autre version {#when-a-machine-has-another-version}

Une machine devrait exécuter la même version de LeapMux que le Hub. Avec une autre version, certains onglets ne peuvent pas se rouvrir. La ligne située sous le nom affiche l’un de ces textes :

- **Update available :** LeapMux peut mettre à jour cette machine SSH pour vous. Cliquez sur **Update**. Consultez la section [Mettre à jour LeapMux sur la machine](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine).
- **Newer than Hub** ou **Build mismatch :** cliquez sur **Details** pour comparer les versions et copier la commande.

Pour un service en arrière-plan, installez sur la machine la même version que celle du Hub, puis redémarrez-y le Worker. Cette opération met fin à ses agents et à ses shells. La page [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/) décrit les étapes, y compris pour un conteneur.

## Lorsque la clé d’une machine a changé {#when-the-key-of-a-machine-changed}

Chaque Worker possède une clé qui prouve son identité. LeapMux mémorise la clé lors de la première connexion. Si la clé est différente par la suite, LeapMux n’envoie rien à la machine et ouvre **Worker public key changed**.

Ce cas est rare. Un Worker conserve sa clé, et une machine que vous enregistrez de nouveau est considérée comme une nouvelle machine, sans cet avertissement. Une clé différente peut signifier qu’un autre programme se fait passer pour votre machine. Vérifiez la clé avant de l’accepter.

{{< screenshot src="worker-key-mismatch" alt="La boîte de dialogue Worker public key changed avec la valeur SHA-256 et la clé publique complète, attendues et annoncées, et les boutons Reject et Accept" caption="Comparez la valeur Announced avec la valeur affichée sur la machine elle-même." >}}

1. Copiez la valeur **SHA-256** située sous **Announced**, puis cliquez sur **Reject**.
2. Ouvrez un shell sur la machine sans passer par LeapMux, par exemple avec `ssh`.
3. Affichez l’état du Worker :

   ```bash
   leapmux daemon worker status
   ```

4. Comparez la ligne `Key SHA-256` avec la valeur que vous avez copiée.
5. Si les valeurs sont identiques, ouvrez le menu de la machine dans **Workers**, puis choisissez **Verify Worker Key…**. Dans la boîte de dialogue, cliquez sur **Accept**, puis cliquez de nouveau dessus pour confirmer.
6. Si les valeurs diffèrent, n’acceptez pas la clé. Prévenez la personne qui gère le Hub.

La commande de l’étape 3 est différente pour ces machines :

- **Un ordinateur avec LeapMux Desktop en mode Solo, ou avec `leapmux up` :** `leapmux daemon solo status`
- **Un Worker dans un conteneur :** `docker exec <container> leapmux daemon worker status`
- **Une machine à laquelle LeapMux se connecte via SSH :** la valeur est `key_sha256` dans la dernière ligne de cette sortie :

  ```bash
  grep 'worker initialized' ~/.local/state/leapmux/ssh-worker/hubs/*/worker.log
  ```

### Lorsqu’une commande refuse la clé {#when-a-command-refuses-the-key}

La commande `leapmux` mémorise les clés séparément de l’application. Lorsqu’elle refuse une clé, elle affiche la nouvelle valeur après `presented`. Comparez cette valeur de la même façon. Si elle est correcte, supprimez l’ancienne clé sur l’ordinateur où la commande a échoué :

```bash
leapmux worker pins list
leapmux worker pins remove <worker>
```

Si la commande utilisait `--hub`, indiquez ici la même valeur pour `--hub`. La connexion suivante enregistre la nouvelle clé.

Un Worker mémorise aussi les clés de vos autres Workers. Il en a besoin pour leur envoyer les modifications des titres de vos espaces de travail et de la mémoire partagée, et pour un tunnel qui démarre dans un onglet. Tant que la clé d’une autre machine diffère de la clé enregistrée, cette autre machine ne reçoit aucune modification, et **Preferences → Memory** l’indique. Après avoir vérifié la nouvelle clé, supprimez la clé enregistrée sur la machine qui refuse la nouvelle :

```bash
leapmux daemon worker cross-worker-pins list
leapmux daemon worker cross-worker-pins remove <worker-id>
```

Pour voir la valeur SHA-256 de chaque clé à laquelle cette application ou ce navigateur fait confiance, ouvrez **Preferences → Advanced → Trusted Worker keys**.

## Supprimer une machine {#remove-a-machine}

**Deregister…**, dans le menu, met fin à tout ce qui s’exécute sur la machine et retire celle-ci de LeapMux. Pour une machine SSH, le menu contient à la place [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove). Pour utiliser de nouveau la machine, ajoutez-la une nouvelle fois. La page [Gérer les Workers](/docs/self-hosting/managing-workers/#remove-a-worker) explique ce qui reste sur son disque.

S’il s’agit de votre seule machine, vous perdez aussi [les titres de vos espaces de travail et la mémoire partagée](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles). La boîte de dialogue vous demande alors d’accepter cette perte.

## Pages associées {#related}

- [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) : l’effet de chaque action sur vos agents.
- [Accéder à un service d’une autre machine](/docs/machines/tunnels/) : les tunnels de cette liste.
- [Modèle de confiance](/docs/security/trust-model/) : pourquoi LeapMux mémorise les clés, et ce qu’un Hub peut voir.
