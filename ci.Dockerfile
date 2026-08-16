# The BOM's check stage. Exports nothing — it exists so a `RUN` failure fails the job.
#
# Go runs in here rather than as a plain `run:` step because the `unrunner` image
# ships no Go toolchain (git, curl, nodejs, buildctl — deliberately lean) and
# host-backend jobs cannot request a `container:`. Same approach as
# uncli/ci.Dockerfile and the platform's mirror-sync workflow.
#
# If you are tempted to replace this with `run: go run ./cmd/genversions -check` —
# that step has no `go`. Check .forgejo/workflows/check.yaml before simplifying.
FROM golang:1.25 AS check
WORKDIR /src
COPY . .

# One RUN each, so a failure names itself in the job log rather than hiding
# inside a compound step.
RUN gofmt -l . | tee /tmp/unformatted && [ ! -s /tmp/unformatted ]
RUN go vet ./...
RUN go test ./...

# The reason this repo exists. `-check` compares every generated consumer against
# what versions.yaml would produce and exits non-zero on any difference:
#   - bootstrap/internal/engine/versions_gen.go   (the substrate consts)
#   - deploy/**                                   (every `image:` line the BOM owns)
# Both are fetched by the workflow before this build; a missing tree is a hard
# error here rather than a silently thin check.
RUN test -d deploy || { echo "deploy/ absent — the workflow's fetch step did not run" >&2; exit 1; }
RUN test -f bootstrap/internal/engine/versions_gen.go || { echo "versions_gen.go absent — the workflow's fetch step did not run" >&2; exit 1; }
RUN go run ./cmd/genversions -check
