# HeroSpeed

A fast, proxy-aware speed test for the terminal. It talks to **Ookla Speedtest servers** with Ookla's own TCP protocol, falls back to Ookla's HTTP protocol where only HTTPS gets through, and ships as one static Go binary for Linux, macOS and Windows.

![HeroSpeed result screen: ping, jitter, download and upload with live graphs](docs/result.png)

*Screenshots are simulated renders of the interface with sample data, drawn with a generic monospace font.*

**Linux / macOS**

```bash
curl -fsSL https://raw.githubusercontent.com/TechnoRed2026/herospeed/main/scripts/get.sh | bash
```

**Windows PowerShell**

```powershell
irm https://raw.githubusercontent.com/TechnoRed2026/herospeed/main/scripts/get.ps1 | iex
```

The installer uses a prebuilt release when one exists. Otherwise it builds from source and, on Linux and macOS, downloads a checksum-verified Go toolchain first if Go 1.21+ is missing (set `HEROSPEED_SOURCE=1` to always build from source).

**Update** on any platform: `herospeed update` (or run the install command again). The installers and the updater verify a SHA-256 checksum before replacing anything. With Go installed you can also run `go install github.com/TechnoRed2026/herospeed/cmd/herospeed@latest`.

## Use it

```sh
herospeed                      # interactive dashboard
herospeed run                  # one test, pretty result card
herospeed run --simple         # three lines, easy to paste
herospeed run --json           # machine-readable result
herospeed run -p socks5://127.0.0.1:1080 -s 4087
herospeed servers --ping       # nearby Ookla servers with measured latency
herospeed history              # earlier results
```

The first run shows Ookla's [personal, non-commercial use notice](https://www.speedtest.net/about/terms) and asks you to accept it. In scripts pass `--accept` once. A test moves real data: about 10 seconds of download plus 10 seconds of upload at your line speed.

### The dashboard

| Key | Action |
| --- | --- |
| `Enter`, `Space`, `r` | Start a test, or cancel the running one |
| `1`–`4`, `Tab` | Test, Servers, Proxy, History |
| `s` `p` `h` | Jump to servers, proxy, history |
| `m` | Cycle protocol: auto → tcp → http |
| `u` | Switch Mbps and MB/s |
| `↑` `↓` `j` `k`, wheel | Move in lists; click a tab or row |
| `Esc` | Back, or cancel a running test |
| `?` / `q` | Help / quit |

On the **Servers** page, `Enter` picks a server, `a` returns to automatic and `r` refreshes the list and re-measures latency. On the **Proxy** page, `Enter` uses a proxy, `n` adds one, `d` deletes it and `t` tests it: exit IP, Ookla directory, and whether the TCP and HTTP protocols both get through. `HEROSPEED_ASCII=1` simplifies the graphs for fonts without block characters.

### Commands and flags

```
herospeed run [flags]
  -s, --server ID        Ookla server ID (default: best of the nearest five)
      --protocol P       auto | tcp | http
  -p, --proxy P          saved name, proxy URL, system or none
  -d, --duration N       seconds per transfer phase, 3-60 (default 10)
  -c, --connections N    parallel connections, 1-16 (default 4)
      --no-download  --no-upload
      --json  --csv  --simple  --bytes  --no-save  --accept

herospeed servers [--search TEXT] [--limit N] [--ping] [--json] [-p PROXY]
herospeed history [--limit N] [--json] [--csv] [--clear] [--bytes]
herospeed config [set protocol|server|duration|connections|unit VALUE]
herospeed proxy list | add NAME URL | use NAME|system|none | rm NAME | bypass HOSTS | test [NAME]
herospeed update [--check] [--tag vX.Y.Z]
```

Results go to stdout; progress and notices go to stderr, so `herospeed run --json | jq .download.mbps` works. Exit codes: 0 success, 1 failure, 2 usage error, 130 cancelled.

## Ookla servers and protocols

Servers always come from Ookla's own directory, nearest first. HeroSpeed measures latency to the five closest and tests the fastest to answer. `herospeed servers --search Berlin` finds others, and `-s ID` pins one. No third-party speed test sites are involved.

| Protocol | How it works | When it is used |
| --- | --- | --- |
| `tcp` | Ookla's native socket protocol on the server's advertised port (usually 8080): `HI`, `PING`, `DOWNLOAD n`, `UPLOAD n`. | Default. Lowest overhead. |
| `http` | Ookla's legacy HTTPS endpoints: `latency.txt`, `random*.jpg`, `upload.php`. | Fallback in `auto` mode, or with `--protocol http`. |

In `auto` mode each candidate is tried over TCP first and over HTTP only if TCP fails. If you force `tcp` or `http`, HeroSpeed never switches silently.

The TCP client was written from the observable protocol exchange and is covered by tests against a local server that speaks it. If a live server answers differently, auto mode uses HTTP and `--protocol tcp` reports the error; please open an issue with the server ID.

### How the numbers are computed

- **Ping** is the mean of 10 TCP round trips (HTTP: 10 requests after discarding a warm-up). **Jitter** is the mean absolute difference between consecutive round trips.
- **Download and upload** use parallel connections (default 4) for a fixed time. The first fifth of each phase, at most 2 seconds, is discarded as TCP ramp-up, and the rest is averaged. Upload counts only bytes the server has acknowledged. **Peak** is the best one-second window.
- Throughput is decimal Mbps (`--bytes` or `u` for MB/s). Results can differ from other Speedtest clients, which choose servers, connection counts and averaging differently.

## Proxy support

Every connection goes through the proxy you choose: the server directory, the HTTP protocol and the TCP protocol.

```sh
herospeed proxy add office 'socks5://alice:${PROXY_PASS}@proxy.example:1080'
herospeed proxy add lab http://10.0.0.2:3128
herospeed proxy use office
herospeed proxy bypass 'localhost,*.lan'
herospeed proxy test                 # exit IP, directory, TCP, HTTP
herospeed run -p lab                 # one-off choice
herospeed run -p system              # HTTP_PROXY / HTTPS_PROXY / ALL_PROXY (and Windows settings)
herospeed run -p none
```

HTTP, HTTPS, SOCKS4/4a and SOCKS5/5h proxies are supported. Write passwords as `${ENV_VAR}` so they never reach `settings.json`; HeroSpeed reads the variable when a test starts. Error messages and the `proxy list` output never include credentials.

Two things to know: the server list reflects where your traffic *exits*, so a proxy in another country lists servers near that country; and many HTTP proxies only allow `CONNECT` to port 443, which blocks the TCP protocol on port 8080. `proxy test` shows this, and auto mode then uses HTTP. A SOCKS5 proxy passes both.

## Output

`--json` prints one object:

```json
{
  "time": "2026-12-21T10:15:30Z",
  "server": {"id": "4087", "name": "Frankfurt", "sponsor": "Example Net", "country": "Germany", "host": "fra.example.net:8080", "distance_km": 12},
  "protocol": "tcp",
  "proxy": "office (socks5://proxy.example:1080)",
  "client_ip": "203.0.113.7",
  "isp": "Example ISP",
  "ping": {"min_ms": 11.2, "avg_ms": 12.3, "max_ms": 15.8, "jitter_ms": 1.1},
  "download": {"mbps": 502.4, "peak_mbps": 602.9, "bytes": 628000000, "seconds": 10, "series": [310.2, 480.0]},
  "upload": {"mbps": 64.8, "peak_mbps": 71.3, "bytes": 81000000, "seconds": 10, "series": [58.1, 66.0]}
}
```

`download` and `upload` are omitted when skipped. `--csv` prints the same fields as one spreadsheet row.

## Data and network use

| What | Where |
| --- | --- |
| Settings and history | `$HEROSPEED_CONFIG`, else `~/.config/herospeed` (Linux), `~/Library/Application Support/herospeed` (macOS), `%AppData%\herospeed` (Windows). `settings.json`, `history.json` (newest 500 results). |
| Network | Ookla's server directory and the chosen Ookla test server; your public IP and ISP from Ookla's config endpoint. `proxy test` also asks `api64.ipify.org` for your exit IP. `update` talks to GitHub. Nothing else. |

Keep the data directory private: it may contain proxy hostnames and, if you wrote one inline, a proxy password.

## Development

```sh
CGO_ENABLED=0 go build -trimpath -o herospeed ./cmd/herospeed
go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
go test -race ./...
```

Tests run against local fake Ookla TCP and HTTP servers, a fake directory and a fake CONNECT proxy; they never touch the network. Version tags such as `v0.1.0` trigger release builds for Linux, macOS and Windows on amd64 and arm64.

Contributors: [TechnoRed2026](https://github.com/TechnoRed2026) and Claude. [MIT license](LICENSE). Speedtest is a trademark of Ookla, LLC; this project is independent and not affiliated with or endorsed by Ookla.
