# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.23-alpine AS builder
WORKDIR /src
ARG SERVICE=api
ARG ENV=staging
ARG TARGETOS
ARG TARGETARCH
COPY go.mod main.go ./
COPY --from=meta /VERSION /VERSION
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -o /out/api .

FROM scratch
COPY --from=builder /out/api /api
COPY --from=builder /VERSION /VERSION
ENTRYPOINT ["/api"]
