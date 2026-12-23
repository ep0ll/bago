# syntax=docker/dockerfile:1

ARG FORMATS="md"
ARG BUILDX_EXPERIMENTAL="0"

FROM alpine:3.20 AS base
WORKDIR /src
RUN mkdir -p /docs/reference && printf '# buildx reference (%s)\n' "${FORMATS}" > /docs/reference/index.md

FROM base AS validate
RUN test -f /docs/reference/index.md

FROM scratch AS update
COPY --from=base /docs/reference/ /
