# syntax=docker/dockerfile:1

ARG GO_VERSION=1.23

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS base
WORKDIR /src
COPY src/go.mod src/main.go src/main_test.go ./

FROM base AS lint
RUN go vet ./...

FROM base AS gopls-analyze
RUN go vet -nilness=false ./...
