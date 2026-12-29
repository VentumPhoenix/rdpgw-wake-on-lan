# The build stage always runs on the builder's own platform. Go compiles for
# the target platform from there, which is much faster than emulating it.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go test ./...
ARG VERSION=dev
ARG TARGETOS TARGETARCH TARGETVARIANT
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/wol-service .

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/wol-service /wol-service
EXPOSE 8081
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s CMD ["/wol-service", "-healthcheck"]
ENTRYPOINT ["/wol-service"]
