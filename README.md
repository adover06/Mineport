# Mineport / CraftBox

A headless, portable Minecraft Java Edition appliance for an Intel NUC:
a dedicated server, a web dashboard, and network control that switches the
Wi-Fi between access point and client modes without locking you out.

Locked out? See [docs/recovery.md](docs/recovery.md). Minecraft data, backups and offline play: [docs/minecraft.md](docs/minecraft.md).

See [docs/architecture.md](docs/architecture.md) for the design and privilege
boundary, and [docs/hardware.md](docs/hardware.md) for the target hardware survey.

## Status

| Phase | State |
|---|---|
| 1. Hardware survey | done |
| 2. Architecture | done |
| 3. Read-only status/discovery | done (`craftboxctl status`) |
| 4. Network state machine, mocks, dry-run | done (`craftboxctl net plan`) |
| 5. NetworkManager backend, firewall, netd, migration | done; verified on the NUC incl. unconfirmed-change revert and reboot |
| 6. Minecraft (Docker Compose) | done; running Java 26.4.1 on the NUC (`craftboxctl mc`) |
| 7. Web UI | done; `craftboxd` on port 80 (`http://<box>/`) |
| 8–10. Installer, review, docs | planned |

## Development

```sh
make test      # unit tests (no network changes, runs on macOS or Linux)
make race      # tests with the race detector
make vet       # vet for host and linux/amd64
make linux     # static binaries in dist/linux-amd64/
go run ./tools/devserver   # dashboard on http://127.0.0.1:8080 with simulated network/Minecraft
```

## Try it on the NUC (read-only)

```sh
craftboxctl status                                  # host + interfaces
craftboxctl net plan -to ROADTRIP                   # what switching to AP would do
craftboxctl net plan -to CLIENT -ssid "Home WiFi" -ask-psk
```

`net plan` is always a dry run: it reads interface state and prints the steps;
it cannot change networking.
