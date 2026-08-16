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

## Not yet here

Release cutting — assembling `unplatform-manifests:<stamp>` from `unplatform:deploy/**` plus
`uncli:deploy/**`, pushing images to `r.unplatform.dev`, and moving `unplatform-release:current`.
That is the next phase; this repo is where it will live.
