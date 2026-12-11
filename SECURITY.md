# Security

## Reporting a vulnerability

Open a GitHub security advisory for vulnerabilities that could expose credentials, bypass the paid-request gate, or send authenticated requests to another host. Do not include real API credentials, account responses, or sensitive query payloads in a public issue.

## Security model

Authenticated `dfs` commands accept only relative API paths beginning with `/v3/`, refuse HTTP redirects, and send credentials only to `https://api.dataforseo.com`. Every API endpoint except the account summary requires `--execute`. The `docs` commands fetch public documentation without credentials.

The gate prevents accidental execution; it is not a spending limit. Review DataForSEO's current pricing and the exact request payload before using `--execute`. Keep credentials in environment variables or a user-readable-only credential file.
