# The agent with git and gh. The build context is the repository root:
#   docker build -f deploy/Dockerfile .
# It needs BuildKit, the default builder of Docker.
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 go build -trimpath -o /angelia-agent ./cmd/angelia-agent

# gh 2.108.0, checked against the checksums of its release. BuildKit builds
# only the stage of the target platform.
FROM scratch AS gh-amd64
ADD --checksum=sha256:09e70fd99387e52be0194131aafbac111d3404970ccc0a936f77654bba5f691e \
    https://github.com/cli/cli/releases/download/v2.108.0/gh_2.108.0_linux_amd64.tar.gz /gh.tar.gz

FROM scratch AS gh-arm64
ADD --checksum=sha256:46bb1b078dc84ce817b6a14dc1eeb3e1d7c7e6c16f61a84b73ed8a2f4466df02 \
    https://github.com/cli/cli/releases/download/v2.108.0/gh_2.108.0_linux_arm64.tar.gz /gh.tar.gz

FROM gh-${TARGETARCH} AS gh-archive

FROM alpine/git:v2.56.1@sha256:6b1d697616ee661cada7b2eb3e46202087ccb6aa14cdee2b316b3cf0f2930d06 AS gh
COPY --from=gh-archive /gh.tar.gz /tmp/
RUN tar -xzf /tmp/gh.tar.gz -C /tmp && mv /tmp/gh_*/bin/gh /usr/local/bin/gh

FROM alpine/git:v2.56.1@sha256:6b1d697616ee661cada7b2eb3e46202087ccb6aa14cdee2b316b3cf0f2930d06
COPY --from=gh /usr/local/bin/gh /usr/local/bin/gh
COPY --from=build /angelia-agent /usr/local/bin/angelia-agent
RUN adduser -D -u 10001 -h /work agent
USER 10001
WORKDIR /work
ENTRYPOINT []
CMD ["angelia-agent"]
