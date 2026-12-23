# syntax=docker/dockerfile:1

ARG GO_VERSION=1.23

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS base
WORKDIR /src
COPY src/go.mod src/main.go src/main_test.go ./

FROM base AS binary-build
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -o /out/ftpgrab .

FROM scratch AS binary
COPY --from=binary-build /out/ftpgrab /ftpgrab

FROM binary-build AS artifact-build
ARG TARGETOS
ARG TARGETARCH
RUN mkdir -p /dist && cp /out/ftpgrab "/dist/ftpgrab_${TARGETOS:-linux}_${TARGETARCH:-amd64}"

FROM scratch AS artifact
COPY --from=artifact-build /dist/ /

FROM alpine:3.20 AS release-build
COPY --from=artifacts / /artifacts/
RUN mkdir -p /release && ls -la /artifacts > /release/manifest.txt

FROM scratch AS release
COPY --from=release-build /release/ /

FROM base AS test-coverage-build
RUN mkdir -p /coverage && go test -coverprofile=/coverage/coverage.out ./...

FROM scratch AS test-coverage
COPY --from=test-coverage-build /coverage/ /

FROM scratch
COPY --from=binary-build /out/ftpgrab /ftpgrab
ENTRYPOINT ["/ftpgrab"]
