# arch-mcp

`arch-mcp` is a local MCP server for Arch Linux. It lets your assistant read the ArchWiki, look up packages in the official repositories and the AUR, and check what's installed with `pacman`. It runs over STDIO and is read-only by default.

> Most of this project's code was written by AI and hasn't been fully reviewed yet.

## AUR Warning

All AUR features in `arch-mcp` are a work in progress and haven't been tested thoroughly. Don't rely on them yet. In particular, don't use the review output to decide whether an AUR package is safe to install.

AUR installation is disabled by default. AUR search, package lookup, and recipe review are available in read-only mode.

**Only confirm a build if you trust the recipe.** `makepkg` runs the `PKGBUILD` with your permissions and without a sandbox. It can read or change your files. If you decline the installation later, any changes the build made will remain.

## Build

### Server only

The standalone server supports read-only use. Installing packages requires the helper included in the [Arch package](#arch-package).

From the project directory run:

```sh
make build
```

This creates `build/arch-mcp` inside your checkout.

### Arch package

The package includes the server, helper, systemd unit, and D-Bus and Polkit configuration.

Build requirements:

- Arch Linux x86_64
- `base-devel`
- Go 1.25 or newer
- `pkgconf`

1. Build:

   ```sh
   make package
   ```

2. Install the archive for the current `PKGBUILD`:

   ```sh
   package=$(PKGDEST="$PWD/build" makepkg --packagelist) &&
     sudo pacman -U "$package"
   ```

   This installs the server at `/usr/bin/arch-mcp`.

## Set up your MCP client

Add a server in your MCP client's settings

### Examples

**OpenCode V2**

```sh
opencode mcp add arch-mcp --global -- "/path/to/arch-mcp"
```

**Claude Code**

```sh
claude mcp add --scope user --transport stdio arch-mcp -- "/path/to/arch-mcp"
```

## What the server exposes

| Tool | What it's for |
| --- | --- |
| `wiki_search` | Find ArchWiki articles by keyword. |
| `wiki_read` | Read an ArchWiki article by title. |
| `official_package_search` | Search the official Arch repositories for packages. |
| `aur_search` | Search the Arch User Repository (AUR) for packages. |
| `aur_package_info` | Look up an AUR package's version, maintainer, and other metadata. |
| `aur_pkgbuild` | Read an AUR package's `PKGBUILD` without running it. |
| `local_installed_package` | Check whether a package is installed and get its version from `pacman`. |
| `install_package` | Install a package from the system's configured pacman repositories, including third-party repositories. Requires `--enable-install`. |
| `install_aur_package` | Build and install an AUR package. Requires `--enable-aur-install` on both the server and the helper. |

| MCP prompt | Argument | What it's for |
| --- | --- | --- |
| `review_aur_package` | `name` | Review a pinned AUR recipe without running it. |

> The review prompt is ai generated. Will be improved later. Its findings still need testing on real-world cases.

## Optional package installation

To enable package installation, [install the Arch package](#arch-package) and configure one of these launch commands in your MCP client. The client must support MCP confirmation forms.

```sh
# Packages from configured pacman repositories
/usr/bin/arch-mcp --enable-install

# AUR packages
/usr/bin/arch-mcp --enable-aur-install

# Both
/usr/bin/arch-mcp --enable-install --enable-aur-install
```

Building AUR packages requires `base-devel`.

For AUR, enable installs on the helper:

1. Open a systemd override:

   ```sh
   sudo systemctl edit arch-mcp-install-helper.service
   ```

   Add:

   ```ini
   [Service]
   ExecStart=
   ExecStart=/usr/lib/arch-mcp/arch-mcp-install-helper --enable-aur-install
   ```

2. Restart the helper if it's already running:

   ```sh
   sudo systemctl try-restart arch-mcp-install-helper.service
   ```

D-Bus starts the helper on demand.

### Install authorization

The helper checks the host's Polkit policy for each installation. The packaged defaults require administrator authentication for active local sessions and deny other sessions. Local rules can allow, deny, or reuse a temporary authorization without showing a password prompt. MCP confirmation is still required by the server.

The actions are `org.archmcp.install.repository` and `org.archmcp.install.aur`. Grant the AUR action with care: it allows the caller to install local packages whose scripts can run as root. Clients calling the helper directly over D-Bus do not go through MCP confirmation.

Both installation tools respect your system's pacman configuration (`/etc/pacman.conf`), including repository priority, signature policies and download settings.

**Repository packages**

- The MCP client shows what will be installed.
- You confirm the installation plan.
- The helper checks Polkit authorization before installing.

**AUR packages**

- You confirm the source and Git revision before `makepkg` builds the package.
- You review the package checksum and the list of packages to install, including dependencies.
- If you confirm the installation, the server sends the package to the helper.
- The helper checks Polkit authorization and verifies that the package and installation plan still match what you approved.
