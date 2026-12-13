# syntax=docker/dockerfile:1
# The Family Hub module image: one static binary on distroless, run as a numeric non-root user. Its two processes
# are `/reminders serve` (the default) and `/reminders worker` (hub-module.yaml). Dependencies are vendored: the
# hub's deployer builds without secrets, so the build fetches no module.
FROM golang:1.26.12-alpine@sha256:d8fb4fff81351d1107e8cf6e1e542e556dcb78bb55e70631c65813e4a4e685dd AS build
ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-mod=vendor
WORKDIR /src
COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/reminders ./cmd/reminders

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/reminders /reminders
# The garbage collector works harder near this, below the container's 256 MB (hub-module.yaml limits.memory).
ENV GOMEMLIMIT=200MiB
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/reminders"]
