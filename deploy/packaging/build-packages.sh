#!/usr/bin/env bash
# ==============================================================================
# Сборка установочных пакетов .deb и .rpm для Artifact Registry (установка в /opt)
# Использование:
#   ./deploy/packaging/build-packages.sh [VERSION] [BINARY_PATH] [RPM_RELEASE]
# Выходные файлы:
#   dist/artifact-registry_<VERSION>_amd64.deb
#   dist/artifact-registry-<RPM_VERSION>-<RPM_RELEASE>.x86_64.rpm
# ==============================================================================
set -euo pipefail
umask 0022

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd -- "${SCRIPT_DIR}/../.." && pwd)"

VERSION="${1:-}"
if [[ -z "${VERSION}" ]]; then
  VERSION="$(awk -F'"' '/var AppVersion =/ {print $2; exit}' "${PROJECT_ROOT}/internal/api/server.go")"
fi
BINARY_PATH="${2:-${PROJECT_ROOT}/bin/artifact-registry}"

RPM_VERSION="${VERSION%%-*}"
RPM_RELEASE="${3:-${PKG_RELEASE:-}}"
if [[ -z "${RPM_RELEASE}" ]]; then
  if [[ "${VERSION}" == *-* ]]; then
    RPM_RELEASE="${VERSION#*-}"
  else
    RPM_RELEASE="1"
  fi
fi
RPM_RELEASE="${RPM_RELEASE//-/.}"

if [[ ! -x "${BINARY_PATH}" ]]; then
  echo "Ошибка: бинарник не найден или не исполняемый: ${BINARY_PATH}" >&2
  exit 1
fi

OUT_DIR="${PROJECT_ROOT}/dist"
mkdir -p "${OUT_DIR}"

WORK_DIR="$(mktemp -d /tmp/ar-pkg-build.XXXXXX)"
trap 'rm -rf "${WORK_DIR}"' EXIT

# ------------------------------------------------------------------------------
# 1. Сборка .deb пакета (Astra Linux 1.8 / Debian 12+ / Ubuntu 22.04+)
# ------------------------------------------------------------------------------
DEB_ROOT="${WORK_DIR}/deb-root"
mkdir -p \
  "${DEB_ROOT}/DEBIAN" \
  "${DEB_ROOT}/opt/artifact-registry/bin" \
  "${DEB_ROOT}/opt/artifact-registry/data/blobs/default" \
  "${DEB_ROOT}/opt/artifact-registry/data/tmp" \
  "${DEB_ROOT}/opt/artifact-registry/logs" \
  "${DEB_ROOT}/lib/systemd/system" \
  "${DEB_ROOT}/etc/logrotate.d" \
  "${DEB_ROOT}/usr/bin"
chmod 0755 "${DEB_ROOT}" "${DEB_ROOT}/DEBIAN" "${DEB_ROOT}/opt" "${DEB_ROOT}/opt/artifact-registry" "${DEB_ROOT}/opt/artifact-registry/bin" "${DEB_ROOT}/lib" "${DEB_ROOT}/lib/systemd" "${DEB_ROOT}/lib/systemd/system" "${DEB_ROOT}/etc" "${DEB_ROOT}/etc/logrotate.d" "${DEB_ROOT}/usr" "${DEB_ROOT}/usr/bin"
chmod 0750 "${DEB_ROOT}/opt/artifact-registry/data" "${DEB_ROOT}/opt/artifact-registry/data/blobs" "${DEB_ROOT}/opt/artifact-registry/data/blobs/default" "${DEB_ROOT}/opt/artifact-registry/data/tmp" "${DEB_ROOT}/opt/artifact-registry/logs"

install -m 0755 "${BINARY_PATH}" "${DEB_ROOT}/opt/artifact-registry/bin/artifact-registry"
install -m 0755 "${SCRIPT_DIR}/setup-instance.sh" "${DEB_ROOT}/opt/artifact-registry/bin/setup-instance.sh"
install -m 0640 "${SCRIPT_DIR}/config.yaml.example" "${DEB_ROOT}/opt/artifact-registry/config.yaml"
sed -E "s|Artifact-Registry/[0-9][0-9A-Za-z._-]*|Artifact-Registry/${VERSION}|g" -i "${DEB_ROOT}/opt/artifact-registry/config.yaml"
install -m 0644 "${SCRIPT_DIR}/artifact-registry.service" "${DEB_ROOT}/lib/systemd/system/artifact-registry.service"
install -m 0644 "${SCRIPT_DIR}/artifact-registry.logrotate" "${DEB_ROOT}/etc/logrotate.d/artifact-registry"
ln -sf "/opt/artifact-registry/bin/artifact-registry" "${DEB_ROOT}/usr/bin/artifact-registry"

INSTALLED_SIZE_KB="$(du -sk "${DEB_ROOT}/opt" "${DEB_ROOT}/lib" "${DEB_ROOT}/usr" | awk '{s+=$1} END{print s}')"

cat > "${DEB_ROOT}/DEBIAN/control" <<EOF
Package: artifact-registry
Version: ${VERSION}
Section: admin
Priority: optional
Architecture: amd64
Maintainer: Nekhoroshev M.V. <sysop200@cisec.ru>
Installed-Size: ${INSTALLED_SIZE_KB}
Depends: postgresql (>= 16), postgresql-contrib, ca-certificates, systemd, adduser, openssl
Recommends: nginx
Homepage: https://git.cisec.ru/admin/artifact-registry
Description: Artifact Registry — универсальный менеджер пакетов и артефактов
 Высокопроизводительный менеджер бинарных артефактов и пакетов на Go
 с поддержкой форматов RAW, APT, RPM, PyPI, npm и Docker/OCI, зеркалированием
 репозиториев, RBAC и веб-интерфейсом. Устанавливается в /opt/artifact-registry
 с автоматической настройкой локальной PostgreSQL и systemd-сервиса.
EOF

cat > "${DEB_ROOT}/DEBIAN/conffiles" <<'EOF'
/opt/artifact-registry/config.yaml
/etc/logrotate.d/artifact-registry
EOF

cat > "${DEB_ROOT}/DEBIAN/postinst" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
umask 0022
case "${1:-}" in
  configure)
    /opt/artifact-registry/bin/setup-instance.sh
    ;;
esac
EOF
chmod 0755 "${DEB_ROOT}/DEBIAN/postinst"

cat > "${DEB_ROOT}/DEBIAN/prerm" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
umask 0022
case "${1:-}" in
  remove|deconfigure)
    if command -v systemctl >/dev/null 2>&1 && [[ -d /run/systemd/system ]]; then
      systemctl stop artifact-registry.service >/dev/null 2>&1 || true
      systemctl disable artifact-registry.service >/dev/null 2>&1 || true
    fi
    ;;
esac
EOF
chmod 0755 "${DEB_ROOT}/DEBIAN/prerm"

cat > "${DEB_ROOT}/DEBIAN/postrm" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
umask 0022
if command -v systemctl >/dev/null 2>&1 && [[ -d /run/systemd/system ]]; then
  systemctl daemon-reload >/dev/null 2>&1 || true
fi
EOF
chmod 0755 "${DEB_ROOT}/DEBIAN/postrm"

DEB_OUT="${OUT_DIR}/artifact-registry_${VERSION}_amd64.deb"
dpkg-deb --build --root-owner-group "${DEB_ROOT}" "${DEB_OUT}"

# ------------------------------------------------------------------------------
# 2. Сборка .rpm пакета (RED OS 8 / RHEL / Rocky / AlmaLinux)
# ------------------------------------------------------------------------------
RPM_TOP="${WORK_DIR}/rpmbuild"
mkdir -p "${RPM_TOP}"/{BUILD,RPMS,SOURCES,SPECS,SRPMS} "${WORK_DIR}/tmp" "${WORK_DIR}/rpmdb"

SRC_DIR="${RPM_TOP}/SOURCES/pkg"
mkdir -p "${SRC_DIR}"
install -m 0755 "${BINARY_PATH}" "${SRC_DIR}/artifact-registry"
install -m 0755 "${SCRIPT_DIR}/setup-instance.sh" "${SRC_DIR}/setup-instance.sh"
install -m 0640 "${SCRIPT_DIR}/config.yaml.example" "${SRC_DIR}/config.yaml"
sed -E "s|Artifact-Registry/[0-9][0-9A-Za-z._-]*|Artifact-Registry/${VERSION}|g" -i "${SRC_DIR}/config.yaml"
install -m 0644 "${SCRIPT_DIR}/artifact-registry.service" "${SRC_DIR}/artifact-registry.service"
install -m 0644 "${SCRIPT_DIR}/artifact-registry.logrotate" "${SRC_DIR}/artifact-registry.logrotate"

cat > "${RPM_TOP}/SPECS/artifact-registry.spec" <<EOF
%global debug_package %{nil}
%global __strip /bin/true
%global __sysusers_requires %{nil}

Name:           artifact-registry
Version:        ${RPM_VERSION}
Release:        ${RPM_RELEASE}
Summary:        Artifact Registry — универсальный менеджер пакетов и артефактов
License:        EPL-2.0
URL:            https://git.cisec.ru/admin/artifact-registry
BuildArch:      x86_64

Requires:       (postgresql-server >= 16 or postgresql16-server or postgresql17-server or postgresql18-server)
Requires:       (postgresql-contrib >= 16 or postgresql16-contrib or postgresql17-contrib or postgresql18-contrib)
Requires:       ca-certificates
Requires:       systemd
Requires:       openssl
Requires(pre):  shadow-utils
Requires(post): systemd
Requires(preun): systemd
Requires(postun): systemd

%description
Универсальный менеджер бинарных артефактов и пакетов на Go с поддержкой
форматов RAW, APT, RPM, PyPI, npm и Docker/OCI, зеркалированием, RBAC и Web UI.
Устанавливается в /opt/artifact-registry с автоматической настройкой
локальной PostgreSQL и systemd-сервиса.

%install
rm -rf %{buildroot}
mkdir -p %{buildroot}/opt/artifact-registry/bin
mkdir -p %{buildroot}/opt/artifact-registry/data/blobs/default
mkdir -p %{buildroot}/opt/artifact-registry/data/tmp
mkdir -p %{buildroot}/opt/artifact-registry/logs
mkdir -p %{buildroot}/usr/lib/systemd/system
mkdir -p %{buildroot}/etc/logrotate.d
mkdir -p %{buildroot}/usr/bin

install -m 0755 %{_sourcedir}/pkg/artifact-registry %{buildroot}/opt/artifact-registry/bin/artifact-registry
install -m 0755 %{_sourcedir}/pkg/setup-instance.sh %{buildroot}/opt/artifact-registry/bin/setup-instance.sh
install -m 0640 %{_sourcedir}/pkg/config.yaml %{buildroot}/opt/artifact-registry/config.yaml
install -m 0644 %{_sourcedir}/pkg/artifact-registry.service %{buildroot}/usr/lib/systemd/system/artifact-registry.service
install -m 0644 %{_sourcedir}/pkg/artifact-registry.logrotate %{buildroot}/etc/logrotate.d/artifact-registry
ln -sf /opt/artifact-registry/bin/artifact-registry %{buildroot}/usr/bin/artifact-registry

%pre
getent group artifact-registry >/dev/null || groupadd -r artifact-registry
getent passwd artifact-registry >/dev/null || useradd -r -g artifact-registry -d /opt/artifact-registry -s /sbin/nologin -c "Artifact Registry Service" artifact-registry
exit 0

%post
/opt/artifact-registry/bin/setup-instance.sh

%preun
if [ "\$1" -eq 0 ] && command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl stop artifact-registry.service >/dev/null 2>&1 || true
  systemctl disable artifact-registry.service >/dev/null 2>&1 || true
fi

%postun
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl daemon-reload >/dev/null 2>&1 || true
  if [ "\$1" -ge 1 ]; then
    systemctl try-restart artifact-registry.service >/dev/null 2>&1 || true
  fi
fi

%files
%dir /opt/artifact-registry
%dir /opt/artifact-registry/bin
%attr(0755,root,root) /opt/artifact-registry/bin/artifact-registry
%attr(0755,root,root) /opt/artifact-registry/bin/setup-instance.sh
%config(noreplace) %attr(0640,root,root) /opt/artifact-registry/config.yaml
%dir %attr(0750,root,root) /opt/artifact-registry/data
%dir %attr(0750,root,root) /opt/artifact-registry/data/blobs
%dir %attr(0750,root,root) /opt/artifact-registry/data/blobs/default
%dir %attr(0750,root,root) /opt/artifact-registry/data/tmp
%dir %attr(0750,root,root) /opt/artifact-registry/logs
/usr/lib/systemd/system/artifact-registry.service
%config(noreplace) %attr(0644,root,root) /etc/logrotate.d/artifact-registry
/usr/bin/artifact-registry
EOF

rpmbuild --define "_topdir ${RPM_TOP}" --define "_tmppath ${WORK_DIR}/tmp" --define "_dbpath ${WORK_DIR}/rpmdb" -bb "${RPM_TOP}/SPECS/artifact-registry.spec"
RPM_BUILT="$(find "${RPM_TOP}/RPMS" -name '*.rpm' | head -n1)"
RPM_OUT="${OUT_DIR}/artifact-registry-${RPM_VERSION}-${RPM_RELEASE}.x86_64.rpm"
cp -f "${RPM_BUILT}" "${RPM_OUT}"

echo ""
echo "Сборка пакетов завершена:"
ls -lh "${DEB_OUT}" "${RPM_OUT}"
