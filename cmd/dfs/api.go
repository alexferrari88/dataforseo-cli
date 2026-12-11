package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

const apiOrigin = "https://api.dataforseo.com"
const accountPath = "/v3/appendix/user_data"

type object = map[string]any

func validatePath(path string) error {
	if !strings.HasPrefix(path, "/v3/") {
		return errors.New("API path must start with /v3/")
	}
	if strings.Contains(path, "://") || strings.ContainsRune(path, '#') ||
		strings.ContainsFunc(path, func(r rune) bool { return r <= ' ' || r == 127 }) {
		return errors.New("API path must be a relative DataForSEO v3 path")
	}
	return nil
}

func optimizedPath(path string) string {
	endpoint, query, hasQuery := strings.Cut(path, "?")
	endpoint = strings.TrimRight(endpoint, "/")
	if !strings.HasSuffix(endpoint, ".ai") {
		endpoint += ".ai"
	}
	if hasQuery {
		return endpoint + "?" + query
	}
	return endpoint
}

func (c cli) client(timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: c.transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// A non-nil response can contain accepted task IDs and costs even on API failure.
func (c cli) apiRequest(method, path, envFile string, body []byte, timeout time.Duration) (object, error) {
	if err := validatePath(path); err != nil {
		return nil, err
	}
	request, err := http.NewRequest(method, apiOrigin+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	username, password, err := credentials(envFile)
	if err != nil {
		return nil, err
	}
	request.SetBasicAuth(username, password)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "dataforseo-cli/"+version)

	// A paid submission gets one attempt. A timeout may leave a billable task.
	response, err := c.client(timeout).Do(request)
	if err != nil {
		return nil, fmt.Errorf("Network error: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 1000))
		return nil, fmt.Errorf("HTTP %d: %s", response.StatusCode, strings.ToValidUTF8(string(detail), "\uFFFD"))
	}

	decoder := json.NewDecoder(response.Body)
	decoder.UseNumber()
	var result any
	if err := decoder.Decode(&result); err != nil {
		return nil, fmt.Errorf("invalid DataForSEO JSON response: %w", err)
	}
	switch err := decoder.Decode(new(any)); err {
	case io.EOF:
	case nil:
		return nil, errors.New("DataForSEO returned extra data after the JSON response")
	default:
		return nil, fmt.Errorf("error after the DataForSEO JSON response: %w", err)
	}
	fields, ok := result.(object)
	if !ok {
		return nil, errors.New("DataForSEO returned a non-object JSON response")
	}
	return fields, validateResponse(fields)
}

func numeric(value any) (float64, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	parsed, err := number.Float64()
	return parsed, err == nil && !math.IsInf(parsed, 0)
}

func successful(value any) bool {
	code, ok := numeric(value)
	return ok && (code == 20000 || code == 20100)
}

func supplied(fields object, key string, fallback any) any {
	if value, ok := fields[key]; ok {
		return value
	}
	return fallback
}

func validateResponse(response object) error {
	code := supplied(response, "status_code", "None")
	if !successful(code) {
		return fmt.Errorf("API error %v: %v", code, supplied(response, "status_message", "unknown error"))
	}

	var failures []string
	if raw := response["tasks"]; raw != nil {
		tasks, ok := raw.([]any)
		if !ok {
			return errors.New("DataForSEO returned an invalid tasks array")
		}
		for _, rawTask := range tasks {
			task, ok := rawTask.(object)
			if !ok {
				return errors.New("DataForSEO returned an invalid tasks array")
			}
			code := supplied(task, "status_code", "None")
			if !successful(code) {
				failures = append(failures, fmt.Sprintf("%v: %v", code, supplied(task, "status_message", "task failed")))
			}
		}
	}
	count := response["tasks_error"]
	number, isNumber := numeric(count)
	switch {
	case len(failures) > 0:
		return fmt.Errorf("DataForSEO task error: %s", strings.Join(failures, "; "))
	case count != nil && (!isNumber || number != 0):
		return errors.New("DataForSEO task error: unknown task error")
	default:
		return nil
	}
}

func totalCost(response object) (float64, bool) {
	if cost, known := numeric(response["cost"]); known {
		return cost, true
	}

	tasks, _ := response["tasks"].([]any)
	var total float64
	for _, raw := range tasks {
		task, _ := raw.(object)
		cost, known := numeric(task["cost"])
		if !known {
			return 0, false
		}
		total += cost
	}
	return total, len(tasks) > 0 && !math.IsInf(total, 0)
}

func firstObject(value any) object {
	items, _ := value.([]any)
	if len(items) == 0 {
		return nil
	}
	first, _ := items[0].(object)
	return first
}

func fieldAt(fields object, keys ...string) any {
	for _, key := range keys[:len(keys)-1] {
		fields, _ = fields[key].(object)
	}
	return fields[keys[len(keys)-1]]
}

func summarizeAccount(response object) object {
	task := firstObject(response["tasks"])
	account := firstObject(task["result"])
	output := object{
		"balance_usd":               fieldAt(account, "money", "balance"),
		"deposited_usd":             fieldAt(account, "money", "total"),
		"spent_today_usd":           fieldAt(account, "money", "statistics", "day", "total"),
		"spent_this_minute_usd":     fieldAt(account, "money", "statistics", "minute", "total"),
		"daily_spending_limit_usd":  fieldAt(account, "money", "limits", "day", "total"),
		"minute_spending_limit_usd": fieldAt(account, "money", "limits", "minute", "total"),
		"daily_request_limit":       fieldAt(account, "rates", "limits", "day", "total"),
		"minute_request_limit":      fieldAt(account, "rates", "limits", "minute", "total"),
		"request_cost_usd":          nil,
	}
	if cost, known := totalCost(response); known {
		output["request_cost_usd"] = cost
	}
	return output
}
