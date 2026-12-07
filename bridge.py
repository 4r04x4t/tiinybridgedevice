#!/usr/bin/env python3
"""
tiiny-bridge: Zero-dependency local HTTP adapter/proxy for Tiiny AI endpoints.

Normalizes:
- GET  /v1/models           -> strict OpenAI ListModels schema
- POST /v1/chat/completions -> pass-through with SSE streaming & error normalization
- POST /v1/responses        -> translates OpenAI Responses API <-> /v1/chat/completions (or passthrough)
- Error responses           -> strict OpenAI {"error": {"message", "type", "code"}}
"""

from __future__ import annotations

import argparse
import http.client
import json
import os
import sys
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any
from urllib.parse import urlparse


DEFAULT_UPSTREAM = os.environ.get("TIINY_UPSTREAM", "http://openai.api.tiiny/v1")
DEFAULT_HOST = os.environ.get("BRIDGE_HOST", "127.0.0.1")
DEFAULT_PORT = int(os.environ.get("BRIDGE_PORT", "11435"))
DEFAULT_TIMEOUT = float(os.environ.get("TIINY_TIMEOUT", "240"))
DEFAULT_API_KEY = os.environ.get("TIINY_API_KEY", "")
DEFAULT_RESPONSES_MODE = os.environ.get("TIINY_RESPONSES_MODE", "translate")  # translate | passthrough


def _mask_secret(value: str) -> str:
    if not value:
        return ""
    if len(value) <= 10:
        return "***"
    return f"{value[:6]}...{value[-4:]}"


def _log(debug: bool, msg: str) -> None:
    if debug:
        ts = time.strftime("%H:%M:%S")
        print(f"[{ts}] {msg}", file=sys.stderr, flush=True)


def normalize_error_payload(status: int, raw_body: bytes) -> bytes:
    """Ensure errors always match OpenAI's {"error": {"message", "type", "code"}}."""
    text = raw_body.decode("utf-8", errors="replace").strip()
    try:
        parsed = json.loads(text) if text else {}
    except json.JSONDecodeError:
        parsed = {"message": text or f"Upstream HTTP {status}"}

    if isinstance(parsed, dict) and isinstance(parsed.get("error"), dict) and "message" in parsed["error"]:
        return json.dumps(parsed).encode("utf-8")

    if isinstance(parsed, dict):
        msg = parsed.get("message") or parsed.get("detail") or (
            parsed.get("error") if isinstance(parsed.get("error"), str) else f"Upstream HTTP {status}"
        )
        code = parsed.get("reason") or parsed.get("code") or (
            parsed.get("error") if isinstance(parsed.get("error"), str) else f"http_{status}"
        )
    else:
        msg = str(parsed)
        code = f"http_{status}"

    err_type = "invalid_request_error"
    if status == 401:
        err_type = "authentication_error"
    elif status == 429:
        err_type = "rate_limit_error"
    elif status >= 500:
        err_type = "server_error"

    return json.dumps({
        "error": {
            "message": msg,
            "type": err_type,
            "code": code,
        }
    }).encode("utf-8")


def normalize_models_payload(raw_body: bytes) -> bytes:
    """Normalize Tiiny /v1/models into strict OpenAI ListModels format."""
    data = json.loads(raw_body.decode("utf-8"))
    if isinstance(data, list):
        items = data
    elif isinstance(data, dict):
        items = data.get("data") or data.get("models") or []
    else:
        items = []

    now = int(time.time())
    normalized: list[dict[str, Any]] = []
    for item in items:
        if isinstance(item, str):
            normalized.append({
                "id": item,
                "object": "model",
                "created": now,
                "owned_by": "tiiny",
            })
        elif isinstance(item, dict):
            model_id = item.get("id") or item.get("model") or item.get("name") or "unknown"
            entry = {
                "id": model_id,
                "object": "model",
                "created": item.get("created") if isinstance(item.get("created"), int) else now,
                "owned_by": item.get("owned_by") or "tiiny",
            }
            for k in ("supports_chat", "context_length", "max_context_length", "type"):
                if k in item:
                    entry[k] = item[k]
            normalized.append(entry)

    return json.dumps({"object": "list", "data": normalized}).encode("utf-8")


def responses_req_to_chat_req(body: dict[str, Any]) -> dict[str, Any]:
    """Translate OpenAI Responses API request into Chat Completions request."""
    messages: list[dict[str, Any]] = []
    instructions = body.get("instructions")
    if isinstance(instructions, str) and instructions.strip():
        messages.append({"role": "system", "content": instructions})

    inp = body.get("input")
    if isinstance(inp, str):
        messages.append({"role": "user", "content": inp})
    elif isinstance(inp, list):
        for item in inp:
            if isinstance(item, str):
                messages.append({"role": "user", "content": item})
            elif isinstance(item, dict):
                item_type = item.get("type")
                if item_type == "function_call_output":
                    messages.append({
                        "role": "tool",
                        "tool_call_id": item.get("call_id", ""),
                        "content": item.get("output", ""),
                    })
                    continue
                role = item.get("role", "user")
                if role == "developer":
                    role = "system"
                content = item.get("content", "")
                if isinstance(content, list):
                    parts = []
                    for c in content:
                        if isinstance(c, dict) and c.get("type") in ("input_text", "output_text", "text"):
                            parts.append(c.get("text", ""))
                        elif isinstance(c, str):
                            parts.append(c)
                    content = "\n".join(parts)
                messages.append({"role": role, "content": content})

    chat_req: dict[str, Any] = {
        "model": body.get("model", ""),
        "messages": messages,
        "stream": bool(body.get("stream", False)),
    }
    if "temperature" in body and body["temperature"] is not None:
        chat_req["temperature"] = body["temperature"]
    if "max_output_tokens" in body and body["max_output_tokens"] is not None:
        chat_req["max_tokens"] = body["max_output_tokens"]

    if isinstance(body.get("tools"), list):
        chat_tools = []
        for t in body["tools"]:
            if isinstance(t, dict) and t.get("type") == "function":
                fn = t.get("function") if "function" in t else {
                    "name": t.get("name"),
                    "description": t.get("description", ""),
                    "parameters": t.get("parameters", {"type": "object", "properties": {}}),
                }
                chat_tools.append({"type": "function", "function": fn})
        if chat_tools:
            chat_req["tools"] = chat_tools

    return chat_req


def chat_resp_to_responses_resp(chat_resp: dict[str, Any], model: str) -> dict[str, Any]:
    """Translate non-streaming Chat Completions response into Responses API format."""
    choices = chat_resp.get("choices") or []
    msg = choices[0].get("message", {}) if choices else {}
    text = msg.get("content") or ""
    resp_id = f"resp_{uuid.uuid4().hex[:24]}"
    msg_id = f"msg_{uuid.uuid4().hex[:24]}"

    output: list[dict[str, Any]] = []
    if text:
        output.append({
            "id": msg_id,
            "type": "message",
            "status": "completed",
            "role": "assistant",
            "content": [{"type": "output_text", "text": text, "annotations": []}],
        })
    for tc in msg.get("tool_calls") or []:
        fn = tc.get("function", {})
        output.append({
            "id": tc.get("id") or f"fc_{uuid.uuid4().hex[:16]}",
            "type": "function_call",
            "call_id": tc.get("id") or f"call_{uuid.uuid4().hex[:16]}",
            "name": fn.get("name", ""),
            "arguments": fn.get("arguments", "{}"),
            "status": "completed",
        })

    usage = chat_resp.get("usage") or {}
    return {
        "id": resp_id,
        "object": "response",
        "created_at": chat_resp.get("created") or int(time.time()),
        "status": "completed",
        "model": chat_resp.get("model") or model,
        "output": output,
        "output_text": text,
        "usage": {
            "input_tokens": usage.get("prompt_tokens", 0),
            "output_tokens": usage.get("completion_tokens", 0),
            "total_tokens": usage.get("total_tokens", 0),
        },
    }


def make_handler(config: argparse.Namespace) -> type[BaseHTTPRequestHandler]:
    parsed_upstream = urlparse(config.upstream.rstrip("/"))
    upstream_scheme = parsed_upstream.scheme or "http"
    upstream_host = parsed_upstream.hostname or "127.0.0.1"
    upstream_port = parsed_upstream.port or (443 if upstream_scheme == "https" else 80)
    upstream_base_path = parsed_upstream.path.rstrip("/")  # e.g. /v1

    class BridgeHandler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, format: str, *args: Any) -> None:
            # Suppress default stderr logging; we use _log()
            pass

        def _connect_upstream(self) -> http.client.HTTPConnection:
            if upstream_scheme == "https":
                return http.client.HTTPSConnection(upstream_host, upstream_port, timeout=config.timeout)
            return http.client.HTTPConnection(upstream_host, upstream_port, timeout=config.timeout)

        def _upstream_path(self, client_path: str) -> str:
            # Avoid double /v1 if upstream already ends with /v1 and client requests /v1/...
            if upstream_base_path and client_path.startswith(upstream_base_path + "/"):
                return client_path
            if upstream_base_path and client_path == upstream_base_path:
                return client_path
            return f"{upstream_base_path}{client_path}"

        def _build_headers(self, body_len: int | None = None) -> dict[str, str]:
            headers: dict[str, str] = {
                "Host": parsed_upstream.netloc,
                "Accept": self.headers.get("Accept", "application/json"),
            }
            if content_type := self.headers.get("Content-Type"):
                headers["Content-Type"] = content_type
            elif body_len is not None:
                headers["Content-Type"] = "application/json"

            auth = self.headers.get("Authorization")
            x_api_key = self.headers.get("x-api-key")
            if auth:
                headers["Authorization"] = auth
            elif x_api_key:
                headers["Authorization"] = f"Bearer {x_api_key}"
            elif config.api_key:
                headers["Authorization"] = f"Bearer {config.api_key}"

            if body_len is not None:
                headers["Content-Length"] = str(body_len)
            return headers

        def _read_body(self) -> bytes:
            length = int(self.headers.get("Content-Length", "0") or "0")
            return self.rfile.read(length) if length > 0 else b""

        def _send_json(self, status: int, payload: bytes) -> None:
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.send_header("Connection", "close")
            self.end_headers()
            self.wfile.write(payload)

        def _send_sse_event(self, event: str, data: dict[str, Any]) -> None:
            chunk = f"event: {event}\ndata: {json.dumps(data)}\n\n".encode("utf-8")
            self.wfile.write(chunk)
            self.wfile.flush()

        def do_GET(self) -> None:
            t0 = time.monotonic()
            path = urlparse(self.path).path
            if path == "/health":
                self._send_json(200, json.dumps({"status": "ok", "upstream": config.upstream}).encode("utf-8"))
                return

            up_path = self._upstream_path(self.path)
            conn = self._connect_upstream()
            try:
                conn.request("GET", up_path, headers=self._build_headers())
                resp = conn.getresponse()
                raw = resp.read()
                dt = (time.monotonic() - t0) * 1000
                _log(config.debug, f"GET {self.path} -> {up_path} [{resp.status}] ({dt:.1f}ms)")

                if resp.status >= 400:
                    self._send_json(resp.status, normalize_error_payload(resp.status, raw))
                    return

                if path == "/v1/models":
                    self._send_json(200, normalize_models_payload(raw))
                    return

                self.send_response(resp.status)
                self.send_header("Content-Type", resp.getheader("Content-Type", "application/json"))
                self.send_header("Content-Length", str(len(raw)))
                self.send_header("Connection", "close")
                self.end_headers()
                self.wfile.write(raw)
            except Exception as exc:
                _log(config.debug, f"GET {self.path} ERROR: {exc}")
                self._send_json(502, normalize_error_payload(502, str(exc).encode("utf-8")))
            finally:
                conn.close()

        def do_POST(self) -> None:
            t0 = time.monotonic()
            path = urlparse(self.path).path
            raw_req = self._read_body()

            if path == "/v1/responses" and config.responses_mode == "translate":
                self._handle_responses_via_chat(raw_req, t0)
                return

            up_path = self._upstream_path(self.path)
            conn = self._connect_upstream()
            try:
                conn.request("POST", up_path, body=raw_req, headers=self._build_headers(len(raw_req)))
                resp = conn.getresponse()
                ctype = resp.getheader("Content-Type", "application/json")

                if resp.status >= 400:
                    raw_err = resp.read()
                    _log(config.debug, f"POST {self.path} -> {up_path} [{resp.status}]")
                    self._send_json(resp.status, normalize_error_payload(resp.status, raw_err))
                    return

                if "text/event-stream" in ctype:
                    self.send_response(resp.status)
                    self.send_header("Content-Type", "text/event-stream; charset=utf-8")
                    self.send_header("Cache-Control", "no-cache")
                    self.send_header("Connection", "close")
                    self.end_headers()
                    while True:
                        line = resp.readline()
                        if not line:
                            break
                        self.wfile.write(line)
                        self.wfile.flush()
                    dt = (time.monotonic() - t0) * 1000
                    _log(config.debug, f"POST {self.path} SSE completed ({dt:.1f}ms)")
                    return

                raw = resp.read()
                dt = (time.monotonic() - t0) * 1000
                _log(config.debug, f"POST {self.path} -> {up_path} [{resp.status}] ({dt:.1f}ms)")
                self.send_response(resp.status)
                self.send_header("Content-Type", ctype)
                self.send_header("Content-Length", str(len(raw)))
                self.send_header("Connection", "close")
                self.end_headers()
                self.wfile.write(raw)
            except Exception as exc:
                _log(config.debug, f"POST {self.path} ERROR: {exc}")
                self._send_json(502, normalize_error_payload(502, str(exc).encode("utf-8")))
            finally:
                conn.close()

        def _handle_responses_via_chat(self, raw_req: bytes, t0: float) -> None:
            try:
                req_json = json.loads(raw_req.decode("utf-8"))
            except json.JSONDecodeError as exc:
                self._send_json(400, normalize_error_payload(400, f"Invalid JSON: {exc}".encode("utf-8")))
                return

            chat_req = responses_req_to_chat_req(req_json)
            chat_bytes = json.dumps(chat_req).encode("utf-8")
            up_path = self._upstream_path("/v1/chat/completions")
            conn = self._connect_upstream()
            try:
                conn.request("POST", up_path, body=chat_bytes, headers=self._build_headers(len(chat_bytes)))
                resp = conn.getresponse()

                if resp.status >= 400:
                    raw_err = resp.read()
                    _log(config.debug, f"POST /v1/responses(->chat) [{resp.status}]")
                    self._send_json(resp.status, normalize_error_payload(resp.status, raw_err))
                    return

                if not chat_req.get("stream"):
                    raw = resp.read()
                    chat_resp = json.loads(raw.decode("utf-8"))
                    out = json.dumps(chat_resp_to_responses_resp(chat_resp, chat_req["model"])).encode("utf-8")
                    dt = (time.monotonic() - t0) * 1000
                    _log(config.debug, f"POST /v1/responses(->chat) [200] ({dt:.1f}ms)")
                    self._send_json(200, out)
                    return

                # Streaming SSE translation: chat.completion.chunk -> Responses SSE events
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream; charset=utf-8")
                self.send_header("Cache-Control", "no-cache")
                self.send_header("Connection", "close")
                self.end_headers()

                resp_id = f"resp_{uuid.uuid4().hex[:24]}"
                msg_id = f"msg_{uuid.uuid4().hex[:24]}"
                model = chat_req["model"]
                full_text: list[str] = []

                self._send_sse_event("response.created", {
                    "type": "response.created",
                    "response": {"id": resp_id, "object": "response", "status": "in_progress", "model": model},
                })
                self._send_sse_event("response.output_item.added", {
                    "type": "response.output_item.added",
                    "output_index": 0,
                    "item": {"id": msg_id, "type": "message", "status": "in_progress", "role": "assistant", "content": []},
                })

                while True:
                    line = resp.readline()
                    if not line:
                        break
                    s = line.decode("utf-8", errors="replace").strip()
                    if not s.startswith("data:"):
                        continue
                    data_str = s[5:].strip()
                    if data_str == "[DONE]":
                        break
                    try:
                        chunk = json.loads(data_str)
                    except json.JSONDecodeError:
                        continue
                    choices = chunk.get("choices") or []
                    if not choices:
                        continue
                    delta = choices[0].get("delta") or {}
                    text_delta = delta.get("content")
                    if text_delta:
                        full_text.append(text_delta)
                        self._send_sse_event("response.output_text.delta", {
                            "type": "response.output_text.delta",
                            "item_id": msg_id,
                            "output_index": 0,
                            "content_index": 0,
                            "delta": text_delta,
                        })

                joined = "".join(full_text)
                self._send_sse_event("response.output_text.done", {
                    "type": "response.output_text.done",
                    "item_id": msg_id,
                    "output_index": 0,
                    "content_index": 0,
                    "text": joined,
                })
                self._send_sse_event("response.completed", {
                    "type": "response.completed",
                    "response": {
                        "id": resp_id,
                        "object": "response",
                        "status": "completed",
                        "model": model,
                        "output": [{
                            "id": msg_id,
                            "type": "message",
                            "status": "completed",
                            "role": "assistant",
                            "content": [{"type": "output_text", "text": joined, "annotations": []}],
                        }],
                    },
                })
                dt = (time.monotonic() - t0) * 1000
                _log(config.debug, f"POST /v1/responses(->chat) SSE completed ({dt:.1f}ms)")
            except Exception as exc:
                _log(config.debug, f"POST /v1/responses ERROR: {exc}")
                self._send_json(502, normalize_error_payload(502, str(exc).encode("utf-8")))
            finally:
                conn.close()

    return BridgeHandler


def main() -> None:
    parser = argparse.ArgumentParser(description="tiiny-bridge local OpenAI/Codex adapter")
    parser.add_argument("--host", default=DEFAULT_HOST)
    parser.add_argument("--port", type=int, default=DEFAULT_PORT)
    parser.add_argument("--upstream", default=DEFAULT_UPSTREAM)
    parser.add_argument("--api-key", default=DEFAULT_API_KEY)
    parser.add_argument("--timeout", type=float, default=DEFAULT_TIMEOUT)
    parser.add_argument("--responses-mode", choices=["translate", "passthrough"], default=DEFAULT_RESPONSES_MODE)
    parser.add_argument("--debug", action="store_true")
    args = parser.parse_args()

    server = ThreadingHTTPServer((args.host, args.port), make_handler(args))
    print(
        f"tiiny-bridge listening on http://{args.host}:{args.port}/v1 "
        f"-> upstream={args.upstream} responses_mode={args.responses_mode} "
        f"api_key={_mask_secret(args.api_key) or 'from-client-header'}",
        flush=True,
    )
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        print("\nShutting down tiiny-bridge.", flush=True)
        server.server_close()


if __name__ == "__main__":
    main()

