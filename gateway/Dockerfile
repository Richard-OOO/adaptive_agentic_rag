FROM golang:1.25-alpine AS builder

WORKDIR /src
COPY go.mod ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/gateway ./cmd/gateway

FROM alpine:3.21

RUN addgroup -S gateway && adduser -S -G gateway gateway
WORKDIR /app
COPY --from=builder /out/gateway /app/gateway
USER gateway

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD ["/app/gateway", "-healthcheck"]

ENTRYPOINT ["/app/gateway"]
