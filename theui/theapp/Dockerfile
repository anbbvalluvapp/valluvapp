# Build Stage (Business App Only — isolated bundle from theapp/)
FROM node:26-alpine AS build
WORKDIR /app

COPY package*.json ./
RUN --mount=type=cache,target=/root/.npm \
    npm install

COPY theapp/ ./theapp/

RUN npm run build

# Production Stage
FROM nginx:stable-alpine
COPY --from=build /app/dist-app /usr/share/nginx/html
COPY theapp/nginx/default.conf /etc/nginx/conf.d/default.conf

# Mount point for external tenant themes (/app/tenants/:mnemonic/theme.css)
RUN mkdir -p /app/tenants

EXPOSE 80
CMD ["nginx", "-g", "daemon off;"]
