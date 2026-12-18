# Builder image requires golang to compile
ARG BUILDER_IMAGE=quay.io/projectquay/golang:1.26

# Use distroless as minimal base image to package the manager binary
# Refer to https://github.com/GoogleContainerTools/distroless for more details
ARG RUNTIME_IMAGE=gcr.io/distroless/static:nonroot

# Build the manager binary
FROM ${BUILDER_IMAGE} AS builder

# Default Konflux to false
ARG KONFLUX="false"

# Default COVER to false (set to "true" to enable coverage instrumentation)
ARG COVER="false"

# Asssume x86 unless otherwise specified
ARG GOARCH="amd64"

WORKDIR /workspace

# Bring in the go dependencies before anything else so we can take
# advantage of caching these layers in future builds.
COPY go.mod go.sum ./
COPY vendor/ vendor/

# Copy the go source
COPY main.go main.go
COPY pkg/api/ pkg/api/
COPY pkg/admissionpolicy/ pkg/admissionpolicy/
COPY controllers/ controllers/

# Build binary with optional coverage instrumentation
# For Konflux, compile with FIPS enabled
# Otherwise compile normally
# If COVER=true, add -cover flag to enable coverage profiling
RUN COVER_FLAG=""; \
    if [[ "${COVER}" == "true" ]]; then \
        echo "Building with coverage instrumentation enabled" && \
        COVER_FLAG="-cover"; \
    fi && \
    if [[ "${KONFLUX}" == "true" ]]; then \
        echo "Compiling with fips" && \
        GOFIPS140=v1.26.0 GOEXPERIMENT=strictfipsruntime CGO_ENABLED=0 GOOS=linux GOARCH=${GOARCH} GO111MODULE=on go build ${COVER_FLAG} -mod=vendor -tags strictfipsruntime,no_openssl -a -o manager main.go; \
    else \
        echo "Compiling without fips" && \
        CGO_ENABLED=0 GOOS=linux GO111MODULE=on go build ${COVER_FLAG} -mod=vendor -a -o manager main.go; \
    fi

# Create the runtime image
FROM ${RUNTIME_IMAGE}

WORKDIR /

COPY --from=builder /workspace/manager .

USER 65532:65532

ENTRYPOINT ["/manager"]
