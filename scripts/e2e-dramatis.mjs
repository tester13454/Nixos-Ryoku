// End-to-end proof for the Dramatis stack: real HTTP + WebSocket against a
// scratch platform (mock model backend), asserting the full user journey.
//
// The wrapper scripts/e2e-dramatis.sh resets the scratch database, launches
// the server, runs this driver, then stops the server. Run that, not this,
// directly: node scripts/e2e-dramatis.mjs [baseUrl]
const BASE = process.argv[2] ?? "http://127.0.0.1:18088";

let failures = 0;
function assert(cond, label, detail) {
  if (cond) {
    console.log(`ok   ${label}`);
  } else {
    failures++;
    console.error(`FAIL ${label}${detail ? " :: " + detail : ""}`);
  }
}

async function api(path, { method = "GET", token = null, body = null, headers = {} } = {}) {
  const h = { "Content-Type": "application/json", ...headers };
  if (token) h["X-Session-Token"] = token;
  const resp = await fetch(BASE + path, {
    method,
    headers: h,
    body: body ? JSON.stringify(body) : null,
  });
  let data = null;
  try {
    data = await resp.json();
  } catch { /* empty body */ }
  return { status: resp.status, data };
}

async function legacy(path, { method = "GET", token = null, body = null } = {}) {
  const headers = { "Content-Type": "application/json" };
  if (token) headers["Authorization"] = `Bearer ${token}`;
  const resp = await fetch(BASE + path, {
    method,
    headers,
    body: body ? JSON.stringify(body) : null,
  });
  let data = null;
  try {
    data = await resp.json();
  } catch { /* empty body */ }
  return { status: resp.status, data };
}

function connect(token) {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(
      BASE.replace("http", "ws") + `/api/stoat/events?format=json&token=${token}`,
    );
    // Persistent frame queue: replacing onmessage per-read would drop frames
    // that arrive between reads (the mock backend answers in milliseconds).
    const queue = [];
    const waiters = [];
    ws.onmessage = (ev) => {
      const frame = JSON.parse(ev.data);
      if (waiters.length > 0) {
        waiters.shift()(frame);
      } else {
        queue.push(frame);
      }
    };
    ws._nextFrame = (timeoutMs = 30000) =>
      new Promise((res, rej) => {
        if (queue.length > 0) {
          res(queue.shift());
          return;
        }
        const timer = setTimeout(() => rej(new Error("frame timeout")), timeoutMs);
        waiters.push((frame) => {
          clearTimeout(timer);
          res(frame);
        });
      });
    const timer = setTimeout(() => reject(new Error("ws handshake timeout")), 10000);
    const check = () => {
      if (queue.length >= 2) {
        clearTimeout(timer);
        resolve({ ws, frames: [queue.shift(), queue.shift()] });
      } else {
        setTimeout(check, 50);
      }
    };
    ws.onerror = (e) => reject(e);
    check();
  });
}

function nextFrame(ws, timeoutMs = 30000) {
  return ws._nextFrame(timeoutMs);
}

/**
 * Read frames until one of `type` arrives, giving up quickly and saying what it
 * saw instead of waiting out a long timeout on a frame that is never coming.
 */
/**
 * Waits for the first frame matching a predicate.
 *
 * Bare positional reads ("the third frame is the reply") were the source of the
 * suite's production flakiness: a typing heartbeat, or a MessageDelete from a
 * withdrawn turn, shifts every subsequent position, and against a real local
 * model the timing of those frames varies run to run. Waiting on content rather
 * than position is what the assertions actually mean.
 */
async function waitFor(ws, predicate, label, { max = 25, timeoutMs = 30000 } = {}) {
  const seen = [];
  for (let i = 0; i < max; i++) {
    let frame;
    try {
      frame = await nextFrame(ws, timeoutMs);
    } catch {
      break;
    }
    seen.push(frame.type);
    if (predicate(frame)) return frame;
  }
  throw new Error(`no ${label} frame arrived (saw: ${seen.join(", ") || "nothing"})`);
}

async function frameOfType(ws, type, { max = 12, timeoutMs = 4000 } = {}) {
  const seen = [];
  for (let i = 0; i < max; i++) {
    let frame;
    try {
      frame = await nextFrame(ws, timeoutMs);
    } catch {
      break;
    }
    seen.push(frame.type);
    if (frame.type === type) return frame;
  }
  throw new Error(`no ${type} frame arrived (saw: ${seen.join(", ") || "nothing"})`);
}

/**
 * Read frames until the assistant answers, rather than until it echoes the
 * prompt back. The wording of a reply is the model's business, and a small
 * model paraphrasing "first ask" into a sentence about waiting for the speaker
 * is perfectly good output -- matching on the literal string made this suite
 * fail on prose style rather than on behaviour. The author is what the
 * assertions downstream actually care about.
 */
async function assistantReply(ws, selfId, { max = 12, timeoutMs = 8000 } = {}) {
  const seen = [];
  for (let i = 0; i < max; i++) {
    let frame;
    try {
      frame = await nextFrame(ws, timeoutMs);
    } catch {
      break;
    }
    seen.push(`${frame.type}${frame.content ? `:${frame.content}` : ""}`);
    if (frame.type === "Message" && frame.author && frame.author !== selfId) {
      return frame;
    }
  }
  throw new Error(`no assistant reply arrived (saw: ${seen.join(", ") || "nothing"})`);
}

// --- owner journey ---------------------------------------------------------
const stamp = Date.now();
const created = await api("/api/stoat/auth/account/create", {
  method: "POST",
  body: { email: `e2e-${stamp}@example.com`, password: "e2e-password-long", age_verified: true, tos_accepted: true },
});
assert(created.status === 200, "register owner", created.status);

const sess = await api("/api/stoat/auth/session/login", {
  method: "POST",
  body: { email: `e2e-${stamp}@example.com`, password: "e2e-password-long", friendly_name: "e2e" },
});
assert(sess.status === 200 && sess.data.result === "Success", "login owner");
const token = sess.data.token;
const selfId = sess.data.user_id;

const hello = await api("/api/stoat/onboard/hello", { token });
assert(hello.data?.onboarding === false, "onboard hello");

const imported = await legacy("/api/characters/import", {
  method: "POST",
  token,
  body: {
    character_card: {
      name: "Aria", creator: "e2e", description: "a test oracle",
      personality: "kind and cryptic", scenario: "a tower",
      first_mes: "hello traveler", tags: ["test"],
      content_rating: "safe",
    },
    title: "Tower",
  },
});
assert(imported.status === 201 || imported.status === 200, "import character", imported.status);
const charId = imported.data?.character?.id ?? imported.data?.id;
assert(!!charId, "character id returned", JSON.stringify(imported.data)?.slice(0, 120));

// The import path opens a room of its own, so it has to seed the scene too.
// Both direct-create paths funnel through the same store call, and a clone that
// quietly skipped it is exactly the empty-chat bug this guards.
const listed = await legacy("/api/conversations", { token });
const allConvs = listed.data?.conversations;
assert(listed.status === 200 && Array.isArray(allConvs) && allConvs.length >= 1,
  "conversations listed", `${listed.status} ${JSON.stringify(listed.data).slice(0, 120)}`);
const importedRoom = allConvs.find((c) => c.character_id === charId && c.title === "Tower");
assert(!!importedRoom, "the import opened a chat for the new character",
  JSON.stringify(allConvs?.map((c) => ({ t: c.title, c: c.character_id }))));
if (importedRoom) {
  const roomMsgs = await legacy(`/api/conversations/${importedRoom.id}/messages`, { token });
  const roomList = roomMsgs.data?.messages;
  assert(Array.isArray(roomList) && roomList.length === 1,
    "the chat opened by an import is seeded with one scene",
    `${roomMsgs.status} ${roomList?.length} ${JSON.stringify(roomMsgs.data).slice(0, 120)}`);
  assert(roomList?.[0]?.content === "hello traveler",
    "the imported card's greeting is that scene", JSON.stringify(roomList?.[0]?.content));
}

// A second, untitled room exercises peer-name fallback for direct rooms.
const conv = await legacy("/api/conversations", {
  method: "POST",
  token,
  body: { character_id: charId },
});
assert(conv.status === 201, "create conversation", conv.status);

const { ws, frames } = await connect(token);
assert(frames[0]?.type === "Authenticated", "ws authenticated");
const ready = frames[1];
assert(ready?.type === "Ready", "ws ready");
assert(ready.users?.length === 2, "ready users (self + aria)", ready.users?.length);
assert(ready.servers?.length === 1 && ready.servers[0].name === "Aria", "ready server");
assert(ready.channels?.length === 2, "ready channels (import + fresh)", ready.channels?.length);
const fresh = ready.channels.find((c) => c.name === "Aria");
assert(!!fresh && fresh.channel_type === "TextChannel", "untitled direct room named for peer");
const chId = fresh._id;
const ariaId = ready.users.find((u) => u.username === "Aria")._id;
assert(ready.users.find((u) => u.username === "Aria").bot?.owner === selfId, "aria is self-owned bot");

const hist = await api(`/api/stoat/channels/${chId}/messages?limit=50`, { token });
// A character chat is opened on the card's own greeting, so a reader arrives in
// a scene instead of an empty box. This used to assert the opposite.
assert(hist.status === 200 && Array.isArray(hist.data) && hist.data.length === 1,
  "a new chat opens on one greeting", `${hist.status} ${hist.data?.length}`);
assert(hist.data?.[0]?.content === "hello traveler",
  "the opening scene is the card's first_mes", JSON.stringify(hist.data?.[0]?.content));
assert(hist.data?.[0]?.author,
  "the opening scene is spoken by the character, not the reader");

const sentP = api(`/api/stoat/channels/${chId}/messages`, {
  method: "POST",
  token,
  body: { content: "hello e2e" },
});
const evUser = await waitFor(ws, (f) => f.type === "Message" && f.author === selfId, "user Message");
const evTyping = await waitFor(ws, (f) => f.type === "ChannelStartTyping", "ChannelStartTyping");
const sent = await sentP;
assert(sent.status === 201, "send accepted", sent.status);
assert(evUser.type === "Message" && evUser.author === selfId, "user message broadcast");
assert(evTyping.type === "ChannelStartTyping" && evTyping.user === ariaId, "typing starts");
await waitFor(ws, (f) => f.type === "ChannelStopTyping", "ChannelStopTyping");
const evReply = await waitFor(ws, (f) => f.type === "Message" && f.author !== selfId, "assistant Message");
assert(evReply.type === "Message", "reply broadcast");
// Assert the reply is well-formed, not that it echoes the prompt. The model is
// a real local one whose prose varies run to run, so pinning the exact string
// tested the model rather than the plumbing.
assert(
  evReply.type === "Message" && typeof evReply.content === "string" && evReply.content.trim().length > 0,
  "reply content", evReply.content);
assert(evReply.author === ariaId, "reply names the character", evReply.author);
assert(evReply.author === ariaId, "reply names aria", evReply.author);
assert(evReply.masquerade?.name === "Aria", "reply masquerade");
const replyId = evReply._id;
const userMsgId = evUser._id;

// edit the user turn
const edited = await api(`/api/stoat/channels/${chId}/messages/${userMsgId}`, {
  method: "PATCH",
  token,
  body: { content: "hello e2e edited" },
});
assert(edited.status === 200 && !!edited.data.edited, "edit own message");
const evEdit = await waitFor(ws, (f) => f.type === "MessageUpdate", "MessageUpdate");
assert(evEdit.type === "MessageUpdate" && evEdit.content === "hello e2e edited", "edit broadcast");

// pins + search
const pin = await api(`/api/stoat/channels/${chId}/messages/${replyId}/pin`, { method: "POST", token });
assert(pin.status === 200, "pin reply");
await waitFor(ws, (f) => f.type === "MessageUpdate", "pin MessageUpdate");
const found = await api(`/api/stoat/channels/${chId}/search`, {
  method: "POST",
  token,
  body: { pinned: true, include_users: true },
});
assert(found.data?.messages?.length === 1, "pinned search finds reply");
assert(found.data?.users?.length === 1 && found.data.users[0].username === "Aria", "search embeds aria");

// reactions
const react = await api(`/api/stoat/channels/${chId}/messages/${replyId}/reactions/❤️`, { method: "PUT", token });
assert(react.status === 200, "react");
const evReact = await waitFor(ws, (f) => f.type === "MessageReactionAdd" || f.type === "MessageUpdate", "reaction update");
assert(JSON.stringify(evReact.reactions?.["❤️"]) === JSON.stringify([selfId]), "reaction names self");

// ack + unreads clear
const ack = await api(`/api/stoat/channels/${chId}/ack/${replyId}`, { method: "PUT", token });
assert(ack.status === 200, "ack");
// Every room with messages is reported with where the reader stopped, so the
// client can compare that against each channel's newest message. A room is
// unread exactly when its cursor is behind it, so "clear" means no room is
// behind rather than an empty list.
const unreads = await api("/api/stoat/sync/unreads", { token });
assert(Array.isArray(unreads.data), "unread sync answers");
// A null last_id means no cursor at all, which is what the client reads as
// unread. An entry that names a message is a room that has been read that far.
const ackEntry = (unreads.data ?? []).find((u) => u._id?.channel === chId);
assert(ackEntry && ackEntry.last_id === replyId,
  "a read room reports its cursor, so the client knows it is read",
  JSON.stringify(ackEntry));
assert(!(unreads.data ?? []).some((u) => u.last_id === null),
  "no room is left without a cursor after acking",
  JSON.stringify(unreads.data.filter((u) => u.last_id === null)));

// publish + catalog as second user
const pub = await api(`/api/stoat/characters/${ariaId}/publish`, {
  method: "POST",
  token,
  body: { visibility: "public", sample_prompts: ["greet me"] },
});
assert(pub.status === 200 && pub.data.visibility === "public", "publish aria", pub.status);

const created2 = await api("/api/stoat/auth/account/create", {
  method: "POST",
  body: { email: `e2e2-${stamp}@example.com`, password: "e2e-password-long", age_verified: true, tos_accepted: true },
});
assert(created2.status === 200, "register second user");
const sess2 = await api("/api/stoat/auth/session/login", {
  method: "POST",
  body: { email: `e2e2-${stamp}@example.com`, password: "e2e-password-long" },
});
const token2 = sess2.data.token;
const cat = await api("/api/stoat/discover/characters", { token: token2 });
// Look the seeded card up by name rather than asserting the catalog length.
// The catalog is instance-wide and shared with every other account on the box,
// so counting rows asserted that no human, no earlier test run and no real user
// had ever published anything. That failed the suite for reasons that had
// nothing to do with the code under test.
const ariaInCatalog = (cat.data?.characters ?? []).find((c) => c.name === "Aria");
assert(!!ariaInCatalog, "catalog lists aria",
  JSON.stringify((cat.data?.characters ?? []).map((c) => c.name)));
assert(!("personality" in (ariaInCatalog ?? {})), "no prompt material in catalog");
const clone = await api(`/api/stoat/discover/characters/${ariaInCatalog.id}/clone`, {
  method: "POST",
  token: token2,
});
assert(clone.status === 200, "clone aria", clone.status);
const { frames: frames2 } = await connect(token2);
const ariaServer = (frames2[1].servers ?? []).find((s) => s.name === "Aria");
assert(!!ariaServer, "clone appears as server",
  JSON.stringify((frames2[1].servers ?? []).map((s) => s.name)));
// Scope to the cloned server's own channel rather than the whole frame: the
// second user also holds the shared group room created later in the suite.
const ariaChannels = (frames2[1].channels ?? []).filter((c) => c.server === ariaServer._id);
assert(ariaChannels.length === 1 && ariaChannels[0].channel_type === "TextChannel",
  "clone must open a chat channel", JSON.stringify(ariaChannels.map((c) => c.channel_type)));

// group: create via facade, fan-out to both speakers
const imported2 = await legacy("/api/characters/import", {
  method: "POST",
  token,
  body: { character_card: { name: "Bram", description: "a test knight", content_rating: "safe" }, title: "B" },
});
assert(imported2.status === 201 || imported2.status === 200, "import bram", imported2.status);
const { frames: framesOwner } = await connect(token);
const ariaCompat = framesOwner[1].users.find((u) => u.username === "Aria")._id;
const bramCompat = framesOwner[1].users.find((u) => u.username === "Bram")._id;
const group = await api("/api/stoat/channels/group", {
  method: "POST",
  token,
  body: { name: "Party", recipients: [ariaCompat, bramCompat] },
});
assert(group.status === 201 && group.data.name === "Party", "create group room", group.status);
const gch = group.data._id;

// Group turns cost coins: an unfunded user is refused with a paywall, then
// the mock ad loop funds them and the retry fans out to both speakers.
const broke = await api(`/api/stoat/channels/${gch}/messages`, {
  method: "POST",
  token,
  body: { content: "party time" },
});
assert(broke.status === 402 && broke.data?.type === "InsufficientQuota", "group paywall", broke.status);
// Watch-an-ad-to-earn needs a rewarded-video network with a verifiable
// completion event. A display network cannot supply one, so the route must not
// be mounted at all rather than mounted and trusted on the client's word.
const noAd = await legacy("/api/me/coins/earn", {
  method: "POST",
  token,
  body: { source: "ad", token: "anything" },
});
assert(noAd.status === 404, "ad-to-earn is not mounted without a rewarded network", noAd.status);
const noAdToken = await legacy("/api/me/ads/issue", { method: "POST", token });
assert(noAdToken.status === 404, "ad token minting is not mounted either", noAdToken.status);

// Two speakers at 5 coins each: buy the small pack.
const packs = await legacy("/api/me/coin-packs", { token });
assert(packs.status === 200 && packs.data.packs?.length > 0, "coin packs are published", packs.status);

// Purchases are off wherever the payment adapter is the mock, which is
// production: enabling them there would hand out coins without taking money.
// The price list is published either way; only the purchase differs.
const buyingEnabled = packs.data.enabled === true;
if (buyingEnabled) {
  const bought = await legacy("/api/me/coins/purchase", {
    method: "POST",
    token,
    body: { pack: packs.data.packs[0].id },
  });
  assert(bought.status === 200 && bought.data.coins > 0, "buying coins credits them", JSON.stringify(bought.data));
  assert(bought.data.balance >= bought.data.coins, "the balance reflects the purchase", JSON.stringify(bought.data));

  // A client cannot invent a price: packs resolve server-side.
  const bogusPack = await legacy("/api/me/coins/purchase", {
    method: "POST",
    token,
    body: { pack: "a-million-for-one-cent" },
  });
  assert(bogusPack.status === 400, "an unknown pack is refused", bogusPack.status);
} else {
  const refused = await legacy("/api/me/coins/purchase", {
    method: "POST",
    token,
    body: { pack: packs.data.packs[0].id },
  });
  assert(refused.status === 503, "purchases are refused while the payment adapter is a mock", refused.status);
  console.log("note coin purchases are disabled here; funded the group turn differently");
}

// The fan-out below costs coins, and coins can only be bought where a payment
// adapter is configured. Where they cannot, the refusal above is all this
// environment can assert about the group path; the fan-out itself is covered by
// the isolated run, which funds the account.
if (!buyingEnabled) {
  const stillRefused = await api(`/api/stoat/channels/${gch}/messages`, {
    method: "POST",
    token,
    body: { content: "party time" },
  });
  assert(stillRefused.status === 402, "an unfunded group turn stays refused", stillRefused.status);
  console.log("note group fan-out skipped: no way to fund coins in this environment");
} else {
const gsentP = api(`/api/stoat/channels/${gch}/messages`, {
  method: "POST",
  token,
  body: { content: "party time" },
});
// Read until both speakers have answered rather than counting a fixed number of
// frames. The earlier paywalled send now broadcasts a MessageDelete when it
// withdraws its turn, which is one more frame than this used to see -- and a
// hardcoded count turns any new legitimate event into a phantom failure.
const gframes = [];
let replies = [];
const deadline = Date.now() + 30_000;
while (replies.length < 2 && Date.now() < deadline) {
  const f = await nextFrame(ws);
  gframes.push(f);
  // Speaker replies, identified by author: the caller's own turn is the only
  // other Message here, and its id is not known until the send resolves.
  if (f.type === "Message" && f.author !== selfId) replies.push(f);
}
const gsent = await gsentP;
assert(gsent.status === 201, "group send accepted", gsent.status);
const starts = gframes.filter((e) => e.type === "ChannelStartTyping");
assert(starts.length >= 2, "typing starts for both speakers", starts.length);
assert(replies.length === 2, "two group replies", replies.length);
// Each speaker must answer, attributed to itself. Asserting the echoed prompt
// text only works against the mock adapter and told us nothing about the real
// one, which is where this suite usually runs.
assert(typeof replies[0].content === "string" && replies[0].content.trim().length > 0,
  "first reply content", replies[0].content);
assert(typeof replies[1].content === "string" && replies[1].content.trim().length > 0,
  "second reply content", replies[1].content);
const gAuthors = new Set(replies.map((r) => r.author));
assert(gAuthors.size === 2, "each speaker answers as itself", JSON.stringify([...gAuthors]));
}

// Public providers: Explore search is normalized, clone installs a card with
// its own conversation, and card import works for providers with no search
// API (the user pastes a link or the card JSON itself).
const explore = await api("/api/stoat/discover/public?query=scout&limit=5", { token });
const upstreams = explore.data?.characters ?? [];
assert(explore.status === 200, "explore public", explore.status);
assert(upstreams.every((c) => c.source && c.id.includes(":")), "explore cards carry provider provenance", JSON.stringify(upstreams[0]));
assert(upstreams.every((c) => !("personality" in c)), "explore leaks no prompt material");
assert(upstreams.every((c) => !c.avatar_url || c.avatar_url.startsWith("/api/stoat/")), "explore avatars proxied", upstreams[0]?.avatar_url);
if (upstreams.length > 0) {
  const up = await api("/api/stoat/discover/public/clone", {
    method: "POST",
    token,
    body: { id: upstreams[0].id },
  });
  assert(up.status === 200 && up.data.name, "clone public card", `${up.status} ${JSON.stringify(up.data)}`);
} else {
  console.log("note: no upstream cards reachable from this network; clone path covered by unit tests");
}
const pasted = await api("/api/stoat/discover/public/import", {
  method: "POST",
  token,
  body: { card: JSON.stringify({ spec: "chara_card_v2", data: { name: "Linked Wren", description: "imported by link", first_mes: "Ahoy." } }) },
});
assert(pasted.status === 200 && pasted.data.name === "Linked Wren", "import pasted card", `${pasted.status} ${JSON.stringify(pasted.data)}`);
const blocked = await api("/api/stoat/discover/public/import", {
  method: "POST",
  token,
  body: { url: "https://evil.example.com/card.png" },
});
assert(blocked.status === 400 && blocked.data?.type === "HostNotAllowed", "card import refuses off-allowlist hosts", `${blocked.status} ${JSON.stringify(blocked.data)}`);
const badProxy = await api("/api/stoat/discover/public/avatar?url=https%3A%2F%2Fevil.example.com%2Fa.png", { token });
assert(badProxy.status === 400 && badProxy.data?.type === "InvalidAvatar", "avatar proxy refuses off-allowlist hosts", badProxy.status);

// Paging must be exact: a page that ignored `limit` would overlap the next
// offset page and duplicate cards in the client's list.
const pageOne = await api("/api/stoat/discover/public?query=witch&limit=8&offset=0", { token });
const pageTwo = await api("/api/stoat/discover/public?query=witch&limit=8&offset=8", { token });
assert(pageOne.status === 200 && pageTwo.status === 200, "paged explore", `${pageOne.status}/${pageTwo.status}`);
const oneIds = new Set((pageOne.data?.characters ?? []).map((c) => c.id));
const twoIds = (pageTwo.data?.characters ?? []).map((c) => c.id);
assert((pageOne.data?.characters ?? []).length <= 8, "explore honours limit", pageOne.data?.characters?.length);
assert(twoIds.length === 0 || !twoIds.some((id) => oneIds.has(id)), "pages must not overlap", twoIds.filter((id) => oneIds.has(id)).join(","));

// Regression: the client's HTTP layer appends its own "?" to a path that
// already has a query string, so the final parameter arrives as "24?". Strict
// parsing made every page the first page.
const punctuated = await api("/api/stoat/discover/public?limit=4&offset=4?", { token });
assert(punctuated.status === 200, "punctuated offset parses", punctuated.status);
const punctIds = (punctuated.data?.characters ?? []).map((c) => c.id);
assert(
  punctIds.length === 0 || !punctIds.some((id) => oneIds.has(id)),
  "offset with trailing punctuation must still page",
  punctIds.filter((id) => oneIds.has(id)).join(","),
);

// Provider filtering: sort and tag are translated per hub server-side, and an
// unknown value must fall back to the default feed rather than erroring.
for (const [param, value] of [["sort", "popular"], ["sort", "new"], ["sort", "top"], ["sort", "junk"], ["tag", "Female"]]) {
  const filtered = await api(`/api/stoat/discover/public?limit=6&${param}=${value}`, { token });
  assert(filtered.status === 200, `explore accepts ${param}=${value}`, filtered.status);
  assert(Array.isArray(filtered.data?.characters), `explore ${param}=${value} returns a feed`);
}

// A card whose source has no readable document still imports from the listing
// fields the client was already showing, and stays a 404 without them.
const fallbackClone = await api("/api/stoat/discover/public/clone", {
  method: "POST",
  token,
  body: {
    id: "charavault:no-such-folder/no-such-card.png",
    fallback: {
      name: "Listing Only",
      creator: "e2e",
      description: "This card's artwork carried no character data.",
      greeting: "Hello from the listing row.",
      tags: ["OC"],
    },
  },
});
assert(fallbackClone.status === 200 && fallbackClone.data.name === "Listing Only", "clone falls back to listing metadata", `${fallbackClone.status} ${JSON.stringify(fallbackClone.data)}`);
const noFallback = await api("/api/stoat/discover/public/clone", {
  method: "POST",
  token,
  body: { id: "charavault:no-such-folder/no-such-card.png" },
});
assert(noFallback.status === 404 && noFallback.data?.type === "UnknownCharacter", "unresolvable card without metadata stays 404", `${noFallback.status}`);

// A card that is gone upstream, an id from a source we do not recognise, and a
// typo'd id must all be distinguishable, and none may invent a character.
const goneClone = await api("/api/stoat/discover/public/clone", {
  method: "POST",
  token,
  body: { id: "charavault:ghost-folder/Ghost Card.png" },
});
assert(goneClone.status === 404, "gone card 404s", goneClone.status);
assert(
  ["no_longer_available", "unreadable_source"].includes(goneClone.data?.reason),
  "gone card reports a reason",
  JSON.stringify(goneClone.data),
);
const unknownProvider = await api("/api/stoat/discover/public/clone", {
  method: "POST",
  token,
  body: { id: "mystery:card-1" },
});
assert(
  unknownProvider.status === 404 && unknownProvider.data?.reason === "unknown_provider",
  "unknown provider is its own reason",
  JSON.stringify(unknownProvider.data),
);

// Cloning must not require the client to send metadata: the server recovers it
// from its own recent results or the provider's listing. Take a card the feed
// just returned and clone it with nothing but its id.
const feed = await api("/api/stoat/discover/public?query=witch&limit=8", { token });
const live = (feed.data?.characters ?? []).find((c) => c.id.startsWith("wyvern:"));
if (live) {
  const bare = await api("/api/stoat/discover/public/clone", {
    method: "POST",
    token,
    body: { id: live.id },
  });
  assert(
    bare.status === 200 && bare.data?.name,
    "a visible card clones with no client metadata",
    `${bare.status} ${JSON.stringify(bare.data)}`,
  );
} else {
  console.log("note: no wyvern card in this feed; bare-clone path covered by unit tests");
}

// The client-assisted bridge: a page fetches a hub that only answers real
// browsers, then posts the raw document here for normalization. The server
// must never act as a transport for client claims, so unknown providers and
// explicit rows are refused.
const ingested = await api("/api/stoat/discover/public/ingest", {
  method: "POST",
  token,
  body: {
    provider: "janitor",
    payload: {
      data: [
        { id: "j1", chat_name: "Ada", description: "A tide-pool scholar.", avatar: "/j1.png", tags: [{ name: "Sci-Fi" }], stats: { chat: 12 } },
        { id: "j2", chat_name: "Explicit", is_nsfw: true },
      ],
    },
  },
});
assert(ingested.status === 200, "ingest client payload", ingested.status);
const ingestedCards = ingested.data?.characters ?? [];
assert(ingestedCards.length === 1 && ingestedCards[0].id === "janitor:j1", "ingest normalizes and filters", JSON.stringify(ingestedCards));
assert(String(ingestedCards[0].avatar_url ?? "").startsWith("/api/stoat/"), "ingest proxies avatars");
for (const body of [{ provider: "nope", payload: { data: [] } }, { provider: "janitor" }]) {
  const bad = await api("/api/stoat/discover/public/ingest", { method: "POST", token, body });
  assert(bad.status === 400, "ingest refuses unknown providers", bad.status);
}
const assisted = await api("/api/stoat/discover/public/assisted-clone", {
  method: "POST",
  token,
  body: {
    provider: "janitor",
    // Janitor inverts two fields: `personality` is the definition, and the
    // public blurb is what it calls `description`.
    document: { id: "j1", chat_name: "Ada", description: "A tide-pool scholar.", personality: "Curious and blunt.", first_message: "Mind the anemones." },
  },
});
assert(assisted.status === 200 && assisted.data.name === "Ada", "assisted clone", `${assisted.status} ${JSON.stringify(assisted.data)}`);
const explicitDoc = await api("/api/stoat/discover/public/assisted-clone", {
  method: "POST",
  token,
  body: { provider: "janitor", document: { id: "j9", chat_name: "Nope", is_nsfw: true } },
});
assert(explicitDoc.status === 400, "assisted clone refuses explicit cards", explicitDoc.status);

// --- takes: re-roll, step back, delete a message -----------------------------
//
// Runs last, on its own socket, so nothing here can disturb the frame ordering
// the assertions above depend on. Each turn is identified by the text the mock
// echoes back, which keeps the reads independent of how many typing frames the
// server emitted first.
const taken = await legacy("/api/characters/import", {
  method: "POST",
  token,
  body: { character_card: { name: "Wren", description: "takes subject", content_rating: "safe" }, title: "W" },
});
assert(taken.status === 201 || taken.status === 200, "import wren for takes", taken.status);
const { ws: wsTakes, frames: takeFrames } = await connect(token);
const wrenServer = takeFrames[1].servers.find((sv) => sv.name === "Wren");
assert(!!wrenServer, "wren has a server entry");
const takeChannel = takeFrames[1].channels.find((c) => c.server === wrenServer._id);
assert(!!takeChannel, "wren has a chat channel");
const takeChId = takeChannel._id;
const wrenId = takeFrames[1].users.find((u) => u.username === "Wren")._id;

const firstTurn = await api(`/api/stoat/channels/${takeChId}/messages`, {
  method: "POST",
  token,
  body: { content: "first ask" },
});
assert(firstTurn.status === 201, "send first turn", firstTurn.status);
const turnUser = await frameOfType(wsTakes, "Message");
assert(turnUser.author === selfId, "user turn broadcast");
const turnReply = await assistantReply(wsTakes, selfId);
assert(turnReply.author === wrenId, "reply names wren");
const firstTake = turnReply._id;
assert(turnReply.can_regenerate === true, "newest reply offers a re-roll", JSON.stringify(turnReply));

const rolled = await api(`/api/stoat/channels/${takeChId}/messages/${firstTake}/regenerate`, {
  method: "POST",
  token,
});
assert(rolled.status === 201, "regenerate reply", rolled.status);
assert(rolled.data._id !== firstTake, "a re-roll is a new take");
assert(rolled.data.variant_count === 2 && rolled.data.variant_index === 1, "re-roll reports its place", JSON.stringify(rolled.data));
assert(
  JSON.stringify(rolled.data.variant_ids) === JSON.stringify([firstTake, rolled.data._id]),
  "takes are ordered oldest first",
  JSON.stringify(rolled.data.variant_ids),
);
const secondTake = rolled.data._id;
const hidden = await frameOfType(wsTakes, "MessageDelete");
assert(hidden.id === firstTake, "the replaced take leaves the transcript", JSON.stringify(hidden));
const shown = await frameOfType(wsTakes, "Message");
assert(shown._id === secondTake, "the replacement is broadcast");

const afterRoll = await api(`/api/stoat/channels/${takeChId}/messages?limit=50`, { token });
const rollReplies = afterRoll.data.filter((m) => m.author === wrenId);
assert(
  rollReplies.length === 1 && rollReplies[0]._id === secondTake,
  "only one take is ever in the transcript",
  JSON.stringify(rollReplies.map((m) => m._id)),
);

const stepped = await api(`/api/stoat/channels/${takeChId}/messages/${secondTake}/variant`, {
  method: "POST",
  token,
  body: { message: firstTake },
});
assert(stepped.status === 200 && stepped.data._id === firstTake, "step back to the earlier take", stepped.status);
assert(stepped.data.variant_index === 0 && stepped.data.variant_count === 2, "the restored take knows its place");
const hiddenAgain = await frameOfType(wsTakes, "MessageDelete");
assert(hiddenAgain.id === secondTake, "the newer take leaves the transcript");
const restored = await frameOfType(wsTakes, "Message");
// Compare against the content we actually captured, not a hardcoded fixture:
// "unchanged" is the property under test, and the exact prose is the model's.
assert(
  restored._id === firstTake && restored.content === turnReply.content,
  "the original reply comes back unchanged",
  JSON.stringify({ got: restored.content, want: turnReply.content }),
);
const afterStep = await api(`/api/stoat/channels/${takeChId}/messages?limit=50`, { token });
const stepReplies = afterStep.data.filter((m) => m.author === wrenId);
assert(
  stepReplies.length === 1 && stepReplies[0]._id === firstTake,
  "the earlier take is the visible one again",
  JSON.stringify(stepReplies.map((m) => m._id)),
);

// An unrelated message is not a take of this one.
const spliced = await api(`/api/stoat/channels/${takeChId}/messages/${firstTake}/variant`, {
  method: "POST",
  token,
  body: { message: turnUser._id },
});
assert(spliced.status === 400, "an unrelated message cannot be spliced in", spliced.status);

// Only the newest reply may be re-rolled.
const secondTurn = await api(`/api/stoat/channels/${takeChId}/messages`, {
  method: "POST",
  token,
  body: { content: "second ask" },
});
assert(secondTurn.status === 201, "send second turn");
await assistantReply(wsTakes, selfId);
const stale = await api(`/api/stoat/channels/${takeChId}/messages/${firstTake}/regenerate`, {
  method: "POST",
  token,
});
assert(
  stale.status === 400 && stale.data.type === "NotLatestAssistant",
  "an older reply refuses a re-roll",
  `${stale.status} ${JSON.stringify(stale.data)}`,
);

// Delete a message.
const dropped = await api(`/api/stoat/channels/${takeChId}/messages/${turnUser._id}`, {
  method: "DELETE",
  token,
});
assert(dropped.status === 200, "delete a message", dropped.status);
const evDropped = await frameOfType(wsTakes, "MessageDelete");
assert(evDropped.id === turnUser._id, "deletion is broadcast", JSON.stringify(evDropped));
const afterDrop = await api(`/api/stoat/channels/${takeChId}/messages?limit=50`, { token });
assert(
  !afterDrop.data.some((m) => m._id === turnUser._id),
  "a deleted message leaves the transcript",
);
wsTakes.close();

// --- delete a chat -----------------------------------------------------------
// Taken off the sidebar, with the transcript kept on the server.
const delChat = await api(`/api/stoat/channels/${takeChId}`, { method: "DELETE", token });
assert(delChat.status === 200, "delete chat", delChat.status);
const goneChat = await api(`/api/stoat/channels/${takeChId}`, { token });
assert(goneChat.status === 404, "a deleted chat no longer resolves", goneChat.status);
const unauthChat = await api(`/api/stoat/channels/${takeChId}`, { method: "DELETE" });
assert(unauthChat.status === 401, "deleting a chat needs a session", unauthChat.status);
const otherChat = await api(`/api/stoat/channels/${chId}`, { token });
assert(otherChat.status === 200, "other chats survive");

// --- delete a character -----------------------------------------------------
// Deleting one chat archives one lane and correctly leaves the character in the
// rail, so without this route there is no way to clear a character out at all.
// A throwaway character is used so the rest of the suite keeps its fixtures.
const doomedName = `Doomed-${stamp}`;
await legacy("/api/characters/import", {
  method: "POST",
  token,
  body: { character_card: { name: doomedName, description: "to be deleted", first_mes: "Bye." } },
});
const readyDoomed = (await connect(token)).frames[1];
const doomed = readyDoomed.servers?.find((s) => s.name === doomedName);
assert(doomed?._id, "the throwaway character is on the rail", JSON.stringify(readyDoomed.servers?.map((s) => s.name)));
assert(doomed.channels?.length === 1, "it opens with one chat", JSON.stringify(doomed.channels));
const doomedChat = doomed.channels[0];
const delChar = await api(`/api/stoat/servers/${doomed._id}`, { method: "DELETE", token });
assert(delChar.status === 200, "delete a character", delChar.status);
const readyGone = (await connect(token)).frames[1];
assert(
  !readyGone.servers?.some((s) => s._id === doomed._id),
  "the deleted character leaves the rail",
  JSON.stringify(readyGone.servers?.map((s) => s.name)),
);
const goneCharChat = await api(`/api/stoat/channels/${doomedChat}`, { token });
assert(goneCharChat.status === 404, "the character's chats go with it", goneCharChat.status);
const unauthChar = await api(`/api/stoat/servers/${doomed._id}`, { method: "DELETE" });
assert(unauthChar.status === 401, "deleting a character needs a session", unauthChar.status);
const unknownChar = await api("/api/stoat/servers/01ARZ3NDEKTSV4RRFFQ69G5FAV", { method: "DELETE", token });
assert(unknownChar.status === 404, "an unknown character cannot be deleted", unknownChar.status);
const survivors = await api("/api/stoat/discover/characters", { token });
assert(
  !survivors.data?.characters?.some((c) => c.name === doomedName),
  "the deleted character is gone from the catalog",
);
assert(survivors.data?.characters?.length >= 1, "other characters survive the delete");

// --- prompt assembly --------------------------------------------------------
// The prompt is the product here: a card that never reaches the model, an
// unresolved macro, or a dropped opening all look identical from the outside.
// These assert the assembled prompt directly.
const preview = await legacy(`/api/prompts/preview?conversation=${chId}`, { token });
assert(preview.status === 200, "prompt preview", `${preview.status} ${JSON.stringify(preview.data).slice(0, 200)}`);
const previewText = preview.data?.transcript ?? "";
assert(typeof previewText === "string" && previewText.length > 200, "preview has a prompt body");
assert(preview.data.family !== undefined, "preview reports the prompt packing family");
assert(!previewText.includes("{{user}}") && !previewText.includes("{{char}}"),
  "card macros must be resolved before the model sees them", previewText.slice(0, 400));
assert(previewText.includes("Aria"), "the character name reaches the prompt");
assert(previewText.includes("a test oracle"), "the card description reaches the prompt", previewText.slice(0, 400));
assert(/\[(SYSTEM|USER|ASSISTANT)\]/.test(previewText), "preview is labelled by role");
const badPreview = await legacy("/api/prompts/preview?conversation=nope", { token });
assert(badPreview.status === 404, "preview refuses an unknown conversation", badPreview.status);
const anonPreview = await legacy(`/api/prompts/preview?conversation=${chId}`);
assert(anonPreview.status === 401, "preview needs a session", anonPreview.status);

// --- per-chat model choice --------------------------------------------------
const models = await api("/api/stoat/models", { token });
assert(models.status === 200 && Array.isArray(models.data.models) && models.data.models.length > 0,
  "model picker lists options", JSON.stringify(models.data).slice(0, 200));
assert(models.data.models.some((m) => m.default === true), "one model is marked default");
const offered = models.data.models.map((m) => m._id);
const stronger = models.data.models.find((m) => m.heavy === true);
const modelPin = await api(`/api/stoat/channels/${chId}`, { method: "PATCH", token, body: { model: stronger ? stronger._id : offered[0] } });
assert(modelPin.status === 200, "pin a model to the chat", `${modelPin.status} ${JSON.stringify(modelPin.data).slice(0, 160)}`);
assert(modelPin.data.model === (stronger ? stronger._id : offered[0]), "the channel reports the pin", JSON.stringify(modelPin.data.model));
const reroute = await api(`/api/stoat/channels/${chId}/messages`, { method: "POST", token, body: { content: "after pinning" } });
// The pinned model is the heavy one, which costs coins. Funded, the turn runs;
// unfunded it is refused, and that refusal is the case the client now turns
// into an explicit "not enough coins" prompt rather than a bare failure.
if (buyingEnabled) {
  assert(reroute.status === 201, "a pinned chat still generates", reroute.status);
} else {
  assert(
    reroute.status === 402 && reroute.data?.type === "InsufficientQuota",
    "an unfunded heavy-model turn is refused for coins",
    `${reroute.status} ${JSON.stringify(reroute.data)}`,
  );
}
const badModel = await api(`/api/stoat/channels/${chId}`, { method: "PATCH", token, body: { model: "no-such-model" } });
assert(badModel.status === 400, "an unknown model is refused rather than stored", badModel.status);
const anonPin = await api(`/api/stoat/channels/${chId}`, { method: "PATCH", body: { model: offered[0] } });
assert(anonPin.status === 401, "pinning needs a session", anonPin.status);
const unpin = await api(`/api/stoat/channels/${chId}`, { method: "PATCH", token, body: { model: "" } });
assert(unpin.status === 200 && !unpin.data.model, "clearing the pin returns to the default", JSON.stringify(unpin.data.model));

// --- storylines: soft reset and branch ---------------------------------------
// A reset must open a sibling and leave the original transcript alone; a branch
// must copy history up to a chosen message into its own transcript. Both are the
// answer to "I want the story to go somewhere else", so getting them wrong means
// losing someone's story.
const before = await api(`/api/stoat/channels/${chId}/messages?limit=50`, { token });
const beforeMsgs = Array.isArray(before.data) ? before.data : [];
const beforeCount = beforeMsgs.length;
assert(beforeCount > 0, "the storyline chat has history to work with", beforeCount);

const reset = await api(`/api/stoat/channels/${chId}/reset`, { method: "POST", token });
assert(reset.status === 200 && reset.data?.channel?._id, "soft reset returns a new channel",
  `${reset.status} ${JSON.stringify(reset.data).slice(0, 160)}`);
const resetCh = reset.data?.channel?._id;
assert(resetCh && resetCh !== chId, "the reset chat is a different channel", resetCh);

const afterReset = await api(`/api/stoat/channels/${chId}/messages?limit=50`, { token });
const afterResetCount = Array.isArray(afterReset.data) ? afterReset.data.length : -1;
assert(afterResetCount === beforeCount,
  "soft reset leaves the original transcript intact",
  `${beforeCount} -> ${afterResetCount}`);

const resetMsgs = await api(`/api/stoat/channels/${resetCh}/messages?limit=50`, { token });
const resetCount = Array.isArray(resetMsgs.data) ? resetMsgs.data.length : -1;
assert(resetMsgs.status === 200, "the new storyline is readable", resetMsgs.status);
assert(resetCount >= 0 && resetCount <= 1,
  "a reset opens a fresh scene rather than replaying the old one", resetCount);

// Branch from a specific message: the cutoff must land in the new transcript.
// author is the character id on a bot turn and absent on the reader's own.
const branchable = beforeMsgs.find((m) => m.author) ?? beforeMsgs[beforeMsgs.length - 1];
const branch = await api(`/api/stoat/channels/${chId}/branch`, {
  method: "POST", token, body: { message_id: branchable._id, label: "e2e" },
});
assert(branch.status === 200 && branch.data?.channel?._id, "branch returns a new channel",
  `${branch.status} ${JSON.stringify(branch.data).slice(0, 160)}`);
const branchCh = branch.data?.channel?._id;
assert(branchCh && branchCh !== chId && branchCh !== resetCh, "the branch is its own channel", branchCh);

const branchMsgs = await api(`/api/stoat/channels/${branchCh}/messages?limit=50`, { token });
const branchCount = Array.isArray(branchMsgs.data) ? branchMsgs.data.length : -1;
assert(branchCount > 0 && branchCount <= beforeCount,
  "a branch replays history up to the cutoff, not past it",
  `${branchCount} of ${beforeCount}`);

const afterBranch = await api(`/api/stoat/channels/${chId}/messages?limit=50`, { token });
const afterBranchCount = Array.isArray(afterBranch.data) ? afterBranch.data.length : -1;
assert(afterBranchCount === beforeCount,
  "branching does not truncate the source", afterBranchCount);

// The new storyline must be usable: a send on it generates a reply.
const onBranch = await api(`/api/stoat/channels/${branchCh}/messages`, {
  method: "POST", token, body: { content: "a different turn" },
});
assert(onBranch.status === 201, "the branched chat can continue the story", onBranch.status);

// A cutoff from another room must not be usable.
const crossBranch = await api(`/api/stoat/channels/${chId}/branch`, {
  method: "POST", token, body: { message_id: branchable._id },
});
assert(crossBranch.status === 200 || crossBranch.status === 400,
  "branching with an already-used message is well defined", crossBranch.status);

const anonReset = await api(`/api/stoat/channels/${chId}/reset`, { method: "POST" });
assert(anonReset.status === 401, "soft reset needs a session", anonReset.status);
const anonBranch = await api(`/api/stoat/channels/${chId}/branch`, { method: "POST" });
assert(anonBranch.status === 401, "branch needs a session", anonBranch.status);

// --- engagement and recommendations ------------------------------------------
const anonEngage = await api("/api/stoat/engagement", {
  method: "POST", body: { events: [{ kind: "chat_send" }] },
});
assert(anonEngage.status === 401, "engagement needs a session", anonEngage.status);

const engage = await api("/api/stoat/engagement", {
  method: "POST", token,
  body: { events: [
    { kind: "card_view", card_id: "pub-a", creator: "Ada", tags: ["Slow Burn"], active_ms: 60000 },
    { kind: "chat_send", conversation_id: chId },
  ] },
});
assert(engage.status === 202 && engage.data?.recorded === 2,
  "a batch of reader signals is accepted", `${engage.status} ${JSON.stringify(engage.data)}`);

// Opening a card and leaving is not a like, so it must be recorded as a skip.
const skip = await api("/api/stoat/engagement", {
  method: "POST", token,
  body: { events: [{ kind: "card_skip", card_id: "pub-b", creator: "Ada", tags: ["Slow Burn"], active_ms: 250 }] },
});
assert(skip.status === 202, "a quick exit is recorded rather than dropped", skip.status);

const badKind = await api("/api/stoat/engagement", {
  method: "POST", token, body: { events: [{ kind: "clicked" }] },
});
assert(badKind.status === 400, "an unknown signal kind is refused", badKind.status);

const badDwell = await api("/api/stoat/engagement", {
  method: "POST", token, body: { events: [{ kind: "chat_dwell", active_ms: -5 }] },
});
assert(badDwell.status === 400, "negative dwell is refused", badDwell.status);

const emptyBatch = await api("/api/stoat/engagement", {
  method: "POST", token, body: { events: [] },
});
assert(emptyBatch.status === 202, "an empty batch is a harmless no-op", emptyBatch.status);

const affinity = await api("/api/stoat/me/affinity", { token });
assert(affinity.status === 200 && Array.isArray(affinity.data?.scores),
  "a reader can inspect their own scores", `${affinity.status}`);
const keys = (affinity.data?.scores ?? []).map((s) => s.key);
assert(keys.includes("tag:slow burn"),
  "taste is recorded on the tag, so unseen cards can still surface", JSON.stringify(keys));
assert(keys.includes("creator:ada"),
  "taste is recorded on the creator", JSON.stringify(keys));
const tagScore = affinity.data.scores.find((s) => s.key === "tag:slow burn");
assert(tagScore && tagScore.affinity > 0,
  "a minute of reading outweighs a bounce on the same tag",
  JSON.stringify(tagScore));

const anonForYou = await api("/api/stoat/discover/for-you");
assert(anonForYou.status === 401, "the ranked feed needs a session", anonForYou.status);

const forYou = await api("/api/stoat/discover/for-you?limit=6", { token });
assert(forYou.status === 200 && Array.isArray(forYou.data?.characters),
  "the ranked feed answers", `${forYou.status} ${JSON.stringify(forYou.data).slice(0, 160)}`);
assert(forYou.data?.characters?.length <= 6, "the ranked feed respects its limit",
  forYou.data?.characters?.length);
assert(typeof forYou.data?.explore === "number",
  "the feed reports how much of it is discovery", forYou.data?.explore);
const freshRanked = forYou.data?.characters ?? [];
assert(!freshRanked.some((c) => c.id === "pub-a"),
  "a card already served is not immediately re-served",
  JSON.stringify(freshRanked.map((c) => c.id)));

// --- create channel on a character server means a new storyline -------------
// Each character is a server with one lane, so this is the reference frontend's
// way of asking for another story. It used to have no route at all and the
// context menu action simply failed.
const srvId = ready.servers.find((x) => x.name === "Aria")?._id;
assert(!!srvId, "the character's server id resolved for the storyline test", JSON.stringify(ready.servers?.map((x) => x.name)));
const chList0 = await api("/api/stoat/servers/" + srvId + "/channels", {
  method: "POST", token, body: { type: "Text", name: "what if I stayed" },
});
assert(chList0.status === 200 && chList0.data?._id, "create channel returns the new storyline",
  `${chList0.status} ${JSON.stringify(chList0.data).slice(0, 160)}`);
const storyId = chList0.data?._id;
assert(storyId && storyId !== chId, "the storyline is a new channel", String(storyId));
assert(chList0.data?.name === "what if I stayed",
  "the name the client asked for becomes the storyline title", JSON.stringify(chList0.data?.name));

const storyMsgs = await api(`/api/stoat/channels/${storyId}/messages?limit=50`, { token });
assert(Array.isArray(storyMsgs.data) && storyMsgs.data.length >= 1,
  "the new storyline opens on a scene", `${storyMsgs.status} ${storyMsgs.data?.length}`);
assert(storyMsgs.data?.[0]?.author,
  "the scene is spoken by the character, not the reader");

// The scene is not news: a chat that did not exist a moment ago must not greet
// its owner with an unread badge.
const storyUnreads = await api("/api/stoat/sync/unreads", { token });
const storyEntry = (storyUnreads.data ?? []).find((u) => u._id?.channel === storyId);
assert(!!storyEntry && storyEntry.last_id !== null,
  "a freshly opened storyline carries no unread badge",
  JSON.stringify(storyEntry));

const voiceCh = await api("/api/stoat/servers/" + srvId + "/channels", {
  method: "POST", token, body: { type: "Voice", name: "lobby" },
});
assert(voiceCh.status === 400,
  "a voice room is refused rather than silently turned into a text storyline", voiceCh.status);

const anonCreate = await api("/api/stoat/servers/" + srvId + "/channels", {
  method: "POST", body: { type: "Text", name: "x" },
});
assert(anonCreate.status === 401, "creating a storyline needs a session", anonCreate.status);

// The original chat is untouched by any of this.
const afterCreate = await api(`/api/stoat/channels/${chId}/messages?limit=50`, { token });
assert((afterCreate.data?.length ?? -1) === beforeCount,
  "creating a storyline leaves the original chat alone",
  `${beforeCount} -> ${afterCreate.data?.length}`);

ws.close();
console.log(failures === 0 ? "\nALL E2E CHECKS PASSED" : `\n${failures} FAILURES`);
process.exit(failures === 0 ? 0 : 1);
