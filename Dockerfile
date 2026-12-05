# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.23 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /out/naturalist-bots ./cmd/naturalist-bots

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/naturalist-bots /naturalist-bots
ENV NB_STORE_PATH=/data/naturalist-bots.db
VOLUME ["/data"]
USER nonroot:nonroot
ENTRYPOINT ["/naturalist-bots"]
CMD ["run"]
