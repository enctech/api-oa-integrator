# Build stage: node_modules and the toolchain stay here, out of the image.
FROM node:20 AS build

WORKDIR /usr/src/app

RUN npm install -g pnpm@10

COPY package*.json ./
RUN pnpm install

COPY . .
RUN pnpm run build

# Runtime: only serve and the static build.
FROM node:20-alpine

# Links the published package to this repository, which is what lets
# GITHUB_TOKEN publish it under the repo owner's namespace.
LABEL org.opencontainers.image.source=https://github.com/enctech/api-oa-integrator

# Same major as package.json; serve.json is validated against its schema.
RUN npm install -g serve@14 && npm cache clean --force

WORKDIR /usr/src/app
COPY --from=build /usr/src/app/build ./build

EXPOSE 3000

USER node

# No -s: --single rewrites every unknown path to index.html with a 200,
# which makes a misrouted request look successful. build/serve.json lists
# the real client-side routes instead, so deep links still work and
# anything else gets a real 404.
#
# NOTE serve validates serve.json strictly - any key outside its schema
# (a "$comment", for instance) makes the container exit on startup.
CMD ["serve", "build"]
