# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.23-alpine AS builder
WORKDIR /src
ARG SERVICE=worker
ARG ENV=staging
ARG TARGETOS
ARG TARGETARCH
COPY go.mod main.go ./
COPY --from=meta /VERSION /VERSION
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -o /out/worker .

FROM scratch
COPY --from=builder /out/worker /worker
COPY --from=builder /VERSION /VERSION
ENTRYPOINT ["/worker"]
