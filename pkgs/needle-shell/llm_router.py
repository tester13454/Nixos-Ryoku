"""
LLM Router - Routes user queries to tools using Qwen2-0.5B via Unsloth API.
Replaces deterministic keyword routing in tree_runner.py.
"""
import json
import os
import requests
from typing import Optional

# API Configuration
API_KEY = os.environ.get("NEEDLE_LLM_API_KEY", "")
BASE_URL = "http://127.0.0.1:8888/v1"
MODEL = "qwen2-0.5b-instruct.Q4_K_M"

SYSTEM_PROMPT = """You are a CLI router. Given a user query, output exactly one JSON tool call.

6 tools:
1. locate — Find files/dirs by name (uses fd)
   Params: pattern: string, path: string, extension: string|null, hidden: bool, exclude: list
2. search — Search inside file contents (uses rg)
   Params: pattern: string, path: string, glob: string|null, ignore_case: bool
3. view — View file contents (uses bat/cat/head/tail)
   Params: path: string, lines: int|null, tool: string
4. listdir — List directory contents, recent files, tree, or disk usage (uses eza)
   Modes: ls, tree, recent, du
   Params: path: string, mode: string, count: int, show_hidden: bool, depth: int|null
5. sysops — Run system or network commands
   Params: command: string, args: list
6. print — Print files (uses lp/CUPS)
   Params: path: string, printer: string|null, copies: int, landscape: bool, duplex: string|null, media: string|null, quality: int|null, pages: string|null, title: string|null, priority: int, silent: bool

Output ONLY a JSON object:
{"tool": "<name>", "params": {<parameters>}}

For non-CLI queries: {"error": "not a CLI query"}

Key rules:
- Use print for: "print this", "print file", "send to printer", "lp"
- Use listdir for: "list files", "recent files", "tree", "disk usage", "project structure"
- Use sysops for: "run ps", "run free", "run uname", "run df"
- ONLY use parameters explicitly mentioned in the query
- args MUST be [] unless user provides specific arguments
- glob MUST be null unless user specifies file type
- Do NOT invent flags, hosts, or URLs
- Extract path from query ("in src/" means path="src/")
- Output ONLY the JSON, no explanation"""


def post_process(query: str, result: dict) -> dict:
    """Fix common routing misclassifications based on query keywords."""
    if "tool" not in result:
        return result
    
    q = query.lower()
    
    # Non-CLI queries that should return error
    NON_CLI_PATTERNS = [
        "what is", "what are", "who is", "who are", "how do", "how does",
        "tell me", "explain", "translate", "write me", "summarize",
        "hello", "hi", "thanks", "yes", "no", "please help",
        "what do you do", "help me", "what can you do", "how are you",
        "good morning", "what time is it", "what day is it",
        "is it raining", "what color", "do fish",
        "meaning of life", "capital of", "largest planet",
        "boiling point", "speed of light",
    ]
    
    for pattern in NON_CLI_PATTERNS:
        if pattern in q:
            return {"error": "not a CLI query"}
    
    # Fix sysops args when user provides explicit arguments
    if result["tool"] == "sysops" and result["params"].get("args") == []:
        # Extract explicit args from query
        cmd = result["params"]["command"]
        if cmd == "ps" and "aux" in q:
            result["params"]["args"] = ["aux"]
        elif cmd == "free" and "-h" in q:
            result["params"]["args"] = ["-h"]
        elif cmd == "uname" and "-a" in q:
            result["params"]["args"] = ["-a"]
        elif cmd == "uname" and "-r" in q:
            result["params"]["args"] = ["-r"]
        elif cmd == "df" and "-h" in q:
            result["params"]["args"] = ["-h"]
        elif cmd == "ss" and "-tlnp" in q:
            result["params"]["args"] = ["-tlnp"]
        elif cmd == "ip" and "addr" in q:
            result["params"]["args"] = ["addr"]
        elif cmd == "ping":
            # Extract host from query
            import re
            host_match = re.search(r'ping\s+([\w.\-]+)', q)
            if host_match:
                host = host_match.group(1)
                result["params"]["args"] = ["-c", "4", host]
        elif cmd == "curl":
            # Extract URL from query
            import re
            url_match = re.search(r'curl\s+([\w:/.\-~]+)', q)
            if url_match:
                url = url_match.group(1)
                result["params"]["args"] = [url]
    
    # "print" keyword should route to print tool
    if any(w in q for w in ("print ", "lp ", "printer", "printing",
                             "print this", "print the", "send to printer")):
        if result["tool"] != "print":
            # Extract file path from query
            import re
            path = ""
            path_match = re.search(r'(?:print|lp)\s+(?:the\s+)?(?:file\s+)?(?:/[\w/.\-~]+|[\w/.\-~]+\.\w+)', query, re.IGNORECASE)
            if path_match:
                path = path_match.group(0)
                path = re.sub(r'^(?:print|lp)\s+(?:the\s+)?(?:file\s+)?', '', path, flags=re.IGNORECASE).strip()
            
            # Detect options
            landscape = "landscape" in q
            duplex = None
            if "double" in q or "duplex" in q or "two-sided" in q or "both sides" in q:
                duplex = "two-sided-long-edge"
            
            media = None
            if "a4" in q:
                media = "a4"
            elif "letter" in q:
                media = "letter"
            
            return {"tool": "print", "params": {
                "path": path,
                "printer": None,
                "copies": 1,
                "landscape": landscape,
                "duplex": duplex,
                "media": media,
                "quality": None,
                "pages": None,
                "title": None,
                "priority": 50,
                "silent": False,
            }}
    
    # "recent" keyword should route to listdir with mode=recent
    if "recent" in q and result["tool"] == "view":
        return {"tool": "listdir", "params": {"path": ".", "mode": "recent", "count": 10, "show_hidden": False, "depth": None}}
    
    # "disk usage" or "space usage" should route to listdir with mode=du
    if ("disk usage" in q or "space usage" in q or "disk space" in q) and result["tool"] == "sysops":
        return {"tool": "listdir", "params": {"path": ".", "mode": "du", "count": 10, "show_hidden": False, "depth": None}}
    
    # "tree" or "structure" should route to listdir with mode=tree
    if ("tree" in q or "structure" in q) and result["tool"] == "view":
        return {"tool": "listdir", "params": {"path": ".", "mode": "tree", "count": 10, "show_hidden": False, "depth": None}}
    
    # Clean up any extra keys in params
    if "tool" in result.get("params", {}):
        del result["params"]["tool"]
    
    return result


def route_query(query: str, verbose: bool = False) -> dict:
    """
    Route a user query to the appropriate tool using the LLM.
    
    Args:
        query: User's natural language query
        verbose: Print debug info
        
    Returns:
        dict: {"tool": "...", "params": {...}} or {"error": "..."}
    """
    try:
        response = requests.post(
            f"{BASE_URL}/chat/completions",
            headers={
                "Authorization": f"Bearer {API_KEY}",
                "Content-Type": "application/json"
            },
            json={
                "model": MODEL,
                "messages": [
                    {"role": "system", "content": SYSTEM_PROMPT},
                    {"role": "user", "content": query}
                ],
                "temperature": 0.0,
                "max_tokens": 256
            },
            timeout=10
        )
        
        if response.status_code != 200:
            return {"error": f"API error: {response.status_code}"}
        
        result = response.json()
        content = result["choices"][0]["message"]["content"].strip()
        
        if verbose:
            print(f"Query: {query}")
            print(f"Raw response: {content}")
        
        # Parse JSON from response
        # Try to extract JSON from response (handle markdown code blocks)
        if "```json" in content:
            content = content.split("```json")[1].split("```")[0].strip()
        elif "```" in content:
            content = content.split("```")[1].split("```")[0].strip()
        
        parsed = json.loads(content)
        
        # Validate it's a valid tool call
        if "tool" in parsed and "params" in parsed:
            if parsed["tool"] in ["locate", "search", "view", "listdir", "sysops", "print"]:
                # Apply post-processing fixes
                return post_process(query, parsed)
            else:
                return {"error": f"Unknown tool: {parsed['tool']}"}
        elif "error" in parsed:
            return parsed
        else:
            return {"error": "Invalid response format"}
            
    except json.JSONDecodeError as e:
        return {"error": f"Failed to parse JSON: {e}"}
    except Exception as e:
        return {"error": f"Request failed: {e}"}


def test_router():
    """Test the router with sample queries."""
    test_cases = [
        # Core tools
        ("find py files", "locate"),
        ("grep for TODO", "search"),
        ("cat main.py", "view"),
        ("list files", "listdir"),
        ("run ps", "sysops"),
        
        # With path
        ("find js files in src/", "locate"),
        ("grep for error in logs/", "search"),
        
        # No invented args
        ("run df", "sysops"),
        ("run free", "sysops"),
        
        # Explicit args preserved
        ("run ps aux", "sysops"),
        ("run free -h", "sysops"),
        
        # Edge cases
        ("where did I save those .rs files", "locate"),
        ("what is the meaning of life", "error"),
        ("hello", "error"),
        
        # Natural language
        ("show me recent files", "listdir"),
        ("project structure", "listdir"),
        ("disk usage", "listdir"),
        ("memory usage", "sysops"),
    ]
    
    print("=" * 60)
    print("Testing LLM Router")
    print("=" * 60)
    
    passed = 0
    failed = 0
    
    for query, expected in test_cases:
        result = route_query(query, verbose=True)
        
        if "error" in result:
            actual = "error"
        else:
            actual = result["tool"]
        
        status = "✓" if actual == expected else "✗"
        if actual == expected:
            passed += 1
        else:
            failed += 1
        
        print(f"  Expected: {expected}, Got: {actual} {status}")
        print()
    
    print("=" * 60)
    print(f"Results: {passed}/{passed + failed} passed")
    print("=" * 60)
    
    return failed == 0


if __name__ == "__main__":
    import sys
    
    if len(sys.argv) > 1:
        # Single query mode
        query = " ".join(sys.argv[1:])
        result = route_query(query, verbose=True)
        print(json.dumps(result, indent=2))
    else:
        # Test mode
        test_router()
