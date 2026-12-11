package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const version = "0.3.0"

const rootHelp = `Usage: dfs [--env-file PATH] <command>

Safety-gated DataForSEO v3 API client. Paid requests require --execute.

Commands:
  account   Show sanitized balance, limits and spending (free endpoint)
  docs      Browse current DataForSEO documentation
  request   Call a DataForSEO v3 endpoint

Options:
  --env-file PATH  Read credentials from PATH (default: ~/.config/dataforseo-cli/env or $XDG_CONFIG_HOME/dataforseo-cli/env)
  --version        Print the version
  -h, --help       Show help for the current command`

const docsHelp = `Usage: dfs docs <command>

Commands:
  index    Fetch the API documentation index
  search   Fetch an API documentation page
`

const requestHelp = `Usage: dfs request {GET,POST,PUT,DELETE} /v3/... [options]

Options:
  --ai                Request the DataForSEO .ai response format
  --data JSON         Use JSON as the request body
  --data-file PATH    Read the JSON body from PATH (use - for stdin)
  --execute           Authorize a potentially paid request
  --timeout SECONDS   Set the HTTP timeout (default: 90)`

const defaultTimeout = 90 * time.Second

type cli struct {
	stdin     io.Reader
	stdout    io.Writer
	stderr    io.Writer
	transport http.RoundTripper
}

func main() {
	command := cli{stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr}
	os.Exit(command.run(os.Args[1:]))
}

func (c cli) run(args []string) int {
	if err := c.dispatch(args); err != nil && !errors.Is(err, errHelp) {
		fmt.Fprintln(c.stderr, "dfs:", err)
		return 2
	}
	return 0
}

func (c cli) dispatch(args []string) error {
	options, rest, err := c.parse(args, rootHelp, []string{"--env-file"}, []string{"--version"}, false)
	if err != nil {
		return err
	}
	if _, found := options["--version"]; found {
		_, err := fmt.Fprintln(c.stdout, "dfs", version)
		return err
	}
	if len(rest) == 0 {
		return errors.New("expected a command; run dfs --help")
	}

	switch rest[0] {
	case "account":
		_, args, err := c.parse(rest[1:], "Usage: dfs account", nil, nil, true)
		if err != nil {
			return err
		}
		if len(args) != 0 {
			return errors.New("account takes no arguments")
		}
		response, err := c.apiRequest(http.MethodGet, accountPath, options["--env-file"], nil, defaultTimeout)
		if err != nil {
			return err
		}
		return c.printJSON(summarizeAccount(response))
	case "docs":
		return c.docsCommand(rest[1:])
	case "request":
		return c.requestCommand(rest[1:], options["--env-file"])
	default:
		return fmt.Errorf("unknown command %q; run dfs --help", rest[0])
	}
}

func (c cli) requestCommand(args []string, envFile string) error {
	options, positionals, err := c.parse(args, requestHelp,
		[]string{"--data", "--data-file", "--timeout"}, []string{"--execute", "--ai"}, true)
	if err != nil {
		return err
	}
	if len(positionals) != 2 {
		return errors.New("request requires a method and path; run dfs request --help")
	}
	method, path := strings.ToUpper(positionals[0]), positionals[1]
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete:
	default:
		return fmt.Errorf("unsupported method %q", positionals[0])
	}
	if err := validatePath(path); err != nil {
		return err
	}
	if _, found := options["--ai"]; found {
		path = optimizedPath(path)
	}
	timeout := defaultTimeout
	if value, found := options["--timeout"]; found {
		seconds, err := strconv.ParseFloat(value, 64)
		nanoseconds := seconds * float64(time.Second)
		if err != nil || math.IsNaN(nanoseconds) || nanoseconds < 1 || nanoseconds >= math.Exp2(63) {
			return errors.New("--timeout must be a positive number of seconds within the supported range")
		}
		timeout = time.Duration(nanoseconds)
	}

	if _, execute := options["--execute"]; !execute && (method != http.MethodGet || path != accountPath) {
		return errors.New("Refusing potentially paid request without --execute. Review the endpoint and payload first.")
	}

	body, err := c.payload(options)
	if err != nil {
		return err
	}
	response, err := c.apiRequest(method, path, envFile, body, timeout)
	if response != nil {
		if printErr := c.printResponse(response); printErr != nil {
			return errors.Join(err, printErr)
		}
	}
	return err
}

func (c cli) payload(options map[string]string) ([]byte, error) {
	inline, hasInline := options["--data"]
	path, hasFile := options["--data-file"]
	var data []byte
	var err error
	switch {
	case hasInline && hasFile:
		return nil, errors.New("--data and --data-file are mutually exclusive")
	case hasInline:
		data = []byte(inline)
	case hasFile && path == "-":
		data, err = io.ReadAll(c.stdin)
	case hasFile:
		data, err = os.ReadFile(path)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data = bytes.TrimPrefix(data, []byte("\uFEFF"))
	if !json.Valid(data) {
		return nil, errors.New("invalid JSON request body")
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil, nil
	}
	return data, nil
}

func (c cli) printJSON(value object) error {
	encoder := json.NewEncoder(c.stdout)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func (c cli) printResponse(response object) error {
	if err := c.printJSON(response); err != nil {
		return err
	}
	message := "unavailable in this response"
	if cost, known := totalCost(response); known {
		message = fmt.Sprintf("$%.6f", cost)
	}
	_, err := fmt.Fprintln(c.stderr, "DataForSEO actual cost:", message)
	return err
}

var errHelp = errors.New("help requested")

// parse supports both option positions used by the CLI and the -- delimiter.
func (c cli) parse(args []string, help string, valueFlags, switches []string, interspersed bool) (map[string]string, []string, error) {
	options := make(map[string]string)
	var positionals []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			if _, err := fmt.Fprintln(c.stdout, strings.TrimRight(help, "\n")); err != nil {
				return nil, nil, err
			}
			return nil, nil, errHelp
		case arg == "--":
			return options, append(positionals, args[i+1:]...), nil
		case arg == "-" || !strings.HasPrefix(arg, "-"):
			if !interspersed {
				return options, args[i:], nil
			}
			positionals = append(positionals, arg)
		default:
			name, value, hasValue := strings.Cut(arg, "=")
			switch {
			case slices.Contains(valueFlags, name):
				if !hasValue {
					if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") || args[i+1] == "-h" {
						return nil, nil, fmt.Errorf("%s requires a value", name)
					}
					i++
					value = args[i]
				}
				options[name] = value
			case !hasValue && slices.Contains(switches, name):
				options[name] = ""
			default:
				return nil, nil, fmt.Errorf("unknown option %q", name)
			}
		}
	}
	return options, positionals, nil
}
