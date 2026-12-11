#!/usr/bin/env python3
"""Small, safety-gated CLI for the DataForSEO v3 REST API."""

from __future__ import annotations

import argparse
import base64
import json
import os
import re
import sys
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any, Mapping

VERSION = "0.2.0"
API_BASE = "https://api.dataforseo.com"
DOCS_ORIGIN = "https://docs.dataforseo.com"
DOCS_BASE = f"{DOCS_ORIGIN}/v3"
FREE_ENDPOINTS = {("GET", "/v3/appendix/user_data")}
SUCCESS_CODES = (20000, 20100)
SECTION_HEADER = re.compile(r"^##[ \t]+(.+)$", re.MULTILINE)


class DataForSEOError(RuntimeError):
    """Raised when DataForSEO reports an API or task failure."""


class DataForSEOResponseError(DataForSEOError):
    """Preserve a response that may include accepted or billed tasks."""

    def __init__(self, message: str, response: Mapping[str, Any]):
        super().__init__(message)
        self.response = response


class NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    """Keep requests on their designated origin."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def default_env_file(
    *, env: Mapping[str, str] | None = None, home: Path | None = None
) -> Path:
    values = os.environ if env is None else env
    home = Path.home() if home is None else home
    config_home = Path(values.get("XDG_CONFIG_HOME", home / ".config"))
    return config_home / "dataforseo-cli" / "env"


DEFAULT_ENV_FILE = default_env_file()


def parse_env_file(path: Path) -> dict[str, str]:
    values: dict[str, str] = {}
    if not path.exists():
        return values
    for raw_line in path.read_text(encoding="utf-8").splitlines():
        line = raw_line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        if line.startswith("export "):
            line = line[7:].lstrip()
        name, value = line.split("=", 1)
        name = name.strip()
        value = value.strip()
        if len(value) >= 2 and value[0] == value[-1] and value[0] in {"'", '"'}:
            value = value[1:-1]
        values[name] = value
    return values


def _first_nonempty(values: Mapping[str, str], names: tuple[str, ...]) -> str | None:
    for name in names:
        value = values.get(name)
        if value:
            return value
    return None


def load_credentials(
    *, env: Mapping[str, str] | None = None, env_file: Path | None = DEFAULT_ENV_FILE
) -> tuple[str, str]:
    merged = parse_env_file(env_file) if env_file is not None else {}
    merged.update(dict(os.environ if env is None else env))
    username = _first_nonempty(
        merged,
        ("DATAFORSEO_USERNAME", "DATAFORSEO_API_LOGIN", "DATAFORSEO_LOGIN"),
    )
    password = _first_nonempty(
        merged, ("DATAFORSEO_PASSWORD", "DATAFORSEO_API_PASSWORD")
    )
    if not username or not password:
        raise DataForSEOError(
            "Missing DataForSEO credentials. Set DATAFORSEO_API_LOGIN and "
            "DATAFORSEO_API_PASSWORD in the environment or credential env file."
        )
    return username, password


def validate_path(path: str) -> str:
    if not path.startswith("/v3/"):
        raise ValueError("API path must start with /v3/")
    if "://" in path or any(c in path for c in "\r\n#"):
        raise ValueError("API path must be a relative DataForSEO v3 path")
    return path


def optimized_path(path: str) -> str:
    endpoint, separator, query = path.partition("?")
    endpoint = endpoint.rstrip("/")
    if not endpoint.endswith(".ai"):
        endpoint += ".ai"
    return validate_path(endpoint + separator + query)


def request_is_allowed(method: str, path: str, *, execute: bool) -> bool:
    return execute or (method.upper(), path) in FREE_ENDPOINTS


def docs_url(page: str) -> str:
    url = urllib.parse.urlsplit(page.strip())
    if url.scheme or url.netloc:
        if url.scheme != "https" or url.netloc.lower() != "docs.dataforseo.com":
            raise ValueError("Use a DataForSEO documentation URL or v3 documentation path")
        if not (
            url.path.startswith("/v3/") or url.path.rstrip("/") in {"/v3", "/v3.md"}
        ):
            raise ValueError("Documentation URL must point to a v3 page")
    path = url.path.strip("/").removesuffix(".md")
    if path == "v3":
        return f"{DOCS_BASE}.md"
    path = path.removeprefix("v3/")
    if not re.fullmatch(r"[\w-]+(?:/[\w-]+)*", path, flags=re.ASCII):
        raise ValueError("Invalid DataForSEO documentation path")
    return f"{DOCS_BASE}/{path}.md/"


def read_docs(url: str) -> str:
    opener = urllib.request.build_opener(NoRedirectHandler())
    try:
        with opener.open(url, timeout=30) as response:
            return response.read().decode("utf-8-sig")
    except urllib.error.HTTPError as error:
        error.close()
        if error.code == 404 and url.endswith(".md/"):
            page_url = url.removesuffix(".md/") + "/"
            raise DataForSEOError(
                f"Documentation Markdown returned HTTP 404. Open {page_url} in a browser."
            ) from error
        raise DataForSEOError(
            f"Documentation request failed with HTTP {error.code}"
        ) from error


def docs_output(args: argparse.Namespace) -> str:
    if args.docs_command == "search":
        return read_docs(docs_url(args.page))

    index = read_docs(f"{DOCS_BASE}/llms.txt/")
    sections = list(SECTION_HEADER.finditer(index))
    if not sections:
        raise DataForSEOError(
            "No API sections found in the DataForSEO documentation index"
        )
    if args.list_sections:
        return "\n".join(section.group(1).strip() for section in sections)
    if args.section is None:
        return index
    name = args.section.strip().casefold()
    for position, section in enumerate(sections):
        if section.group(1).strip().casefold() == name:
            end = sections[position + 1].start() if position + 1 < len(sections) else len(index)
            return index[section.start():end]
    raise DataForSEOError(
        f"Unknown documentation section {args.section!r}. Run dfs docs index --list-sections."
    )


def validate_api_response(response: Mapping[str, Any]) -> None:
    status_code = response.get("status_code")
    if status_code not in SUCCESS_CODES:
        raise DataForSEOResponseError(
            f"API error {status_code}: {response.get('status_message', 'unknown error')}",
            response,
        )
    tasks = response.get("tasks")
    if tasks is None:
        tasks = []
    if not isinstance(tasks, list) or not all(isinstance(task, Mapping) for task in tasks):
        raise DataForSEOResponseError("DataForSEO returned an invalid tasks array", response)
    failed_tasks = [task for task in tasks if task.get("status_code") not in SUCCESS_CODES]
    if response.get("tasks_error", 0) or failed_tasks:
        details = "; ".join(
            f"{task.get('status_code')}: {task.get('status_message', 'task failed')}"
            for task in failed_tasks
        )
        raise DataForSEOResponseError(
            f"DataForSEO task error: {details or 'unknown task error'}", response
        )


def total_cost(response: Mapping[str, Any]) -> float | None:
    top_level = response.get("cost")
    if isinstance(top_level, (int, float)):
        return float(top_level)
    tasks = response.get("tasks")
    if not isinstance(tasks, list) or not tasks:
        return None
    total = 0.0
    for task in tasks:
        cost = task.get("cost") if isinstance(task, Mapping) else None
        if not isinstance(cost, (int, float)):
            return None
        total += cost
    return total


def print_response(response: Mapping[str, Any]) -> None:
    print(json.dumps(response, indent=2, sort_keys=True))
    cost = total_cost(response)
    cost_message = f"${cost:.6f}" if cost is not None else "unavailable in this response"
    print(f"DataForSEO actual cost: {cost_message}", file=sys.stderr)


def summarize_account(response: Mapping[str, Any]) -> dict[str, Any]:
    tasks = response.get("tasks") or []
    result = tasks[0].get("result") if tasks else None
    account = result[0] if result else {}
    money = account.get("money") or {}
    rates = account.get("rates") or {}
    money_limits = money.get("limits") or {}
    money_statistics = money.get("statistics") or {}
    rate_limits = rates.get("limits") or {}
    return {
        "balance_usd": money.get("balance"),
        "deposited_usd": money.get("total"),
        "spent_today_usd": (money_statistics.get("day") or {}).get("total"),
        "spent_this_minute_usd": (money_statistics.get("minute") or {}).get(
            "total"
        ),
        "daily_spending_limit_usd": (money_limits.get("day") or {}).get("total"),
        "minute_spending_limit_usd": (money_limits.get("minute") or {}).get(
            "total"
        ),
        "daily_request_limit": (rate_limits.get("day") or {}).get("total"),
        "minute_request_limit": (rate_limits.get("minute") or {}).get("total"),
        "request_cost_usd": total_cost(response),
    }


def api_request(
    method: str,
    path: str,
    *,
    username: str,
    password: str,
    payload: Any = None,
    timeout: float = 90.0,
) -> dict[str, Any]:
    path = validate_path(path)
    token = base64.b64encode(f"{username}:{password}".encode()).decode()
    body = None if payload is None else json.dumps(payload).encode("utf-8")
    request = urllib.request.Request(
        f"{API_BASE}{path}",
        data=body,
        method=method.upper(),
        headers={
            "Authorization": f"Basic {token}",
            "Content-Type": "application/json",
            "Accept": "application/json",
            "User-Agent": f"dataforseo-cli/{VERSION}",
        },
    )
    opener = urllib.request.build_opener(NoRedirectHandler())
    try:
        with opener.open(request, timeout=timeout) as http_response:
            response = json.load(http_response)
    except urllib.error.HTTPError as error:
        with error:
            body_text = error.read().decode("utf-8", errors="replace")
        raise DataForSEOError(f"HTTP {error.code}: {body_text[:1000]}") from error
    except urllib.error.URLError as error:
        raise DataForSEOError(f"Network error: {error.reason}") from error
    if not isinstance(response, dict):
        raise DataForSEOError("DataForSEO returned a non-object JSON response")
    validate_api_response(response)
    return response


def _load_payload(args: argparse.Namespace) -> Any:
    if args.data is not None:
        return json.loads(args.data)
    if args.data_file is not None:
        if args.data_file == "-":
            return json.load(sys.stdin)
        with Path(args.data_file).open(encoding="utf-8") as handle:
            return json.load(handle)
    return None


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="dfs",
        description="Safety-gated DataForSEO v3 API client. Paid requests require --execute.",
    )
    parser.add_argument("--version", action="version", version=f"%(prog)s {VERSION}")
    parser.add_argument(
        "--env-file",
        type=Path,
        default=DEFAULT_ENV_FILE,
        help=f"credential env file (default: {DEFAULT_ENV_FILE})",
    )
    subparsers = parser.add_subparsers(dest="command", required=True)

    subparsers.add_parser(
        "account", help="show sanitized balance, limits and spending (free endpoint)"
    )

    docs_parser = subparsers.add_parser("docs", help="browse current DataForSEO documentation")
    docs_commands = docs_parser.add_subparsers(dest="docs_command", required=True)
    docs_index = docs_commands.add_parser("index", help="fetch the API documentation index")
    index_filter = docs_index.add_mutually_exclusive_group()
    index_filter.add_argument("--section", help="show only the named section")
    index_filter.add_argument("--list-sections", action="store_true", help="list section names")
    docs_search = docs_commands.add_parser("search", help="fetch an API documentation page")
    docs_search.add_argument("page", help="v3 documentation path or official HTTPS URL")

    request_parser = subparsers.add_parser(
        "request", help="call a DataForSEO v3 endpoint"
    )
    request_parser.add_argument("method", type=str.upper, choices=("GET", "POST", "PUT", "DELETE"))
    request_parser.add_argument("path", help="relative path beginning with /v3/")
    request_parser.add_argument(
        "--ai", action="store_true", help="request the DataForSEO .ai response format"
    )
    payload_group = request_parser.add_mutually_exclusive_group()
    payload_group.add_argument("--data", help="JSON request body")
    payload_group.add_argument("--data-file", help="JSON file, or - for stdin")
    request_parser.add_argument(
        "--execute",
        action="store_true",
        help="authorize execution of a potentially paid endpoint",
    )
    request_parser.add_argument("--timeout", type=float, default=90.0)
    return parser


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    try:
        if args.command == "docs":
            print(docs_output(args).rstrip())
            return 0

        if args.command == "account":
            username, password = load_credentials(env_file=args.env_file)
            response = api_request(
                "GET",
                "/v3/appendix/user_data",
                username=username,
                password=password,
            )
            print(json.dumps(summarize_account(response), indent=2, sort_keys=True))
            return 0

        method = args.method
        path = validate_path(args.path)
        if args.ai:
            path = optimized_path(path)
        if not request_is_allowed(method, path, execute=args.execute):
            raise DataForSEOError(
                "Refusing potentially paid request without --execute. "
                "Review the endpoint and payload first."
            )
        payload = _load_payload(args)
        username, password = load_credentials(env_file=args.env_file)
        try:
            response = api_request(
                method,
                path,
                username=username,
                password=password,
                payload=payload,
                timeout=args.timeout,
            )
        except DataForSEOResponseError as error:
            print_response(error.response)
            raise
        print_response(response)
        return 0
    except (DataForSEOError, ValueError, json.JSONDecodeError, OSError) as error:
        print(f"dfs: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
