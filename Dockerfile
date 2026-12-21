# --- build -------------------------------------------------------------------
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum VERSION ./
RUN go mod download
COPY *.go CHANGELOG.md openapi.yaml ./
COPY internal ./internal
COPY templates ./templates
COPY assets ./assets
ARG BUILD=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.build=${BUILD}" -o /atualiza . && mkdir -p /out/data

# --- runtime -----------------------------------------------------------------
# distroless static: no shell, ca-certs and a nonroot user; the zone database is built into the binary.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /atualiza /atualiza
# /data keeps state.json and report.json; owned by the app's user so a new volume takes this owner
COPY --from=build --chown=65532:65532 /out/data /data
USER 65532:65532
# no command: one round, then exit; `worker` runs the schedule from the database, `serve` the page
# (healthcheck: serve -healthcheck)
EXPOSE 8080
ENTRYPOINT ["/atualiza"]
