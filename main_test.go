package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func mockServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.Method != "txpool_status" {
			t.Errorf("method = %q, want txpool_status", req.Method)
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
}

func TestFetchStatusOK(t *testing.T) {
	srv := mockServer(t, 200, `{"jsonrpc":"2.0","id":1,"result":{"pending":"0x2a","queued":"0xe"}}`)
	defer srv.Close()

	p, err := fetchStatus(context.Background(), newRPCClient(srv.URL, time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if p.Pending != 42 || p.Queued != 14 || p.total() != 56 {
		t.Errorf("pending/queued/total = %d/%d/%d, want 42/14/56", p.Pending, p.Queued, p.total())
	}
	if got := p.queuedShare(); got != 0.25 {
		t.Errorf("queuedShare = %v, want 0.25", got)
	}
	line := formatStatus(time.Date(2026, 12, 23, 8, 0, 0, 0, time.UTC), p)
	for _, want := range []string{"pending=42", "queued=14", "total=56", "queued_share=25.0%"} {
		if !strings.Contains(line, want) {
			t.Errorf("line %q missing %q", line, want)
		}
	}
}

func TestFetchStatusEmptyPool(t *testing.T) {
	srv := mockServer(t, 200, `{"jsonrpc":"2.0","id":1,"result":{"pending":"0x0","queued":"0x0"}}`)
	defer srv.Close()

	p, err := fetchStatus(context.Background(), newRPCClient(srv.URL, time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if p.total() != 0 || p.queuedShare() != 0 {
		t.Errorf("empty pool: total=%d share=%v, want 0/0", p.total(), p.queuedShare())
	}
}

func TestUnsupportedMethodNotFound(t *testing.T) {
	// What geth answers when the txpool namespace is not enabled.
	srv := mockServer(t, 200, `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"the method txpool_status does not exist/is not available"}}`)
	defer srv.Close()

	_, err := fetchStatus(context.Background(), newRPCClient(srv.URL, time.Second))
	if !errors.Is(err, errUnsupported) {
		t.Fatalf("err = %v, want errUnsupported", err)
	}

	var out, errOut strings.Builder
	code := run(context.Background(), newRPCClient(srv.URL, time.Second), time.Millisecond, 1, &out, &errOut)
	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if out.Len() != 0 {
		t.Errorf("stdout should be empty on unsupported, got %q", out.String())
	}
	if !strings.Contains(errOut.String(), "not available on this endpoint") ||
		!strings.Contains(errOut.String(), "your own node") {
		t.Errorf("stderr missing honest hint:\n%s", errOut.String())
	}
}

func TestUnsupportedWhitelistMessage(t *testing.T) {
	srv := mockServer(t, 200, `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"txpool_status is not whitelisted"}}`)
	defer srv.Close()

	_, err := fetchStatus(context.Background(), newRPCClient(srv.URL, time.Second))
	if !errors.Is(err, errUnsupported) {
		t.Fatalf("err = %v, want errUnsupported", err)
	}
}

func TestUnsupportedOverHTTP400(t *testing.T) {
	// Observed on a real public provider: JSON-RPC error, HTTP 400.
	srv := mockServer(t, 400, `{"id":1,"jsonrpc":"2.0","error":{"message":"method is not available on free plan, please upgrade to paid plan","code":35}}`)
	defer srv.Close()

	_, err := fetchStatus(context.Background(), newRPCClient(srv.URL, time.Second))
	if !errors.Is(err, errUnsupported) {
		t.Fatalf("err = %v, want errUnsupported", err)
	}
}

func TestGenericRPCErrorIsNotUnsupported(t *testing.T) {
	srv := mockServer(t, 200, `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"internal error"}}`)
	defer srv.Close()

	var out, errOut strings.Builder
	code := run(context.Background(), newRPCClient(srv.URL, time.Second), time.Millisecond, 1, &out, &errOut)
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
}

func TestHTTPError(t *testing.T) {
	srv := mockServer(t, 500, `upstream down`)
	defer srv.Close()

	_, err := fetchStatus(context.Background(), newRPCClient(srv.URL, time.Second))
	if err == nil || errors.Is(err, errUnsupported) {
		t.Fatalf("err = %v, want plain http error", err)
	}
	if !strings.Contains(err.Error(), "http 500") {
		t.Errorf("err = %v, want http 500", err)
	}
}

func TestRunMultipleReadings(t *testing.T) {
	srv := mockServer(t, 200, `{"jsonrpc":"2.0","id":1,"result":{"pending":"0x1","queued":"0x0"}}`)
	defer srv.Close()

	var out, errOut strings.Builder
	code := run(context.Background(), newRPCClient(srv.URL, time.Second), time.Millisecond, 3, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr %s", code, errOut.String())
	}
	if lines := strings.Count(strings.TrimSpace(out.String()), "\n") + 1; lines != 3 {
		t.Errorf("got %d lines, want 3:\n%s", lines, out.String())
	}
}
