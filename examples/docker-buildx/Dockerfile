# syntax=docker/dockerfile:1

ARG GO_VERSION=1.23

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS base
WORKDIR /src
COPY src/go.mod src/main.go src/main_test.go ./

FROM base AS binaries-build
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -o /out/buildx .

FROM scratch AS binaries
COPY --from=binaries-build /out/buildx /docker-buildx

FROM binaries-build AS release-build
ARG TARGETOS
ARG TARGETARCH
RUN mkdir -p /release && cp /out/buildx "/release/buildx_${TARGETOS:-linux}_${TARGETARCH:-amd64}"

FROM scratch AS release
COPY --from=release-build /release/ /

FROM base AS test-coverage-build
RUN mkdir -p /coverage && go test -coverprofile=/coverage/coverage.out ./...

FROM scratch AS test-coverage
COPY --from=test-coverage-build /coverage/ /

FROM base AS integration-test-base
ARG GO_EXTRA_FLAGS=""
ARG HTTP_PROXY=""
ARG HTTPS_PROXY=""
ARG NO_PROXY=""
ARG BUILDKIT_VERSION=""
ENV GO_EXTRA_FLAGS=${GO_EXTRA_FLAGS}

FROM integration-test-base AS integration-test
RUN go test -v ./...

FROM scratch
COPY --from=binaries-build /out/buildx /docker-buildx
ENTRYPOINT ["/docker-buildx"]
