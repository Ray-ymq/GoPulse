# syntax=docker/dockerfile:1

# 构建阶段：使用与 .nvmrc 一致的 Node.js 大版本构建前端静态资源。
FROM node:26-alpine AS build

WORKDIR /app

COPY package.json package-lock.json ./
RUN npm ci --no-audit --no-fund

COPY . .
RUN npm run build

# 运行阶段：Nginx 托管 dist，并反代后端接口与健康检查。
FROM nginx:stable-alpine

RUN rm -f /etc/nginx/conf.d/default.conf

COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /app/dist /usr/share/nginx/html

EXPOSE 80
