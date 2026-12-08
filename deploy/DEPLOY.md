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

Edit `/etc/sideeye-web/sideeye-web.env` to review `SIDEEYE_WEB_CAMPAIGN_BUDGET_USD=8.0`, `SIDEEYE_WEB_CAMPAIGN_MAX_CALLS`, and optionally set `SIDEEYE_API_KEY`.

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

Ensure TLS certificates exist at `/etc/letsencrypt/live/sideeye.tinyyana.com/` (for example via `certbot --nginx -d sideeye.tinyyana.com`) before enabling the 443 block. If traffic passes through Cloudflare in front of Nginx, set `SIDEEYE_WEB_TRUST_CF_HEADER=true` in `/etc/sideeye-web/sideeye-web.env`.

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
