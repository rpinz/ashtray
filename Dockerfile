FROM golang:1.27.5-bookworm AS toolchain

FROM ubuntu:24.04 AS builder
ARG ASHTRAY_VERSION=dev
COPY --from=toolchain /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:${PATH}"
RUN apt-get update \
    && apt-get -o Acquire::Retries=0 dist-upgrade -y \
    && apt-get install -y --no-install-recommends ca-certificates gcc libc6-dev \
    && apt-get clean

WORKDIR /src/ashtray
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY pluginapi ./pluginapi
RUN CGO_ENABLED=1 go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X main.version=${ASHTRAY_VERSION}" \
    -o /out/ashtray ./cmd/ashtray

FROM ubuntu:24.04
RUN apt-get update \
    && apt-get -o Acquire::Retries=0 dist-upgrade -y \
    && apt-get install -y --no-install-recommends ca-certificates curl dnsutils fping netcat-openbsd openssh-client traceroute rrdtool \
    && apt-get clean \
    && if id ubuntu >/dev/null 2>&1; then userdel ubuntu; fi \
    && useradd --uid 1000 --no-create-home --shell /usr/sbin/nologin ashtray \
    && mkdir -p /ashtray/data \
    && chown ashtray:ashtray /ashtray /ashtray/data

COPY --from=builder /out/ashtray /usr/local/bin/ashtray
COPY --chown=ashtray:ashtray examples/standalone_dns/config.yml /ashtray/config.yml
COPY examples/go_mvp/smokeping.conf /opt/ashtray/smokeping.conf
COPY --chmod=0755 examples/go_mvp/tcpping /opt/ashtray/tcpping
ENV ASHTRAY_HOME=/ashtray
WORKDIR /ashtray
USER ashtray
EXPOSE 7021
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD curl --fail --silent --show-error http://127.0.0.1:7021/healthz >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/ashtray"]
CMD ["start", "--no-fork"]
