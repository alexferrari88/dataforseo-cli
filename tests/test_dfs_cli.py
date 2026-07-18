import json
import os
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest.mock import patch

import dfs_cli


class EnvParsingTests(unittest.TestCase):
    def test_parse_env_file_supports_export_quotes_and_comments(self):
        with tempfile.TemporaryDirectory() as tmp:
            env_path = Path(tmp) / ".env"
            env_path.write_text(
                "# comment\n"
                "export DATAFORSEO_API_LOGIN='api-user'\n"
                'DATAFORSEO_API_PASSWORD="api-password"\n'
            )

            values = dfs_cli.parse_env_file(env_path)

            self.assertEqual(values["DATAFORSEO_API_LOGIN"], "api-user")
            self.assertEqual(values["DATAFORSEO_API_PASSWORD"], "api-password")

    def test_load_credentials_accepts_api_names(self):
        env = {
            "DATAFORSEO_API_LOGIN": "api-user",
            "DATAFORSEO_API_PASSWORD": "api-password",
        }

        username, password = dfs_cli.load_credentials(env=env, env_file=None)

        self.assertEqual(username, "api-user")
        self.assertEqual(password, "api-password")

    def test_process_environment_takes_precedence_over_file(self):
        with tempfile.TemporaryDirectory() as tmp:
            env_path = Path(tmp) / ".env"
            env_path.write_text(
                "DATAFORSEO_API_LOGIN=file-user\n"
                "DATAFORSEO_API_PASSWORD=file-password\n"
            )
            env = {
                "DATAFORSEO_USERNAME": "process-user",
                "DATAFORSEO_PASSWORD": "process-password",
            }

            username, password = dfs_cli.load_credentials(env=env, env_file=env_path)

            self.assertEqual(username, "process-user")
            self.assertEqual(password, "process-password")


class SafetyTests(unittest.TestCase):
    def test_default_env_file_uses_home_config_by_default(self):
        self.assertEqual(
            dfs_cli.default_env_file(env={}, home=Path.home()),
            Path.home() / ".config" / "dataforseo-cli" / "env",
        )

    def test_default_env_file_honors_xdg_config_home(self):
        self.assertEqual(
            dfs_cli.default_env_file(
                env={"XDG_CONFIG_HOME": "/tmp/custom-config"},
                home=Path("/unused"),
            ),
            Path("/tmp/custom-config/dataforseo-cli/env"),
        )

    def test_refused_request_does_not_load_credentials(self):
        with patch.object(dfs_cli, "load_credentials") as load_credentials:
            exit_code = dfs_cli.main(
                ["request", "POST", "/v3/serp/google/organic/live/advanced"]
            )

        self.assertEqual(exit_code, 2)
        load_credentials.assert_not_called()

    def test_only_account_endpoint_is_implicitly_allowed(self):
        self.assertTrue(
            dfs_cli.request_is_allowed("GET", "/v3/appendix/user_data", execute=False)
        )
        self.assertFalse(
            dfs_cli.request_is_allowed(
                "POST", "/v3/serp/google/organic/live/advanced", execute=False
            )
        )
        self.assertTrue(
            dfs_cli.request_is_allowed(
                "POST", "/v3/serp/google/organic/live/advanced", execute=True
            )
        )

    def test_validate_path_rejects_external_urls(self):
        with self.assertRaises(ValueError):
            dfs_cli.validate_path("https://attacker.example/v3/appendix/user_data")

    def test_validate_path_requires_v3_prefix(self):
        with self.assertRaises(ValueError):
            dfs_cli.validate_path("/other/path")

    def test_api_request_does_not_follow_redirects_with_credentials(self):
        received_authorization = []

        class RedirectTarget(BaseHTTPRequestHandler):
            def do_GET(self):
                received_authorization.append(self.headers.get("Authorization"))
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(b'{"status_code": 20000}')

            def log_message(self, format, *args):
                pass

        target = ThreadingHTTPServer(("127.0.0.1", 0), RedirectTarget)
        target_thread = threading.Thread(target=target.serve_forever, daemon=True)
        target_thread.start()

        target_url = f"http://127.0.0.1:{target.server_port}/capture"

        class RedirectSource(BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(302)
                self.send_header("Location", target_url)
                self.end_headers()

            def log_message(self, format, *args):
                pass

        source = ThreadingHTTPServer(("127.0.0.1", 0), RedirectSource)
        source_thread = threading.Thread(target=source.serve_forever, daemon=True)
        source_thread.start()

        try:
            with patch.object(
                dfs_cli, "API_BASE", f"http://127.0.0.1:{source.server_port}"
            ):
                with self.assertRaises(dfs_cli.DataForSEOError):
                    dfs_cli.api_request(
                        "GET",
                        "/v3/appendix/user_data",
                        username="api-user",
                        password="api-password",
                    )
        finally:
            source.shutdown()
            source.server_close()
            target.shutdown()
            target.server_close()

        self.assertEqual(received_authorization, [])


class ResponseTests(unittest.TestCase):
    def test_summarize_account_excludes_login_and_keeps_cost_controls(self):
        response = {
            "cost": 0,
            "tasks": [
                {
                    "result": [
                        {
                            "login": "private@example.com",
                            "money": {
                                "total": 50.0,
                                "balance": 49.5,
                                "limits": {
                                    "day": {"total": 5, "api": {"nested": 5}},
                                    "minute": {"total": 1},
                                },
                                "statistics": {
                                    "day": {"total": 0.5, "api": {"nested": 0.5}},
                                    "minute": {"total": 0.01},
                                },
                            },
                            "rates": {
                                "limits": {
                                    "day": {"total": 10000},
                                    "minute": {"total": 2000, "api": {"nested": 2000}},
                                }
                            },
                        }
                    ]
                }
            ],
        }

        summary = dfs_cli.summarize_account(response)

        self.assertEqual(summary["balance_usd"], 49.5)
        self.assertEqual(summary["deposited_usd"], 50.0)
        self.assertEqual(summary["spent_today_usd"], 0.5)
        self.assertEqual(summary["spent_this_minute_usd"], 0.01)
        self.assertEqual(summary["daily_spending_limit_usd"], 5)
        self.assertEqual(summary["minute_spending_limit_usd"], 1)
        self.assertEqual(summary["daily_request_limit"], 10000)
        self.assertEqual(summary["minute_request_limit"], 2000)
        self.assertNotIn("nested", json.dumps(summary))
        self.assertNotIn("login", json.dumps(summary))
        self.assertNotIn("private@example.com", json.dumps(summary))

    def test_validate_api_response_rejects_failed_task(self):
        response = {
            "status_code": 20000,
            "status_message": "Ok.",
            "tasks_error": 1,
            "tasks": [
                {
                    "status_code": 40501,
                    "status_message": "Invalid Field",
                    "cost": 0,
                }
            ],
        }

        with self.assertRaises(dfs_cli.DataForSEOError):
            dfs_cli.validate_api_response(response)

    def test_total_cost_sums_top_level_and_task_cost_without_double_counting(self):
        response = {
            "cost": 0.004,
            "tasks": [{"cost": 0.004}, {"cost": 0.0}],
        }

        self.assertEqual(dfs_cli.total_cost(response), 0.004)


if __name__ == "__main__":
    unittest.main()
