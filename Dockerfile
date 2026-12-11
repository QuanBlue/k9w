# syntax=docker/dockerfile:1

# Frontend build. Runs on the build platform; the output is architecture independent.
# Base images are tag@digest: the digest decides what is built, the tag lets Renovate update it.
FROM --platform=$BUILDPLATFORM node:22-alpine@sha256:4e5e4d771c83a7427bf92fa7706b43a3bb0e0374ff2583319a4af2e46e05e694 AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Go build. Cross-compiles on the build platform instead of emulating the target.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:373193bcdbf03ded14f4fce730caddd5fd877bebf719d7829c50a75589e45c8d AS build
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
