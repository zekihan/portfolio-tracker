FROM --platform=$BUILDPLATFORM busybox:1.38.0@sha256:2d0d9169fc0a3269ef05f24de738404f8dea709fa115a63d6c24190d6a452082 AS build
ARG TARGETOS
ARG TARGETARCH
COPY dist/portfolio-tracker_${TARGETOS}_${TARGETARCH}/portfolio-tracker /portfolio-tracker

RUN mkdir -p /data /tmp && chmod 755 /data && chmod 1777 /tmp

FROM ghcr.io/zekihan/distroless:1.0.0-r1@sha256:af9aab3cd99d1f40bca0b21ec21fe4da082422a5bc148b152c35a45802c69a2a AS final
COPY --from=build --chown=25110:25110 /data /data
COPY --from=build --chmod=1777 /tmp /tmp
WORKDIR /app
COPY --from=build /portfolio-tracker /usr/local/bin/portfolio-tracker
COPY web ./web
COPY LICENSE /usr/share/licenses/portfolio-tracker/LICENSE
USER 25110:25110
EXPOSE 8080 9090
VOLUME ["/data"]
ENV DB_PATH=/data/portfolio.db PORT=8080
ENTRYPOINT ["portfolio-tracker"]
LABEL org.opencontainers.image.authors="zekihan@noqer.com" \
      org.opencontainers.image.url="https://noqer.com/" \
      org.opencontainers.image.documentation="https://github.com/zekihan/portfolio-tracker#readme" \
      org.opencontainers.image.vendor="Zekihan AZMAN" \
      org.opencontainers.image.source="https://github.com/zekihan/portfolio-tracker" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.title="portfolio-tracker" \
      org.opencontainers.image.description="Self-hosted personal portfolio tracker"
