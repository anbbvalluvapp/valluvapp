# Build Stage (Admin Console Only — isolated bundle from theadmin/)
FROM node:26-alpine AS build
WORKDIR /app

COPY package*.json ./
RUN --mount=type=cache,target=/root/.npm \
    npm install

COPY theadmin/ ./theadmin/

RUN npm run build:admin

# Production Stage
FROM nginx:stable-alpine
COPY --from=build /app/dist-admin /usr/share/nginx/html
COPY theadmin/nginx/default.conf /etc/nginx/conf.d/default.conf

EXPOSE 80
CMD ["nginx", "-g", "daemon off;"]
