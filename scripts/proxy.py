#!/usr/bin/env python3
import difflib
import json
import os
import re
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.error import HTTPError, URLError
from urllib.parse import parse_qs, urlsplit
from urllib.request import Request, urlopen

BIND_HOST = "127.0.0.1"
BIND_PORT = 8080
LANGUAGETOOL_URL = "http://localhost:8081/v2/check"
LANGUAGETOOL_LANGUAGES_URL = "http://localhost:8081/v2/languages"
GROQ_URL = "https://api.groq.com/openai/v1/chat/completions"
GROQ_MODEL = "openai/gpt-oss-120b"
AI_DEBOUNCE_SECONDS = 3.0
MIN_AI_CHARS = 20
GROQ_TIMEOUT_SECONDS = 2.0
REPHRASE_TIMEOUT_SECONDS = 30.0
MAX_BODY_BYTES = 4 * 1024 * 1024
LAST_AI_BY_CLIENT = {}
LAST_AI_LOCK = threading.Lock()

AI_SYSTEM_PROMPT = (
    "You are a careful writing editor. Rewrite the user's text for clarity, concision, "
    "and natural style without changing its meaning, facts, language, names, numbers, "
    "code, quotations, or paragraph breaks. Return only the complete rewritten text, "
    "with no explanation, headings, labels, or Markdown fences."
)
REPHRASE_SYSTEM_PROMPT = (
    "You are a meticulous proofreader and copyeditor. Correct spelling, grammar, "
    "punctuation, and awkward style in the supplied text while preserving its meaning, "
    "language, names, numbers, code, and formatting. Return only the corrected complete "
    "text, with no explanation, headings, labels, or Markdown fences."
)


def log(message):
    print(f"[lt-proxy] {message}", file=sys.stderr, flush=True)


def extract_text(body):
    text = body.decode("utf-8", "replace")
    try:
        payload = json.loads(text)
    except (TypeError, ValueError):
        payload = None
    if isinstance(payload, dict) and isinstance(payload.get("text"), str):
        return payload["text"]
    try:
        values = parse_qs(text, keep_blank_values=True)
    except ValueError:
        return ""
    values = values.get("text", [])
    return values[0] if values else ""


def split_sentences(text):
    return [
        match.group(0).strip()
        for match in re.finditer(r"[^.!?]+(?:[.!?]+|$)", text)
        if match.group(0).strip()
    ]


def groq_rewrite(text, system_prompt, timeout):
    api_key = os.environ.get("GROQ_API_KEY")
    if not api_key:
        raise RuntimeError("GROQ_API_KEY is not set")
    request_body = json.dumps(
        {
            "model": GROQ_MODEL,
            "messages": [
                {"role": "system", "content": system_prompt},
                {"role": "user", "content": text},
            ],
            "max_tokens": 4096,
            "reasoning_effort": "low",
        }
    ).encode("utf-8")
    request = Request(
        GROQ_URL,
        data=request_body,
        headers={
            "Authorization": f"Bearer {api_key}",
            "Content-Type": "application/json",
            "Accept": "application/json",
            "User-Agent": "curl/8.0",
        },
        method="POST",
    )
    with urlopen(request, timeout=timeout) as response:
        payload = json.loads(response.read().decode("utf-8"))
    try:
        content = payload["choices"][0]["message"]["content"]
    except (KeyError, IndexError, TypeError) as error:
        raise RuntimeError("Groq response had no assistant content") from error
    if isinstance(content, list):
        content = "".join(
            part.get("text", "")
            for part in content
            if isinstance(part, dict)
        )
    if not isinstance(content, str) or not content.strip():
        raise RuntimeError("Groq returned empty assistant content")
    return content.strip()


def sentence_matches(original, rewritten):
    if original == rewritten:
        return []
    original_sentences = split_sentences(original)
    rewritten_sentences = split_sentences(rewritten)
    if len(original_sentences) != len(rewritten_sentences):
        return [
            {
                "offset": 0,
                "length": len(original),
                "message": "AI style suggestion: consider the proposed rewrite.",
                "shortMessage": "AI style suggestion",
                "replacements": [{"value": rewritten}],
                "context": {"text": original, "offset": 0, "length": len(original)},
                "rule": {
                    "id": "AI_REWRITE",
                    "description": "AI style suggestion",
                    "issueType": "style",
                    "category": {"id": "STYLE", "name": "Style"},
                },
            }
        ]
    matcher = difflib.SequenceMatcher(None, original_sentences, rewritten_sentences, autojunk=False)
    matches = []
    search_offset = 0
    for tag, i1, i2, j1, j2 in matcher.get_opcodes():
        if tag == "equal":
            for sentence in original_sentences[i1:i2]:
                search_offset = original.find(sentence, search_offset) + len(sentence)
            continue
        for index in range(i1, i2):
            original_sentence = original_sentences[index]
            offset = original.find(original_sentence, search_offset)
            if offset < 0:
                continue
            replacement = rewritten_sentences[j1 + (index - i1)] if index - i1 < j2 - j1 else ""
            if replacement.strip():
                matches.append(
                    {
                        "offset": offset,
                        "length": len(original_sentence),
                        "message": "AI style suggestion: consider the proposed rewrite.",
                        "shortMessage": "AI style suggestion",
                        "replacements": [{"value": replacement}],
                        "context": {
                            "text": original_sentence,
                            "offset": offset,
                            "length": len(original_sentence),
                        },
                        "rule": {
                            "id": "AI_REWRITE",
                            "description": "AI style suggestion",
                            "issueType": "style",
                            "category": {"id": "STYLE", "name": "Style"},
                        },
                    }
                )
            search_offset = offset + len(original_sentence)
    return matches


class ProxyHandler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, format_string, *args):
        log("HTTP " + (format_string % args))

    def send_json(self, status, payload):
        body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Access-Control-Allow-Origin", "*")
        self.send_header("Access-Control-Allow-Headers", "Content-Type")
        self.send_header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
        self.end_headers()
        self.wfile.write(body)

    def send_empty(self, status):
        self.send_response(status)
        self.send_header("Content-Length", "0")
        self.send_header("Access-Control-Allow-Origin", "*")
        self.send_header("Access-Control-Allow-Headers", "Content-Type")
        self.send_header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
        self.end_headers()

    def read_body(self):
        try:
            length = int(self.headers.get("Content-Length", "0"))
        except ValueError:
            return None, 400
        if length < 0 or length > MAX_BODY_BYTES:
            return None, 413
        try:
            return self.rfile.read(length), 200
        except OSError as error:
            log(f"request read failed: {error}")
            return None, 400

    def do_OPTIONS(self):
        self.send_empty(204)

    def do_GET(self):
        if urlsplit(self.path).path == "/v2/languages":
            try:
                request = Request(LANGUAGETOOL_LANGUAGES_URL, method="GET")
                with urlopen(request, timeout=5) as response:
                    body = response.read()
                    self.send_response(response.status)
                    self.send_header("Content-Type", "application/json; charset=utf-8")
                    self.send_header("Content-Length", str(len(body)))
                    self.send_header("Access-Control-Allow-Origin", "*")
                    self.end_headers()
                    self.wfile.write(body)
            except (HTTPError, URLError, TimeoutError, OSError, ValueError) as error:
                log(f"LanguageTool languages request failed: {error}")
                self.send_json(502, {"error": "LanguageTool is unavailable"})
            return
        self.send_json(404, {"error": "not found"})

    def do_POST(self):
        path = urlsplit(self.path).path
        if path == "/v2/check":
            self.handle_check()
        elif path == "/v2/rephrase":
            self.handle_rephrase()
        else:
            self.send_json(404, {"error": "not found"})

    def handle_check(self):
        body, status = self.read_body()
        if body is None:
            self.send_json(status, {"error": "invalid request body"})
            return
        text = extract_text(body)
        log(f"check text length: {len(text.strip())}")
        request = Request(
            LANGUAGETOOL_URL,
            data=body,
            headers={"Content-Type": self.headers.get("Content-Type", "application/x-www-form-urlencoded")},
            method="POST",
        )
        try:
            with urlopen(request, timeout=10) as response:
                response_body = response.read()
                response_status = response.status
        except HTTPError as error:
            response_body = error.read()
            response_status = error.code
        except (URLError, TimeoutError, OSError, ValueError) as error:
            log(f"LanguageTool check failed: {error}")
            self.send_json(502, {"error": "LanguageTool is unavailable"})
            return
        try:
            result = json.loads(response_body.decode("utf-8"))
        except (TypeError, ValueError, UnicodeDecodeError) as error:
            log(f"LanguageTool returned invalid JSON: {error}")
            self.send_json(502, {"error": "LanguageTool returned invalid JSON"})
            return
        if response_status >= 400 or not isinstance(result, dict):
            self.send_json(response_status if response_status >= 400 else 502, result)
            return
        query = parse_qs(urlsplit(self.path).query, keep_blank_values=True)
        forced = "1" in query.get("ai", [])
        client = self.client_address[0]
        now = time.monotonic()
        should_call = False
        if text and len(text.strip()) >= MIN_AI_CHARS:
            with LAST_AI_LOCK:
                last = LAST_AI_BY_CLIENT.get(client)
                if forced or last is None or now - last >= AI_DEBOUNCE_SECONDS:
                    LAST_AI_BY_CLIENT[client] = now
                    should_call = True
        log(f"AI check decision: {'call Groq' if should_call else 'skip Groq'}")
        if should_call:
            try:
                rewritten = groq_rewrite(text, AI_SYSTEM_PROMPT, GROQ_TIMEOUT_SECONDS)
                result.setdefault("matches", [])
                if isinstance(result["matches"], list):
                    ai_matches = sentence_matches(text, rewritten)
                    result["matches"].extend(ai_matches)
                    log(f"Groq AI check added {len(ai_matches)} match(es)")
            except (HTTPError, URLError, TimeoutError, OSError, RuntimeError, ValueError, KeyError, TypeError) as error:
                log(f"Groq check failed; returning plain LanguageTool result: {error}")
        self.send_json(response_status, result)

    def handle_rephrase(self):
        body, status = self.read_body()
        if body is None:
            self.send_json(status, {"error": "invalid request body"})
            return
        try:
            payload = json.loads(body.decode("utf-8"))
            text = payload["text"]
        except (KeyError, TypeError, ValueError, UnicodeDecodeError) as error:
            self.send_json(400, {"error": "expected JSON with a text string"})
            return
        if not isinstance(text, str) or not text.strip():
            self.send_json(400, {"error": "text must be a non-empty string"})
            return
        try:
            result = groq_rewrite(text, REPHRASE_SYSTEM_PROMPT, REPHRASE_TIMEOUT_SECONDS)
        except (HTTPError, URLError, TimeoutError, OSError, RuntimeError, ValueError, KeyError, TypeError) as error:
            log(f"Groq rephrase failed: {error}")
            self.send_json(502, {"error": "Groq rephrase unavailable"})
            return
        self.send_json(200, {"result": result})


def main():
    server = ThreadingHTTPServer((BIND_HOST, BIND_PORT), ProxyHandler)
    log(f"listening on http://{BIND_HOST}:{BIND_PORT}")
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == "__main__":
    main()
