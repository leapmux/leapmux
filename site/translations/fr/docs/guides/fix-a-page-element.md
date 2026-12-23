---
title: "Désigner un élément de page pour le corriger"
description: "Ouvrez le serveur de développement à côté d’un agent, cliquez sur ce qui pose problème et envoyez-le à l’agent avec une remarque, sa ligne source et une image."
type: docs
weight: 3
source_blob: 223f1f250e527916a09b8860d0e471bd6730ff15
---

Un bouton de votre page ne fonctionne pas, et vous ne savez pas dans quel fichier il est défini. Ce guide montre comment cliquer sur ce bouton et l’envoyer à un agent. L’agent reçoit l’élément, une image de celui-ci et, dans la plupart des cas, le fichier source et la ligne.

## Avant de commencer {#before-you-begin}

- Un projet web qui démarre un serveur de développement, par exemple avec `npm run dev`.
- Un agent dans le dossier de ce projet. Consultez la page [Démarrer un agent](/docs/agents/start-an-agent/).

## Envoyer l’élément à l’agent {#send-the-element-to-the-agent}

1. Cliquez sur **New Terminal** dans la barre d’onglets, ouvrez le terminal dans le dossier du projet et démarrez le serveur de développement. Notez son port, par exemple `5173`.
2. Cliquez sur **New Browser** dans la barre d’onglets, ou appuyez sur `⇧⌘B` / `Ctrl+Shift+B`. Saisissez le port dans **URL**, puis cliquez sur **Open**. Votre page apparaît. Le navigateur s’exécute sur la machine de votre agent : cela fonctionne donc aussi pour une machine distante.
3. Cliquez sur l’icône **Select Element** dans la barre d’outils, ou appuyez sur `⇧⌘E` / `Ctrl+Shift+E`.
4. Cliquez sur l’élément qui pose problème. La zone **Element** s’ouvre et affiche le nom de l’élément, sa ligne source et une image.
5. Décrivez le problème, par exemple :

   ```text
   Save does nothing after I change the billing email. Find the reason and correct it.
   ```

6. Sélectionnez votre agent dans le menu **To:**, puis cliquez sur **Send**. L’onglet de l’agent s’ouvre, et l’agent commence à travailler. S’il travaille déjà, choisissez **Queue** pour envoyer l’élément après le tour, ou **Steer** pour l’ajouter au tour en cours.

{{< screenshot src="browser-pick-popover" alt="La zone Element au-dessus d’un bouton Save. Elle affiche le nom du bouton, la ligne source src/SaveBar.tsx:8, une image du bouton, une remarque, le menu To et le bouton Send." caption="L’agent reçoit l’élément, sa ligne source, l’image et votre remarque." >}}

## Vérifier la correction {#check-the-correction}

1. Revenez à l’onglet de navigateur. La plupart des serveurs de développement rechargent la page après la modification d’un fichier. Si ce n’est pas le cas du vôtre, cliquez sur **Reload**.
2. Testez de nouveau l’élément. Si le problème persiste, sélectionnez l’élément une nouvelle fois et indiquez à l’agent ce que vous voyez maintenant.
3. Pour laisser l’agent tester lui-même la page, cliquez sur **Hand Back**. La ligne située au-dessus de la page indique alors **Agents control this browser** (les agents contrôlent ce navigateur). Demandez à l’agent de cliquer sur l’élément et de vous indiquer le résultat.

## Confier toute la correction à l’agent {#let-the-agent-do-all-of-it}

Un agent doté des [Agent Skills](/docs/cli/agent-skills/) peut ouvrir la page, trouver le problème et vérifier sa propre correction. Envoyez-lui ce message :

```text
/leapmux Start the dev server, and open it in a browser tab of LeapMux. Change the billing email and click Save. Find out why nothing happens, correct it, and check the page again.
```

## Depuis la ligne de commande {#from-the-command-line}

Exécutez ces commandes dans un onglet de terminal de LeapMux. Remplacez `5173` par votre port. La première commande ouvre la page dans un nouvel onglet de navigateur :

```sh
leapmux browser open http://localhost:5173 --focus
```

Sélectionnez un élément dans cet onglet, comme aux étapes 3 et 4. Si la ligne au-dessus de la page indique que des agents contrôlent celle-ci, LeapMux prend le contrôle pour la sélection. Revenez ensuite à l’onglet de terminal. Cette commande affiche ce que vous avez sélectionné et enregistre l’image dans un fichier :

```sh
leapmux browser picks --all --save-crops
```

La page [Laisser un agent utiliser le navigateur](/docs/cli/agent-browser/) répertorie les commandes qui permettent de cliquer, de saisir du texte et de vérifier une page.

## Dans quels cas la ligne source apparaît {#when-the-source-line-appears}

LeapMux lit le fichier source et la ligne dans la version de développement de la page :

- **React et Svelte :** aucune préparation n’est nécessaire.
- **Vue :** LeapMux affiche le fichier. Pour obtenir aussi la ligne, ajoutez `vite-plugin-vue-inspector`.
- **Solid :** ajoutez `solid-devtools`.
- **Toute autre page :** placez un attribut comme `data-source-loc="src/SaveBar.tsx:8"` sur l’élément, ou sur un élément qui l’entoure.

Le fichier doit se trouver dans le dossier de l’onglet de navigateur, et non dans `node_modules`. Le signe `≈` devant le fichier signifie que la ligne peut ne plus être à jour.

## En cas de problème {#if-something-goes-wrong}

- **La zone n’affiche aucune ligne source :** la page n’est pas une version de développement, ou son framework [nécessite un plugin](#when-the-source-line-appears). L’agent peut tout de même trouver l’élément grâce à son nom et à son code HTML.
- **La page ne s’ouvre pas :** assurez-vous que le serveur de développement s’exécute sur la même machine que le navigateur. Laissez **URL** vide et cliquez sur **Open** pour voir les serveurs de cette machine.
- **La page ignore vos clics :** un agent la contrôle. Cliquez sur **Take Control**.

## Étapes suivantes {#next-steps}

- [Relire une modification et envoyer des commentaires](/docs/guides/review-a-change/) : lisez la correction avant de la valider dans un commit.
- [Onglets de navigateur](/docs/workspace/browser/) : connectez-vous à un compte, testez une mise en page pour téléphone et enregistrez ce qui se passe dans un onglet.
