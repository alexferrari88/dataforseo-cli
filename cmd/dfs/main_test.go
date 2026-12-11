package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func httpResponse(status int, content string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(content))}
}

func invoke(transport roundTripFunc, input string, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	c := cli{stdin: strings.NewReader(input), stdout: &stdout, stderr: &stderr, transport: transport}
	status := c.run(args)
	return status, stdout.String(), stderr.String()
}

func noNetwork(t *testing.T) roundTripFunc {
	t.Helper()
	return func(request *http.Request) (*http.Response, error) {
		t.Errorf("unexpected network request to %s", request.URL)
		return nil, errors.New("unexpected network request")
	}
}

func writeFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func fixtureCredentials(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, key := range []string{"DATAFORSEO_USERNAME", "DATAFORSEO_LOGIN", "DATAFORSEO_PASSWORD"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DATAFORSEO_API_LOGIN", "fixture-user")
	t.Setenv("DATAFORSEO_API_PASSWORD", "fixture-password")
}

func TestHelpAndVersion(t *testing.T) {
	for _, args := range [][]string{
		{"--help"}, {"account", "-h"}, {"docs", "--help"}, {"docs", "index", "--help"},
		{"docs", "search", "--help"}, {"request", "--help"}, {"--version"},
	} {
		status, out, stderr := invoke(noNetwork(t), "", args...)
		if status != 0 || !strings.Contains(out, "dfs") || stderr != "" {
			t.Errorf("%v returned (%d, %q, %q)", args, status, out, stderr)
		}
	}
}

func TestCredentials(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	path := filepath.Join(root, "dataforseo-cli", "env")
	writeFixture(t, path, "\uFEFF# comment\r\nexport DATAFORSEO_API_LOGIN='file-user'\r\nDATAFORSEO_API_PASSWORD=\"file=pw#x\"\r\n")
	values, err := readEnvFile(path)
	if err != nil || values["DATAFORSEO_API_LOGIN"] != "file-user" || values["DATAFORSEO_API_PASSWORD"] != "file=pw#x" {
		t.Fatalf("readEnvFile returned %v, %v", values, err)
	}
	t.Setenv("DATAFORSEO_API_LOGIN", "env-user")
	if got := credentialValue(values, "DATAFORSEO_API_LOGIN"); got != "env-user" {
		t.Errorf("environment override returned %q", got)
	}
	if got, err := defaultEnvFile(); err != nil || got != path {
		t.Errorf("defaultEnvFile returned %q, %v", got, err)
	}
}

func TestPaidRequestsFailClosed(t *testing.T) {
	for _, args := range [][]string{
		{"POST", "/v3/serp/google/organic/live/advanced", "--data-file", "missing.json"},
		{"GET", accountPath, "--ai"}, {"GET", accountPath + "?page=1"}, {"GET", accountPath + "/"},
		{"PUT", accountPath}, {"DELETE", accountPath}, {"GET", "/v3/locations"},
	} {
		flags := append([]string{"--env-file", t.TempDir(), "request"}, args...)
		status, out, stderr := invoke(noNetwork(t), "", flags...)
		if status != 2 || out != "" || !strings.Contains(stderr, "Refusing potentially paid request without --execute") {
			t.Errorf("%v returned (%d, %q, %q)", args, status, out, stderr)
		}
	}
}

func TestInvalidRequestsFailBeforeTransport(t *testing.T) {
	fixtureCredentials(t)
	for _, args := range [][]string{
		{"GET", apiOrigin + accountPath, "--execute"}, {"GET", "/v2/test", "--execute"},
		{"GET", "/v3/test#fragment", "--execute"}, {"POST", "/v3/test", "--exec"},
		{"POST", "/v3/test", "--execute=true"}, {"POST", "/v3/test", "--execute", "--data", "{}{}"},
		{"POST", "/v3/test", "--execute", "--data", "[]", "--data-file", "-"},
		{"POST", "/v3/test", "--execute", "--timeout", "0"},
	} {
		status, out, stderr := invoke(noNetwork(t), "[]", append([]string{"request"}, args...)...)
		if status != 2 || out != "" || stderr == "" {
			t.Errorf("%v returned (%d, %q, %q)", args, status, out, stderr)
		}
	}
}

func TestAccountAndCredentialOverride(t *testing.T) {
	fixtureCredentials(t)
	t.Setenv("DATAFORSEO_API_LOGIN", "")
	t.Setenv("DATAFORSEO_API_PASSWORD", "")
	file := filepath.Join(t.TempDir(), "credential file.env")
	writeFixture(t, file, "DATAFORSEO_USERNAME=account-login\nDATAFORSEO_PASSWORD=account-password\n")
	transport := func(req *http.Request) (*http.Response, error) {
		user, password, ok := req.BasicAuth()
		if req.Method != "GET" || req.URL.String() != apiOrigin+accountPath ||
			!ok || user != "account-login" || password != "account-password" {
			t.Fatal("account did not use the expected destination and credential file")
		}
		return httpResponse(200, `{"status_code":20000,"cost":0,"tasks":[{"status_code":20000,"result":[{"login":"account-login","money":{"balance":49.5,"total":50,"limits":{"day":{"total":5}},"statistics":{"minute":{"total":0.01}}},"rates":{"limits":{"day":{"total":10000}}}}]}]}`), nil
	}
	status, out, stderr := invoke(transport, "", "--env-file", file, "account")
	var got map[string]any
	if status != 0 || stderr != "" || json.Unmarshal([]byte(out), &got) != nil ||
		strings.Contains(out, "login") || got["balance_usd"] != 49.5 ||
		got["deposited_usd"] != float64(50) || got["daily_spending_limit_usd"] != float64(5) ||
		got["spent_this_minute_usd"] != 0.01 || got["daily_request_limit"] != float64(10000) {
		t.Fatalf("unexpected account response (%d, %s, %s)", status, out, stderr)
	}
	status, out, stderr = invoke(transport, "", "--env-file", file, "request", "GET", accountPath)
	if status != 0 || !strings.Contains(out, "account-login") || !strings.Contains(stderr, "$0.000000") {
		t.Fatalf("free raw account request returned (%d, %q, %q)", status, out, stderr)
	}
}

func TestPayloadSourcesAndMethods(t *testing.T) {
	fixtureCredentials(t)
	payload := `[{"query":"héllo","value":9007199254740993}]`
	file := filepath.Join(t.TempDir(), "input data.json")
	writeFixture(t, file, "\uFEFF"+payload)
	cases := []struct {
		method, input string
		flags         []string
	}{
		{"post", "", []string{"--data", payload}},
		{"PuT", "", []string{"--data-file", file}},
		{"DELETE", payload, []string{"--data-file=-"}},
	}
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			var calls int
			transport := func(req *http.Request) (*http.Response, error) {
				calls++
				body, err := io.ReadAll(req.Body)
				req.Body.Close()
				if err != nil || string(body) != payload || req.Method != strings.ToUpper(tc.method) ||
					req.URL.String() != apiOrigin+"/v3/example" {
					t.Fatalf("unexpected request %s %s with payload %q (%v)", req.Method, req.URL, body, err)
				}
				return httpResponse(200, `{"status_code":20000,"tasks":[{"status_code":20100,"id":"accepted","cost":0.002}],"value":9007199254740993}`), nil
			}
			args := append([]string{"request", tc.method, "/v3/example", "--execute", "--timeout", "2.5"}, tc.flags...)
			status, out, stderr := invoke(transport, tc.input, args...)
			if status != 0 || calls != 1 || !strings.Contains(out, "9007199254740993") ||
				!strings.Contains(out, "accepted") || !strings.Contains(stderr, "$0.002000") {
				t.Fatalf("unexpected result with %d calls (%d, %q, %q)", calls, status, out, stderr)
			}
		})
	}
}

func TestPartialAndFailedAPIResponses(t *testing.T) {
	fixtureCredentials(t)
	cases := []struct {
		name, response, errorText string
	}{
		{"mixed", `{"status_code":20000,"cost":0.002,"tasks_error":1,"tasks":[{"status_code":20100,"id":"accepted","cost":0.002},{"status_code":40501,"status_message":"Invalid field","cost":0}]}`, "40501: Invalid field"},
		{"api-error", `{"status_code":40100,"status_message":"Error"}`, "API error 40100"},
		{"invalid-tasks", `{"status_code":20000,"tasks":[3]}`, "invalid tasks array"},
		{"task-count", `{"status_code":20000,"tasks_error":1}`, "unknown task error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			transport := func(*http.Request) (*http.Response, error) {
				calls++
				return httpResponse(200, tc.response), nil
			}
			status, out, stderr := invoke(transport, "", "request", "POST", "/v3/serp/google/organic/task_post", "--execute")
			if status != 2 || calls != 1 || !json.Valid([]byte(out)) || !strings.Contains(stderr, tc.errorText) {
				t.Fatalf("unexpected result with %d calls (%d, %q, %q)", calls, status, out, stderr)
			}
			if tc.name == "mixed" && (!strings.Contains(out, "accepted") || !strings.Contains(stderr, "$0.002000") || strings.Contains(stderr, "20100")) {
				t.Fatalf("mixed batch lost its accepted task or reported the wrong cost/status (%q, %q)", out, stderr)
			}
		})
	}
}

func TestAIResponseAndUnknownCost(t *testing.T) {
	fixtureCredentials(t)
	for _, suffix := range []string{"locations/?page=2", "locations.ai?page=2"} {
		transport := func(req *http.Request) (*http.Response, error) {
			if req.URL.RequestURI() != "/v3/serp/google/locations.ai?page=2" {
				t.Errorf("incorrect .ai URL %s", req.URL)
			}
			return httpResponse(200, `{"status_code":20000,"items":[{"country":"NL"}]}`), nil
		}
		status, out, stderr := invoke(transport, "", "request", "GET", "/v3/serp/google/"+suffix, "--ai", "--execute")
		if status != 0 || !strings.Contains(out, "NL") || !strings.Contains(stderr, "cost: unavailable") {
			t.Errorf("unexpected .ai response (%d, %q, %q)", status, out, stderr)
		}
	}
}

func TestRedirectsAreRefused(t *testing.T) {
	fixtureCredentials(t)
	for _, command := range [][]string{{"account"}, {"request", "POST", "/v3/task_post", "--execute"}, {"docs", "index"}} {
		var calls int
		transport := func(req *http.Request) (*http.Response, error) {
			calls++
			if calls > 1 {
				t.Errorf("followed redirect to %s", req.URL)
				return nil, errors.New("unexpected redirect")
			}
			_, _, authed := req.BasicAuth()
			if authed == (command[0] == "docs") {
				t.Error("unexpected authorization on redirect source")
			}
			response := httpResponse(http.StatusTemporaryRedirect, "")
			response.Header = http.Header{"Location": {req.URL.Scheme + "://" + req.URL.Host + "/redirect"}}
			return response, nil
		}
		status, out, stderr := invoke(transport, "", command...)
		if status != 2 || out != "" || !strings.Contains(stderr, "HTTP 307") || calls != 1 {
			t.Errorf("%v did not refuse redirect (%d, %q, %q, %d calls)", command, status, out, stderr, calls)
		}
	}
}

func TestNetworkFailureDoesNotRetryPaidSubmission(t *testing.T) {
	fixtureCredentials(t)
	var calls int
	transport := func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("interrupted")
	}
	status, out, stderr := invoke(transport, "", "request", "POST", "/v3/task_post", "--execute")
	if status != 2 || calls != 1 || out != "" || !strings.Contains(stderr, "interrupted") {
		t.Fatalf("unexpected result with %d calls (%d, %q, %q)", calls, status, out, stderr)
	}
}
