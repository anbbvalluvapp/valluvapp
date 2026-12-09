# Build Stage (Business App Only — isolated bundle from theapp/)
ARG SERVER_IMAGE=valluvapp/thesvcs:latest
FROM ${SERVER_IMAGE} AS vapps

FROM node:26-alpine AS build
WORKDIR /app

COPY package*.json ./
RUN --mount=type=cache,target=/root/.npm \
    npm install

COPY theapp/ ./theapp/

# Refresh UI grid i18n catalogs Docker-internally using vapps from the server image
COPY --from=vapps /app/core/vapps /tmp/vapps
RUN mkdir -p /tmp/geni18n && \
    (cd /tmp/geni18n && VAPP_REQUIRE_SYSCONTEXT=false /tmp/vapps geni18n -locales /app/theapp/src/locales) && \
    rm -rf /tmp/vapps /tmp/geni18n

RUN npm run build

# Production Stage
FROM nginx:stable-alpine
COPY --from=build /app/dist-app /usr/share/nginx/html
COPY theapp/nginx/default.conf /etc/nginx/conf.d/default.conf

# Mount point for external tenant themes (/app/tenants/:mnemonic/theme.css)
RUN mkdir -p /app/tenants

EXPOSE 80
CMD ["nginx", "-g", "daemon off;"]
