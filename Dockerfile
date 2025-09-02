# Build the manager binary
FROM golang:1.19 as builder

WORKDIR /workspace
# Copy the Go Modules manifests
COPY go.mod go.mod
COPY go.sum go.sum
# cache deps before building and copying source so that we don't need to re-download as much
# and so that source changes don't invalidate our downloaded layer
RUN go mod download

# Copy the go source
COPY main.go main.go
COPY api/ api/
COPY controllers/ controllers/
COPY pkg/ pkg/

# Build
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -a -o manager main.go

# Use distroless as minimal base image to package the manager binary
# Refer to https://github.com/GoogleContainerTools/distroless for more details
FROM gcr.io/google.com/cloudsdktool/cloud-sdk:alpine
RUN apk add --no-cache ca-certificates

# Create a non-root user with home directory and necessary permissions
RUN adduser -D -u 65532 -h /home/nonroot nonroot

# Create necessary directories for gcloud with proper permissions
RUN mkdir -p /home/nonroot/.config/gcloud /home/nonroot/.kube && \
    chown -R 65532:65532 /home/nonroot

WORKDIR /home/nonroot
COPY --from=builder /workspace/manager /manager

# Set HOME environment variable
ENV HOME=/home/nonroot
ENV CLOUDSDK_CONFIG=/home/nonroot/.config/gcloud

USER 65532:65532

ENTRYPOINT ["/manager"]
