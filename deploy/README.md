# TeleTransfer build and deployment

## Local development on Windows

Install a 64-bit Go toolchain matching the version in `go.mod`, Node.js 24 and FFmpeg. Run the following commands in PowerShell from the project root:

```powershell
cd C:\Users\icurff\Desktop\teletransfer
cd frontend
npm ci
npm run build
cd ..
$env:WEB_DIR = (Resolve-Path frontend/dist).Path
go run ./cmd/teletransfer
```

The backend reads `.env` from its working directory. Configure `APP_ID`, `APP_HASH` and `WEB_PASSWORD` there before starting. `SESSION_FILE`, `DATABASE_PATH`, `DATA_KEY_FILE` and `LISTEN_ADDR` are optional. See the repository `.env.example` for local settings. Open `http://127.0.0.1:8080` after startup. For frontend development, use `npm run dev` in `frontend` with the backend running on port 8080.

`go env GOARCH` should report `amd64`. Compiling the generated Telegram client requires significantly more memory than running the resulting binary. Building in CI avoids installing Go and Node on the VPS.

## Build a Linux release

On Linux with GNU Make, Go and Node installed, run from the project root:

```sh
make test
make release
```

The result is `dist/teletransfer`, built for Linux x86-64 with CGO disabled. The frontend is embedded in the binary. GitHub Actions also runs tests, builds the frontend and uploads the same binary as the `teletransfer-linux-amd64` artifact. FFmpeg and FFprobe are system dependencies and are installed separately on the VPS.

For a local Windows build, use PowerShell:

```powershell
cd C:\Users\icurff\Desktop\teletransfer
cd frontend
npm ci
npm run build
cd ..
New-Item -ItemType Directory -Force internal/web/dist, dist | Out-Null
Copy-Item -Path frontend/dist/* -Destination internal/web/dist -Recurse -Force
$env:CGO_ENABLED = "0"
$env:GOOS = "linux"
$env:GOARCH = "amd64"
go build -trimpath -o dist/teletransfer ./cmd/teletransfer
Remove-Item Env:CGO_ENABLED, Env:GOOS, Env:GOARCH
```

## Ubuntu server

Copy the release binary and the `deploy` directory to the server. The commands below assume both are in the current directory and the binary is named `teletransfer`.

```sh
sudo apt update
sudo apt install -y ffmpeg caddy
sudo useradd --system --home-dir /var/lib/teletransfer --shell /usr/sbin/nologin teletransfer
sudo install -d -o teletransfer -g teletransfer -m 700 /var/lib/teletransfer
sudo install -d -o root -g teletransfer -m 750 /etc/teletransfer
sudo install -d -o root -g root -m 755 /opt/teletransfer
sudo install -o root -g root -m 755 ./teletransfer /opt/teletransfer/teletransfer
sudo install -o root -g teletransfer -m 640 deploy/teletransfer.env.example /etc/teletransfer/teletransfer.env
sudo editor /etc/teletransfer/teletransfer.env
sudo install -o root -g root -m 644 deploy/teletransfer.service /etc/systemd/system/teletransfer.service
sudo systemctl daemon-reload
sudo systemctl enable --now teletransfer
sudo systemctl status teletransfer --no-pager
```

Set the real Telegram API credentials and a web password in the environment file. To configure HTTPS, set your domain in `deploy/Caddyfile`, point its DNS record at the VPS, allow inbound TCP ports 80 and 443, then install and validate the Caddy configuration:

```sh
sudo install -o root -g root -m 644 deploy/Caddyfile /etc/caddy/Caddyfile
sudo caddy validate --config /etc/caddy/Caddyfile
sudo systemctl reload caddy
```

The sample Caddyfile replaces the server's current configuration when installed. Merge its site block into an existing Caddyfile if that server already hosts other sites. `LISTEN_ADDR` is bound to loopback so the web service is reached through Caddy. Check logs with `sudo journalctl -u teletransfer -f`.

Keep the environment file and `/var/lib/teletransfer` private. Back up the database, key file and session together. Restoring the database without its key prevents recovery of data encrypted with that key. Deploying a new binary requires stopping the service, replacing `/opt/teletransfer/teletransfer`, and restarting the service. Preserve the data directory during upgrades.

## Vercel frontend with Ubuntu backend

Set the Vercel project root directory to `frontend`. The `frontend/vercel.json` rewrite forwards `/api` to `https://152-69-217-153.sslip.io`, while other routes serve the SPA. The browser keeps the Vercel origin, including its login cookie and SSE requests. Configure `WEB_ORIGIN=https://frontend-zeta-six-69.vercel.app` on the backend so that requests from this origin pass the origin check. Change both settings if the public origins change.

`deploy/Caddyfile.vercel` configures Caddy for the VPS hostname. DNS and inbound TCP 80 and 443 must reach the VPS for Caddy to provision and renew the HTTPS certificate. The Go service remains bound to `127.0.0.1:8080`. After starting the service, sign in to Telegram on the dashboard. Each server keeps its own Telegram session and task database.
