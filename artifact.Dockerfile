# The release artifact: every manifest the platform reconciles, as one OCI image.
#
# FROM scratch + COPY is the whole build. Flux's OCIRepository pulls this and
# extracts the layers, so the image IS the artifact — no oras, no crane, nothing
# the unrunner image does not already have. That constraint is load-bearing:
# unrunner ships git, curl, nodejs and buildctl and nothing else, on purpose
# ("no dind, no kubectl, no go / docker-cli / crane. Keep it lean.").
#
# Layout inside the artifact — chosen so existing Kustomization paths keep working:
#   /deploy/**        unplatform's manifests, at the path sync.yaml already names
#   /uncli/deploy/**  uncli's manifests (unroll, unauthor), which today are a
#                     separate Flux GitRepository pointing at a repo a customer
#                     will not have
#
# The context is assembled by .forgejo/workflows/release.yaml, not by this file.
FROM scratch
COPY . /
