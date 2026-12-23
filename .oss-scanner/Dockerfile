# Build environment for Anthropic's OSS Scanner. The scanner clones the
# repository, builds this file with network access, then works offline in /src.
FROM golang:1

COPY . /src
WORKDIR /src

# The scanner does not clone submodules. The tests and fuzz seeds need this one.
RUN git submodule update --init

# The generator tests build testdata/basic, which is a separate module.
RUN go mod download \
    && (cd maxminddb-gen/testdata/basic && go mod download)

# This also fills the build cache for the race detector and for 32-bit builds.
RUN go build ./... \
    && go test -race -run '^$' ./... \
    && CGO_ENABLED=0 GOARCH=386 go test -run '^$' ./...

RUN go test ./... || echo "WARNING: go test reported failures"

ENV GOFLAGS=-mod=readonly GOPROXY=off
