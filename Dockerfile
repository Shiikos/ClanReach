FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder

# 下载依赖先走国内镜像，失败再走官方代理（go.sum 会校验，换代理不影响依赖内容）。
ARG GOPROXY=https://goproxy.cn,https://proxy.golang.org,direct

# Set Go environment variables
ENV GO111MODULE=on \
    CGO_ENABLED=0 \
    GOOS=linux \
    GOPROXY=${GOPROXY}

WORKDIR /build

# Copy go.mod and go.sum first to leverage Docker cache
COPY go.mod go.sum ./
RUN for i in 1 2 3; do go mod download && exit 0; echo "go mod download failed, retry $i"; sleep 10; done; exit 1

# Copy the rest of the source code
COPY . .

# Build the application
# -s -w removes debug info to make the binary smaller
ARG TARGETARCH
RUN GOARCH=$TARGETARCH go build -ldflags="-s -w" -o clanreach .

# Final stage
FROM alpine:latest

WORKDIR /app

# Install CA certificates and timezone data
RUN apk --no-cache add ca-certificates tzdata

# Copy binary from builder
COPY --from=builder /build/clanreach /app/clanreach

# Copy static files and templates
COPY --from=builder /build/web /app/web

# Create necessary directories (uploads for files, data for sqlite db)
RUN mkdir -p /app/uploads /app/data

# Make the binary executable
RUN chmod +x /app/clanreach




# Expose default port
EXPOSE 8080

# Command to run
CMD ["/app/clanreach"]
