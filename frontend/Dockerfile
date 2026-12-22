ARG NODE_ALPINE_IMAGE=node:24-alpine
FROM ${NODE_ALPINE_IMAGE} AS deps
WORKDIR /app
ARG NPM_REGISTRY=https://registry.npmjs.org/
ENV NPM_CONFIG_REGISTRY=$NPM_REGISTRY
COPY package.json package-lock.json* ./
RUN npm ci

FROM ${NODE_ALPINE_IMAGE} AS build
WORKDIR /app
ARG BACKEND_URL=http://tugantry-backend:8080
ARG NPM_REGISTRY=https://registry.npmjs.org/
ARG RELEASE_VERSION=development
ENV BACKEND_URL=$BACKEND_URL NEXT_TELEMETRY_DISABLED=1 NPM_CONFIG_REGISTRY=$NPM_REGISTRY NEXT_PUBLIC_TUGANTRY_FRONTEND_VERSION=$RELEASE_VERSION
COPY --from=deps /app/node_modules ./node_modules
COPY . .
COPY .build-inputs/attachment-policy.json /backend/internal/attachmentpolicy/policy.json
RUN npm test && npm run build && npm ls --all

FROM ${NODE_ALPINE_IMAGE} AS run
ARG RELEASE_VERSION=development
ENV NODE_ENV=production HOSTNAME=0.0.0.0 PORT=3000 NEXT_TELEMETRY_DISABLED=1 NEXT_PUBLIC_TUGANTRY_FRONTEND_VERSION=$RELEASE_VERSION
WORKDIR /app
RUN addgroup -g 10001 -S app && adduser -u 10001 -S app -G app
COPY --from=build --chown=app:app /app/.next/standalone ./
COPY --from=build --chown=app:app /app/.next/static ./.next/static
COPY --from=build --chown=app:app /app/public ./public
USER 10001:10001
EXPOSE 3000
CMD ["node", "server.js"]
