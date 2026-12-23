# syntax=docker/dockerfile:1

FROM alpine:3.20 AS base
WORKDIR /src
COPY AUTHORS ./

FROM base AS validate
RUN test -s AUTHORS

FROM scratch AS update
COPY --from=base /src/AUTHORS /AUTHORS
