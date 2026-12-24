# Builds Rune from the checkout at /src the way CI does (.github/workflows/test-linux.yml) for
# Anthropic's OSS Scanner, and keeps the Go module and build caches in the image so the scanner can
# rebuild, run tests and compile reproducers with the network disabled.
FROM docker.io/library/golang:1.27-trixie

ENV DEBIAN_FRONTEND=noninteractive

# The C toolchain and the OpenGL, X11, Wayland and ALSA headers the GUI links against
# (.github/actions/setup-build), plus xvfb for the tests that open a display.
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates git make gcc g++ pkg-config procps \
      libgl1-mesa-dev libx11-dev libxrandr-dev libxcursor-dev libxinerama-dev libxi-dev \
      libxxf86vm-dev libasound2-dev libwayland-dev libxkbcommon-dev \
      xauth xvfb \
    && rm -rf /var/lib/apt/lists/*

# Workspace and agent tests create commits in temporary repositories.
RUN git config --system user.name "OSS Scanner" \
    && git config --system user.email "oss-scanner@localhost"

COPY . /src
WORKDIR /src

RUN go mod download

# Every binary in bin/, built as a release is: rune, rune-agent, runectl, xsandbox and the
# language extensions.
RUN make && ./bin/rune --version

# Compile every test binary, with and without the race detector `make test` uses, so tests and
# reproducers start quickly offline.
RUN go test -vet=off -count=1 -run '^$' ./... \
    && go test -vet=off -race -count=1 -run '^$' ./...

# Baseline tests for the packages that handle untrusted input (see threat_model.md). A failing test
# must not abort the build.
RUN xvfb-run -a go test -vet=off -count=1 -timeout 600s \
      ./internal/term/vte/... \
      ./internal/ide/ideauthorizer/... \
      ./internal/ide/idepkg/... \
      ./internal/extension/... \
      ./internal/runenet/... \
      ./internal/tailnet/... \
      ./internal/workspace/workspacessh/... \
      ./cmd/rune-agent/agent/... \
      ./cmd/rune-agent/extension/... \
      ./cmd/rune-agent/hooks/... \
      ./cmd/rune-agent/mcp/... \
    || echo 'WARNING: baseline tests reported failures'

# Builds, tests and reproducers must work with the network disabled.
ENV GOPROXY=off \
    GOSUMDB=off \
    GOTOOLCHAIN=local

CMD ["bash"]
