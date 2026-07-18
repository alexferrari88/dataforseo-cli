#!/usr/bin/env python3
"""Small, safety-gated CLI for the DataForSEO v3 REST API."""

from __future__ import annotations

import argparse
import base64
import json
import os
import sys
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any, Mapping

API_BASE = "https://api.dataforseo.com"
FREE_ENDPOINTS = {("GET", "/v3/appendix/user_data")}


class DataForSEOError(RuntimeError):
    """Raised when DataForSEO reports an API or task failure."""


class NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    """Refuse redirects so Basic credentials never leave the configured origin."""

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
    if "://" in path or path.startswith("//") or any(c in path for c in "\r\n"):
        raise ValueError("API path must be a relative DataForSEO v3 path")
    return path


def request_is_allowed(method: str, path: str, *, execute: bool) -> bool:
    return execute or (method.upper(), path) in FREE_ENDPOINTS


def validate_api_response(response: Mapping[str, Any]) -> None:
    status_code = response.get("status_code")
    if status_code != 20000:
        raise DataForSEOError(
            f"API error {status_code}: {response.get('status_message', 'unknown error')}"
        )
    tasks = response.get("tasks") or []
    failed_tasks = [task for task in tasks if task.get("status_code") != 20000]
    if response.get("tasks_error", 0) or failed_tasks:
        details = "; ".join(
            f"{task.get('status_code')}: {task.get('status_message', 'task failed')}"
            for task in failed_tasks
        )
        raise DataForSEOError(f"DataForSEO task failure: {details or 'unknown task error'}")


def total_cost(response: Mapping[str, Any]) -> float:
    top_level = response.get("cost")
    if isinstance(top_level, (int, float)):
        return float(top_level)
    return sum(
        float(task.get("cost", 0) or 0)
        for task in response.get("tasks", [])
        if isinstance(task, Mapping)
    )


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
            "User-Agent": "dataforseo-cli/0.1.0",
        },
    )
    opener = urllib.request.build_opener(NoRedirectHandler())
    try:
        with opener.open(request, timeout=timeout) as http_response:
            response = json.load(http_response)
    except urllib.error.HTTPError as error:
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

    request_parser = subparsers.add_parser(
        "request", help="call a DataForSEO v3 endpoint"
    )
    request_parser.add_argument("method", choices=("GET", "POST", "get", "post"))
    request_parser.add_argument("path", help="relative path beginning with /v3/")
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

        method = args.method.upper()
        path = validate_path(args.path)
        if not request_is_allowed(method, path, execute=args.execute):
            raise DataForSEOError(
                "Refusing potentially paid request without --execute. "
                "Review the endpoint and payload first."
            )
        payload = _load_payload(args)
        username, password = load_credentials(env_file=args.env_file)
        response = api_request(
            method,
            path,
            username=username,
            password=password,
            payload=payload,
            timeout=args.timeout,
        )
        print(json.dumps(response, indent=2, sort_keys=True))
        print(f"DataForSEO actual cost: ${total_cost(response):.6f}", file=sys.stderr)
        return 0
    except (DataForSEOError, ValueError, json.JSONDecodeError, OSError) as error:
        print(f"dfs: {error}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
