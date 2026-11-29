# syntax=docker/dockerfile:1

# Frontend build. Runs on the build platform; the output is architecture independent.
# node:22-alpine
FROM --platform=$BUILDPLATFORM node@sha256:f8e5d4bb28fa55c74f1345166a082a10b7c68f22304350c1ce0d18358ae94996 AS web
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
      -o /out/k9w ./cmd/k9w

# Runtime: no shell, non-root.
# gcr.io/distroless/static:nonroot
FROM gcr.io/distroless/static@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
# On the PATH, so `kubectl exec deploy/k9w -- k9w user add ...` works.
COPY --from=build /out/k9w /usr/local/bin/k9w
# Numeric UID of "nonroot", so Kubernetes can verify runAsNonRoot.
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/k9w"]
CMD ["serve"]
