# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.25-bookworm AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY internal/ internal/
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH
ENV LDFLAGS="-X unchained/internal/version.version=$VERSION -X unchained/internal/version.commit=$COMMIT"

FROM source AS build-server
COPY cmd/server/ cmd/server/
RUN go build -trimpath -ldflags "$LDFLAGS" -o /unchained-server ./cmd/server

FROM source AS build-client
COPY cmd/client/ cmd/client/
RUN go build -trimpath -ldflags "$LDFLAGS" -o /unchained-client ./cmd/client

FROM scratch AS server
COPY --from=build-server /unchained-server /unchained-server
USER 65532:65532
ENV UNCHAINED_LISTEN=:8080
EXPOSE 8080 3478/udp
ENTRYPOINT ["/unchained-server"]

FROM scratch AS client
COPY --from=build-client /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build-client /unchained-client /unchained-client
USER 65532:65532
ENTRYPOINT ["/unchained-client"]
