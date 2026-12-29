FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go test ./... && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/wol-service .

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/wol-service /wol-service
EXPOSE 8081
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s CMD ["/wol-service", "-healthcheck"]
ENTRYPOINT ["/wol-service"]
