# AxottleV2

**English** · [Русский](README.ru.md) · [Build from source](#build-from-source) · [MIT license](LICENSE)

AxottleV2 is a self-hosted control panel for Remnawave infrastructure. Connect servers, plan traffic routes, monitor services and manage subscriptions from one workspace.

This open-source fork of [Axottle/axottle](https://github.com/Axottle/axottle) continues the history of [looksmm/axottle v1.9.5](https://github.com/looksmm/axottle/tree/c15a1aec2f65bea1e32086b54d30781bc8647a36). The fork retains the original [copyright notice and MIT license](LICENSE).

> **[AxottleV2 1.26.9](https://github.com/looksmm/AxottleV2/releases/tag/v1.26.9)** ships with [Agent flow-241](https://github.com/looksmm/AxottleV2/releases/tag/flow-241). Before changing a SelfSteal site, the agent checks whether other Nginx files reference port 8443. It verifies worker turnover, listeners and HTTPS after a reload or rollback. [Upgrade notes and signature verification](docs/release-1.26.9.ru.md). Source builds stay on the dev channel.

## Components

| Repository | Responsibility |
| --- | --- |
| [Main project](https://github.com/looksmm/AxottleV2) | API, accounts, migrations, embedded panel and integration builds |
| [Web](https://github.com/looksmm/AxottleV2-web) | Next.js, static export and assets shared with Go |
| [SDK](https://github.com/looksmm/AxottleV2-sdk) | Task types, wire formats and compatibility fixtures |
| [Agent](https://github.com/looksmm/AxottleV2-agent) | Node service, local tasks and recovery |
| [Engine](https://github.com/looksmm/AxottleV2-engine) | Compilation, Unix socket transport, process supervision and apply receipts |
| [Installer](https://github.com/looksmm/AxottleV2-installer) | Independent terminal interface for installation |

Clone just this repository to build the panel. [go.mod](go.mod) pins the Web, SDK, Agent and Engine revisions. [go.sum](go.sum) records their checksums. Engine owns the shared runtime API and standalone command. Core serves the UI in both modes. [Component maintenance guide in Russian](docs/components.ru.md).

## Build from source

Use Make, Python 3.11+, Go from [go.mod](go.mod), npm and the exact [Node.js version for Web](https://github.com/looksmm/AxottleV2-web/blob/main/.nvmrc). Run from the repository root.

```sh
make check
make linux
```

`make check` builds the UI and native binaries, runs the test suites and verifies dependencies. Add `browser` to test the embedded panel in Chromium. For a build without tests, run `make build`. The embedded panel is written to `./axottle`, the engine and agent to `bin/`. The optional `make linux` target builds amd64 and arm64 binaries under `bin/linux-amd64` and `bin/linux-arm64`. Run `make package-dev` to build both Linux targets and write unsigned test archives and checksums to `bin/dev/`.

Run `make verify-dev` from a clean checkout with OpenSSL to build and verify both archives using a temporary test key. The [offline rehearsal guide in Russian](docs/release-rehearsal.ru.md) covers the separate Linux test for upgrades, database outages and rollback.

The build generates `web/admin`. Make UI changes in the Web repository. Existing executable names, service paths and API headers are preserved. The [runtime guide](docs/source-runtime.md) and feature overview below describe the previous distribution.

## Flow Studio in action

Add nodes, connect routes and build your topology on one canvas.

https://github.com/user-attachments/assets/17ec1460-6b67-475f-a343-31c3b20ea4d2

## What you can do

### Nodes

Connect existing servers over SSH or import nodes from Remnawave. Configure agents, services and TLS, and organize nodes into groups. Node cards display the hosting company and its logo. Removing a node from the panel leaves the rented server running.

### Flow Studio

Build visual topologies with entry points, transit nodes, WARP and routing rules on one canvas. Connect external HTTP proxies, import existing Remnawave configurations, manage Flow versions and inspect diagnostics before applying changes.

### Transports and load balancing

Manage HAProxy servers, routes, pools, connection limits and port rotation. Run OpenFlux alongside the rest of your network, with configuration and operational state available from the panel.

### Flow Guard and RescueFlow

Build recovery scenarios with checks, conditions and explicit action branches. Switch routes where supported, choose manual execution or permitted automation and follow each attempt in the execution history.

### Multiple Remnawave panels

Connect several Remnawave panels to one Axottle installation. Organize work by project, synchronize users, import configurations into Flow, manage updates and move installations between servers.

### Monitoring and service status

Inspect node metrics, service health, TLS and route checks, and external probes. Receive Telegram notifications. Manage a [public Horizon status page](docs/statuspage.md) per project, with private previews and separate edit and publish permissions.

### DNS and routing

Configure Direct, Proxy, Block and split DNS in [Routing](docs/geo-assets.md). Saving Default updates managed Xray JSON templates in Remnawave without applying Flows. Default embeds rules in Xray JSON. The inline policy does not distribute GeoIP or GeoSite files.

### Subscriptions and Happ

Publish customer subscription pages connected to Remnawave. Configure Happ themes, personalize presentation, send announcements to users or groups and use the subscription API for integrations.

### Franchises

[Configure independent Telegram bots](docs/franchises.ru.md) with their own menus, Telegram Stars plans and Remnawave subscription pages. Choose an agent node for polling separately from the squads that provide subscriber access.

### Security and access controls

Investigate abuse signals, configure QoS and node protection profiles, and manage outgoing traffic with Egress Guard. Control team permissions and MFA, protect stored secrets with encryption and review operations in the audit log.

The installation owner can open **Security → Panel traffic** to see request rates, estimated HTTP volume, errors and automatic throttling across all projects on this Core process. Review [limits and trusted proxy settings](docs/security.ru.md) before deployment.

**Settings → General** lets the installation owner pause or resume automatic protection, enabled by default. [Local setup from a development archive](docs/server-security.ru.md) enables the panel and SSH monitoring at boot and checks Fail2Ban. **Security → Server and SSH** shows host resource usage, up to 30 days of HTTP history, security events and alert thresholds.

### Backups and recovery

Schedule backups for Axottle and Remnawave, configure retention and store archives locally or in S3-compatible storage, including R2 and MinIO. Encrypt archives, verify their integrity and restore data through the available recovery tools.

### API and MCP

Connect external clients and automate operations through scoped permissions. The searchable MCP catalog loads only the operation schemas needed for the task.

## From your first node to daily operations

1. **Connect your installation.** Set up AxottleV2, connect Remnawave and register your nodes.
2. **Build a Flow.** Choose the nodes, entry points and routing your service needs.
3. **Check and apply.** Review the configuration, apply it and inspect the result.
4. **Operate from one panel.** Monitor node health and configure recovery.
