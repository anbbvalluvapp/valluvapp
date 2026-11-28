# Build Stage
FROM node:26-alpine AS build
WORKDIR /app

# 1. Dependency installation layer with BuildKit npm cache mount
COPY package*.json ./
RUN --mount=type=cache,target=/root/.npm \
    npm install

# 2. Explicit source file copies
COPY vite.config.js index.html ./
COPY public/ ./public/
COPY src/ ./src/

# 3. Production Vite compilation
RUN npm run build

# Production Stage
FROM nginx:stable-alpine
COPY --from=build /app/dist /usr/share/nginx/html
COPY nginx/default.conf /etc/nginx/conf.d/default.conf

# Mount point for external tenant themes (/app/tenants/:mnemonic/theme.css)
RUN mkdir -p /app/tenants

EXPOSE 80
CMD ["nginx", "-g", "daemon off;"]
