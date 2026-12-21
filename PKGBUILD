# Builds from the local checkout.
pkgname=arch-mcp
pkgver=0.1.0
pkgrel=1
pkgdesc='Local MCP server for Arch Linux and its optional installation service'
arch=('x86_64')
license=('MIT')
depends=('dbus' 'git' 'glibc' 'libarchive' 'libalpm.so' 'pacman' 'polkit' 'systemd' 'util-linux')
makedepends=('go>=1.25' 'pkgconf')
optdepends=('base-devel: build AUR packages')
options=('!debug')

build() {
    make -C "$startdir" BUILD_DIR="$srcdir" build helper
}

check() {
    cd "$startdir"
    go test -tags libalpm ./...
}

package() {
    install -Dm755 "$srcdir/arch-mcp" "$pkgdir/usr/bin/arch-mcp"
    install -Dm755 "$srcdir/arch-mcp-install-helper" "$pkgdir/usr/lib/arch-mcp/arch-mcp-install-helper"
    install -Dm644 "$startdir/LICENSE" "$pkgdir/usr/share/licenses/$pkgname/LICENSE"
    install -Dm644 "$startdir/packaging/dbus/org.archmcp.Install1.conf" "$pkgdir/usr/share/dbus-1/system.d/org.archmcp.Install1.conf"
    install -Dm644 "$startdir/packaging/dbus/org.archmcp.Install1.service" "$pkgdir/usr/share/dbus-1/system-services/org.archmcp.Install1.service"
    install -Dm644 "$startdir/packaging/polkit/org.archmcp.install.policy" "$pkgdir/usr/share/polkit-1/actions/org.archmcp.install.policy"
    install -Dm644 "$startdir/packaging/systemd/arch-mcp-install-helper.service" "$pkgdir/usr/lib/systemd/system/arch-mcp-install-helper.service"
}
