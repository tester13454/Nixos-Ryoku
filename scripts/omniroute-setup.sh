#!/usr/bin/env bash
# omniroute-setup.sh — interactive provisioning of the OmniRoute gateway
# (modules/ai-repair.nix). Run with sudo, from a terminal:
#
#   sudo ./scripts/omniroute-setup.sh
#
# What it does:
#   1. offers the providers that matter (quick picks), then the full
#      OmniRoute API-key catalog, then the OAuth/local/free ones (those
#      need the dashboard, not an env var), then a custom KEY=VALUE line
#   2. reads each key with `read -s` — keys are never echoed, logged, or
#      written anywhere except the root-only env file
#   3. writes /etc/secrets/omniroute.env (0600 root:root) — the same
#      secret placement every other service uses (docs/ONBOARDING.md)
#   4. restarts the gateway container (its ConditionPathExists gate opens
#      once the file exists) and health-checks the loopback endpoint
#   5. prints how to route the repair agent through the gateway
#
# Provider coverage: the catalog below is OmniRoute's own provider
# registry (300 providers: API-key, OAuth, local, free/no-auth) plus
# opencode's 75+ provider directory. Env var names follow OmniRoute's
# convention (<PROVIDER_ID>_API_KEY, verified in its .env.example);
# where a provider uses a different name (HF_TOKEN, FAL_KEY, AWS_*,
# GITLAB_TOKEN, CLOUDFLARE_API_TOKEN, ...) the real name is listed and
# you can override it at the prompt.
#
# The env file is READ BY THE CONTAINER — the same keys also work
# directly in opencode (they are the providers' standard variables).
set -euo pipefail

ENV_FILE=/etc/secrets/omniroute.env

[ "$(id -u)" -eq 0 ] || { echo "omniroute-setup: run with sudo (writes $ENV_FILE)" >&2; exit 1; }
[ -t 0 ] || { echo "omniroute-setup: interactive only — run from a terminal" >&2; exit 1; }

# id|display name|env var
QUICK_PICKS=(
  'openai|OpenAI|OPENAI_API_KEY|GPT-5.x family'
  'anthropic|Anthropic|ANTHROPIC_API_KEY|Claude - best for hard edits'
  'google|Google|GEMINI_API_KEY|Gemini (GOOGLE_API_KEY also works)'
  'groq|Groq|GROQ_API_KEY|fast open models, free tier'
  'deepseek|DeepSeek|DEEPSEEK_API_KEY|DeepSeek V4 / R1'
  'cerebras|Cerebras|CEREBRAS_API_KEY|Qwen Coder, very fast'
  'nvidia|NVIDIA|NVIDIA_API_KEY|Nemotron - free tier, fast'
  'openrouter|OpenRouter|OPENROUTER_API_KEY|aggregator: every model'
  'mistral|Mistral|MISTRAL_API_KEY|Mistral / Magistral'
  'xai|xAI|XAI_API_KEY|Grok'
  'together|Together AI|TOGETHER_API_KEY|open models + media'
  'fireworks|Fireworks AI|FIREWORKS_API_KEY|open models, cheap'
  'moonshot|Moonshot AI|MOONSHOT_API_KEY|Kimi'
  'minimax|MiniMax|MINIMAX_API_KEY|MiniMax M2'
  'zai|Z.AI|ZAI_API_KEY|GLM'
  'chutes|Chutes|CHUTES_API_KEY|open models, cheap'
  'helicone|Helicone|HELICONE_API_KEY|gateway + observability'
  'baseten|Baseten|BASETEN_API_KEY|hosted inference'
  'edenai|Eden AI|EDENAI_API_KEY|EU gateway'
  'huggingface|Hugging Face|HF_TOKEN|17+ providers, one token'
  'venice-ai|Venice AI|VENICE_API_KEY|uncensored'
  'zenmux|ZenMux|ZENMUX_API_KEY|router'
  'io.net|IO.NET|IONET_API_KEY|17 optimised models'
  'deepinfra|Deep Infra|DEEPINFRA_API_KEY|many models'
  'ollama-cloud|Ollama Cloud|OLLAMA_API_KEY|hosted Ollama'
  'azure|Azure OpenAI|AZURE_API_KEY|also AZURE_RESOURCE_NAME'
  'cloudflare-ai-gateway|Cloudflare AI Gateway|CLOUDFLARE_API_TOKEN|one gateway, many models'
  'cloudflare-workers-ai|Cloudflare Workers AI|CLOUDFLARE_API_KEY|no extra account needed'
  'gitlab|GitLab Duo|GITLAB_TOKEN|experimental'
  'bedrock|Amazon Bedrock|AWS_ACCESS_KEY_ID|also AWS_SECRET_ACCESS_KEY'
  'digitalocean|DigitalOcean|DIGITALOCEAN_ACCESS_TOKEN|inference + routers'
  'vercel-ai-gateway|Vercel AI Gateway|VERCEL_AI_GATEWAY_API_KEY|one key, many models'
  'scaleway|Scaleway|SCALEWAY_API_KEY|EU'
  'ovhcloud-ai-endpoints|OVHcloud AI Endpoints|OVH_API_KEY|EU'
  'stackit|STACKIT|STACKIT_API_KEY|EU'
  'nebius|Nebius Token Factory|NEBIUS_API_KEY|hosted Kimi'
  'aimlapi|AI/ML API|AIMLAPI_API_KEY|many models, cheap'
  'agentrouter|AgentRouter|AGENTROUTER_API_KEY|router'
  'unorouter|UnoRouter|UNOROUTER_API_KEY|router'
  'requesty|Requesty|REQUESTY_API_KEY|router'
  'synthetic|Synthetic|SYNTHETIC_API_KEY|open models'
  'ai21|AI21 Labs|AI21_API_KEY|Jamba'
  'cohere|Cohere|COHERE_API_KEY|Command R'
  'inference|Inference.net|INFERENCE_API_KEY|many models'
  'siliconflow|SiliconFlow|SILICONFLOW_API_KEY|cheap, many models'
  'qwen|Qwen / DashScope|DASHSCOPE_API_KEY|Qwen models'
  'replicate|Replicate|REPLICATE_API_TOKEN|model hosting'
  'stability|Stability AI|STABILITY_API_KEY|images'
  'luma|Luma|LUMA_API_KEY|video'
  'fal|fal.ai|FAL_KEY|media'
  'jina|Jina AI|JINA_AI_API_KEY|embeddings'
)

# The full OmniRoute API-key catalog (id|display|env var).
CATALOG=(
  'oneminai|1min.AI|ONEMINAI_API_KEY'
  '360ai|360 AI|360AI_API_KEY'
  'agnes|Agnes AI|AGNES_API_KEY'
  'agnes-cn|Agnes AI (China)|AGNES_CN_API_KEY'
  'ainative|AINative Studio|AINATIVE_API_KEY'
  'aion|Aion Labs|AION_API_KEY'
  'alibaba-cn|Alibaba (China)|ALIBABA_CN_API_KEY'
  'alibaba|Alibaba Cloud Model Studio|ALIBABA_API_KEY'
  'bailian-coding-plan|Alibaba Token Plan|BAILIAN_CODING_PLAN_API_KEY'
  'ant-ling|Ant Ling / Ring (inclusionAI)|ANT_LING_API_KEY'
  'anyapi|AnyAPI AI|ANYAPI_API_KEY'
  'api-airforce|Api.airforce|API_AIRFORCE_API_KEY'
  'apmix|Apmix|APMIX_API_KEY'
  'arcee-ai|Arcee AI|ARCEE_AI_API_KEY'
  'auriko|Auriko|AURIKO_API_KEY'
  'azure-ai|Azure AI Foundry|AZURE_AI_API_KEY'
  'azure-openai|Azure OpenAI|AZURE_API_KEY'
  'bai|b.ai|BAI_API_KEY'
  'baichuan|Baichuan|BAICHUAN_API_KEY'
  'baidu|Baidu (ERNIE)|BAIDU_API_KEY'
  'qianfan|Baidu Qianfan|QIANFAN_API_KEY'
  'bazaarlink|BazaarLink|BAZAARLINK_API_KEY'
  'beatapi|BeatAPI|BEATAPI_API_KEY'
  'bigmodel|BigModel.cn (Zhipu)|BIGMODEL_API_KEY'
  'black-forest-labs|Black Forest Labs|BLACK_FOREST_LABS_API_KEY'
  'blackbox|Blackbox AI|BLACKBOX_API_KEY'
  'bluesminds|BluesMinds|BLUESMINDS_API_KEY'
  'byteplus|BytePlus ModelArk|BYTEPLUS_API_KEY'
  'bytez|Bytez|BYTEZ_API_KEY'
  'charm-hyper|Charm Hyper|CHARM_HYPER_API_KEY'
  'chat-oripe|Chat Oripe|CHAT_ORIPE_API_KEY'
  'chatanywhere|ChatAnywhere|CHATANYWHERE_API_KEY'
  'cheaperinference|Cheaper Inference|CHEAPERINFERENCE_API_KEY'
  'chenzk|Chenzk API|CHENZK_API_KEY'
  'clarifai|Clarifai|CLARIFAI_API_KEY'
  'cloudcode-one|CloudCode.ONE|CLOUDCODE_ONE_API_KEY'
  'cloudflare-ai|Cloudflare Workers AI|CLOUDFLARE_AI_API_KEY'
  'codestral|Codestral|CODESTRAL_API_KEY'
  'command-code|Command Code|COMMAND_CODE_API_KEY'
  'coze|Coze|COZE_API_KEY'
  'crof|CrofAI|CROF_API_KEY'
  'cursor-api|Cursor API|CURSOR_API_API_KEY'
  'dahl|Dahl|DAHL_API_KEY'
  'daoxe|DaoXE|DAOXE_API_KEY'
  'databricks|Databricks|DATABRICKS_API_KEY'
  'datarobot|DataRobot|DATAROBOT_API_KEY'
  'deepai|DeepAI|DEEPAI_API_KEY'
  'demonroute|Demon Route|DEMONROUTE_API_KEY'
  'dgrid|DGrid|DGRID_API_KEY'
  'dify|Dify|DIFY_API_KEY'
  'dit|DIT.ai|DIT_API_KEY'
  'doubao|Doubao|DOUBAO_API_KEY'
  'dxnt|DXNT / DX Token|DXNT_API_KEY'
  'electronhub|Electron Hub|ELECTRONHUB_API_KEY'
  'empower|Empower|EMPOWER_API_KEY'
  'eurouter|EURouter|EUROUTER_API_KEY'
  'factory|Factory|FACTORY_API_KEY'
  'fal-ai|Fal.ai|FAL_AI_API_KEY'
  'fastrouter|FastRouter|FASTROUTER_API_KEY'
  'featherless-ai|Featherless AI|FEATHERLESS_AI_API_KEY'
  'fenayai|FenayAI|FENAYAI_API_KEY'
  'free-ai|Free.ai|FREE_AI_API_KEY'
  'freeaiapikey|FreeAIAPIKey|FREEAIAPIKEY_API_KEY'
  'freebuff|Freebuff|FREEBUFF_API_KEY'
  'freeinference|FreeInference|FREEINFERENCE_API_KEY'
  'freemodel-dev|FreeModel.dev|FREEMODEL_DEV_API_KEY'
  'freetheai|FreeTheAi|FREETHEAI_API_KEY'
  'friendliai|FriendliAI|FRIENDLIAI_API_KEY'
  'g4f-gemini|g4f.space — Gemini|G4F_GEMINI_API_KEY'
  'g4f-groq|g4f.space — Groq|G4F_GROQ_API_KEY'
  'g4f-nvidia|g4f.space — NVIDIA|G4F_NVIDIA_API_KEY'
  'g4f-ollama|g4f.space — Ollama|G4F_OLLAMA_API_KEY'
  'g4f-pollinations|g4f.space — Pollinations|G4F_POLLINATIONS_API_KEY'
  'galadriel|Galadriel|GALADRIEL_API_KEY'
  'gemini|Gemini (Google AI Studio)|GEMINI_API_KEY'
  'gigachat|GigaChat (Sber)|GIGACHAT_API_KEY'
  'gitlawb-gmi|Gitlawb Opengateway (GMI Cloud)|GITLAWB_GMI_API_KEY'
  'gitlawb|Gitlawb Opengateway (MiMo)|GITLAWB_API_KEY'
  'glm|GLM Coding|GLM_API_KEY'
  'glm-cn|GLM Coding (China)|GLM_CN_API_KEY'
  'glmt|GLM Thinking|GLMT_API_KEY'
  'getgoapi|GoAPI|GETGOAPI_API_KEY'
  'greenpt|GreenPT|GREENPT_API_KEY'
  'haiper|Haiper|HAIPER_API_KEY'
  'helixmind|HelixMind|HELIXMIND_API_KEY'
  'helyxai|Helyx AI|HELYXAI_API_KEY'
  'heroku|Heroku AI|HEROKU_API_KEY'
  'hcnsec|Huancheng Public API|HCNSEC_API_KEY'
  'hyperbolic|Hyperbolic|HYPERBOLIC_API_KEY'
  'watsonx|IBM watsonx.ai Gateway|WATSONX_API_KEY'
  'ideogram|Ideogram|IDEOGRAM_API_KEY'
  'iflytek|iFlytek Spark|IFLYTEK_API_KEY'
  'inception|Inception|INCEPTION_API_KEY'
  'inference-net|Inference.net|INFERENCE_NET_API_KEY'
  'internlm|InternLM (Intern-S1)|INTERNLM_API_KEY'
  'jina-ai|Jina AI (Foundation API)|JINA_AI_API_KEY'
  'jina-reader|Jina Reader (r.jina.ai)|JINA_READER_API_KEY'
  'kenari|Kenari|KENARI_API_KEY'
  'kie|KIE.AI|KIE_API_KEY'
  'kilo-gateway|Kilo Gateway|KILO_GATEWAY_API_KEY'
  'kimi|Kimi (Legacy Moonshot API)|MOONSHOT_API_KEY'
  'kimi-coding-apikey|Kimi Code API Key|KIMI_CODING_APIKEY_API_KEY'
  'lambda-ai|Lambda AI|LAMBDA_AI_API_KEY'
  'laozhang|LaoZhang AI|LAOZHANG_API_KEY'
  'leonardo|Leonardo AI|LEONARDO_API_KEY'
  'liquid|Liquid AI|LIQUID_API_KEY'
  'literouter|LiteRouter|LITEROUTER_API_KEY'
  'llamagate|LlamaGate|LLAMAGATE_API_KEY'
  'llmgateway|LLM Gateway|LLMGATEWAY_API_KEY'
  'llm-kiwi|LLM.Kiwi|LLM_KIWI_API_KEY'
  'llm7|LLM7.io|LLM7_API_KEY'
  'logfare|Logfare|LOGFARE_API_KEY'
  'longcat|LongCat AI|LONGCAT_API_KEY'
  'lyceum|Lyceum|LYCEUM_API_KEY'
  'magnific|Magnific|MAGNIFIC_API_KEY'
  'maritalk|Maritalk|MARITALK_API_KEY'
  'meganova-ai|MegaNova AI|MEGANOVA_AI_API_KEY'
  'meta-llama|Meta Llama API|META_LLAMA_API_KEY'
  'minimax-cn|Minimax (China)|MINIMAX_CN_API_KEY'
  'mixedbread|Mixedbread AI|MIXEDBREAD_API_KEY'
  'mixlayer|Mixlayer|MIXLAYER_API_KEY'
  'mnn-ai|MNN AI|MNN_AI_API_KEY'
  'modal|Modal|MODAL_API_KEY'
  'modelscope|ModelScope|MODELSCOPE_API_KEY'
  'monsterapi|MonsterAPI|MONSTERAPI_API_KEY'
  'morph|Morph|MORPH_API_KEY'
  'naga-ai|Naga AI|NAGA_AI_API_KEY'
  'naga-ac|Naga.ac|NAGA_AC_API_KEY'
  'nan|NaN.Builders|NAN_API_KEY'
  'nanogpt|NanoGPT|NANOGPT_API_KEY'
  'nara|NaraRouter|NARA_API_KEY'
  'clova-studio|Naver CLOVA Studio|CLOVA_STUDIO_API_KEY'
  'navy|NavyAI|NAVY_API_KEY'
  'nlpcloud|NLP Cloud|NLPCLOUD_API_KEY'
  'nomic|Nomic|NOMIC_API_KEY'
  'nous-research|Nous Research|NOUS_RESEARCH_API_KEY'
  'novita|Novita AI|NOVITA_API_KEY'
  'nscale|nScale|NSCALE_API_KEY'
  'nube|Nube.sh|NUBE_API_KEY'
  'oci|OCI Generative AI|OCI_API_KEY'
  'ofoxai|OfoxAI|OFOXAI_API_KEY'
  'openadapter|OpenAdapter|OPENADAPTER_API_KEY'
  'openference-api|Openference API|OPENFERENCE_API_API_KEY'
  'openvecta|OpenVecta|OPENVECTA_API_KEY'
  'opper|Opper|OPPER_API_KEY'
  'orcarouter|OrcaRouter|ORCAROUTER_API_KEY'
  'ovhcloud|OVHcloud AI|OVHCLOUD_API_KEY'
  'perplexity|Perplexity|PERPLEXITY_API_KEY'
  'perplexity-agent|Perplexity Agent|PERPLEXITY_AGENT_API_KEY'
  'piapi|PiAPI|PIAPI_API_KEY'
  'pioneer|Pioneer AI|PIONEER_API_KEY'
  'plamo|PLaMo|PLAMO_API_KEY'
  'poe|Poe|POE_API_KEY'
  'poixe-ai|Poixe AI|POIXE_AI_API_KEY'
  'pollinations|Pollinations AI|POLLINATIONS_API_KEY'
  'poolside|Poolside|POOLSIDE_API_KEY'
  'predibase|Predibase|PREDIBASE_API_KEY'
  'publicai|PublicAI|PUBLICAI_API_KEY'
  'qiniu|Qiniu|QINIU_API_KEY'
  'qwen-cloud|Qwen Cloud|QWEN_CLOUD_API_KEY'
  'qwen-cloud-token-plan|Qwen Cloud Token Plan|QWEN_CLOUD_TOKEN_PLAN_API_KEY'
  'recraft|Recraft|RECRAFT_API_KEY'
  'regolo|Regolo AI|REGOLO_API_KEY'
  'reka|Reka|REKA_API_KEY'
  'routeway|Routeway|ROUTEWAY_API_KEY'
  'runwayml|Runway|RUNWAYML_API_KEY'
  'sambanova|SambaNova|SAMBANOVA_API_KEY'
  'sap|SAP Generative AI Hub|SAP_API_KEY'
  'sarvam|Sarvam AI|SARVAM_API_KEY'
  'sealion|SEA-LION|SEALION_API_KEY'
  'seekai|SeekAi|SEEKAI_API_KEY'
  'segmind|Segmind|SEGMIND_API_KEY'
  'sensenova|SenseNova|SENSENOVA_API_KEY'
  'snowflake|Snowflake Cortex|SNOWFLAKE_API_KEY'
  'sparkdesk|SparkDesk|SPARKDESK_API_KEY'
  'speka|Speka AI|SPEKA_API_KEY'
  'stability-ai|Stability AI|STABILITY_AI_API_KEY'
  'stepfun|StepFun|STEPFUN_API_KEY'
  'sumopod|SumoPod|SUMOPOD_API_KEY'
  'tabitoken|TabiToken|TABITOKEN_API_KEY'
  'tencent|Tencent Hunyuan|TENCENT_API_KEY'
  'thebai|TheB.AI|THEBAI_API_KEY'
  'tinyfish|TinyFish Fetch|TINYFISH_API_KEY'
  'token-kiosk|Token Kiosk|TOKEN_KIOSK_API_KEY'
  'tokenmarket|Token Market|TOKENMARKET_API_KEY'
  'tokenreply|TokenReply|TOKENREPLY_API_KEY'
  'tokenrouter|TokenRouter|TOKENROUTER_API_KEY'
  'topaz|Topaz|TOPAZ_API_KEY'
  'typesafe|TypeSafe AI|TYPESAFE_API_KEY'
  'typhoon|Typhoon|TYPHOON_API_KEY'
  'uc-direct|UC Direct (uncensored.com)|UC_DIRECT_API_KEY'
  'udio|Udio|UDIO_API_KEY'
  'upstage|Upstage|UPSTAGE_API_KEY'
  'v0-vercel|v0 (Vercel)|V0_VERCEL_API_KEY'
  'venice|Venice.ai|VENICE_API_KEY'
  'vertex|Vertex AI|VERTEX_API_KEY'
  'vertex-partner|Vertex AI Partners|VERTEX_PARTNER_API_KEY'
  'void-ai|Void AI|VOID_AI_API_KEY'
  'volcengine|Volcengine|VOLCENGINE_API_KEY'
  'volcengine-agent-plan|Volcengine Ark Agent Plan|VOLCENGINE_AGENT_PLAN_API_KEY'
  'volcengine-coding-plan|Volcengine Ark Coding Plan|VOLCENGINE_CODING_PLAN_API_KEY'
  'voyage-ai|Voyage AI|VOYAGE_AI_API_KEY'
  'wafer|Wafer AI|WAFER_API_KEY'
  'wandb|Weights & Biases Inference|WANDB_API_KEY'
  'writer|Writer|WRITER_API_KEY'
  'x5lab|X5Lab|X5LAB_API_KEY'
  'xiaomi-mimo|Xiaomi MiMo|XIAOMI_MIMO_API_KEY'
  'xiaomi-mimo-token-plan|Xiaomi MiMo Token Plan|XIAOMI_MIMO_TOKEN_PLAN_API_KEY'
  'xkiro|xKiro|XKIRO_API_KEY'
  'y-api|Y-API|Y_API_API_KEY'
  'yi|Yi (01.AI)|YI_API_KEY'
  'yolo-auto|Yolo-Auto|YOLO_AUTO_API_KEY'
  'zerolimitai|ZeroLimitAI|ZEROLIMITAI_API_KEY'
  'zylo-api|Zylo API|ZYLO_API_API_KEY'
)

# Providers that need the dashboard instead of an env var (OAuth, local
# servers, free/no-auth) — listed so nobody wonders where they are.
DASHBOARD_ONLY=(
  'aihorde|AI Horde|noauth'
  'amazon-q|Amazon Q|oauth'
  'antigravity|Antigravity|oauth'
  'agy|Antigravity CLI|oauth'
  'auggie|Augment (Auggie CLI)|noauth'
  'claude|Claude Code|oauth'
  'cline|Cline|oauth'
  'clinepass|ClinePass|oauth'
  'cloudflare-playground|Cloudflare AI Playground|noauth'
  'codebuddy-cn|CodeBuddy CN|oauth'
  'codebuddy-intl|CodeBuddy Intl|oauth'
  'comfyui|ComfyUI|local'
  'cursor|Cursor IDE|oauth'
  'devin-cli|Devin CLI|oauth'
  'devin-cli-agentic|Devin CLI Agentic Bridge|noauth'
  'devin-desktop|Devin Desktop|oauth'
  'docker-model-runner|Docker Model Runner|local'
  'duckduckgo-web|DuckDuckGo AI Chat|noauth'
  'github|GitHub Copilot|oauth'
  'ghe-copilot|GitHub Enterprise Copilot|oauth'
  'gitlab-duo|GitLab Duo|oauth'
  'grok-cli|Grok Build|oauth'
  'kilocode|Kilo Code|oauth'
  'kimi-coding|Kimi Code CLI|oauth'
  'kiro|Kiro AI|oauth'
  'lemonade|Lemonade Server|local'
  'llama-cpp|llama.cpp|local'
  'llamafile|Llamafile|local'
  'lm-studio|LM Studio|local'
  'mlx-gemma|MLX Gemma 26B|local'
  'mlx-qwen|MLX Qwen 3.8 27B|local'
  'muse-code|Muse Code (Meta)|oauth'
  'triton|NVIDIA Triton|local'
  'ollama-local|Ollama|local'
  'oobabooga|oobabooga|local'
  'codex|OpenAI Codex|oauth'
  'codex-app-server|OpenAI Codex (App-Server)|noauth'
  'openference|Openference|oauth'
  'qoder|Qoder|oauth'
  'sdwebui|SD WebUI|local'
  'trae|Trae|oauth'
  'uncloseai|UncloseAI|noauth'
  'veoaifree-web|Veo AI Free|noauth'
  'vllm|vLLM|local'
  'workbuddy|WorkBuddy|oauth'
  'xai-oauth|xAI OAuth (Grok)|oauth'
  'xinference|XInference|local'
  'zcode|ZCode (GLM Coding Plan)|noauth'
  'zed-hosted|Zed Hosted Models|oauth'
  'zed|Zed IDE|oauth'
)

# ---------------------------------------------------------------- helpers

say() { echo "omniroute-setup: $*" >&2; }

lookup() { # <id> -> "name|env"
  local id="$1" row
  for row in "${QUICK_PICKS[@]}" "${CATALOG[@]}"; do
    case "$row" in
      "$id|"*) echo "$row" | cut -d'|' -f2,3; return 0 ;;
    esac
  done
  return 1
}

# ---------------------------------------------------------------- menu

echo
echo "================ OmniRoute gateway setup ================"
echo
echo "STEP 1 — quick picks (the ones worth having; * = free tier)"
echo
i=1
for row in "${QUICK_PICKS[@]}"; do
  IFS='|' read -r id nm ev note <<<"$row"
  printf '  %2d) %-24s %-28s %s\n' "$i" "$nm" "$ev" "$note"
  i=$((i + 1))
done
echo
echo "STEP 2 — the full OmniRoute API-key catalog (${#CATALOG[@]} providers)"
echo "         (list below; pick numbers, or type an id, or a search term)"
echo
# numbering continues from the quick picks: one global number space
i=$(( ${#QUICK_PICKS[@]} + 1 ))
for row in "${CATALOG[@]}"; do
  IFS='|' read -r id nm ev <<<"$row"
  printf '  %3d) %-26s %-30s\n' "$i" "$nm" "$ev"
  i=$((i + 1))
done
echo
echo "STEP 3 — providers that need the DASHBOARD instead of an env var"
echo "         (OAuth sign-ins, local servers, free/no-auth) —"
echo "         add them later at http://127.0.0.1:20128 (Providers -> Add)"
echo
i=1
for row in "${DASHBOARD_ONLY[@]}"; do
  IFS='|' read -r id nm kind <<<"$row"
  printf '  %3d) %-28s [%s]\n' "$i" "$nm" "$kind"
  i=$((i + 1))
done
echo

if [ -f "$ENV_FILE" ]; then
  echo "existing $ENV_FILE contains:"
  grep -oE '^[A-Z_]+=' "$ENV_FILE" | sed 's/=$//;s/^/  /' || true
  read -r -p "replace it? [y/N] " ow
  case "${ow:-}" in y|Y|yes|YES) ;; *) echo "keeping the existing file — nothing to do."; exit 0 ;; esac
fi

read -r -p "STEP 4 — pick providers (quick-pick numbers, catalog numbers, ids; comma-separated): " selection

tmp="$(mktemp)"
chmod 600 "$tmp"
{
  echo "# OmniRoute upstream provider keys — provisioned by scripts/omniroute-setup.sh"
  echo "# $(date -u '+%Y-%m-%d %H:%M UTC')"
} > "$tmp"

count=0
for n in ${selection//,/ }; do
  [ -n "$n" ] || continue
  # a number: quick picks first, then the catalog
  id="" ev="" nm=""
  if [[ "$n" =~ ^[0-9]+$ ]]; then
    idx=$((n))
    if [ "$idx" -ge 1 ] && [ "$idx" -le "${#QUICK_PICKS[@]}" ]; then
      IFS='|' read -r id nm ev _ <<<"${QUICK_PICKS[$((idx - 1))]}"
    else
      # catalog numbers continue after the quick picks (same numbering the
      # menu printed)
      cidx=$((idx - ${#QUICK_PICKS[@]}))
      if [ "$cidx" -ge 1 ] && [ "$cidx" -le "${#CATALOG[@]}" ]; then
        IFS='|' read -r id nm ev <<<"${CATALOG[$((cidx - 1))]}"
      else
        say "no provider with number $n — skipping"
        continue
      fi
    fi
  else
    # an id, or a search term matching a name
    if ! row="$(lookup "$n")"; then
      match="$(for r in "${QUICK_PICKS[@]}" "${CATALOG[@]}"; do
               case "$r" in *"${n}"*) echo "$r" ;; esac
             done | head -1)"
      if [ -z "$match" ]; then
        say "no provider matches '$n' — skipping"
        continue
      fi
      row="$match"
    fi
    IFS='|' read -r nm ev <<<"$row"
    id="$n"
  fi
  [ -n "$ev" ] || continue
  read -r -s -p "  API key for $nm [$ev]: " key
  echo >&2
  if [ -z "$key" ]; then
    say "  empty — skipping $nm"
    continue
  fi
  read -r -p "  env var name [$ev]: " var
  [ -n "$var" ] || var="$ev"
  if grep -q "^$var=" "$tmp" 2>/dev/null; then
    say "  $var already set — replacing the earlier value"
    sed -i "/^$var=/d" "$tmp"
  fi
  printf '%s=%s\n' "$var" "$key" >> "$tmp"
  count=$((count + 1))
done

# anything the menu does not cover
read -r -p "STEP 5 — add a custom KEY=VALUE line (blank to skip): " custom
if [ -n "${custom:-}" ]; then
  case "$custom" in
    *=*) printf '%s\n' "$custom" >> "$tmp"; count=$((count + 1)) ;;
    *) say "not a KEY=VALUE line — skipping" ;;
  esac
fi

if [ "$count" -eq 0 ]; then
  say "no keys given — aborting, nothing written"
  rm -f "$tmp"
  exit 1
fi

install -d -m 0750 "$(dirname "$ENV_FILE")"
mv "$tmp" "$ENV_FILE"
chmod 600 "$ENV_FILE"
echo
echo "wrote $count key(s) to $ENV_FILE (0600 root:root)"

echo "==> restarting the gateway (its env-file condition is now satisfied)"
systemctl reset-failed podman-omniroute.service 2>/dev/null || true
systemctl restart podman-omniroute.service
sleep 5
if systemctl is-active --quiet podman-omniroute.service; then
  echo "    container active"
else
  echo "    container NOT active — status:" >&2
  systemctl status podman-omniroute.service --no-pager >&2 || true
  journalctl -u podman-omniroute.service -n 20 --no-pager >&2 || true
  exit 1
fi

echo "==> health-checking the loopback endpoint"
if curl -sf -m 8 http://127.0.0.1:20128/v1/models >/dev/null 2>&1; then
  echo "    endpoint healthy (models listing responds)"
else
  echo "    /v1/models did not respond yet — the gateway may still be booting;" >&2
  echo "    re-check in a minute: curl -s http://127.0.0.1:20128/v1/models" >&2
fi

cat <<'EOF'

Done. To route the repair agent through the gateway, set
  NIXIFIED_REPAIR_MODEL=omniroute/<model-id>
(e.g. in hosts/<name>.nix via the module env, or per run:
 NIXIFIED_REPAIR_MODEL=omniroute/auto nixified update)

List the models the gateway currently serves:
  curl -s http://127.0.0.1:20128/v1/models | jq -r '.data[].id' | head -40

OAuth / local / free providers are added in the dashboard:
  http://127.0.0.1:20128  (Providers -> Add Provider)

See docs/REPAIR.md for the safety model.
EOF
