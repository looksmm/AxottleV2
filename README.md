# AxottleV2

**English** · [Русский](README.ru.md) · [Build from source](#build-from-source) · [MIT license](LICENSE)

AxottleV2 is a self-hosted control panel for Remnawave infrastructure. Connect servers, plan traffic routes, monitor services and manage subscriptions from one workspace.

This open-source fork of [Axottle/axottle](https://github.com/Axottle/axottle) continues the history of [looksmm/axottle v1.9.5](https://github.com/looksmm/axottle/tree/c15a1aec2f65bea1e32086b54d30781bc8647a36). The fork retains the original [copyright notice and MIT license](LICENSE).

> **Development build.** AxottleV2 has no signed releases yet. Existing installations should stay on their current update channel. The inherited deployment guides, agent downloads and scripts under `packaging/` refer to the earlier distribution. Use a separate test environment for this version.

The [terminal installer interface](https://github.com/looksmm/AxottleV2-installer) builds and runs its tests independently. You can build the panel without cloning it.

## Build from source

Use the Go version in [go.mod](go.mod), the exact Node.js version in [web/admin/.nvmrc](web/admin/.nvmrc), npm and Python 3. Build the web interface first so Go can embed the generated files in the panel binary.

```sh
python3 scripts/open-core/build-ui.py
go build -trimpath -buildvcs=false \
  -ldflags="-X github.com/looksmm/AxottleV2/internal/version.EngineBase=v2.0.5 -X github.com/looksmm/AxottleV2/internal/version.EngineRequired=embedded" \
  -o axottle ./cmd/axottle-core
go test ./...
(cd cmd/axottle-reality-probe && go test ./...)
```

The build produces `./axottle`. It keeps the existing executable name, service paths and API headers for compatibility. The [runtime guide](docs/source-runtime.md) describes the inherited server components. The feature overview below reflects the previous distribution.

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

### Backups and recovery

Schedule backups for Axottle and Remnawave, configure retention and store archives locally or in S3-compatible storage, including R2 and MinIO. Encrypt archives, verify their integrity and restore data through the available recovery tools.

### API and MCP

Connect external clients and automate operations through scoped permissions. The searchable MCP catalog loads only the operation schemas needed for the task.

## From your first node to daily operations

1. **Connect your installation.** Set up AxottleV2, connect Remnawave and register your nodes.
2. **Build a Flow.** Choose the nodes, entry points and routing your service needs.
3. **Check and apply.** Review the configuration, apply it and inspect the result.
4. **Operate from one panel.** Monitor node health and configure recovery.
