# Splixo domain model

Splixo is a desktop application for managing downloads and local network
paths. It has no relay service, remote tunnel, or server-side session.

| Term | Meaning |
|---|---|
| **Client** | The desktop app in `cmd/splixo-client`; it hosts the local dashboard and coordinates supported features. |
| **Adapter binding** | Selecting a physical network interface for an individual outbound connection. |
| **Range download** | Multiple independent HTTP requests for byte ranges of one file, when the origin supports ranges. |
| **Local proxy** | A loopback service that forwards supported TCP connections directly through selected local adapters. |
| **System-wide local router** | Opt-in packet forwarding through a local Wintun adapter on Windows or TUN device on Linux. |
| **Game profile** | Dashboard metadata for a game, its process names, and display regions; it does not install game routes. |
| **IPv6 fail-closed** | Preventing unsupported IPv6 traffic from escaping through an unintended path while the local router is active. |

## Boundaries

- A connection can use a selected adapter; independent connections can use
  different adapters.
- Multi-link HTTP range downloads require server range support and
  reachability over the selected interfaces.
- The local router distributes separate flows and does not bond one arbitrary
  TCP or UDP connection across links.
- The operating system's route and adapter state is changed only for the
  opt-in local-router feature, with cleanup paths for disable and failure.
- User configuration and download state remain under their established
  legacy storage paths for compatibility.
