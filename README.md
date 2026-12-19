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
| 8. Installer, pinning, discovery | done except a final installer re-run on the NUC (`make dist`, `sudo ./install.sh`) |
| 9–10. Review, docs | planned |

## Development

```sh
make test      # unit tests (no network changes, runs on macOS or Linux)
make race      # tests with the race detector
make vet       # vet for host and linux/amd64
make linux     # static binaries in dist/linux-amd64/
go run ./tools/devserver   # dashboard on http://127.0.0.1:8080 with simulated network/Minecraft
make deploy    # update the dashboard on the NUC (HOST=user@host NUC_KEY=~/.ssh/key)
make deploy-all  # also the root network helper (re-applies network + firewall)
make dist      # release tarball for a fresh install
```

## Install on a fresh NUC

```sh
make dist                                   # on your computer
scp dist/craftbox-*.tar.gz nuc:             # copy it over
tar xzf craftbox-*.tar.gz && cd craftbox-*/
sudo ./install.sh                           # asks for the Minecraft EULA and an admin password
```

The installer needs Internet once (packages, the Minecraft server jar, the
Docker image). Afterwards everything runs offline. Re-running it never
overwrites settings, passwords or worlds. It does not touch how the NUC
connects to the network; the one-time Wi-Fi hand-over to NetworkManager is
`sudo craftbox-migrate-wifi` (see docs/recovery.md first).

## Try it on the NUC (read-only)

```sh
craftboxctl status                                  # host + interfaces
craftboxctl net plan -to ROADTRIP                   # what switching to AP would do
craftboxctl net plan -to CLIENT -ssid "Home WiFi" -ask-psk
```

`net plan` is always a dry run: it reads interface state and prints the steps;
it cannot change networking.
