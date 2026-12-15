# Web Server Configuration

YAAMon includes its own HTTP server — no external web server is required. The
default HTTP port is **8080** so it can coexist with ASL3's Apache2 on port 80.

## Deployment options

| Scenario | See |
| ---------- | ----- |
| Run standalone (no other web server) | [Standalone](standalone.md) |
| Behind Apache (ASL3 coexistence on port 80) | [Behind Apache](apache.md) |
| Behind nginx | [Behind nginx](nginx.md) |
| Behind Caddy (TLS termination, auth proxy) | [Behind Caddy](caddy.md) |

## Ports

Configure ports in `config.yaml`:

```yaml
server:
  http_port: 8080    # default — change to 80 if standalone
  https_port: 443
  redirect_http: true   # 301 redirect http → https when TLS is enabled
```

Or via environment variables:

```sh
YAAMON_SERVER_HTTP_PORT=80
YAAMON_SERVER_HTTPS_PORT=443
```

## Reverse proxy options

When running behind a reverse proxy, these settings control YAAMon's
behaviour:

| Setting | Purpose |
| --- | --- |
| `server.bind_address` | Restrict the listener to a specific interface (e.g. `127.0.0.1`). Default `""` = all interfaces. |
| `server.base_path` | Mount the app under a sub-path prefix (e.g. `/yaamon`). Required when the proxy forwards a sub-path. |
| `server.trusted_proxies` | Addresses or CIDRs of your reverse proxies. Default: loopback only (`127.0.0.0/8`, `::1/128`). |

```yaml
server:
  bind_address: 127.0.0.1   # only reachable from the proxy, not the network
  base_path: /yaamon         # omit for root proxy; set to match the proxy location
```

With `base_path` set, the health check answers at both `/health` (for
Docker's `HEALTHCHECK`) and `<base_path>/health` (for monitoring through
the proxy).

### Trusted proxies

YAAMon accepts the headers a proxy adds only from the addresses in
`server.trusted_proxies`:

- `X-Forwarded-For` and `X-Real-IP`, the original client address. The
  login rate limiter and the access log use it.
- `X-Forwarded-Host`, used by the CSRF origin check.
- The [proxy auth](../proxy-auth.md) and [Tailscale](../tailscale.md)
  identity headers.

From any other peer YAAMon drops these headers, so a client that reaches
YAAMon directly cannot pick the address the rate limiter sees or claim to be
another user.

The default, loopback only, fits a proxy on the same host (Apache or nginx
with `bind_address: 127.0.0.1`, or `tailscale serve`). When the proxy runs
elsewhere, for example Caddy in another Docker container, list its address
or network:

```yaml
server:
  trusted_proxies:
    - 127.0.0.0/8
    - ::1/128
    - 172.18.0.0/16   # the Docker network Caddy and YAAMon share
```

List only your proxies. A broad range such as all of RFC 1918, or
Tailscale's `100.64.0.0/10`, lets every device in it forge these headers.

If YAAMon receives an identity header from a peer it does not trust, it logs
a warning naming the header and the peer address.

As an environment variable, separate entries with commas:
`YAAMON_SERVER_TRUSTED_PROXIES=127.0.0.0/8,172.18.0.0/16`.

## Plaintext HTTP safety check

When `tls.mode: disabled` and no proxy auth is configured, YAAMon checks the
bound address at startup. If any interface address is publicly routable
(outside RFC 1918, loopback, link-local, RFC 6598 CGNAT, and Tailscale
ranges), YAAMon **refuses to start** and logs an error explaining the risk.

This protects against accidentally running an unauthenticated, unencrypted
server on a VPS or cloud host. The check is automatically skipped when:

- `tls.mode` is anything other than `disabled` (TLS is active).
- `proxy_auth.enabled: true` or `tailscale_auth.enabled: true` (the proxy owns
  TLS).
- `server.bind_address` is set to a private address (e.g. `127.0.0.1`).

If you have an external security layer and intentionally want plaintext HTTP on
a public address, set:

```yaml
server:
  allow_public_plaintext: true
```
