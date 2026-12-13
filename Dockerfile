FROM --platform=$BUILDPLATFORM golang:1-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /locatarr .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /locatarr /locatarr
EXPOSE 8282
USER nonroot:nonroot
ENTRYPOINT ["/locatarr"]
