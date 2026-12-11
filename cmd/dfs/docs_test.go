package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestDocsURL(t *testing.T) {
	for input, want := range map[string]string{
		"https://docs.dataforseo.com/v3.md":                   docsBase + ".md",
		"https://docs.dataforseo.com/v3/appendix/errors/?php": docsBase + "/appendix/errors.md/",
		" /v3/appendix/errors.md/ ":                           docsBase + "/appendix/errors.md/",
		"serp/google/organic/live/regular":                    docsBase + "/serp/google/organic/live/regular.md/",
	} {
		got, err := docsURL(input)
		if err != nil || got != want {
			t.Errorf("docsURL(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{
		"https://api.dataforseo.com/v3/appendix/errors",
		"http://docs.dataforseo.com/v3",
		"https://fixture@docs.dataforseo.com/v3",
		"https://docs.dataforseo.com/v2/test",
		"v3/../test",
	} {
		status, out, stderr := invoke(noNetwork(t), "", "docs", "search", input)
		if status != 2 || out != "" || stderr == "" {
			t.Errorf("invalid docs input %q returned (%d, %q, %q)", input, status, out, stderr)
		}
	}
}

func TestDocumentationCommands(t *testing.T) {
	fixtureCredentials(t)
	const index = "# Index\n## New API\n### Subsection\n- Endpoint\n## Appendix\n- Status\n"
	cases := []struct {
		args []string
		link string
		want string
	}{
		{[]string{"index"}, docsBase + "/llms.txt/", index},
		{[]string{"index", "--section", "new api"}, docsBase + "/llms.txt/", "## New API\n### Subsection\n- Endpoint\n"},
		{[]string{"index", "--list-sections"}, docsBase + "/llms.txt/", "New API\nAppendix\n"},
		{[]string{"search", "https://docs.dataforseo.com/v3/appendix/errors/?php"}, docsBase + "/appendix/errors.md/", "# Page\n"},
	}
	for _, tc := range cases {
		var calls int
		transport := func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.String() != tc.link || req.Header.Get("Authorization") != "" {
				t.Errorf("incorrect docs request to %s or unexpected authorization", req.URL)
			}
			if tc.args[0] == "search" {
				return httpResponse(200, "\uFEFF# Page"), nil
			}
			return httpResponse(200, index), nil
		}
		status, out, stderr := invoke(transport, "", append([]string{"docs"}, tc.args...)...)
		if status != 0 || calls != 1 || out != tc.want || stderr != "" {
			t.Errorf("%v returned (%d, %q, %q, %d calls)", tc.args, status, out, stderr, calls)
		}
	}
}

func TestMissingDocsPageShowsBrowserURL(t *testing.T) {
	transport := func(*http.Request) (*http.Response, error) {
		return httpResponse(404, ""), nil
	}
	status, out, stderr := invoke(transport, "", "docs", "search", "appendix/errors")
	if status != 2 || out != "" || !strings.Contains(stderr, "Open "+docsBase+"/appendix/errors/ in a browser") {
		t.Errorf("unexpected docs failure (%d, %q, %q)", status, out, stderr)
	}
}
