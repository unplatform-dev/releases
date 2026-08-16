# One image, copied. The whole build is a FROM.
#
# buildkit resolves SRC, re-exports its layers under a new name, and pushes. The
# manifest digest changes (a new config is written); the content does not. That
# is acceptable here precisely because our own images are excluded from the BOM —
# one release stamp pins all four, and the artifact names them by TAG. Anything
# pinned by digest must not be copied this way.
#
# Why not crane: unrunner ships git, curl, nodejs and buildctl and nothing else,
# deliberately ("no dind, no kubectl, no go / docker-cli / crane. Keep it lean.").
# Pulling crane in to copy an image would mean mirroring crane first — the
# bootstrap problem this whole effort exists to remove, reintroduced one layer up.
ARG SRC
FROM ${SRC}
