# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=1.0.0
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
      -ldflags="-s -w -X user-api/internal/version.Version=${VERSION}" \
      -o /out/user-api .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -u 10001 app \
 && mkdir -p /tmp/nacos /app \
 && chown -R app:app /tmp/nacos /app

COPY --from=build /out/user-api /app/user-api
USER app
WORKDIR /app
EXPOSE 8080
ENTRYPOINT ["/app/user-api"]
