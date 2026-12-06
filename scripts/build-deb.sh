#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

PKG="onionmail-reborn"
UPSTREAM_DEB="${UPSTREAM_DEB:-$ROOT/onionmail_1.12.0-1_all.deb}"
WORK_BASE="${WORK:-$ROOT/build/deb}"
OUT_DIR="${OUT_DIR:-$ROOT}"

die() { printf 'build-deb: %s\n' "$*" >&2; exit 1; }

command -v go >/dev/null 2>&1 || die "go is required"
command -v dpkg-deb >/dev/null 2>&1 || die "dpkg-deb is required (install dpkg-dev)"
[ -f "$UPSTREAM_DEB" ] || die "upstream package not found: $UPSTREAM_DEB"

# Verify the upstream package against the committed checksum before its
# maintainer scripts ever run on an install machine.
UPSTREAM_SHA="$ROOT/onionmail_1.12.0-1_all.deb.sha256"
if [ -f "$UPSTREAM_SHA" ]; then
	( cd "$ROOT" && sha256sum -c "$(basename "$UPSTREAM_SHA")" >/dev/null ) \
		|| die "upstream deb checksum mismatch: $UPSTREAM_DEB"
fi

# Target architectures. Override with ARCHS, or with ARCH/GOARCH for a single
# build. By default both amd64 and arm64 packages are produced.
if [ -n "${ARCH:-}" ] || [ -n "${GOARCH:-}" ]; then
        ARCHS="${ARCHS:-${ARCH:-${GOARCH}}}"
else
        ARCHS="${ARCHS:-amd64 arm64}"
fi

deb_arch() {
        case "$1" in
                amd64) echo amd64 ;;
                arm64) echo arm64 ;;
                386)   echo i386 ;;
                arm)   echo armhf ;;
                *)     echo "$1" ;;
        esac
}

OM_VERSION="$(awk -F'"' '/^const omVersion = /{print $2; exit}' cmd/om/main.go)"
OM_VERSION="${OM_VERSION#beta }"
[ -n "$OM_VERSION" ] || die "could not extract omVersion from cmd/om/main.go"
REBORN_VERSION="${REBORN_VERSION:-$OM_VERSION}"
DEB_VERSION="${DEB_VERSION:-1.12.0+reborn${REBORN_VERSION}-1}"

mkdir -p "$OUT_DIR"

build_arch() {
        local GOARCH="$1"
        local ARCH
        ARCH="$(deb_arch "$GOARCH")"
        local WORK="$WORK_BASE/$GOARCH"
        local OUT_DEB="${PKG}_${DEB_VERSION}_${ARCH}.deb"

        printf 'Building %s (onionmail-reborn %s, GOARCH=%s)\n' \
                "$OUT_DEB" "$REBORN_VERSION" "$GOARCH"

        rm -rf "$WORK"
        mkdir -p "$WORK/bin" "$WORK/pkg"

        CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH" go build -trimpath -ldflags "-s -w" -o "$WORK/bin/om" ./cmd/om
        CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH" go build -trimpath -ldflags "-s -w" -o "$WORK/bin/om-front" ./cmd/front
        CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH" go build -trimpath -ldflags "-s -w" -o "$WORK/bin/om-voucher" ./cmd/voucher

        # Start from the official OnionMail package: it provides the Java backend,
        # setupkit, default configuration and the seed wwwroot used by the front.
        dpkg-deb -R "$UPSTREAM_DEB" "$WORK/pkg"

        install -Dm0755 "$WORK/bin/om" "$WORK/pkg/usr/bin/om"
        install -Dm0755 "$WORK/bin/om-front" "$WORK/pkg/usr/bin/om-front"
        install -Dm0755 "$WORK/bin/om-voucher" "$WORK/pkg/usr/bin/om-voucher"
        install -Dm0644 languages.json "$WORK/pkg/usr/share/onionmail/languages.json"
        install -Dm0644 languages.extra.json "$WORK/pkg/usr/share/onionmail/languages.extra.json"
        install -Dm0644 packaging/onionmail-front.service "$WORK/pkg/lib/systemd/system/onionmail-front.service"
        install -Dm0644 packaging/onionmail-reborn.default "$WORK/pkg/etc/default/onionmail-reborn"

        mkdir -p "$WORK/pkg/usr/share/onionmail/theme"
        cp -a theme/. "$WORK/pkg/usr/share/onionmail/theme/"

        cat > "$WORK/pkg/DEBIAN/control" <<EOF
Package: ${PKG}
Version: ${DEB_VERSION}
Architecture: ${ARCH}
Maintainer: OnionMail Reborn <onionmail@example.invalid>
Depends: tor, default-jre, cpulimit, wipe, libcap2-bin, dnsutils, openssh-server, ca-certificates, procps, iproute2
Conflicts: onionmail
Replaces: onionmail
Section: mail
Priority: optional
Homepage: https://github.com/proximacentav-pp/onionmail-reborn
Description: Anonymous TOR mail server with the OnionMail Reborn front end
 OnionMail Reborn repackages the original OnionMail 1.12 SMTP/POP3
 server and adds a webmail interface, administration panel,
 voucher registration and multilingual light/dark themes.
 .
 This package contains the original Java backend together with the
 om, om-front and om-voucher binaries and their assets.
EOF
        chmod 0644 "$WORK/pkg/DEBIAN/control"

        printf '/etc/default/onionmail-reborn\n' > "$WORK/pkg/DEBIAN/conffiles"
        chmod 0644 "$WORK/pkg/DEBIAN/conffiles"

        cat > "$WORK/pkg/DEBIAN/changelog" <<EOF
${PKG} (${DEB_VERSION}) stable; urgency=low

  * Repackaged OnionMail 1.12 with the OnionMail Reborn front end.

 -- OnionMail Reborn <onionmail@example.invalid>  $(date -R)
EOF
        chmod 0644 "$WORK/pkg/DEBIAN/changelog"

        # Debian Policy 12.5 / GPL-3 section 4: every conveyed copy carries the
        # copyright notice and license information. The upstream DEBIAN/copyright
        # (OnionMail backend) is kept and the Reborn part is appended; the full
        # GPL text and the NOTICE file ship in /usr/share/doc/onionmail-reborn.
        DOC="$WORK/pkg/usr/share/doc/onionmail-reborn"
        mkdir -p "$DOC"
        if [ -f "$WORK/pkg/DEBIAN/copyright" ]; then
                cp "$WORK/pkg/DEBIAN/copyright" "$DOC/copyright.upstream"
        fi
        {
                echo "OnionMail Reborn packaged from https://github.com/proximacentav-pp/onionmail-reborn"
                echo ""
                echo "Copyright (C) 2026 OnionMail Reborn contributors"
                echo ""
                echo "License: GPL-3+"
                echo " OnionMail Reborn is licensed under the GNU General Public License,"
                echo " version 3 or later. On Debian systems the full text is in"
                echo " /usr/share/common-licenses/GPL-3; the verbatim copy follows:"
                echo ""
                cat LICENSE
        } > "$DOC/copyright"
        install -Dm0644 NOTICE "$DOC/NOTICE"
        chmod 0644 "$DOC/copyright"

        # The upstream maintainer scripts configure the server and service. Add the
        # front-end unit on top of them.
        cat >> "$WORK/pkg/DEBIAN/postinst" <<'EOF'

# --- onionmail-reborn front end ---
if command -v systemctl >/dev/null 2>&1; then
        systemctl daemon-reload >/dev/null 2>&1 || true
        systemctl enable onionmail-front.service >/dev/null 2>&1 || true
        if [ -z "${ONIONMAIL_SKIP_FRONT_START:-}" ] && [ -d /run/systemd/system ]; then
                systemctl restart onionmail-front.service >/dev/null 2>&1 || true
        fi
fi
EOF

        cat >> "$WORK/pkg/DEBIAN/prerm" <<'EOF'

# --- onionmail-reborn front end ---
if command -v systemctl >/dev/null 2>&1; then
        systemctl stop onionmail-front.service >/dev/null 2>&1 || true
        systemctl disable onionmail-front.service >/dev/null 2>&1 || true
fi
EOF

<<<<<<< ours
        chmod 0755 "$WORK/pkg/DEBIAN/postinst" "$WORK/pkg/DEBIAN/prerm" "$WORK/pkg/DEBIAN/postrm"

        (
                cd "$WORK/pkg"
                find . -type f ! -path './DEBIAN/*' -print0 |
                        sort -z |
                        xargs -0 md5sum |
                        sed 's#  \./#  #' > DEBIAN/md5sums
        )

        dpkg-deb --root-owner-group -Zxz --build "$WORK/pkg" "$OUT_DIR/$OUT_DEB"
        (
                cd "$OUT_DIR"
                sha256sum "$OUT_DEB" > "$OUT_DEB.sha256"
        )
        printf 'Package: %s\nChecksum: %s\n' "$OUT_DIR/$OUT_DEB" "$OUT_DIR/$OUT_DEB.sha256"
=======
	# postrm comes from the upstream package and may be absent.
	[ -f "$WORK/pkg/DEBIAN/postrm" ] || : > "$WORK/pkg/DEBIAN/postrm"
	chmod 0755 "$WORK/pkg/DEBIAN/postinst" "$WORK/pkg/DEBIAN/prerm" "$WORK/pkg/DEBIAN/postrm"

	(
		cd "$WORK/pkg"
		find . -type f ! -path './DEBIAN/*' -print0 |
			sort -z |
			xargs -0 md5sum |
			sed 's#  \./#  #' > DEBIAN/md5sums
	)

	dpkg-deb --root-owner-group -Zxz --build "$WORK/pkg" "$OUT_DIR/$OUT_DEB"
	(
		cd "$OUT_DIR"
		sha256sum "$OUT_DEB" > "$OUT_DEB.sha256"
	)
	printf 'Package: %s\nChecksum: %s\n' "$OUT_DIR/$OUT_DEB" "$(cut -d' ' -f1 < "$OUT_DIR/$OUT_DEB.sha256")"
>>>>>>> theirs
}

for a in $ARCHS; do
        build_arch "$a"
done

printf 'Done. Built: %s\n' "$(printf '%s ' $ARCHS)"
