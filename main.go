// Command tx-pool-monitor-go reads txpool_status from an EVM JSON-RPC
// endpoint and summarises how many transactions are pending (ready to
// be mined) versus queued (waiting on a nonce gap or a low balance).
//
// Honest limitation: most public RPC providers disable the txpool
// namespace, so this only works against your own node (or a provider
// that explicitly enables it). When the endpoint does not support the
// method, the tool says exactly that and exits with code 2 instead of
// printing made-up zeros.
//
// Standard library only.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"
)

// errUnsupported marks "this endpoint does not serve txpool_status",
// which is a different problem from "the endpoint is down".
var errUnsupported = errors.New("txpool_status not supported by this endpoint")

type rpcClient struct {
	url  string
	http *http.Client
}

func newRPCClient(url string, timeout time.Duration) *rpcClient {
	return &rpcClient{url: url, http: &http.Client{Timeout: timeout}}
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message) }

type rpcResponse struct {
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func (c *rpcClient) call(ctx context.Context, method string) (json.RawMessage, time.Duration, error) {
	body, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: 1, Method: method, Params: []any{}})
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")

	start := time.Now()
	resp, err := c.http.Do(req)
	latency := time.Since(start)
	if err != nil {
		return nil, latency, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, latency, err
	}
	// Providers disagree on how to refuse a method: a JSON-RPC error
	// object with HTTP 200 (geth), the same object with HTTP 400
	// (observed on a public provider: "method is not available on
	// free plan"), or a bare HTTP 404/405. Check the error object
	// first, whatever the HTTP status.
	var rpcResp rpcResponse
	if err := json.Unmarshal(data, &rpcResp); err == nil && rpcResp.Error != nil {
		if isUnsupported(rpcResp.Error) {
			return nil, latency, fmt.Errorf("%w: %s", errUnsupported, rpcResp.Error.Message)
		}
		return nil, latency, rpcResp.Error
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
			return nil, latency, fmt.Errorf("%w (http %d)", errUnsupported, resp.StatusCode)
		}
		return nil, latency, fmt.Errorf("http %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if err := json.Unmarshal(data, &rpcResp); err != nil {
		return nil, latency, fmt.Errorf("decode response: %w", err)
	}
	return rpcResp.Result, latency, nil
}

// isUnsupported recognises the ways nodes/providers say "no txpool
// here": -32601 is the JSON-RPC "method not found" code; geth also
// returns plain messages like "the method txpool_status does not
// exist/is not available" or "... is not whitelisted".
func isUnsupported(e *rpcError) bool {
	if e.Code == -32601 {
		return true
	}
	msg := strings.ToLower(e.Message)
	for _, hint := range []string{
		"does not exist", "not available", "not whitelisted",
		"method not found", "not supported", "unknown method",
		"namespace", "disabled",
	} {
		if strings.Contains(msg, hint) {
			return true
		}
	}
	return false
}

// parseHexUint parses a JSON-RPC hex quantity such as "0x2a".
func parseHexUint(s string) (uint64, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "0x") && !strings.HasPrefix(s, "0X") {
		return 0, fmt.Errorf("not a hex quantity: %q", s)
	}
	return strconv.ParseUint(s[2:], 16, 64)
}

// poolStatus is one txpool_status reading.
type poolStatus struct {
	Pending uint64 // executable now
	Queued  uint64 // waiting (nonce gap / insufficient funds)
	Latency time.Duration
}

func (p poolStatus) total() uint64 { return p.Pending + p.Queued }

// queuedShare is the fraction of the pool that is stuck in the queue,
// 0 when the pool is empty.
func (p poolStatus) queuedShare() float64 {
	if p.total() == 0 {
		return 0
	}
	return float64(p.Queued) / float64(p.total())
}

// fetchStatus calls txpool_status once.
func fetchStatus(ctx context.Context, client *rpcClient) (poolStatus, error) {
	raw, latency, err := client.call(ctx, "txpool_status")
	if err != nil {
		return poolStatus{}, err
	}
	var result struct {
		Pending string `json:"pending"`
		Queued  string `json:"queued"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return poolStatus{}, fmt.Errorf("decode txpool_status: %w", err)
	}
	pending, err := parseHexUint(result.Pending)
	if err != nil {
		return poolStatus{}, fmt.Errorf("pending: %w", err)
	}
	queued, err := parseHexUint(result.Queued)
	if err != nil {
		return poolStatus{}, fmt.Errorf("queued: %w", err)
	}
	return poolStatus{Pending: pending, Queued: queued, Latency: latency}, nil
}

// formatStatus renders one reading as a single line.
func formatStatus(now time.Time, p poolStatus) string {
	return fmt.Sprintf("%s  pending=%d  queued=%d  total=%d  queued_share=%.1f%%  latency=%s",
		now.Format("15:04:05"), p.Pending, p.Queued, p.total(),
		p.queuedShare()*100, p.Latency.Round(time.Millisecond))
}

const unsupportedHint = "most public RPC providers disable the txpool namespace; " +
	"point --rpc at your own node (geth: --http.api eth,net,web3,txpool) or a provider that enables it"

// run polls count times (count <= 0 = until ctx is cancelled) and
// returns the process exit code: 0 ok, 1 endpoint error, 2 unsupported.
func run(ctx context.Context, client *rpcClient, interval time.Duration, count int, out, errOut io.Writer) int {
	for i := 0; count <= 0 || i < count; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return 0
			case <-time.After(interval):
			}
		}
		status, err := fetchStatus(ctx, client)
		if err != nil {
			if ctx.Err() != nil {
				return 0
			}
			if errors.Is(err, errUnsupported) {
				fmt.Fprintf(errOut, "txpool_status is not available on this endpoint: %v\n%s\n", err, unsupportedHint)
				return 2
			}
			fmt.Fprintf(errOut, "error: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, formatStatus(time.Now(), status))
	}
	return 0
}

func main() {
	rpcURL := flag.String("rpc", "http://127.0.0.1:8545", "EVM JSON-RPC endpoint URL (txpool is usually only on your own node)")
	interval := flag.Duration("interval", 5*time.Second, "time between polls when --count is not 1")
	count := flag.Int("count", 1, "number of readings to take, then exit (0 = run until Ctrl-C)")
	timeout := flag.Duration("timeout", 10*time.Second, "per-request timeout")
	flag.Parse()

	if *interval <= 0 || *count < 0 {
		fmt.Fprintln(os.Stderr, "--interval must be positive and --count >= 0")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, newRPCClient(*rpcURL, *timeout), *interval, *count, os.Stdout, os.Stderr))
}
