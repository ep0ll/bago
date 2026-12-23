# syntax=docker/dockerfile:1

FROM nginx:1.27-alpine
ARG SERVICE=web
ARG ENV=staging
COPY index.html /usr/share/nginx/html/index.html
COPY --from=meta /VERSION /usr/share/nginx/html/version.txt
EXPOSE 80
