// Command probe is a tiny sandbox probe used by the acceptance tests (AC-M1-3, AC-M1-6). It is compiled to a static
// binary and run inside bwrap; it reports what the sandbox can reach and what its environment holds.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

func main() {
	socket := os.Getenv("FACTORY_SOCKET")
	token := os.Getenv("FACTORY_TOKEN")

	out := map[string]any{
		"env":           envNames(),
		"withToken":     call(socket, token, "/v1/chat/completions", `{"model":"m","messages":[]}`),
		"withoutToken":  call(socket, "", "/v1/chat/completions", `{"model":"m","messages":[]}`),
		"toolWithToken": call(socket, token, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`),
		"external":      callURL("http://1.1.1.1/", 2*time.Second),
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
}

func envNames() []string {
	names := []string{}
	for _, kv := range os.Environ() {
		names = append(names, strings.SplitN(kv, "=", 2)[0])
	}
	sort.Strings(names)
	return names
}

// call posts to the unix socket and returns the status code, or an error string.
func call(socket, token, path, body string) any {
	if socket == "" {
		return "no-socket"
	}
	client := &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
		Timeout: 5 * time.Second,
	}
	req, err := http.NewRequest(http.MethodPost, "http://unix"+path, strings.NewReader(body))
	if err != nil {
		return "error: " + err.Error()
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "error: " + err.Error()
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// callURL tries to reach an external host; in a `none`-network sandbox it must fail.
func callURL(url string, timeout time.Duration) any {
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(url)
	if err != nil {
		return "unreachable: " + err.Error()
	}
	defer resp.Body.Close()
	return fmt.Sprintf("reached %d", resp.StatusCode)
}
