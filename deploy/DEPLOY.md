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

## 1.5 Install omp (real agent for live chat)

Live chat runs a real [`omp`](https://omp.sh) (Oh My Pi) subprocess per turn, in a one-off per-session workspace, and feeds its real session `.jsonl` into the real SideEye Go Core. Without it the site stays fully usable in keyless replay fallback.

```sh
# linux/arm64 build of omp (tested with 19.4.9); install it where the service user can execute but not modify it
sudo install -m 0755 omp /usr/local/bin/omp
# run_tests (the agent's only way to execute code) needs a Go toolchain on the host
/usr/local/go/bin/go version
```

The live path needs all of: `LLM_API_KEY`, `SIDEEYE_WEB_OMP_BIN=/usr/local/bin/omp`, and a usable `SIDEEYE_WEB_WORK_DIR=/var/lib/sideeye-web/sessions`. If any is missing, `/api/status` reports `mode: replay_fallback` and `/api/chat` degrades gracefully (never a 500).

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
- Optional `LLM_API_KEY`, plus `LLM_BASE_URL` (default `https://api.openai.com/v1`) and `LLM_MODEL` (default `gpt-6-luna`) for any OpenAI-compatible endpoint; leave `LLM_API_KEY` unset for keyless replay-only mode
- `SIDEEYE_WEB_OMP_BIN=/usr/local/bin/omp` and `SIDEEYE_WEB_WORK_DIR=/var/lib/sideeye-web/sessions` for the real omp live path (see section 1.5; `SIDEEYE_WEB_GO_BIN` if `go` is not on the service PATH)
- Optional `SIDEEYE_WEB_MEDIA_DIR=/var/lib/sideeye-web/media` (absolute path, inside `ReadWritePaths`) for the Desktop plugin tab's real-device media. Only three filenames are ever served at `/assets/media/{name}`: `native-plugin.mp4` (`video/mp4`, supports HTTP `Range`), `native-pet.png` and `native-card.png` (`image/png`). Symlinks and anything else return 404. `/api/status` reports `media_available` as `{video, pet, card}`, checked on every request, so dropping a file in takes effect without a restart; a file that is absent is simply not rendered, never an empty box. `--check-env` prints `media_dir=`.

- Optional `SIDEEYE_WEB_RELEASES_DIR=/var/lib/sideeye-web/releases` (absolute path, inside `ReadWritePaths`) for the Desktop plugin tab's direct downloads and the one-line installers. See section 2.5.

> **Cloudflare (`SIDEEYE_WEB_TRUST_CF_HEADER`) 安全限制**：預設必須維持 `SIDEEYE_WEB_TRUST_CF_HEADER=false`。**只有在 Origin 防火牆／Authenticated Origin Pulls 已確保僅接受 Cloudflare 連線來源後，才可啟用 `SIDEEYE_WEB_TRUST_CF_HEADER=true`**，否則外部繞過 CDN 直連或代理鏈未隔離時可能偽造 `CF-Connecting-IP`。

## 2.5 Publish Desktop Releases (`/install.sh`, `/install.ps1`, `/releases/`)

`sideeye-web` serves two embedded installers and the packaged desktop binaries. Nothing here needs CI: build the four platforms on a workstation (macOS or Linux bash, needs `go` and `zip`), then copy the files to the host.

```sh
# Cross-compiles darwin/arm64, darwin/amd64, windows/amd64 and linux/amd64 with CGO_ENABLED=0,
# injects the version into `sideeye --version`, and writes the six release files to ./dist.
bash scripts/package-release.sh --version v0.1.0 --out ./dist

# /var/lib/sideeye-web is 0750 sideeye:sideeye, so copy to a staging directory first, then install into place.
sudo install -d -m 0755 -o sideeye -g sideeye /var/lib/sideeye-web/releases
ssh host mkdir -p /tmp/sideeye-release
scp dist/sideeye-*.tar.gz dist/sideeye-*.zip dist/SHA256SUMS dist/manifest.json host:/tmp/sideeye-release/
# On the host: archives first, SHA256SUMS and manifest.json last, so a download never sees new checksums for old archives.
# Each file goes in as <name>.new and is renamed, so a half-written file is never served (".new" is not on the whitelist).
cd /tmp/sideeye-release
for f in sideeye-*.tar.gz sideeye-*.zip SHA256SUMS manifest.json; do
  sudo install -m 0644 -o sideeye -g sideeye "$f" "/var/lib/sideeye-web/releases/$f.new"
  sudo mv -f "/var/lib/sideeye-web/releases/$f.new" "/var/lib/sideeye-web/releases/$f"
done
```

Set `SIDEEYE_WEB_RELEASES_DIR=/var/lib/sideeye-web/releases` in the env file and restart once. After that, replacing files needs no restart.

- Six-file whitelist: `GET`/`HEAD /releases/{name}` serves only `sideeye-darwin-arm64.tar.gz`, `sideeye-darwin-amd64.tar.gz`, `sideeye-windows-amd64.zip`, `sideeye-linux-amd64.tar.gz`, `SHA256SUMS` and `manifest.json`. Archives are sent as attachments; everything is `nosniff` and supports `Range`. Path traversal, other names, symlinks, directories, a missing file and an unset directory all return 404.
- `/api/status` reports `releases_available` as `{available, version, checksums, platforms}`, checked on every request. `platforms` lists only the archives that exist, `version` comes from `manifest.json` when it is present and valid. The Desktop plugin tab shows the direct-download list only when `available` is true and never renders an empty box or a dead link.
- Installers verify SHA-256 against `SHA256SUMS` before unpacking and abort without touching an existing install on any mismatch or missing entry. `SIDEEYE_BASE_URL` overrides the download origin and `SIDEEYE_INSTALL_DIR` the target directory for both scripts.
- `--check-env` prints `releases_dir=`; a configured directory without any archive only warns.

## 3. Install and Validate systemd Service

```sh
sudo cp deploy/systemd/sideeye-web.service /etc/systemd/system/sideeye-web.service
sudo systemctl daemon-reload
sudo -u sideeye sh -a -c '. /etc/sideeye-web/sideeye-web.env && /usr/local/bin/sideeye-web --check-env'
sudo systemctl enable --now sideeye-web
sudo systemctl status sideeye-web --no-pager
```

If `--check-env` fails, systemd `ExecStartPre` blocks startup cleanly with exit code `1`.

`--check-env` also reports, without creating anything and without printing keys or paths:

- `omp_bin=ready (executable)` or `unset / unusable (will run in replay fallback)`
- `work_dir=writable (no symlink)`, or `unusable` / `invalid` (symlinked root, relative path, home directory, unwritable) which also means replay fallback
- `mode=live_omp`, `replay_fallback` (key set but omp or work dir unusable) or `replay-only` (no key)

A bad omp or work dir never blocks startup (the site still serves replay); a corrupt budget file still fails closed and blocks startup.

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

# 6. Streaming turn: NDJSON lines (text / step / mood / done) must arrive incrementally, not all at the end.
#    --no-buffer proves Nginx is not buffering (proxy_buffering off + X-Accel-Buffering: no).
curl -sS --no-buffer -X POST 'https://sideeye.tinyyana.com/api/chat?stream=1' \
  -H 'Content-Type: application/json' \
  -d '{"message":"Fix the failing test in the inventory package"}'

# 7. Desktop plugin media (only when SIDEEYE_WEB_MEDIA_DIR holds the files): expect 206 with Content-Range through Nginx
curl -sS -o /dev/null -D - -H 'Range: bytes=0-15' https://sideeye.tinyyana.com/assets/media/native-plugin.mp4

# 8. Installers and releases (only when SIDEEYE_WEB_RELEASES_DIR holds the files)
curl -fsS https://sideeye.tinyyana.com/install.sh | head -n 3
curl -sS -o /dev/null -D - -H 'Range: bytes=0-15' https://sideeye.tinyyana.com/releases/sideeye-linux-amd64.tar.gz
curl -fsS https://sideeye.tinyyana.com/releases/SHA256SUMS
```

### Verification Checklist

- `/healthz` returns `{"status":"ok"}` with security headers (`Content-Security-Policy`, `X-Content-Type-Options`, `X-Frame-Options`).
- `/api/status` reports `live_chat_enabled`, `live_chat_available`, and `quota` without exposing API keys, filesystem paths, or visitor IPs.
- `/api/replay` executes all three scenarios without an API key.
- `/api/status` includes `media_available`; with the three files in `SIDEEYE_WEB_MEDIA_DIR` it is all `true`, and the Range request in step 7 returns `206 Partial Content`. Any other filename under `/assets/media/` returns 404.
- `/api/status` includes `releases_available`; with the release files in `SIDEEYE_WEB_RELEASES_DIR` it reports `available: true`, `/install.sh` and `/install.ps1` return `text/plain; charset=utf-8` with `nosniff`, the Range request in step 8 returns `206 Partial Content`, and `shasum -a 256 -c SHA256SUMS` passes on the downloaded files. Any other filename under `/releases/` returns 404.
- `/api/chat` returns normal `live_sandbox` JSON when enabled, or graceful `degraded` JSON (`no_api_key`, `ip_quota_exceeded`, `global_quota_exceeded`, `campaign_budget_exceeded`, `campaign_calls_exceeded`) with `suggest_replay: true` and zero 500 error pages.
- `/api/status` shows `mode: live_omp` only when omp, the key and the work dir are all usable; otherwise `replay_fallback`.
- After a live turn, `ls /var/lib/sideeye-web/sessions` shows one directory per open session and nothing after the session closes, idles out or the service stops; `pgrep -a omp` is empty once no turn is running.
- Restarting `sudo systemctl restart sideeye-web` preserves `campaign_calls`, `campaign_spent_usd`, and same-day `global_daily_used` in `/var/lib/sideeye-web/usage.json`, and `journalctl -u sideeye-web -n 20` shows single-line JSON request logs without visitor IPs, tokens, or message text.

## 6. Pure Static Offline Backup (GitHub Pages / Static Nginx Fallback)

If the live backend is temporarily offline, decommissioned, or you want a zero-backend mirror on GitHub Pages (including project subpaths like `/SideEye/`), export a self-contained static bundle using `sideeye-web --export-static`:

```sh
# Target must not exist yet or must be an empty non-symlink directory.
/usr/local/bin/sideeye-web --export-static ./dist-static
# Or directly from source:
go run ./cmd/sideeye-web --export-static ./dist-static
```

The exporter pre-computes all three keyless replay scenarios (SideEye on/off, remediation diff, observer trace, and `6`/`10`/`16` backoff states) via the real observer pipeline into `data/static-bundle.json`, writes relative `./` asset URLs into `index.html` with `<meta name="sideeye-static-bundle" content="./data/static-bundle.json">`, and copies `web/` plus `assets/characters/default/` (`keshin` 26 parts and `tui.json`).

### Local Verification (No Backend Required)

```sh
python3 -m http.server 8081 --directory ./dist-static
```

### Switching GitHub Pages or Nginx to Static Fallback

- **GitHub Pages**: publish the contents of `./dist-static` (with an empty `.nojekyll` file if serving from a branch). All 3 scenarios, `SideEye` on/off A/B comparison, remediation, observer drawer, and both `2D` and `TUI` pet skins operate from `data/static-bundle.json` with relative `./` paths, while live chat displays the static backup notice without calling `/api/chat`.
- **Nginx static fallback**: replace the `proxy_pass http://127.0.0.1:8080;` location with a static root pointing to the exported directory:

```nginx
location / {
    root /var/www/sideeye-static;
    try_files $uri $uri/ /index.html;
}
```

## 7. Live omp Isolation Model and Known Residual Risks

What the service enforces for every live session:

- A fresh `0700` directory under `SIDEEYE_WEB_WORK_DIR` containing a small sample Go project (one deliberately failing test). It is deleted on session close, idle timeout, request timeout and service stop; a startup sweep removes leftovers from a crashed process.
- omp runs in its own process group with stdin on `/dev/null`, a scrubbed environment (private `HOME`, `PI_CODING_AGENT_DIR`, no inherited secrets), `--offline`, no skills, rules, LSP, PTY, or other extensions, and `--max-cost` / `--max-time`. The whole group is killed on timeout, cancellation and shutdown.
- The real model key never reaches omp. omp talks to a loopback proxy inside `sideeye-web` with a per-session random key; the proxy injects the real key and only forwards the chat-completions path. On Linux the process also sets `PR_SET_DUMPABLE=0` so same-uid processes cannot read its memory or `/proc/<pid>/environ`.
- Tools are limited to `read, edit, write, grep, glob, run_tests`. A guard extension confines every path to the session workspace (realpath checked, no symlink or `..` escape, no hidden-path writes), blocks URLs and other tools, and `run_tests` runs a fixed `go test` argv with a scrubbed env, `GOPROXY=off`, a 10s test timeout and a 15s hard cap after an import allowlist preflight.
- Cost is reserved atomically before a turn and settled from real usage; if usage cannot be accounted for (timeout, cancel, proxy count mismatch) the turn is marked unmetered and the campaign budget fails closed.

Residual risks to accept knowingly (they are not fully removable without a container or separate uid per session, which the single-binary Arm A1-1 deployment does not have):

1. **Same-uid cross-session reads.** All sessions run as the `sideeye` user, so a prompt-injected agent that escapes the guard could in theory read another session's directory. The `0700` root, random session ids and the guard's realpath confinement are the mitigation, not a hard boundary.
2. **`run_tests` executes model-written Go test code.** Before running, a preflight allowlist rejects every import outside a small pure-computation set (`fmt`, `strings`, `sort`, `testing`, `time` and similar). `os`, `os/exec`, `net`, `net/http`, `syscall`, `unsafe` and cgo are all rejected, so a test cannot open sockets or spawn processes through normal Go code. This is a static check, not a sandbox: it does not stop a determined bypass, and no per-process outbound filter is available because systemd IP filtering applies to the whole service cgroup, including the legitimate proxy to the model API and the SideEye reviewer calls. Separating omp into its own uid or cgroup is the proper hardening and is out of scope for the single-binary deployment.
3. **Real model behavior is unverified in CI.** Automated tests use a stub omp and a recorded real jsonl; the real `omp` against a live upstream model key and the Arm A1-1 host itself are verified only by the smoke tests above.
