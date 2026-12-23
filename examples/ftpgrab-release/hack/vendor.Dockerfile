# syntax=docker/dockerfile:1

ARG GO_VERSION=1.23

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS base
WORKDIR /src
COPY src/ .

FROM base AS update
RUN go mod tidy

FROM base AS validate
RUN go mod verify

FROM base AS gomod-updates
RUN go list -m all
