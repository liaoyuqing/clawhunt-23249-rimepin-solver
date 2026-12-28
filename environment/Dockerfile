# Build from the repository root:  docker build -f environment/Dockerfile -t rimepin-task .
FROM golang:1.24-bookworm

WORKDIR /work
COPY . /work

RUN cd /work/environment && go build ./... && go vet ./...

# The task is offline; only the Go 1.24 standard library is used.
ENV GOTOOLCHAIN=local
CMD ["/bin/bash"]
