# syntax=docker/dockerfile:1

ARG GO_VERSION=1.23
ARG GOLANGCI_FROM_SOURCE="false"

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS base
WORKDIR /src
COPY src/go.mod src/main.go src/main_test.go .golangci.yml ./

FROM base AS lint
RUN go vet ./...

FROM base AS validate-golangci
RUN test -f .golangci.yml

FROM base AS gopls-analyze
RUN go vet ./...

FROM base AS modernize-fix
RUN gofmt -w .
