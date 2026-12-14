# Upgrade Notes

Most upgrades need no action: install the new package or pull the new image
and restart YAAMon. The database schema is migrated automatically, and the
`.deb` package does not overwrite an existing `/etc/yaamon/config.yaml`.

Some releases change behaviour in a way that needs you to act. Those releases
list the change under **⚠️ Breaking changes** at the top of their release
notes, and this page explains what to do. Entries are newest first; check
every entry between the version you run and the one you are installing.

## Breaking changes

### Proxy headers are accepted only from trusted proxies

YAAMon now accepts `X-Forwarded-For`, `X-Real-IP` and the proxy-auth and
Tailscale identity headers only from the addresses in the new
[`server.trusted_proxies`](../configuration/web-server/README.md#trusted-proxies)
setting, which defaults to loopback (`127.0.0.0/8`, `::1/128`). Before, they
were accepted from any client, which let anyone who could reach YAAMon
directly bypass the login rate limiter or log in as another user.

**Who is affected:** setups where the reverse proxy that does
[proxy auth](../configuration/proxy-auth.md) or
[Tailscale auth](../configuration/tailscale.md) is not on the same host as
YAAMon. The usual case is Caddy or oauth2-proxy in another Docker container.
A proxy on the same host (Apache or nginx with `bind_address: 127.0.0.1`, or
`tailscale serve`) needs no change.

**Symptom:** proxy or Tailscale logins stop working and users see the login
page. YAAMon logs:

```text
ignoring identity header from a peer that is not a trusted proxy; ... peer=172.18.0.5
```

**What to do:** add your proxy's address, or the Docker network it shares
with YAAMon, to `config.yaml` and restart YAAMon:

```yaml
server:
  trusted_proxies:
    - 127.0.0.0/8
    - ::1/128
    - 172.18.0.0/16   # the Docker network Caddy and YAAMon share
```

Or set `YAAMON_SERVER_TRUSTED_PROXIES=127.0.0.0/8,::1/128,172.18.0.0/16`.
List only your proxies: do not add all of RFC 1918 or Tailscale's
`100.64.0.0/10`.
