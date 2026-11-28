# syntax=docker/dockerfile:1

# Frontend build. Runs on the build platform; the output is architecture independent.
# node:22-alpine
FROM --platform=$BUILDPLATFORM node@sha256:1314fb30ec37592d5845e5a160d522c0e680972aa534549940b8d73bde88481a AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Go build. Cross-compiles on the build platform instead of emulating the target.
# golang:1.27.4-alpine
FROM --platform=$BUILDPLATFORM golang@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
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
      -o /out/w9s ./cmd/w9s

# Runtime: no shell, non-root.
# gcr.io/distroless/static:nonroot
FROM gcr.io/distroless/static@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
# On the PATH, so `kubectl exec deploy/w9s -- w9s user add ...` works.
COPY --from=build /out/w9s /usr/local/bin/w9s
# Numeric UID of "nonroot", so Kubernetes can verify runAsNonRoot.
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/w9s"]
CMD ["serve"]
