# Orion

> **Statut — dernière vérification : 2026-12-08.**
> **Version : 2.0.3** (état documenté ; les derniers commits visibles mentionnent
> v2.0.2 — dérive de version connue, à aligner sur le fichier `VERSION` avant toute
> release).
> **État : actif, mais fragile en production.** Dernier commit 2026-10-19
> (merge #469). **21 issues ouvertes**, dont **2 incidents de production ouverts
> depuis août 2026** (voir « Incidents ouverts » ci-dessous).
> **Ne pas déployer en production sans avoir lu ces deux incidents.**

Orion est le runtime local d'exécution broadcast. Il admet les capsules signées
ZabCanvas, exécute leurs programmes Blue validés, expose les contrats opérateur
et publie les mutations LSML au récepteur LSDP natif partagé. Solar rend ces
documents avec Vision. Un changement de scène ne compile aucun bundle Solar.

Program et Preview ont chacun leur instance Blue et leur ressource native.
Les stream-rules ont leurs propres instances et survivent au changement de scène.
Le LSML durable stream-control conserve les règles activées et l'intention des
applications ; le contrôleur de processus maintient leur état réel, dont Marker.

## Ce que c'est

- Le **runtime d'exécution des shows** de la plateforme ZabLaboratory : il prend
  une capsule signée (scène + programme Blue validé) et l'exécute localement.
- Un service **stateless** (depuis #15 / #331) : pas de base de données, pas
  d'état durable propre — l'état durable vit dans le LSML stream-control et
  dans les projections.
- Le point d'admission unique des scènes : référence signée, digests
  (`artifact_set_digest`, `scene_digest`, `scene_version` — ces valeurs
  peuvent différer), bail de commit par voie, barrière native.

## Ce que ce N'EST PAS

- **Pas un moteur de rendu.** Orion ne rend rien à l'écran : Solar rend avec
  Vision, Pulsar compose et diffuse. Orion orchestre.
- **Pas un service de diffusion.** Il ne touche ni à l'encodage ni au RTMP.
- **Pas l'ancien Orion « stream + WHIP / MediaMTX ».** Le modèle d'avant juin 2026
  (`/orion/api/v1/streams`, `start`/`stop`, `mediamtx_path`, `whip_endpoint`)
  n'existe plus. Les clients qui parlent encore ce modèle (par exemple mPrism)
  ne peuvent plus parler à l'Orion actuel.
- **Pas un service déployable tel quel en production aujourd'hui** : voir les
  incidents ouverts ci-dessous.

## Place dans l'écosystème

```
ZabCanvas (authoring, capsules signées)
  → Orion (Go, loopback 4007) : exécute Blue, publie LSML via LSDP natif
      ├─ Solar (rendu de scènes versionnées) → Vision rend (Rust GPU)
      └─ Pulsar (OBS headless, Windows) : composition / encodage / RTMP
  → Prism (station Electron) : pilote Orion via ZabGate
```

Dépôts liés (org `ZabLaboratory`, sauf mention) :

- [Prism](https://github.com/ZabLaboratory/Prism) — station de contrôle qui pilote Orion.
- [Solar](https://github.com/ZabLaboratory/Solar) — runtime de rendu des scènes.
- [Blue](https://github.com/ZabLaboratory/Blue) — moteur de blueprints exécuté par Orion.
- [Pulsar](https://github.com/ZabLaboratory/Pulsar) — moteur de diffusion headless.
- [ZabCanvas](https://github.com/ZabLaboratory/ZabCanvas) — auteur des capsules signées.
- [Lumencast](https://github.com/Lumencast/lumencast-protocol) (org `Lumencast`) — standard LSDP/1 + LSML.
- [mPrism](https://github.com/ZabLaboratory/mPrism) — **déprécié** : incompatible avec cet Orion stateless.

Dépendances notables (`go.mod`) : `Lumencast/lumencast-go v0.3.2` avec un
`replace` vers `./third_party/lumencast-go` (**fork vendu dans le dépôt**),
`Blue/runtime/go v0.1.1`, pgx, prometheus. Go 1.26.

## Incidents ouverts — à lire avant tout usage en production

**Vérifiés ouverts le 2026-12-08 (21 issues ouvertes au total) :**

- **#399 — [INCIDENT] Orion redémarre entièrement toutes les ~6 min en prod —
  rotation workload mTLS appelle `docker restart`.** Ouvert depuis le 2026-08-17.
  C'est le risque n° 1 du dépôt.
- **#398 — [INCIDENT] `prepare-preview` projette sur le fil de l'antenne —
  MirrorFor cable en dur, slot ignoré.** Ouvert depuis le 2026-08-17.
  Un prepare-preview peut atteindre l'antenne.

Autres issues ouvertes notables : #396 (gate `boundLeafSet` inactif),
#340 / #339 (retrait DB/runtime/credentials legacy et cutover borné),
#318 (clearance Bastion sur le régime d'accès du dépôt de build, ADR 018),
#292 / #286 / #285 / #283 (overlay-apps et routes opérateur),
#274 (collapse au lieu de drop silencieux quand le buffer WS est plein),
#24 (wire LSDP/1.1 via lumencast-go, ADR 007).

## Responsabilités

| Responsabilité | Propriétaire | Contrat |
|---|---|---|
| Démarrage et autorité locale | cmd/orion/main.go | Loopback et secret de handshake par requête |
| Admission de scène | internal/api/scene_intent.go | Référence signée, digests, bail de commit par voie, barrière native |
| Exécution Blue | internal/bluehost et internal/bluewire | Step initial avant ticks ; calls/awaits typés, événements bornés |
| Capacités | internal/providers et bluehost/effect_*.go | Disponibilité configurée et politique Preview explicite |
| Publication et reprise native | internal/lsdpreception | Identité de transaction conservée, queue bornée, refus des issues ambiguës |
| Règles et processus locaux | internal/streamcontrol | Intention atomique durable, PID possédé, réconciliation et OFF |
| Affichage et médias | Solar, Vision, Pulsar | Révision source exacte, textures caméra, composition CEF |

L'adresse source est artifact_set_digest ; Blue et l'interface opérateur utilisent
scene_digest. Ces valeurs peuvent différer. L'hôte applicatif lance le nœud natif
avec le serveur packagé Solar ; Orion le vérifie et l'utilise sans second daemon.

## Surface opérateur et diagnostic

HTTP écoute sur loopback 4007, les diagnostics sur 4017 par défaut.
internal/api/public.go est le propriétaire canonique des routes.

| Entrée | Comportement |
|---|---|
| POST /api/v1/host/scene-intent | Admission Preview ou Take Program |
| GET /api/v1/host/status | Identités chargées et dernière projection |
| GET /api/v1/cockpit/contracts | Inputs source, triggers et awaits |
| POST /api/v1/operator/call/{blueprint}/{entrypoint} | Appel opérateur admis |
| POST /api/v1/operator/resolve/{blueprint}/{await} | Résolution typée |
| GET /api/v1/runtime/host-surface | Capacités, disponibilité, limites et état de livraison native |
| GET /api/v1/show/stream-rules | Instances globales activées |
| GET /api/v1/show/overlay-apps | État réel PID/running/error |
| GET /api/v1/ready | Dépendance native et contrôleur local vérifiés |

Les ressources de rendu sont solar/program, solar/preview, solar/generations et
solar/sessions. orion/state porte les projections de contrôle. Les anciennes
routes push/store et LSDP/1 de rendu ne sont pas enregistrées par l'exécutable.
Les modules de compatibilité conservés ont des consommateurs/tests explicites.

**Attention :** les ADR et runbooks anciens de ce dépôt sont des **traces
historiques, pas la vérité des routes** — `internal/api/public.go` fait foi.
Ne pas se fier à une ADR pour une route sans vérifier le code.

## Développement et qualification

```sh
go test ./...
go vet ./...
staticcheck ./...
go build -o ./bin/orion ./cmd/orion
```

Consulter .env.template et internal/config pour les paramètres réels : secret
local, adresse/ressource native, clés de confiance Canvas et capsules exactes.
Un port ouvert ne prouve pas la readiness. Les tests natifs/Marker sont opt-in ;
un skip ne compte jamais comme preuve d'exécution complète.

- [Carte des fonctionnalités](docs/development/scene-feature-map.md)
- [Frontière source et rendu](docs/development/source-render-boundary.md)
- [Ajouter une capacité](docs/development/extending-orion.md)
- [Reprise native](docs/runbooks/native-recovery.md)
- [Maturité locale et preuves](docs/development/maturity.md)
- [Publication native](internal/lsdpreception/README.md)
- [Contrôle durable](internal/streamcontrol/README.md)

## Limites honnêtes

- Cette migration est qualifiée localement, sans publication ni déploiement.
- Un petit LSML déclarant une scène désirée ne déclenche pas encore l'admission
  coordonnée Blue/contrats/Solar.
- La synchronisation et le transfert d'autorité Prism restent hors de ce périmètre.
- Les limites courantes sont dans la frontière source.
- Architecture rigoureuse (bail de commit par voie, barrière native, refus des
  résultats ambigus, digests distincts), mais les deux incidents de production
  ci-dessus sont ouverts depuis août 2026 et non fermés.
