FROM netenv-guard:0.1.0-dev
RUN apk add --no-cache wireguard-tools-wg
COPY --chmod=755 peer.sh /usr/local/bin/peer
ENTRYPOINT ["/usr/local/bin/peer"]
HEALTHCHECK NONE
