FROM golang:1.25-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN go build -o scriptwriting-app .

FROM alpine:3.19
# curl is the health probe; install as root before dropping privileges.
RUN apk add --no-cache curl

# Run as an unprivileged user: the DB and backups live under the WORKDIR, so
# the app needs to write there but nothing else.
RUN adduser -D -H -u 10001 scriptwriter \
    && mkdir -p /home/scriptwriter \
    && chown -R scriptwriter:scriptwriter /home/scriptwriter
WORKDIR /home/scriptwriter
USER scriptwriter
COPY --from=builder /app/scriptwriting-app ./

# /healthz returns 200 "ok" only when the DB is reachable — the right probe
# for an orchestrator deciding liveness/readiness.
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8080/healthz || exit 1

EXPOSE 8080
ENV PORT=8080
CMD ["./scriptwriting-app"]
