# unplatform/release — the BOM and the drift guard

`versions.yaml` is the single source of truth for every pinned third-party component.
Bump a pin here, run `go run ./cmd/genversions`, commit the result.

## Why this repo exists

The previous BOM existed in no repo, no git object, and no forge entry. Its generator
(`genversions`) survived inside `unplatform/bootstrap`, where its inputs — `versions.yaml`
and a `deploy/` tree — are not present, so it could not run and had no caller. The
consequence, measured 2026-08-15: `versions_gen.go` was generated **once**, on 2026-07-13,
and never again; `seedpayload.tar` was refreshed by hand five times and then stopped; and a
customer environment (ciunni.com) sat on Forgejo **15.0.3** while production ran **16.0.1**.

Nothing anywhere compared what shipped against what was current. **That is the failure this
repo exists to make impossible** — not the BOM itself, which was fine, but the absence of a
check that fails a build.

So the load-bearing artifact here is `.forgejo/workflows/check.yaml`, not `versions.yaml`.
A BOM without an enforced check is exactly what was here before.

## The two consumers

`genversions` writes both, and `-check` compares both against what `versions.yaml` implies:

| Consumer | Repo | What is generated |
|---|---|---|
| `bootstrap/internal/engine/versions_gen.go` | `unplatform/bootstrap` | the substrate consts (flatcar, k3s, cert-manager, mirror, artifact hashes) |
| `deploy/**` | `unplatform/unplatform` | every `image:` line whose base appears in the BOM |

They live in other repos, so `check.yaml` clones both, assembles the single root
`genversions` expects, and runs `-check` over it. A drifted pin fails **here**.

### Prerequisite: the `PLATFORM_BOT_TOKEN` secret

Both workflows clone the consumer repos with it. Without it every run fails in about a
second — the clone URL becomes `http://platform-bot:@forgejo.platform.svc:3000/...` and the
forge 401s immediately, which reads convincingly like the job dying before it ever started.
It is not; an in-cluster auth failure is simply that fast. Two runs and a diagnostic probe
went into learning that, so it is written down here rather than rediscovered.

Set it at the org level (`/org/unplatform/settings/actions/secrets`) so every repo inherits,
or on this repo under Settings → Actions → Secrets. To mint one, in the forgejo pod:

```sh
forgejo admin user generate-access-token \
  --username platform-bot --token-name release-ci --scopes all --raw
```

platform-bot also needs read on `unplatform/unplatform`, `unplatform/uncli` and
`unplatform/bootstrap`; and the Lander needs **write** here or nothing can be approved —
a merge whitelist naming a non-collaborator is inert. This repo is deliberately **not
seeded** (it is the one repo exempt, so a reinstall can never re-create the thing that cuts
releases), which is exactly why none of that arrives automatically.

## What is deliberately NOT in the BOM

`unplatformd`, `unrunner`, `uncli`, `dev-workstation-v4`. Those four are ours, built from
source, and they always move together — one release stamp pins all four. Listing them here
would require a digest that cannot exist until after the release is cut.

## Running the check locally

`genversions` is repo-root-relative and expects one tree:

```sh
mkdir -p /tmp/bomroot/bootstrap/internal/engine
cp versions.yaml /tmp/bomroot/
cp -r <unplatform-checkout>/deploy /tmp/bomroot/deploy
cp <bootstrap-checkout>/bootstrap/internal/engine/versions_gen.go \
   /tmp/bomroot/bootstrap/internal/engine/
cd /tmp/bomroot && go run <this-repo>/cmd/genversions -check
```

## Re-resolving digests

Every `<comp>.digest` is the manifest-list digest the mirror sync enforces. To refresh one:

```sh
docker buildx imagetools inspect --format '{{.Manifest.Digest}}' <image>:<tag>
```

(`~/.docker` is read-only in a workspace — set `DOCKER_CONFIG` to a writable dir first.)

## Cutting a release

`.forgejo/workflows/release.yaml`, run by hand (`workflow_dispatch`). Publishing a release is
an act, not a side effect of a push — and the converger takes `current` by **equality**, so
moving it is what rolls the fleet, in either direction. Re-cutting from an older commit of
this repo is therefore the rollback.

It clones `unplatform` and `uncli`, assembles one tree, and pushes it as a single OCI image
built `FROM scratch` — which is the whole build. Flux's `OCIRepository` extracts the layers,
so no `oras` or `crane` is involved, which matters: `unrunner` ships git, curl, nodejs and
`buildctl` and nothing else, deliberately.

```
/RELEASE           stamp + the three source commits, so the artifact can answer
                   "which commits is this?" without a CI log that ages out
/deploy/**         unplatform's manifests, at the path sync.yaml already names
/uncli/deploy/**   unroll + unauthor, today a separate Flux GitRepository pointing
                   at a repo a customer will not have
```

Both tags — `:<stamp>` and `:current` — are pushed from **one** build, so they can never
name different bytes.

### Mirroring the images

The cut copies every image the artifact names into the release registry — zot, at
`registry.apps.svc:5000` in-cluster, `r.<domain>` from outside. **This is what lets a
customer pull the platform instead of building it**, and building it is the only reason
`platform/` and `unui/` source still rides the seed payload.

The list is read out of the assembled artifact, never a hand-kept roster: a new workload
naming a new image of ours would otherwise be mirrored by nobody and fail to pull on a
customer's box months later. Each copy is a `FROM` in `mirror.Dockerfile` — buildkit
re-exports the layers under the new name — because `unrunner` has no `crane`, and pulling
one in would mean mirroring `crane` first, which is this whole problem one layer up.

The step then reads zot back **anonymously** to confirm each tag arrived. Anonymous read is
zot's configured policy (`anonymousPolicy: ["read"]`), and it is also why a customer needs no
pull credential.

#### Prerequisite: the `REGISTRY_PUSH_TOKEN` secret

zot's push identity is the htpasswd user `unmirror`; the plaintext token lives in the
`registry-push-token` Secret in namespace `apps` (kept separate from the htpasswd Secret so
zot never mounts the plaintext). Copy it into an Actions secret named `REGISTRY_PUSH_TOKEN`:

```sh
kubectl -n apps get secret registry-push-token -o jsonpath='{.data.token}' | base64 -d
```

Without it the mirror step fails loudly and names the secret. It runs **after** the artifact
push and hard-fails: the artifact must not be blocked by a newer rail, but a mirror that
quietly does not run is how you find out on a customer's box that the images were never
there.

### What it still does not do

It does not rewrite the `image:` refs. They still name `forgejo.platform.svc:3000`, so
nothing consumes the mirrored copies yet and the mirror step cannot break a running cluster.

That ordering is deliberate: a rewrite landing before the copies are proven would produce an
artifact whose pods cannot pull, and the first environment to reconcile it is this one, the
dogfood box. The rewrite is one `sed` over the assembled tree, once the copies have a green
run behind them.
