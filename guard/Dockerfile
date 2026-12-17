FROM alpine@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2
RUN apk add --no-cache nftables iproute2-minimal curl ca-certificates
COPY --chmod=755 guard.sh /usr/local/bin/guard
ENTRYPOINT ["/usr/local/bin/guard"]
HEALTHCHECK --interval=3s --timeout=2s --retries=1 CMD ["guard","verify"]
