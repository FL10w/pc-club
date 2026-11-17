FROM golang:1.26.8-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN go build -trimpath -ldflags="-s -w" -o /out/pcclub ./cmd/server
RUN go build -trimpath -ldflags="-s -w" -o /out/import-products ./cmd/import-products

FROM alpine:3.22
RUN apk add --no-cache ca-certificates \
    && addgroup -g 10001 pcclub \
    && adduser -D -H -u 10001 -G pcclub pcclub
WORKDIR /app
COPY --from=build --chmod=0755 /out/pcclub /app/pcclub
COPY --from=build --chmod=0755 /out/import-products /app/import-products
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/app/pcclub"]
