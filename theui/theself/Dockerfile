# Build Stage (Customer Self-Care Portal Only — isolated bundle from theself/)
FROM node:26-alpine AS build
WORKDIR /app

COPY package*.json ./
RUN --mount=type=cache,target=/root/.npm \
    npm install

COPY theself/ ./theself/

RUN npm run build:self

# Production Stage
FROM nginx:stable-alpine
COPY --from=build /app/dist-self /usr/share/nginx/html
COPY theself/nginx/default.conf /etc/nginx/conf.d/default.conf

EXPOSE 80
CMD ["nginx", "-g", "daemon off;"]
