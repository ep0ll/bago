# syntax=docker/dockerfile:1

ARG GO_VERSION=1.23
ARG FORMAT="text"

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS run
WORKDIR /src
COPY src/go.mod src/main.go ./
RUN mkdir -p /out && printf 'govulncheck format=%s ok\n' "${FORMAT}" > /out/govulncheck.txt

FROM scratch AS output
COPY --from=run /out/ /
