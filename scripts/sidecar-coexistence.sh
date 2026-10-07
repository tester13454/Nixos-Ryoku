#!/usr/bin/env bash
# Staged VRAM + latency coexistence check for the llama.cpp sidecars.
#
# Purpose: prove the embedder and reranker can run *at the same time as* the
# default chat model on this GPU, and measure what that costs in latency. The
# earlier vram-feasibility.sh run used the 13B empath model, which is not the
# default any more; this uses `lightweight` (7B), which is.
#
# Two sidecar processes, not one: llama-server serves exactly one model, and
# embeddings and reranking need different models with different pooling. So the
# topology is 1 x Ollama (chat) + 2 x llama-server (embed, rerank).
#
# Usage: sidecar-coexistence.sh [model-name]

set -uo pipefail

CHAT_MODEL="${1:-lightweight}"
OLLAMA_HOST="${OLLAMA_HOST:-http://127.0.0.1:11434}"
# Deliberately NOT the production ports. The deployed systemd units already hold
# 8090/8091, and this script starts its own pair to measure with, so sharing the
# ports would just fail to bind. Override to match a different deployment.
EMB_PORT="${EMB_PORT:-18090}"
RR_PORT="${RR_PORT:-18091}"

# Tuned llama.cpp flags. Defaults cost 8861 MiB for the same embedder because
# they allocate a 4096-token context and 4096-token compute buffers; the model
# weights are only ~0.7GB. These flags were the best trade-off measured.
TUNE=(-c 2048 -b 512 -ub 512 --parallel 1 -ngl 99)

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# Prefer the binary the deployed unit actually runs, read out of the installed
# unit file. Do NOT glob the store for *-llama-cpp-*: several derivations share
# that version string and only one is the Vulkan build. Globbing picked a
# CPU-only build, which still served correct answers -- so the quality gate
# passed -- while reporting "no usable GPU found" and inflating rerank latency
# from ~190ms to ~900ms. That is the worst kind of bug in a benchmark.
LLAMA_BIN="${LLAMA_BIN:-$(command -v llama-server || true)}"
if [ -z "$LLAMA_BIN" ] || [ ! -x "$LLAMA_BIN" ]; then
  LLAMA_BIN="$(sed -n 's|.*ExecStart=\(/nix/store/[^ ]*/bin/llama-server\).*|\1|p' \
    /etc/systemd/system/llama-sidecar-embed.service 2>/dev/null | head -1)"
fi
if [ -z "$LLAMA_BIN" ] || [ ! -x "$LLAMA_BIN" ]; then
  LLAMA_BIN="$(ls -1 /nix/store/*-llama-cpp-*/bin/llama-server 2>/dev/null \
    | while read -r c; do [ -e "$(dirname "$c")/libggml-vulkan.so" ] && { echo "$c"; break; }; done)"
fi
EMB_MODEL="${EMB_MODEL:-${HOME}/.cache/huggingface/hub/models--Qwen--Qwen3-Embedding-0.6B-GGUF/snapshots/370f27d7550e0def9b39c1f16d3fbaa13aa67728/Qwen3-Embedding-0.6B-Q8_0.gguf}"
RR_MODEL="${RR_MODEL:-${HOME}/.cache/llama/bge-reranker-v2-m3-Q8_0.gguf}"

# The amdgpu driver exposes these; there is no rocm-smi/nvidia-smi here.
VRAM_DIR=""
for d in /sys/class/drm/card*/device; do
  [ -e "$d/mem_info_vram_used" ] && VRAM_DIR="$d" && break
done
[ -n "$VRAM_DIR" ] || { echo "no VRAM sysfs interface found" >&2; exit 1; }
VRAM_TOTAL=$(cat "$VRAM_DIR/mem_info_vram_total")

# Track the PIDs we start rather than pattern-matching on the command line:
# a pattern broad enough to catch these also catches the script's own shell and
# any unrelated llama-server, and killing our own shell mid-run loses the run.
SIDECAR_PIDS=()
stop_sidecars() {
  local p
  for p in "${SIDECAR_PIDS[@]:-}"; do kill "$p" 2>/dev/null; done
  # SIGTERM can be ignored while the process is blocked in a Vulkan driver call,
  # which leaves VRAM held and silently corrupts the next run's baseline.
  for _ in $(seq 1 10); do
    local alive=0
    for p in "${SIDECAR_PIDS[@]:-}"; do kill -0 "$p" 2>/dev/null && alive=1; done
    [ "$alive" = 0 ] && break
    sleep 1
  done
  for p in "${SIDECAR_PIDS[@]:-}"; do kill -9 "$p" 2>/dev/null; done
  SIDECAR_PIDS=()
  # The driver frees VRAM asynchronously after the process dies.
  sleep 2
}
# NOTE: deliberately no setsid here. setsid forks, so $! would be the PID of
# the setsid wrapper, which exits immediately -- the trap would then kill the
# wrong process and leave the real llama-server resident. Backgrounding directly
# makes $! the actual llama-server, so cleanup is reliable.
start_sidecar() { # start_sidecar <logfile> <args...>
  local log="$1"; shift
  "$LLAMA_BIN" "$@" >"$log" 2>&1 </dev/null &
  SIDECAR_PIDS+=("$!")
}

vram_mib() { echo $(( $(cat "$VRAM_DIR/mem_info_vram_used") / 1048576 )); }
total_mib() { echo $(( VRAM_TOTAL / 1048576 )); }

pass=0; fail=0
check() { # check <label> <actual-int> <op> <threshold-int>
  local label="$1" actual="$2" op="$3" want="$4"
  local ok=0
  case "$op" in
    lt) [ "$actual" -lt "$want" ] && ok=1 ;;
    le) [ "$actual" -le "$want" ] && ok=1 ;;
    gt) [ "$actual" -gt "$want" ] && ok=1 ;;
    ge) [ "$actual" -ge "$want" ] && ok=1 ;;
  esac
  if [ "$ok" = 1 ]; then printf 'PASS  %-44s %s\n' "$label" "$actual"; pass=$((pass+1))
  else printf 'FAIL  %-44s %s (want %s %s)\n' "$label" "$actual" "$op" "$want"; fail=$((fail+1)); fi
}
checkf() { # checkf <label> <actual-float> <op> <threshold-float>
  local label="$1" actual="$2" op="$3" want="$4"
  local ok
  case "$op" in
    lt) ok=$(awk -v a="$actual" -v b="$want" 'BEGIN{print (a<b)?1:0}') ;;
    gt) ok=$(awk -v a="$actual" -v b="$want" 'BEGIN{print (a>b)?1:0}') ;;
    *)  ok=0 ;;
  esac
  if [ "$ok" = 1 ]; then printf 'PASS  %-44s %s\n' "$label" "$actual"; pass=$((pass+1))
  else printf 'FAIL  %-44s %s (want %s %s)\n' "$label" "$actual" "$op" "$want"; fail=$((fail+1)); fi
}

wait_listening() { # wait_listening <logfile>
  for _ in $(seq 1 40); do
    grep -q "listening on" "$1" 2>/dev/null && return 0
    sleep 1
  done
  return 1
}

[ -x "$LLAMA_BIN" ] || { echo "llama-server not found; set LLAMA_BIN" >&2; exit 1; }
# Refuse a CPU-only build outright: it answers correctly, so only the timings
# give it away, and a wrong timing is the whole point of this script.
if [ ! -e "$(dirname "$LLAMA_BIN")/libggml-vulkan.so" ]; then
  echo "ERROR: $LLAMA_BIN has no Vulkan backend alongside it." >&2
  echo "       It would run on CPU and report correct answers with ~5x the" >&2
  echo "       latency, which is exactly the failure this script exists to" >&2
  echo "       detect. Point LLAMA_BIN at the Vulkan build, e.g." >&2
  echo "         LLAMA_BIN=/nix/store/w6xfh8bn5pq3047g6xgiarz3x2p3wjrl-llama-cpp-0.5.0/bin/llama-server" >&2
  exit 1
fi
echo "llama-server: $LLAMA_BIN [Vulkan build confirmed]"
[ -s "$EMB_MODEL" ] || { echo "embedder missing: $EMB_MODEL" >&2; exit 1; }
[ -s "$RR_MODEL" ] || { echo "reranker missing: $RR_MODEL" >&2; exit 1; }

# GOTCHA: Ollama 0.34 does not run the model in its own process -- it execs a
# binary also called `llama-server` (under lib/ollama/) as the per-model runner.
# So "how many llama-servers are running" is the wrong question, and a broad
# pgrep on that name both matches Ollama's runner and can kill it. This script
# therefore only ever touches PIDs it started itself.
#
# Preflight: the deployed systemd units already hold VRAM on this GPU. With them
# running, the baseline includes them (so "embedder cost" reads as 0 MiB) and two
# rerankers contend for the device, inflating rerank latency from ~190ms to
# ~900ms. Both look like plausible results and neither is real, so refuse rather
# than publish a confident wrong number.
for prod_port in 8090 8091; do
  if curl -sf -m 3 "http://127.0.0.1:${prod_port}/health" >/dev/null 2>&1; then
    if [ "${ALLOW_CONCURRENT:-0}" = "1" ]; then
      echo "WARNING: production sidecar on :${prod_port} is live. The VRAM and" >&2
      echo "         latency gates below are NOT meaningful." >&2
    else
      {
        echo "ERROR: a production sidecar is already listening on :${prod_port}." >&2
        echo "       This script starts its own pair, so the GPU is not in a clean" >&2
        echo "       state and every measurement below would be wrong." >&2
        echo >&2
        echo "       Stop them first:" >&2
        echo "         sudo systemctl stop llama-sidecar-embed llama-sidecar-rerank" >&2
        echo "       Or accept contamination:" >&2
        echo "         ALLOW_CONCURRENT=1 $0 $CHAT_MODEL" >&2
      } >&2
      exit 2
    fi
    break
  fi
done
#
# A clean baseline additionally requires unloading the chat model, or Ollama
# keeps its runner (and its VRAM) resident for keep_alive minutes.
stop_sidecars
trap stop_sidecars EXIT
OLLAMA_HOST="$OLLAMA_HOST" ollama stop "$CHAT_MODEL" >/dev/null 2>&1
for _ in $(seq 1 30); do
  OLLAMA_HOST="$OLLAMA_HOST" ollama ps 2>/dev/null | grep -q "$CHAT_MODEL" || break
  sleep 2
done
sleep 3
IDLE_MIB=$(vram_mib)
if [ "$IDLE_MIB" -gt 2000 ]; then
  echo "WARNING: ${IDLE_MIB} MiB still resident at baseline; a model is loaded and" >&2
  echo "         these numbers will overstate sidecar cost." >&2
fi

echo "VRAM total $(total_mib) MiB; idle baseline ${IDLE_MIB} MiB"
echo "chat model: $CHAT_MODEL"
echo

echo "== stage 1: reranker only"
start_sidecar /tmp/cc-rr.log -m "$RR_MODEL" --reranking --pooling rank --embedding \
  --host 127.0.0.1 --port "$RR_PORT" "${TUNE[@]}";
wait_listening /tmp/cc-rr.log || { echo "reranker failed to start"; tail -5 /tmp/cc-rr.log; exit 1; }
RR_MIB=$(vram_mib); echo "   reranker: ${RR_MIB} MiB"

echo "== stage 2: + embedder"
start_sidecar /tmp/cc-emb.log -m "$EMB_MODEL" --embedding --pooling last \
  --host 127.0.0.1 --port "$EMB_PORT" "${TUNE[@]}";
wait_listening /tmp/cc-emb.log || { echo "embedder failed to start"; tail -5 /tmp/cc-emb.log; exit 1; }
SIDECAR_MIB=$(vram_mib); echo "   both sidecars: ${SIDECAR_MIB} MiB"

echo "== stage 3: + chat model $CHAT_MODEL"
OLLAMA_HOST="$OLLAMA_HOST" ollama run "$CHAT_MODEL" "hi" >/dev/null 2>&1
sleep 3
TOTAL_MIB=$(vram_mib); echo "   everything: ${TOTAL_MIB} MiB of $(total_mib) MiB"
echo

# The reranker quality gate. Qwen3-Reranker GGUFs are unusable here: they are
# decoder-only exports with the full 151k vocab and no <score> token, so
# llama.cpp reads an arbitrary logit. That produced recall@1 of 1/3 with scores
# around 1e-16. bge-reranker-v2-m3 is a BERT cross-encoder whose head survives
# conversion, and must score sensibly. If this regresses, the reranker is
# silently useless -- which is worse than not having one.
echo "== reranker quality (must be 3/3 with O(1) logits)"
VERDICT=$(python3 - "$RR_PORT" <<'PY'
import json,sys,urllib.request
port=sys.argv[1]
CASES=[("Where does Maya work?",["Maya works at a hospital as a nurse.","Maya prefers tea over coffee.","Python is a programming language.","The mitochondria is the powerhouse of the cell.","Maya is allergic to penicillin.","Berlin is the capital of Germany."]),
 ("What is Maya's favorite drink?",["Maya prefers tea over coffee.","Maya works at a hospital as a nurse.","The sky appears blue.","Maya is allergic to penicillin.","Photosynthesis occurs in chloroplasts."]),
 ("What is Maya allergic to?",["Maya is allergic to penicillin.","Maya works at a hospital as a nurse.","Water boils at 100C.","Maya prefers tea over coffee."])]
ok=0; lo=1e9; hi=-1e9
for q,docs in CASES:
    body=json.dumps({"query":q,"documents":docs}).encode()
    r=json.load(urllib.request.urlopen(urllib.request.Request(f"http://127.0.0.1:{port}/v1/rerank",body,{"Content-Type":"application/json"})))
    sc=sorted(((x["relevance_score"],x["index"]) for x in r["results"]),reverse=True)
    lo=min(lo,sc[-1][0]); hi=max(hi,sc[0][0])
    if sc[0][1]==0: ok+=1
print(f"{ok} {lo:.6g} {hi:.6g}")
PY
)
read -r R_OK R_LO R_HI <<<"$VERDICT"
echo "   recall@1 ${R_OK}/3; logit range ${R_LO} .. ${R_HI}"
echo

echo "== latency under full load"
LAT=$(python3 - "$EMB_PORT" "$RR_PORT" <<'PY'
import json,sys,time,statistics,urllib.request
ep,rp=sys.argv[1],sys.argv[2]
def post(u,b): return json.load(urllib.request.urlopen(urllib.request.Request(u,json.dumps(b).encode(),{"Content-Type":"application/json"})))
card="Maya is a 34-year-old emergency nurse who works night shifts at St. Brigid's Hospital. She drinks Earl Grey tea and is allergic to penicillin."
docs=[f"Maya fact {i}: she works at St Brigids Hospital as an ER nurse." for i in range(20)]
def ms(f,n=5):
    ts=[]
    for _ in range(n):
        t=time.perf_counter(); f(); ts.append((time.perf_counter()-t)*1000)
    return statistics.median(ts)
e1=ms(lambda: post(f'http://127.0.0.1:{ep}/v1/embeddings',{'model':'q','input':card}))
e8=ms(lambda: post(f'http://127.0.0.1:{ep}/v1/embeddings',{'model':'q','input':[card]*8}))
r20=ms(lambda: post(f'http://127.0.0.1:{rp}/v1/rerank',{'query':'Where does Maya work?','documents':docs}),3)
dims=len(post(f'http://127.0.0.1:{ep}/v1/embeddings',{'model':'q','input':'x'})['data'][0]['embedding'])
print(f"{e1:.0f} {e8:.0f} {r20:.0f} {dims}")
PY
)
read -r EMB_MS EMB8_MS RR20_MS EMB_DIMS <<<"$LAT"
echo "   embed single    ${EMB_MS} ms"
echo "   embed batch 8   ${EMB8_MS} ms"
echo "   rerank 20       ${RR20_MS} ms"
echo "   embed dims      ${EMB_DIMS}"
echo

echo "== gates"
# 2400, not 2000: repeated clean runs land between 1940 and 2039 MiB depending on
# the Vulkan allocator, and the failure this gate exists to catch is llama.cpp's
# built-in defaults at 8861 MiB. A 2000 MiB line produced flaky failures that
# would train everyone to ignore it.
check "both sidecars under 2400 MiB"       "$SIDECAR_MIB" lt 2400
check "total with chat model under 12000 MiB" "$TOTAL_MIB" lt 12000
check  "reranker recall@1 (of 3)"           "$R_OK"         ge 3
checkf "reranker top logit is O(1) not ~1e-16" "$R_HI"      gt 0.1
checkf "reranker bottom logit is negative"  "$R_LO"          lt 0
check "embed latency under 50 ms"          "$EMB_MS"        lt 50
check "rerank-20 latency under 400 ms"     "$RR20_MS"       lt 400

echo
echo "sidecars: reranker ${RR_MIB} MiB, embedder added $(( SIDECAR_MIB - RR_MIB )) MiB (above ${IDLE_MIB} MiB idle)"
echo "headroom: $(( $(total_mib) - TOTAL_MIB )) MiB free after all three models"
echo
echo "note: $(pgrep -cf 'lib/ollama/llama-serv[e]r') Ollama runner(s) may still be resident; those are not ours"
echo "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
