# The cloche network sidecar image.
#
# One statically linked binary on an empty filesystem: no shell, no package
# manager, no other program. It is the only thing that runs in the sidecar
# container. See SAFETY.md, "Network sidecars".
#
# The cloche daemon carries the SHA-256 of this file and of every file it
# COPYs, and refuses to build or start the sidecar if any of them differs.
# The only image pulled is the build stage's base, pinned by digest.
FROM golang:1.25@sha256:699337d620559a59b4a2bb298ad59611e535d2ee755a34cf2d2a98f37578dc80 AS build
WORKDIR /src
RUN printf 'module github.com/swordsmanluke/cloche\n\ngo 1.25\n' > go.mod
COPY internal/adapters/egress/egress.go internal/adapters/egress/record.go internal/adapters/egress/dns.go internal/adapters/egress/
COPY main.go main.go
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /cloche-sidecar ./main.go

FROM scratch
COPY --from=build /cloche-sidecar /cloche-sidecar
USER 65534:65534
ENTRYPOINT ["/cloche-sidecar"]
