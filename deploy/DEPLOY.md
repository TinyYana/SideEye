# SideEye Public Web Deployment Guide (Arm A1-1)

Target host: `https://sideeye.tinyyana.com` (`linux/arm64`, systemd + Nginx reverse proxy to `127.0.0.1:8080`).

## 1. Build Static Binary

Build on a workstation or CI with `CGO_ENABLED=0`:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o sideeye-web ./cmd/sideeye-web
```

Install the binary to `/usr/local/bin/sideeye-web`:

```sh
sudo install -m 0755 sideeye-web /usr/local/bin/sideeye-web
```

## 2. Create Service User, State Directory, and Environment File

```sh
sudo useradd --system --no-create-home --shell /usr/sbin/nologin sideeye || true
sudo install -d -m 0750 -o root -g sideeye /etc/sideeye-web
sudo install -d -m 0750 -o sideeye -g sideeye /var/lib/sideeye-web
sudo cp deploy/systemd/sideeye-web.env.example /etc/sideeye-web/sideeye-web.env
sudo chown root:sideeye /etc/sideeye-web/sideeye-web.env
sudo chmod 0640 /etc/sideeye-web/sideeye-web.env
```

Edit `/etc/sideeye-web/sideeye-web.env` to review the production security and budget settings (already pre-configured in `deploy/systemd/sideeye-web.env.example`):

- `SIDEEYE_WEB_TRUST_PROXY=true` with loopback CIDR `SIDEEYE_WEB_TRUSTED_PROXIES=127.0.0.1/32,::1/128` (trust only local Nginx reverse proxy)
- `SIDEEYE_WEB_ALLOWED_ORIGINS=https://sideeye.tinyyana.com`
- `SIDEEYE_WEB_CAMPAIGN_BUDGET_USD=8.0` and `SIDEEYE_WEB_CAMPAIGN_MAX_CALLS=1200`
- `SIDEEYE_WEB_USAGE_STATE_PATH=/var/lib/sideeye-web/usage.json`
- Optional `SIDEEYE_API_KEY` (leave unset for keyless replay-only mode)

> **Cloudflare (`SIDEEYE_WEB_TRUST_CF_HEADER`) 安全限制**：預設必須維持 `SIDEEYE_WEB_TRUST_CF_HEADER=false`。**只有在 Origin 防火牆／Authenticated Origin Pulls 已確保僅接受 Cloudflare 連線來源後，才可啟用 `SIDEEYE_WEB_TRUST_CF_HEADER=true`**，否則外部繞過 CDN 直連或代理鏈未隔離時可能偽造 `CF-Connecting-IP`。

## 3. Install and Validate systemd Service

```sh
sudo cp deploy/systemd/sideeye-web.service /etc/systemd/system/sideeye-web.service
sudo systemctl daemon-reload
sudo -u sideeye sh -a -c '. /etc/sideeye-web/sideeye-web.env && /usr/local/bin/sideeye-web --check-env'
sudo systemctl enable --now sideeye-web
sudo systemctl status sideeye-web --no-pager
```

If `--check-env` fails, systemd `ExecStartPre` blocks startup cleanly with exit code `1`.

## 4. Configure Nginx Reverse Proxy

```sh
sudo cp deploy/nginx/sideeye.tinyyana.com.conf /etc/nginx/sites-available/sideeye.tinyyana.com.conf
sudo ln -sf /etc/nginx/sites-available/sideeye.tinyyana.com.conf /etc/nginx/sites-enabled/sideeye.tinyyana.com.conf
sudo nginx -t
sudo systemctl reload nginx
```

Ensure TLS certificates exist at `/etc/letsencrypt/live/sideeye.tinyyana.com/` (for example via `certbot --nginx -d sideeye.tinyyana.com`) before enabling the 443 block. Both Nginx server blocks configure `access_log off;` so visitor IP addresses (`$remote_addr`) are not written to Nginx access logs. Only enable `SIDEEYE_WEB_TRUST_CF_HEADER=true` after verifying Origin firewall rules or Authenticated Origin Pulls strictly allow Cloudflare source IPs.

## 5. Post-Deploy Smoke Tests

Run from the server or a client against `https://sideeye.tinyyana.com`:

```sh
# 1. Health check
curl -fsS https://sideeye.tinyyana.com/healthz

# 2. Anonymous status & quota flags (no secrets, paths, or IPs)
curl -fsS https://sideeye.tinyyana.com/api/status

# 3. Scenario catalog (keyless replay mode)
curl -fsS https://sideeye.tinyyana.com/api/scenarios

# 4. Keyless scenario replay (real observer pipeline)
curl -fsS -X POST https://sideeye.tinyyana.com/api/replay \
  -H 'Content-Type: application/json' \
  -d '{"scenario_id":"migration-skip","voice":"dry_wit"}'

# 5. Live sandbox turn (or graceful degraded JSON when key unset or quota exhausted)
curl -sS -X POST https://sideeye.tinyyana.com/api/chat \
  -H 'Content-Type: application/json' \
  -d '{"message":"Check auth middleware error handling"}'
```

### Verification Checklist

- `/healthz` returns `{"status":"ok"}` with security headers (`Content-Security-Policy`, `X-Content-Type-Options`, `X-Frame-Options`).
- `/api/status` reports `live_chat_enabled`, `live_chat_available`, and `quota` without exposing API keys, filesystem paths, or visitor IPs.
- `/api/replay` executes all three scenarios without an API key.
- `/api/chat` returns normal `live_sandbox` JSON when enabled, or graceful `degraded` JSON (`no_api_key`, `ip_quota_exceeded`, `global_quota_exceeded`, `campaign_budget_exceeded`, `campaign_calls_exceeded`) with `suggest_replay: true` and zero 500 error pages.
- Restarting `sudo systemctl restart sideeye-web` preserves `campaign_calls`, `campaign_spent_usd`, and same-day `global_daily_used` in `/var/lib/sideeye-web/usage.json`, and `journalctl -u sideeye-web -n 20` shows single-line JSON request logs without visitor IPs, tokens, or message text.

## 6. Pure Static Offline Backup (GitHub Pages / Static Nginx Fallback)

If the live backend is temporarily offline, decommissioned, or you want a zero-backend mirror on GitHub Pages (including project subpaths like `/SideEye/`), export a self-contained static bundle using `sideeye-web --export-static`:

```sh
# Target must not exist yet or must be an empty non-symlink directory.
/usr/local/bin/sideeye-web --export-static ./dist
# Or directly from source:
go run ./cmd/sideeye-web --export-static ./dist
```

The exporter pre-computes all three keyless replay scenarios (SideEye on/off, remediation diff, observer trace, and `6`/`10`/`16` backoff states) via the real observer pipeline into `data/static-bundle.json`, writes relative `./` asset URLs into `index.html` with `<meta name="sideeye-static-bundle" content="./data/static-bundle.json">`, and copies `web/` plus `assets/characters/default/` (`keshin` 26 parts and `tui.json`).

### Local Verification (No Backend Required)

```sh
python3 -m http.server 8081 --directory ./dist
```

### Switching GitHub Pages or Nginx to Static Fallback

- **GitHub Pages**: publish the contents of `./dist` (with an empty `.nojekyll` file if serving from a branch). All 3 scenarios, `SideEye` on/off A/B comparison, remediation, observer drawer, and both `2D` and `TUI` pet skins operate from `data/static-bundle.json` with relative `./` paths, while live chat displays the static backup notice without calling `/api/chat`.
- **Nginx static fallback**: replace the `proxy_pass http://127.0.0.1:8080;` location with a static root pointing to the exported directory:

```nginx
location / {
    root /var/www/sideeye-static;
    try_files $uri $uri/ /index.html;
}
```
