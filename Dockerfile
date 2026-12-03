# syntax=docker/dockerfile:1

# Frontend build. Runs on the build platform; the output is architecture independent.
# Base images are tag@digest: the digest decides what is built, the tag lets Renovate update it.
FROM --platform=$BUILDPLATFORM node:22-alpine@sha256:1314fb30ec37592d5845e5a160d522c0e680972aa534549940b8d73bde88481a AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Go build. Cross-compiles on the build platform instead of emulating the target.
FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine@sha256:5f1b98fa02fe396ebce2a0227a0e08309e11792915b9dd2e1f71053d7e7e6666 AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath \
      -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" \
      -o /out/k9w ./cmd/k9w

# Runtime: no shell, non-root.
FROM gcr.io/distroless/static:nonroot@sha256:4c2cd1dee442c9a99924a378c7c126fac8fef14771579ef567c3f2bdd7a5122a
# On the PATH, so `kubectl exec deploy/k9w -- k9w user add ...` works.
COPY --from=build /out/k9w /usr/local/bin/k9w
# Numeric UID of "nonroot", so Kubernetes can verify runAsNonRoot.
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/k9w"]
CMD ["serve"]
