FROM golang:1.22-bookworm AS build

WORKDIR /src
COPY go.mod ./
# Root package "onionmail" (guide.go + embedded guide.md) is imported by cmd/om,
# so it must be present in the build stage or `go build ./cmd/om` fails with
# "package onionmail is not in std".
COPY guide.go ./
COPY guide.md ./
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/om ./cmd/om \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/om-front ./cmd/front \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/om-voucher ./cmd/voucher

FROM debian:bookworm-slim

ENV DEBIAN_FRONTEND=noninteractive
ENV LANG=C.UTF-8

# Seed data and runtime dirs must be writable by the non-root service user.
# sudo: the container runs as debian-onionmail, but administrative commands
# (om setup, om controlport ...) need uid 0; the image's root account is
# locked, so `su` cannot be used and passwordless sudo is the supported way.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates gnupg wget curl openssl iproute2 openssh-server \
      tor obfs4proxy default-jre cpulimit wipe libcap2-bin dnsutils \
      net-tools procps util-linux tini sudo \
 && rm -rf /var/lib/apt/lists/*

WORKDIR /tmp/onionmail-install
COPY onionmail_1.12.0-1_all.deb /tmp/onionmail-install/
COPY onionmail_1.12.0-1_all.deb.sha256 /tmp/onionmail-install/
RUN sha256sum -c onionmail_1.12.0-1_all.deb.sha256 \
 && dpkg -i onionmail_1.12.0-1_all.deb \
 && rm -f /tmp/onionmail-install/* \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /

RUN mkdir -p /opt/seed \
 && cp -a /etc/onionmail /opt/seed/etc-onionmail \
 && rm -f /opt/seed/etc-onionmail/bootToken /opt/seed/etc-onionmail/.service_pass \
 && cp -a /var/lib/onionmail /opt/seed/var-lib-onionmail \
 && mkdir -p /opt/seed/var-onionmail \
 && cp -a /var/onionmail/. /opt/seed/var-onionmail/ \
 && chmod -R a=rX /opt/seed

COPY theme/ /usr/local/share/onionmail/theme/
COPY --from=build /out/om /usr/local/bin/om
COPY --from=build /out/om-front /usr/local/bin/om-front
COPY --from=build /out/om-voucher /usr/local/bin/om-voucher
COPY languages.json /usr/local/share/onionmail/languages.json
COPY languages.extra.json /usr/local/share/onionmail/languages.extra.json
# GPL-3 section 4: the conveyed image carries the license text and notices.
COPY LICENSE NOTICE /usr/share/doc/onionmail-reborn/
COPY entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh /usr/local/bin/om /usr/local/bin/om-front /usr/local/bin/om-voucher \
 && mkdir -p /var/log/onionmail /var/lib/onionmail /var/onionmail \
 && chown -R debian-onionmail:debian-onionmail /etc/onionmail /var/lib/onionmail /var/onionmail /var/log/onionmail \
 && echo 'debian-onionmail ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/onionmail \
 && chmod 440 /etc/sudoers.d/onionmail

# Run the container as the unprivileged onionmail service user; entrypoint.sh
# handles privilege drops and tor modes accordingly. Administrative commands
# are run with passwordless sudo: `sudo om setup` (or `docker exec -u root ...`
# from the host).
USER debian-onionmail

# 20025/20110 are the actual SMTP/POP3 listener ports used by the backend and
# the host-tor forwarding rules; 80 is the onion-published web front.
EXPOSE 20025 20110 80 18000 18001

LABEL org.opencontainers.image.title="OnionMail Reborn" \
      org.opencontainers.image.description="OnionMail 1.12 with webmail, admin panel and Tor hidden service" \
      org.opencontainers.image.version="1.12" \
      org.opencontainers.image.licenses="GPL-3.0-or-later"

HEALTHCHECK --interval=30s --timeout=5s --start-period=180s --retries=5 \
  CMD curl -fsS http://127.0.0.1:18000/healthz || exit 1

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/entrypoint.sh"]
