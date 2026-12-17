# Previews

English | [简体中文](zh/preview.md)

A preview makes a dev server on the SoloQueue machine reachable at its own hostname next to the console, so you can open what an agent is building from any browser, including your phone through a tunnel.

A preview with id `abcd2345` is served at the console's hostname with the leftmost label replaced by `p-abcd2345`:

| Console | Preview |
|---|---|
| `https://soloqueue.example.com` | `https://p-abcd2345.example.com` |
| `http://127.0.0.1:57647` | `http://p-abcd2345.localhost:57647` |

SoloQueue reads only the leftmost label, so changing the console's domain needs no change in SoloQueue. Previews never stop on their own: they run until you or an agent stops them, their working directory is removed, or SoloQueue exits.

## Starting previews

**From a conversation.** Interactive L1, L2 sessions (including errand sessions) and the agents they delegate to have the `Preview` tool. Ask for it in plain words ("start the site and give me a preview"). The tool:

- picks a free port and exports it as `$PORT`; the command must listen on it, for example `pnpm dev --port $PORT --strictPort` (Vite), `pnpm next dev -p $PORT` or `python3 -m http.server $PORT`. A command with a fixed port passes it as `port` instead;
- runs the command in its own process group in the session's working directory, logging to `~/.soloqueue/logs/previews/<id>.log`;
- returns once the port accepts connections, or with the log tail if the command exits first. A slow server is returned as `starting` and keeps being checked.

Scheduled task runs do not get the tool.

**By hand.** The **Previews** page in the Web Console maps a port that is already listening to a preview hostname. SoloQueue forwards requests to it and does not manage the process. Manual mappings are kept across restarts.

## Managing previews

- The **Previews** page lists every preview with its status, port, command and log, and stops it. Stopping a started preview kills its whole process group; stopping a manual one only removes the mapping.
- The chat inspector's **Previews** tab lists the previews the current conversation started.
- Removing an errand worktree stops the previews running inside it first.
- When SoloQueue exits, every started preview is stopped. Manual mappings remain.

## Exposing previews through Cloudflare

SoloQueue binds `127.0.0.1` and has no authentication; the ingress provides both. With Cloudflare Tunnel and Access, configure once:

1. **Tunnel route.** Add a published application route: subdomain `*`, your domain, service `http://localhost:57647` (the same target as the console).
2. **DNS.** The route usually creates a proxied `CNAME *` record pointing at `<tunnel-id>.cfargotunnel.com`; add it by hand if not. Records for specific names still take precedence over the wildcard.
3. **Access.** Add `*.<your domain>` as a destination of the console's Access application, so previews require the same login.

Cloudflare's free Universal SSL certificate covers only one wildcard level, so previews use `p-<id>.example.com` rather than a deeper name. If other public sites live under the same domain, exclude them from the wildcard Access destination with a more specific Bypass application.

Other ingresses work the same way: route `*.<domain>` to SoloQueue, keep the `Host` header and allow WebSocket upgrades.

## Security

Previews and the console are on the same site, so the browser sends the ingress login cookie to both:

- Before forwarding to a dev server, SoloQueue removes the `Cf-Access-Jwt-Assertion` header and the `CF_Authorization` cookie, so code in a dev server never sees a token valid for the console.
- The console rejects state-changing requests whose `Origin` is neither its own host nor a loopback address. A page on a preview host cannot drive the console.
- Requests to any `p-*` hostname never reach the console's routes, registered or not.

## Known limits

- Vite's HMR client connects to the dev server port by default. Through HTTPS on port 443, set `server.hmr.clientPort: 443`.
- An app that hard-codes `http://localhost:<port>` URLs works locally but not through the preview hostname; SoloQueue does not rewrite response bodies.
- When the Web Console runs from the Vite dev server (`pnpm dev`, port 5173), its preview links point at the Vite port and do not work. Open them on the backend port instead.
