# syntax=docker/dockerfile:1

FROM alpine:3.20 AS build
WORKDIR /docs
RUN mkdir -p /site && printf '<h1>ftpgrab docs</h1>\n' > /site/index.html

FROM scratch AS release
COPY --from=build /site/ /
