# Orion — contrats

> vérification : 2026-12-08 ; émetteur Continuum ajouté le 2026-12-12
> (mergé sur `main` le 2026-12-11). Version documentée : 2.0.3.

## `orion.scene-control.v1` — sélection déclarative des scènes

- **Rôle :** décision de scène. Document LSML sous `/scene_control` dans
  la ressource native `orion/state` : `desired` / `observed` Program et
  Preview, avec `scene_id`, `scene_version`, `stream_id`.
- **Autorité :** `take-on-air` pour Program, `prepare-preview` pour
  Preview — même corps, même autorité que `scene-intent`, via
  `POST /api/v1/runtime/scene-catalog` (préparation : vérifie les octets
  sans activer ni exécuter Blue).
- **Sémantique :** une sélection valide est nécessaire pour changer ;
  retirer une entrée `desired` ne libère pas la scène courante ; rejouer
  la même sélection n'exécute pas de nouvel on-start ; A → B → A produit
  une nouvelle activation de A. Statuts publiés : `preparing`, `active`,
  `failed`, `superseded` (avec `activation_id` et raison d'échec).
- **Identités :** dans ce document, `scene_version` identifie l'ensemble
  admis (`artifact_set_digest`). Dans `solar/program` et `solar/preview`,
  `scene_version` est l'adresse LSML publiée par Canvas ;
  `x-orion-artifact-set` porte l'identité admise. Ne jamais substituer.
- **Référence :** `docs/development/scene-control.md`,
  `internal/api/scene_control.go`.

## `orion.lane-commit.v1` — commit de voie côté Orion

Consommé par `lane_commit.go` sur `/scene_control/defaults/lane_commit`
dans `orion/state`. Champs : `runtime_instance_id`,
`prepare_command_id`, etc. Distinct du `Take` Pulsar
(`pulsar.scene-switch.v1`) : le lane-commit est la décision/coordination
côté Orion, le Take est l'exécution média côté Pulsar.

## Émetteur Continuum — journal des décisions Orion

- **Statut :** mergé sur `main` le 2026-12-11 (`b642ba25`), **inerte
  sans `ORION_CONTINUUM_SOCKET`** (vide ou non définie = désactivé,
  comportement inchangé) ; activation production non faite.
- **Frontière :** Orion décide, Continuum journalise et rejoue.
  Orion n'émet que `intent` / `abort` / `marker` (socket Unix vers
  `continuum_writer`), jamais de fait d'exécution. `intent`
  journalisé avant exécution, `abort` si échec ou superseded.
- **Surface :** sélections `SceneControl` (program/preview)
  seulement ; named pipe Windows restant.
- **Référence :** `continuum-emitter.md`, `internal/continuum`.

## Admission — `scene-intent`

`POST /api/v1/host/scene-intent` : référence signée, digests
(`artifact_set_digest`, `scene_digest`, `scene_version`), bail de commit
par voie, barrière native. Référence : `internal/api/scene_intent.go`.

## Contrats voisins (hors de ce repo, à ne pas redéfinir ici)

| Contrat | Propriétaire | Relation avec Orion |
|---|---|---|
| `pulsar.scene-switch.v1` | Pulsar | Exécution du Take à la frontière de frame. Orion décide, Pulsar exécute. Voir `../architecture/switch-authority.md`. |
| `blue.program.v1`, `blue-runtime-api-v1` | Blue | Programmes exécutés par Orion (instances Program/Preview distinctes). |
| LSDP/1 + LSML 1.1/1.2 | Lumencast | LSML publié au récepteur LSDP natif ; wire LSDP/1.1 via lumencast-go (issue #24, ADR 007 — ouvert). |
| `lsdp/2.0-tcp` (TCP) / `lsdp.v2-ws` (WS) | lumencast-lsdp-native | **Autre wire, incompatible** : LSDP/2.0 gelé (D-15) ; le token draft `LSDP-TCP/2.0-draft2` est retiré. Ne pas confondre avec LSDP/1. Voir ADR 020. |

## Règles de versionnement

- Les digests sont des identités, pas des versions affichées : ne pas les
  tronquer ni les réinterpréter.
- Toute modification de `orion.scene-control.v1` ou du lane-commit exige
  une montée de version du schéma et une ADR.
- La version affichée (2.0.3) doit être alignée sur le fichier `VERSION`
  avant toute release — dérive connue au 2026-12-08.
