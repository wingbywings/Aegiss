# syntax=docker/dockerfile:1
# Build the matching Linux binary with ./build.sh --target linux/<architecture>.
FROM debian:bookworm-slim
ARG TARGETARCH
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates git \
    && rm -rf /var/lib/apt/lists/* \
    && install -d -o 65532 -g 65532 -m 0700 /data
COPY dist/aegiss-linux-${TARGETARCH}/aegiss /usr/local/bin/aegiss
COPY dist/aegiss-linux-${TARGETARCH}/aegiss-recovery /usr/local/bin/aegiss-recovery
ENV AEGISS_DATA_DIR=/data AEGISS_LISTEN=0.0.0.0:8585
USER 65532:65532
EXPOSE 8585
ENTRYPOINT ["/usr/local/bin/aegiss"]
