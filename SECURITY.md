# Security

## Reporting a vulnerability

Open a GitHub security advisory for vulnerabilities that could expose credentials, bypass the paid-request gate, or send authenticated requests to another host. Do not include real API credentials, account responses, or sensitive query payloads in a public issue.

## Security model

`dfs` only accepts relative paths beginning with `/v3/`, refuses HTTP redirects, and sends credentials only to `https://api.dataforseo.com`. It refuses every endpoint except the account summary unless `--execute` is supplied.

The gate prevents accidental execution; it is not a spending limit. Review DataForSEO's current pricing and the exact request payload before using `--execute`. Keep credentials in environment variables or a user-readable-only credential file.
