# Used by goreleaser: the prebuilt binary is copied in.
FROM alpine:3
RUN apk add --no-cache ca-certificates && adduser -D -H -u 1000 nanos3 \
    && mkdir -p /data && chown nanos3 /data
COPY nanos3 /usr/local/bin/nanos3
USER nanos3
VOLUME /data
EXPOSE 9000
ENV NANOS3_DATA=/data NANOS3_LISTEN=:9000
ENTRYPOINT ["/usr/local/bin/nanos3"]
