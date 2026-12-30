---
title: "Guides"
description: "Guides complets : agents en parallèle, relecture, correction de page, test du travail combiné, agents en CI, hébergement d’un Hub, création d’une application."
type: docs
weight: 2
sidebar:
  open: false
source_blob: f51327a481879741b39d5972c5bdad6b04e2d2fe
---

Chaque guide décrit une tâche du début à la fin. Si vous n’avez pas encore démarré d’agent dans LeapMux, commencez par la page [Démarrage rapide](/docs/getting-started/quick-start/).

## Travailler avec vos agents {#work-with-your-agents}

{{< cards >}}
  {{< card link="/docs/guides/parallel-agents/" title="Exécuter des agents en parallèle" icon="view-grid" subtitle="Répartissez une tâche entre deux agents, chacun dans son propre worktree, et fusionnez les résultats." >}}
  {{< card link="/docs/guides/review-a-change/" title="Relire une modification et envoyer des commentaires" icon="document-text" subtitle="Lisez le diff, renvoyez certaines lignes avec un commentaire et validez la modification dans un commit." >}}
  {{< card link="/docs/guides/fix-a-page-element/" title="Désigner un élément de page pour le corriger" icon="globe-alt" subtitle="Dans votre serveur de développement, cliquez sur l’élément qui pose problème et envoyez-le à l’agent." >}}
  {{< card link="/docs/guides/second-opinion-review/" title="Demander un deuxième avis" icon="users" subtitle="Faites relire la modification par un agent d’un autre fournisseur." >}}
  {{< card link="/docs/guides/verify-parallel-work/" title="Vérifier le travail mené en parallèle avant de fusionner" icon="check-circle" subtitle="Testez les modifications combinées de plusieurs branches, sans modifier vos branches." >}}
{{< /cards >}}

## Automatiser et héberger {#automate-and-host}

{{< cards >}}
  {{< card link="/docs/automations/create-an-automation/" title="Créer une automatisation" icon="clock" subtitle="Exécutez un agent selon un calendrier ou lorsqu’une vérification échoue sur vos propres machines." >}}
  {{< card link="/docs/guides/automations-and-roles/" title="Automatiser les tâches récurrentes avec des rôles" icon="sparkles" subtitle="Combinez rôles de dépôt, paramètres par défaut au démarrage, mémoire partagée et automatisations pour la CI, les résumés et le tri des pull requests." >}}
  {{< card link="/docs/guides/run-in-ci/" title="Exécuter des agents depuis la CI" icon="refresh" subtitle="Compilez sur votre propre machine et obtenez la relecture d’un agent dans un job de CI." >}}
  {{< card link="/docs/guides/host-a-hub/" title="Héberger un Hub sur votre serveur" icon="server" subtitle="D’un serveur Linux vide à un Hub avec HTTPS, un administrateur et deux Workers." >}}
  {{< card link="/docs/guides/build-an-app/" title="Créer une application qui utilise LeapMux" icon="code" subtitle="Enregistrez votre propre application, obtenez un jeton et effectuez un premier appel." >}}
{{< /cards >}}
