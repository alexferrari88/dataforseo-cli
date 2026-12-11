package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const docsOrigin = "https://docs.dataforseo.com"
const docsBase = docsOrigin + "/v3"

var docsPath = regexp.MustCompile(`^[\w-]+(?:/[\w-]+)*$`)
var sectionHeader = regexp.MustCompile(`(?m)^##[ \t]+(.+)$`)

func docsURL(page string) (string, error) {
	link, err := url.Parse(strings.TrimSpace(page))
	if err != nil {
		return "", fmt.Errorf("invalid DataForSEO documentation URL: %w", err)
	}
	path := link.EscapedPath()
	if link.Scheme != "" || link.Host != "" || link.User != nil {
		if link.Scheme != "https" || !strings.EqualFold(link.Host, "docs.dataforseo.com") || link.User != nil {
			return "", errors.New("Use a DataForSEO documentation URL or v3 documentation path")
		}
		root := strings.TrimRight(path, "/")
		if !strings.HasPrefix(path, "/v3/") && root != "/v3" && root != "/v3.md" {
			return "", errors.New("Documentation URL must point to a v3 page")
		}
	}

	path = strings.TrimSuffix(strings.Trim(path, "/"), ".md")
	if path == "v3" {
		return docsBase + ".md", nil
	}
	path = strings.TrimPrefix(path, "v3/")
	if !docsPath.MatchString(path) {
		return "", errors.New("Invalid DataForSEO documentation path")
	}
	return docsBase + "/" + path + ".md/", nil
}

func (c cli) readDocs(link string) (string, error) {
	response, err := c.client(30 * time.Second).Get(link)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound && strings.HasSuffix(link, ".md/") {
		return "", fmt.Errorf("Documentation Markdown returned HTTP 404. Open %s/ in a browser.", strings.TrimSuffix(link, ".md/"))
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("Documentation request failed with HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(response.Body)
	return strings.TrimPrefix(string(body), "\ufeff"), err
}

func filterIndex(index string, list bool, section string, filter bool) (string, error) {
	headings := sectionHeader.FindAllStringSubmatchIndex(index, -1)
	if len(headings) == 0 {
		return "", errors.New("No API sections found in the DataForSEO documentation index")
	}
	if !list && !filter {
		return index, nil
	}
	var names []string
	for i, heading := range headings {
		name := strings.TrimSpace(index[heading[2]:heading[3]])
		if list {
			names = append(names, name)
			continue
		}
		if strings.EqualFold(name, strings.TrimSpace(section)) {
			end := len(index)
			if i+1 < len(headings) {
				end = headings[i+1][0]
			}
			return index[heading[0]:end], nil
		}
	}
	if list {
		return strings.Join(names, "\n"), nil
	}
	return "", fmt.Errorf("Unknown documentation section %q. Run dfs docs index --list-sections.", section)
}

func (c cli) docsCommand(args []string) error {
	_, rest, err := c.parse(args, docsHelp, nil, nil, false)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("expected a docs command; run dfs docs --help")
	}

	var output string
	switch rest[0] {
	case "index":
		options, args, err := c.parse(rest[1:], "Usage: dfs docs index [--section NAME | --list-sections]",
			[]string{"--section"}, []string{"--list-sections"}, true)
		if err != nil {
			return err
		}
		if len(args) != 0 {
			return errors.New("docs index takes no positional arguments")
		}
		section, filter := options["--section"]
		_, list := options["--list-sections"]
		if filter && list {
			return errors.New("--section and --list-sections are mutually exclusive")
		}
		index, err := c.readDocs(docsBase + "/llms.txt/")
		if err != nil {
			return err
		}
		output, err = filterIndex(index, list, section, filter)
		if err != nil {
			return err
		}
	case "search":
		_, args, err := c.parse(rest[1:], "Usage: dfs docs search PAGE", nil, nil, true)
		if err != nil {
			return err
		}
		if len(args) != 1 {
			return errors.New("docs search requires one documentation page")
		}
		link, err := docsURL(args[0])
		if err != nil {
			return err
		}
		output, err = c.readDocs(link)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown docs command %q", rest[0])
	}
	_, err = fmt.Fprintln(c.stdout, strings.TrimRightFunc(output, unicode.IsSpace))
	return err
}
