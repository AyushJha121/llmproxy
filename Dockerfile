# syntax=docker/dockerfile:1

# ---- build stage ----
FROM golang:1.26 AS build
WORKDIR /src

# Cache dependencies first.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# modernc.org/sqlite is pure Go, so CGO can stay off for a fully static binary.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/llmproxy ./cmd/llmproxy

# ---- runtime stage ----
# distroless "static" ships CA certificates (needed for HTTPS to providers) and
# nothing else — small attack surface, no shell.
FROM gcr.io/distroless/static-debian12
WORKDIR /data
COPY --from=build /out/llmproxy /usr/local/bin/llmproxy

# SQLite database lives in the /data volume by default.
ENV DATABASE_URL=/data/llmproxy.db
EXPOSE 8080
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/llmproxy"]
# If /config/config.yaml is mounted it is used; otherwise built-in defaults apply.
CMD ["-config", "/config/config.yaml"]
