FROM golang:1.27.1-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/fundmanagementbackend ./cmd

FROM alpine:3.22

RUN addgroup -S appgroup && adduser -S appuser -G appgroup

WORKDIR /app
COPY --from=builder /out/fundmanagementbackend ./fundmanagementbackend

USER appuser
EXPOSE 8080

ENTRYPOINT ["/app/fundmanagementbackend"]
