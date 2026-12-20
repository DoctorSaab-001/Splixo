# Splixo architecture

Splixo is a local desktop application for downloads, adapter selection, and
local traffic routing. It has no relay server, remote tunnel, or server-side
component.

## Components

- **Desktop client** (`cmd/splixo-client`) hosts the loopback dashboard and
  coordinates downloads, torrents, adapter metrics, and router controls.
- **Dashboard** (`ui_source/`) presents local status and configuration.
- **Download manager** splits supported HTTP downloads into independent byte
  ranges. Each worker can bind its socket to a selected network adapter.
- **Local proxy** accepts supported local TCP connections and opens outbound
  connections through selected adapters. It does not proxy UDP.
- **System-wide local router** captures traffic through a local virtual
  adapter: Wintun on Windows and TUN on Linux. The client forwards supported
  TCP and UDP flows directly through physical adapters.

## Data paths

### Multi-adapter HTTP download

```text
Dashboard -> download manager -> independent HTTP range workers
                                  -> adapter-bound sockets
                                  -> Wi-Fi / Ethernet -> origin server
```

Range splitting depends on the origin supporting byte ranges and being
reachable over the selected adapters. The workers are separate connections;
this is not transparent bonding of an arbitrary connection.

### System-wide local router

```text
Application -> OS routes -> local Wintun/TUN adapter
                         -> local TCP/IP forwarding
                         -> adapter-bound outbound flow
                         -> Wi-Fi / Ethernet -> destination
```

Each outbound flow is sent directly through a physical adapter. The local
router does not contact a Splixo server or relay. Existing flows remain bound
to their selected adapter and may fail if that link disconnects.

## Routing safety

The router is opt-in and requires administrator/root privileges for virtual
adapter and route operations. Route setup has corresponding cleanup and
rollback paths. IPv6 is fail-closed where the active local router backend
cannot safely forward it; do not infer IPv6 forwarding support from IPv4
status.

Adapter-bound downloads and router egress use the operating system's
interface-selection mechanisms rather than environment proxy variables.
Interface binding selects a path for a connection; it cannot combine the
bandwidth of multiple adapters for one connection.

## Profiles and telemetry

Game profiles provide dashboard metadata such as process names and region
labels. They do not install game-specific routes or tunnel traffic. Adapter
and router rates are local measurements and should not be interpreted as a
promise that every application uses every link.

## Local API

The client exposes its dashboard API on loopback. State-changing calls are
protected by the local request guard in the client. The API reports local
downloads, torrents, adapters, router state, and diagnostics; it has no
connect-to-relay or remote-session API.

## Related documentation

- [Project README](../README.md)
- [Contributor guide](../CONTRIBUTING.md)
- [Deployment and local operation](DEPLOYMENT.md)
- [Game profiles](PROFILES.md)
- [Disclaimer](DISCLAIMER.md)
