# delta-local — the local truth-first study assistant

`my.features.deltaLocal = true` installs the **delta-local** browser
extension: a study assistant whose *correct* answers are read from the
platform's own payload inside your tab, never from a model and never from a
third-party server.

The extension's source of truth is its own checkout; this flake vendors the
built bundle in `pkgs/delta-local/extension/` and keeps it in sync with
`pkgs/delta-local/sync.sh`.

## What it does

- **DeltaMath** — the truth comes from the live student API the app itself
  uses:
  - `GET /api/student/problemByAssignment/{taId}?sk={customSkillId}&last_edit={ts}&toggleObfuscation=true`
    with the session's bearer token (the legacy
    `POST /new3/scripts/get_problems_by_assignment.php` endpoint is **gone** —
    it answers 404).
  - The correct answer is in `problem.answers` (for multiple choice these are
    0-based indexes into `problem.choices`), the worked solution in
    `problem.lines`, and the student's own record in `problem.log_data`.
    A correct `log_data` entry is the answer for a problem solved first try.
  - The platform only releases the answer once the problem instance is
    **finished** (solved, attempts exhausted, or given up). For a fresh
    problem there is no answer to read, so the card offers an explicit
    two-click **reveal** that sends the platform's own give-up request
    (`POST /api/student/check_answer` with `submitted.stuck`) and shows what
    the platform returns. Reveal marks the problem incorrect on DeltaMath and
    never happens on its own.
  - The card's **fetch** button performs the same GET the app performs, and a
    result is only applied when it belongs to the problem on screen.
  - The UI configuration blob (`problem.data`) is decrypted in-tab with
    CryptoJS (vendored in the extension, because the site's CSP blocks the
    CDN).
- **Khan Academy / Edpuzzle / Wayground** — their clients ship the answers in
  their own payloads; the extension reads them from the page session.
- **One card, honest timer** — the HUD and the tabbed panel are a single
  floating card (the `⌄` toggle opens the panels inside it), and the timer
  only runs while a real problem is open. On the assignment list the card says
  "waiting for a problem" instead of inventing a question number.
- **The brain** (the local model) is **optional** and may only:
  1. label complexity (tiny model),
  2. write a realistic **wrong** answer for a planned miss,
  3. teach, through the HUD's **Learn** button, grounded in the local truth.

  It is never allowed to produce the correct answer; a "wrong" answer that
  matches the truth is rejected before it reaches the HUD. Without a model the
  local algorithms take over: the wrong answer comes from the error-class
  algorithm, the Learn explanation is assembled from the platform's own worked
  solution lines, the complexity label comes from the feature score, and the
  timing engine is local in any case.
- **The solver** (v0.5, `my.features.deltaLocalSolver`) is the second truth
  tier: DeltaMath withholds the answer for an unfinished problem, so the
  extension computes it with **exact local math** — never a model:
  - a loopback-only SymPy user service (`pkgs.delta-local-solver`, port
    20130 by default; assertions guard the Ollama port 11434)
    solves fractions, complex numbers, equations, systems, radicals and
    polynomials exactly, with an embedded BigInt exact-rational fallback
    in the bundle that keeps plain arithmetic working even with the
    service stopped;
  - problems may be **converted** into whatever solves exactly (e.g.
    decimals evaluated numerically and rationalized back — only where the
    true answer is guaranteed rational); conversions are remembered per
    skill and tried first next time;
  - a **trust flywheel** compares every computed answer against the
    platform's own released answer when the instance finishes: matches
    show as `solver ✓ n`, and a skill that disagrees twice is banned from
    tier-2 display (one mismatch is allowed for format quirks);
  - all `dlocal_*` storage keys are namespaced per signed-in user, so
    calibration, residuals, trust and conversion memory never mix across
    accounts on one browser profile.

## Configuration

```nix
my.features.deltaLocal = true;         # the extension
my.features.deltaLocalSolver = true;   # the loopback SymPy solver service

my.deltaLocal.brain = {
  provider = "ollama";                  # ollama | custom
  baseUrl = "http://127.0.0.1:11434/v1"; # the local Ollama daemon
  reasonerModel = "gemma4:e4b";         # wrong answers + Learn
  classifierModel = "gemma4:e2b";       # complexity label only
};

my.deltaLocal.solver = {
  enable = true;                        # or just the feature toggle above
  port = 20130;                         # loopback only
};
```

The provider `ollama` points at the local Ollama daemon; `custom` points at
any other OpenAI-compatible endpoint via `baseUrl`. The brain defaults are
baked into the packaged bundle, so a freshly installed extension already
points at the right endpoint. The user can override anything in the
extension's **Brain** tab (stored in localStorage only).

The brain configuration is optional polish: the extension never demands an
API key, and it works with no model at all. If the endpoint answers `401`, it
is simply reported as unreachable.

## What lands where

| Path | What |
|---|---|
| `~/.local/share/delta-local/extension/` | the unpacked extension |
| `~/.config/delta-local/brain.json` | the brain configuration (machine-readable) |
| `delta-local` (PATH) | the CLI |
| `delta-local-solver` (PATH) | the solver server binary (python + sympy) |
| `systemd --user start delta-local-solver` | the solver service (auto with the feature toggle) |

```sh
delta-local path     # where the unpacked extension lives
delta-local pack     # zip it for distribution
delta-local brain    # probe the local model endpoint
delta-local solver   # run the SymPy solver in the foreground (Ctrl-C stops)
delta-local launch   # start the browser with the extension loaded
```

## Windows

The extension, the solver server and the model endpoint are platform-neutral:
the extension is plain Chromium (MV3), the solver is plain Python 3 (SymPy),
and the brain is Ollama on loopback. **Only this flake is Linux-specific**
(the systemd user service, the baked defaults, the `delta-local` CLI).

On Windows the checkout carries the equivalent in `windows/`:

```powershell
powershell -ExecutionPolicy Bypass -File .\windows\delta-local.ps1 setup
# chrome://extensions -> Developer mode -> Load unpacked -> extension\
.\windows\delta-local.ps1 solver      # the loopback exact-math engine
.\windows\solver-service.ps1 install  # start it at logon, no console window
```

The full guide (install, verification, troubleshooting) lives in the
checkout: `docs/WINDOWS.md`.

## The bundled brain (v0.7.9) — no separate inference stack needed

The solver can own the model itself. With

```nix
my.deltaLocal.solver.brain = {
  enable = true;
  model = "${config.ryoku.host.homeDirectory}/AI/models/saluki/Underdog-Saluki-27B-1.0-IQ2-mix.gguf";
  # port = 20131; ctxSize = 8192; gpuLayers = 999; tools = true;
  # llamaCpp = pkgs.llama-cpp-vulkan;
};
```

the `delta-local-solver` user service also spawns `llama-server` with that
GGUF (loopback port 20131) and answers the extension's `/proxy/ollama*`
requests itself — no ollama service, no `myInference` stack. The model can
call the solver's own exact SymPy engine through the `math_solve` tool (the
proxy executes the calls in-process), and the same tool is exposed at
`POST /mcp` (`tools/list`, `tools/call`) for any MCP client. Per role the
proxy picks the mode: the classifier runs with thinking disabled and no
tools, the reasoner keeps its native mode with the tool.

Benchmark (2026-11-05, full table in the checkout's `docs/BENCH-BRAIN.md`):
saluki 27B IQ2 reaches 9/10 exact answers through the tool (gemma4:e4b
managed 5-6/10 without it) and gives clean labels/wrong answers in
reasoning-off mode at ~1 s median — it is the recommended bundled model on
this machine. Thinking-only models (glm-5.3, kimi-k3, r1 distills) cannot
disable reasoning and are the wrong pick here.

## Privacy

- No account, no upload of session data, no fingerprinting.
- The extension talks to the platform only through your own browsing session.
- The brain is a **local** endpoint (loopback) and is optional; nothing leaves
  the machine.
- The solver binds **127.0.0.1 only** and does exact math with sympy — no
  model, no network; its `doCheck` runs the 19-case offline oracle suite
  inside the Nix build.
- The optional School Cheats storage-key bridge (off by default, in the
  extension's Brain tab) is the one path that talks to a third-party server —
  and it is the same trade the official extension makes.
