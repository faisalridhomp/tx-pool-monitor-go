# tx-pool-monitor-go

Read `txpool_status` from an EVM JSON-RPC endpoint and summarise the
transaction pool: **pending** (executable now) versus **queued**
(waiting on a nonce gap or insufficient funds), in **Go, standard
library only**.

A growing queued share usually means stuck transactions — nonce gaps or
underfunded accounts piling up — while pending tracks what the next
blocks can actually include.

## Usage

```console
$ go run . --rpc https://ethereum-rpc.publicnode.com
01:36:14  pending=33  queued=19503  total=19536  queued_share=99.8%  latency=798ms
```

```console
$ go run . --rpc https://bsc-dataseed.binance.org
01:36:15  pending=39  queued=2365  total=2404  queued_share=98.4%  latency=756ms
```

(Real runs against those public endpoints. The queued counts look
extreme because a public node's pool accumulates stuck transactions
from everyone; on your own node the numbers describe your node only.
Timestamps are local time.)

Repeat readings:

```console
$ go run . --rpc http://127.0.0.1:8545 --count 10 --interval 5s
```

Options:

- `--rpc URL` — endpoint (default `http://127.0.0.1:8545`, because
  txpool is most reliably available on your own node)
- `--count N` — number of readings (default `1`; `0` = until Ctrl-C)
- `--interval 5s` — time between readings
- `--timeout 10s` — per-request timeout

## When the endpoint does not support txpool

Many public providers disable the `txpool` namespace. The tool detects
the refusal — JSON-RPC `-32601`, geth's "does not exist/is not
available", whitelist messages, a JSON-RPC error over HTTP 400, or a
bare HTTP 404/405 — prints an honest explanation, and exits with code
`2`, distinct from `1` for a plain endpoint error:

```console
$ ./tx-pool-monitor-go --rpc https://cloudflare-eth.com
txpool_status is not available on this endpoint: txpool_status not supported by this endpoint: Method not found
most public RPC providers disable the txpool namespace; point --rpc at your own node (geth: --http.api eth,net,web3,txpool) or a provider that enables it
$ echo $?
2
```

(Real run. Note `go run .` masks the program's exit code as `1` and
prints `exit status 2`; use the built binary when the exit code
matters.)

## Build & test

```console
$ go build -o tx-pool-monitor-go .
$ go test ./...
$ go vet ./...
```

Tests use `httptest` mock RPC servers: a normal reading, an empty pool,
method-not-found, whitelist refusal, unsupported-over-HTTP-400, a
generic RPC error (exit `1`, not `2`), an HTTP 500, and multiple
readings.

## Limitations

- `txpool_status` only gives counts. It cannot tell you *which*
  transactions are stuck; that needs `txpool_content`, which is much
  heavier and even more often disabled.
- Counts are one node's local view of its pool, not a network-wide
  mempool. Two nodes will disagree, and a public node's pool is not
  representative of the chain.
- Public endpoints rate-limit quickly (observed HTTP 429 after a few
  calls); use your own node for continuous monitoring.
- Some providers refuse with a generic HTTP error that cannot be told
  apart from a real outage; those are reported as plain errors
  (exit `1`), not guessed as "unsupported".

## License

MIT
