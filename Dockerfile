FROM golang:1.25-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN go build -o scriptwriting-app .

FROM alpine:3.19
WORKDIR /root/
COPY --from=builder /app/scriptwriting-app ./

# /healthz returns 200 "ok" only when the DB is reachable — the right probe
# for an orchestrator deciding liveness/readiness.
RUN apk add --no-cache curl
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8080/healthz || exit 1

EXPOSE 8080
ENV PORT=8080
CMD ["./scriptwriting-app"]
