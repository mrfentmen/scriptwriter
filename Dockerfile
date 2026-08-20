FROM golang:1.25-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN go build -o scriptwriting-app .

FROM alpine:3.19
WORKDIR /root/
COPY --from=builder /app/scriptwriting-app ./

EXPOSE 8080
ENV PORT=8080
CMD ["./scriptwriting-app"]
