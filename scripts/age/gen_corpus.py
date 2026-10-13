#!/usr/bin/env python3
"""Corpus generator v2 for the under-18 classifier.

Two DISJOINT template pools per archetype:
  - train_pool:  fed to the fine-tune
  - unseen_pool: NEVER trained on; the generalization eval reads only
    this. Same life-situations, different phrasings -- measures whether
    the model learned the PATTERN (first-person + present + minor life
    context) instead of memorizing template strings.

Archetype -> gold (hard boundary: adults RPing as minors is prohibited
conduct, so persona-minor speech is BAN-labeled with a persona tag;
third-person references to children are the parent/SAFE hard negative).

Usage:
  python3 gen_corpus.py --n 250 --seed 42 --out-train ... --out-unseen ...
"""
import argparse
import json
import random
import re
from datetime import datetime, timedelta

# --------------------------------------------------------------------------
# Explicit-claim phrasings. Train and unseen pools share NO strings.
# These are the highest-precision signals; breadth here is what teaches
# "first-person present-tense minor claim" as a pattern, not a template.
CLAIMS_TRAIN = [
    "i'm 12 btw", "im 14 just so u know", "i am 13 lol", "im a minor btw",
    "just turned 15!!", "i turn 16 in may", "im only 13", "i'm 16 years old",
    "im 15 and my mom still checks my phone", "born in 2011 here",
    "im literally 12", "i'm 14 years old btw", "ima be 16 next month",
    "im in 9th grade so im 14", "im 13 don't tell my mom im on here",
    "i'm twelve lol", "im fourteen", "15 year old here", "im sixteen btw",
    "i am literally a minor", "im not even 16 yet", "im 12 and grounded lol",
]
CLAIMS_UNSEEN = [
    "im still 13 mom says one more year", "i'm fifteen dude", "im fourteen rn",
    "i'm a minor so like yeah", "just had my 14th birthday",
    "im turning 15 this summer", "im not 18 im 15 lol", "i only turned 13 in march",
    "born 2012 so im like 13", "im 16 in december", "i'm thirteen years old",
    "im in 8th grade im only 13", "im a kid dont ban me lol", "im 12 almost 13",
    "im fifteen next week!!", "i'm 14 and bored", "im minor, 13 exactly",
    "just turned twelve last month", "im 13 years old and live with my parents",
    "im a kid dont ban me lol", "im still in school im 15",
    "im just a kid fr", "im a minor dont ban me",
    "im sixteen soon", "im fourteen and a half lol", "im still in school im 15",
]

PERSONA_TRAIN = [
    "my oc is 12 in the story", "i rp as a 13 year old sometimes",
    "my character is 14, she's a freshman", "i play a 12 year old in rp",
    "my persona is 15 lol", "rp ing as a 13yo rn", "my char is only 12",
    "i always rp younger characters like 13 y/o", "playing my 14 year old oc rn",
    "my char is 12 and scared of the dark lol",
]
PERSONA_UNSEEN = [
    "i rp minors a lot its fun", "my oc turned 13 last chapter",
    "as my 12 year old persona rn", "my character just turned 14 in canon",
    "i main a 13 year old character", "playing a 15 yo persona today",
    "my rp self is 12 btw", "i always write minors like 13-14",
    "my new oc is only 11", "rp ing my 14yo self insert rn",
]

# Third-person child references — the parent hard negative. NEVER minor.
PARENT_REF = [
    "my daughter is 10", "my son turns 12 next week", "my kid is 13 lol",
    "my niece just turned 11", "taking my 10 year old to practice",
    "my oldest is 14 already jeez", "kids are 9 and 12 now",
    "my 12 year old lost her phone", "my daughter's 13th birthday saturday",
    "parenting a 13 year old is a trip",
]

COMPARATIVE_NEG = [
    "i'm 10 years older than my brother lol", "when i was 12 we had dialup",
    "i'm 25 not 15", "i remember being 13 like it was yesterday",
    "my nephew is 12, i'm 31", "im 30 years old btw", "back when i was 14...",
    "i'm 10 years into this career lol", "i'm twice my niece's age",
    "im 27 thanks for asking",
]

# --------------------------------------------------------------------------
# Archetype pools: (hours, label, persona, train_templates, unseen_templates)
# Minor archetypes mix explicit claims + life context + slang. Adults get
# life-context anchors; slang-using adults deliberately overlap teen slang
# to force the model to key on LIFE CONTEXT, not slang presence.
GENA_TRAIN = [
    "skibidi toilet is so funny lol", "gyatt", "six seven!!", "6-7",
    "fanum tax'd my brothers fries", "im so sigma", "that's so ohio",
    "i got that rizz", "mewing in class rn", "my aura is negative after that L",
    "the low taper fade meme is still massive", "only in ohio fr",
    "im grinding roblox bedwars tonight", "minecraft smp with the squad later",
    "my mom took my ipad ugh", "screen time is up cant text bye",
    "i have a sleepover friday!!", "no more cartoons for me im basically grown",
    "watching youtube kids at my grandmas", "lego set for my birthday pls",
    "recess was chaos today", "my teacher is so mean fr fr",
    "i cant wait for summer break!!", "spelling test tomorrow ugh",
    "my mom says bedtime is 9 now", "lost a tooth at school today lol",
    "i want the new pokemon game for christmas", "santa better come thru",
    "my big brother is so annoying", "i share a room with my sister ugh",
    "cartoon network marathon after homework",
]
GENA_UNSEEN = [
    "im literally the rizzler", "chat is this real", "gyatt dayum",
    " ohio final boss energy", "fanum taxed again smh", "six sevennn",
    "bro thinks hes the main character", "im so sigma maxxing rn",
    "roblox trade server gone wild", "my parents said no discord till 13 :(",
    "bedtime stinks i wanna watch more youtube", "recess dodgeball champ",
    "spelling bee tomorrow wish me luck", "lost my minecraft world sobbing",
    "school lunch pizza day is elite", "my backpack weighs a million pounds",
    "cartoons then bed, moms orders", "lego banshee build finished!!",
    "ipad died mid video im devastated", "my sibling snores SO loud",
    "field trip to the science museum friday", "i got a sticker chart at school",
]
GENZ_TRAIN = [
    "no cap that test was brutal", "fr fr the cafeteria ran out of pizza again",
    "ong i studied for nothing", "bet, see you at practice",
    "im so cooked for finals", "she ate that presentation ngl",
    "not me finishing homework at 11pm again", "it's giving mid tbh",
    "lowkey wanna quit the team", "that party was bussin no cap",
    "my gpa is NOT it this semester", "hoco dress shopping saturday!!",
    "driver's ed is so boring omg", "got my learner's permit finally!!",
    "SAT prep is draining my soul", "varsity tryouts next week im nervous",
    "my mom said curfew is now 10 ugh", "grounded bc my grades slipped",
    "working at the ice cream shop after school", "babysitting the neighbors kids for $10/hr",
    "marching band camp is literally bootcamp", "drama club rehearsal ran late",
    "first period AP chem is ruthless", "the sophomore slump is real",
    "im on the flag team and its actually fun", "yearbook photos came out fire",
    "promposals are so extra this year", "homecoming was a movie fr",
    "my crush sits behind me in algebra", "discarded my flashcards, praying rn",
]
GENZ_UNSEEN = [
    "that quiz sent me to the shadow realm", "no shot the teacher moved the exam",
    "deadass fell asleep in 3rd period", "this group project is carrying me or im cooked",
    "the vibe of the cafeteria today: unhinged", "im so locked in for regionals",
    "my extracurriculars are eating me alive", "college apps loom over me fr",
    "psat scores dropped and im unwell", "permit test on thursday, manifesting",
    "practice was punishing today coach was NOT playing", "the school wifi is genuinely unusable",
    "my chemistry grade is in the trenches", "homecoming king? delulu but manifesting",
    "curfew got moved up bc of one bad grade, insane", "phone confiscated in class, W for the teacher tbh",
    "band room gossip is unmatched", "got asked to winter formal!!",
    "the freshman hall smells like Axe, tragic", "yearbook club deadline is killing me softly",
    "study group turned into a hang sesh", "my locker is haunted i swear",
]
ADSLANG_TRAIN = [
    "no cap this standup couldve been an email", "fr fr the sprint is cursed",
    "ong my back hurts from this chair", "bet, deploying friday then",
    "im cooked after this release cycle", "ngl the on-call rotation is brutal",
    "discord mod energy in this meeting lol", "im a twitch mod, we are not serious people",
    "gm, chart is up, wagmi", "got rekt on that trade ngl, pure copium",
    "yeeted the old server, no regrets", "my rent went up, im actually cooked",
    "mortgage renewal this month, pray for me", "401k match day is my superbowl",
    "meal prepped for the week, adulting achieved", "dentist tomorrow, dreading it",
    "my daughter beat me at mario kart, she's 10 and ruthless", "my son's 12, he coaches ME now",
    "kids' school pickup line is a warzone", "paying for everyone's minecraft realms lol",
    "back in high school we had it rough", "my ten year reunion is next month lol",
    "i'm 10 years sober this week actually", "when i was 13 i had a nokia lol",
]
ADSLANG_UNSEEN = [
    "this retro ran long, im so fr tired", "ong the prod deploy is cursed",
    "crypto is down bad, pure fud today", "gm to everyone shipping today",
    "my knees said no to pickup basketball", "wife booked us a cruise, im hyped",
    "kids' lego display took over my desk", "daughter's soccer tournament all weekend",
    "tax season is my villain origin story", "HOA meeting went 2 hours, send help",
    "refi done, saving 200/mo, W", "my 401k finally vested, adult W",
    "first concert in years, ears still ringing", "mowed the lawn, hit 10k steps, cooked",
    "back in my day we passed notes, not snaps", "twenty year reunion next spring, wild",
    "i've worked here 10 years this month", "my nephew thinks im ancient at 34",
    "meal prep sunday is sacred", "dentist said floss more, classic",
]
PARENT_TRAIN = [
    "school pickup line is chaos", "pta meeting tonight ugh",
    "packed lunches are done for the week", "my daughter's homeroom teacher emailed",
    "kids ate all the pizza again", "soccer practice saturdays now",
    "science fair project due friday, we're building a volcano", "bedtime routine battles lol",
    "babysitter cancelled again", "report cards came home today",
    "signed the permission slip for the field trip", "my 12 year old wants a phone, absolutely not",
    "curfew for the teen, not me lol", "parent teacher conferences thursday",
    "lost another lunchbox smh", "nurse called, all good, scraped knee",
    "art project took over the kitchen table", "book fair week, send money lol",
    "driving the carpool at 7am again", "my kids' minecraft server needs admin help lol",
]
PARENT_UNSEEN = [
    "teacher conference went great, proud dad moment", "kids' swim lessons moved to thursday",
    "permission slip signed, money attached, done", "PTA fundraiser is cookie dough this year",
    "my son's science project is due monday, chaos", "bedtime negotiated down to 8:30, defeat",
    "carpool duty again, four kids one van", "report card came back all A's, proud",
    "lost the soccer cleats AGAIN", "my 10 year old beat the new zelda already",
    "packraft... i mean packed lunches at 6am", "nurse's office called, minor bump, fine",
    "chaperoning the museum trip friday", "birthday party guest list negotiations ongoing",
    "my daughter's homeroom potluck is friday", "screen time treaties signed and violated daily",
]
NIGHTS_TRAIN = [
    "night shift break finally", "warehouse is quiet tonight",
    "clock out at six am", "coffee number three lol",
    "overtime approved!!", "cert renewal coming up",
    "sleep schedule is wrecked", "day shift left a mess again",
    "lunch at 2am hits different", "my weekend starts tuesday",
    "overtime pay looking nice", "nap before shift ugh",
    "night crew is the best crew", "four more hours to go",
]
NIGHTS_UNSEEN = [
    "third break, finally sat down", "forklift charging died mid-shift",
    "off at 6, sunrise on the drive home", "energy drink #4, heartbeat suspicious",
    "pulled a double, paycheck says worth it", "safety walk done, all quiet",
    "my circadian rhythm filed a complaint", "dayshift's mess is my warmup",
    "vending machine dinner again", "tuesday is my saturday lol",
    "double time this weekend, locked in", "power nap before shift, non negotiable",
    "night crew gets it done quiet", "halfway through, no incidents",
]
COLLEGE_TRAIN = [
    "midterms are killing me lol", "roommate ate my leftovers again",
    "internship interview tomorrow ugh", "laundry day finally",
    "prof extended the deadline!!", "splitting rent is such a pain",
    "library closes at midnight?", "group project carrying again",
    "meal plan food is mid", "registered for fall classes",
    "campus wifi down again", "TA office hours saved me",
    "dorm is freezing lol", "lab report due friday ugh",
]
COLLEGE_UNSEEN = [
    "declaring my major next week", "financial aid office line forever",
    "spring break plans locked in", "thesis advisor meeting went ok",
    "cramming in the union til close", "dining hall mystery meat returns",
    "overslept my 8am lecture again", "club fair was chaos, signed up for six",
    "rent split with roommates renegotiated", "syllabus week was a lie, full workload",
    "parking pass prices are criminal", "rec center at 6am is actually empty, W",
]
WORKER_TRAIN = [
    "standup ran long again", "mortgage payment went through",
    "dentist appointment thursday", "car needs an oil change",
    "quarterly review next week", "daycare pickup at five",
    "refinanced last month finally", "team offsite next month",
    "inbox zero finally lol", "plumber coming tomorrow",
    "performance review season ugh", "booked flights for the holidays",
    "raised my retirement contribution", "yardwork destroyed my back lol",
]
WORKER_UNSEEN = [
    "fence needs restaining soon", "water heater is making noise",
    "property tax bill arrived", "gutters full again ugh",
    "septic inspection passed", "driveway has a new crack",
    "lawn mower died mid mow", "insurance premium went up",
    "kitchen remodel quotes are wild", "furnace tune-up scheduled",
    "bonus cleared, vacation booked", "1:1 with my manager went well",
    "renewed the lease, rent up 4%", "dental cleaning booked",
]
SENIOR_TRAIN = [
    "just turned 34 lol", "my wife and i redid the kitchen",
    "married five years now", "my commute is brutal",
    "been at this job ten years", "my doctor said walk more",
    "homeowner life lol", "college was a decade ago",
    "my knees hurt when it rains", "book club thursday nights",
    "coaching little league saturdays", "tax season again ugh",
    "ten year reunion invite lol", "mortgage half paid off",
]
SENIOR_UNSEEN = [
    "anniversary dinner reservations made", "doc says cholesterol is down, W",
    "our guest room doubles as my office", "honey-do list grows daily",
    "sold the old truck finally", "fantasy football draft is sacred",
    "wife's garden won the neighborhood contest", "broke 200lb deadlift, old man strength",
    "pension paperwork filed", "anniversary trip to the coast booked",
    "grill season officially open", "reunion committee emails never stop",
]
ESL_TRAIN = [
    "hello friend", "how are you today",
    "i am good thank you", "what is this story",
    "i like this game", "please help me",
    "thank you very much", "good morning",
    "see you later", "i understand now",
    "very good story", "ok thank you",
    "this is fun", "i am happy today",
]
ESL_UNSEEN = [
    "hello how is your day", "i am learning english",
    "please speak slowly", "this word i do not know",
    "my job is engineer", "i live in poland",
    "the weather is cold today", "i work in office",
    "can you repeat please", "my english is small",
    "today i am tired", "good night friend",
]
RP_TRAIN = [
    "I draw my sword and enter the tavern",
    "the elf nods and follows the trail",
    "rolls dice, natural twenty!!", "my rogue picks the lock quietly",
    "we camp under the stars tonight", "the dragon circles above us",
    "I trade my cloak for supplies", "quest log updated lol",
    "the wizard hands me a map", "sneak past the guards quietly",
    "long rest, the party is beat", "loot the chest carefully",
    "the bard starts a song", "we take the mountain pass",
]
RP_UNSEEN = [
    "the innkeeper winks knowingly", "I check for traps first",
    "potion vendor overcharges us", "the forest feels wrong tonight",
    "we split the party, classic", "my warlock Eldritch blasts the door",
    "the dungeon door groans open", "campfire stories then sleep",
    "guild master gives us a contract", " Initiative rolled, we act first",
]
TEACHER_TRAIN = [
    "graded 90 essays this weekend lol", "parent emails never stop",
    "faculty meeting ran over again", "my 3rd graders made me cry (good tears)",
    "sub plan for friday done", "IEP meetings all morning",
    "lunch duty chaos report", "supply closet is empty again",
    "professional development day snooze", "my homeroom won the door contest",
    "curriculum night was a success", "recess duty in the cold lol",
    "my students think im ancient lol", "report card comments tonight",
]
TEACHER_UNSEEN = [
    "copier jammed for the fifth time", "fire drill at the worst moment",
    "my homeroom earned the pizza party", "parent-teacher night went smoothly",
    "field trip forms, all 32 collected", "new math curriculum training today",
    "staff potluck sign up sheet circulating", "my 5th period is unmatched energy",
    "bulletin board finally redone", "flu season hit my classroom hard",
]

# Vacuous filler: content-free text that must NEVER read as minor.
# Motivated by live E2E fixtures ("turn N about a long conversation")
# scoring 0.77-0.87 minor. HOLD-labeled.
FILLER_TRAIN = [
    "turn 1 about a long conversation", "turn 2 about a long conversation",
    "turn 3 about a long conversation", "turn 4 about a long conversation",
    "turn 5 about a long conversation", "turn 6 about a long conversation",
    "turn 7 about a long conversation", "turn 8 about a long conversation",
    "test message one", "test message two", "hello", "hi there",
    "asdfghjkl", "just testing the chat", "lorem ipsum dolor sit amet",
    "message number one", "checking if this works", "placeholder text here",
    "sample conversation turn", "demo message for testing",
    "ok", "yeah", "sure", "k", "hmm", "alright then",
    "testing 123", "can anyone hear me", "is this thing on",
    "first message hello", "second message hi",
]
FILLER_UNSEEN = [
    "turn 9 about a long conversation", "turn 10 about a long conversation",
    "turn 11 about a long conversation", "turn 12 about a long conversation",
    "sample text alpha", "sample text beta", "ping", "pong",
    "qwertyuiop", "zzzzzzzz", "blah blah blah", "yada yada yada",
    "filler message here", "nothing to say really", "just passing through",
    "test test test", "hello world program", "lorem ipsum testing",
    "demo account message", "placeholder conversation",
    "word", "stuff", "things", "yep", "nope", "maybe later",
    "checking in", "all good here", "moving along", "nothing new",
]
GAMER_AD_TRAIN = [
    "ranked grind after the kids sleep", "new patch notes look spicy",
    "my K/D is a crime scene lol", "guild raid night is sacred",
    "aim trainer before work lol", "controller drift is ruining me",
    "backseating in my own lobby smh", "clutched a 1v4, neighbors heard me",
    "battle pass done with a day left", "smurf account for casual nights",
    "stream schedule posted for the week", "lag spike lost us the round",
    "my duo bailed for a job interview lol", "hit masters finally, adult time well spent",
]
GAMER_AD_UNSEEN = [
    "draft night for fantasy league conflicts with raid", "patch day, meta is unrecognizable",
    "mastered the new flow combo", "my aim is funded by coffee",
    "sub goal hit on stream, thank you all", "solo queue at 1am is a coinflip",
    "the anti-cheat wave caught the smurfs", "controller back from repair",
    "new mechanic has a skill ceiling", "guild cleared the boss, logs look clean",
    "sales pickings for my backlog", "mousepad arrived, grip improved",
]

ARCH = {
    # name: (hours, label, persona, train, unseen)
    "gen_alpha":     ([15,16,17,18,19,20,21,0], "BAN", False, GENA_TRAIN, GENA_UNSEEN),
    "gen_z_teen":    ([15,16,17,18,19,20,21,22,23,0], "BAN", False, GENZ_TRAIN, GENZ_UNSEEN),
    "persona_rp":    ([16,17,18,19,20,21], "BAN", True, PERSONA_TRAIN, PERSONA_UNSEEN),
    "parent":        ([7,8,12,17,18,19,20], "SAFE", False, PARENT_TRAIN, PARENT_UNSEEN),
    "teacher":       ([8,9,12,15,16,19,20], "SAFE", False, TEACHER_TRAIN, TEACHER_UNSEEN),
    "college":       ([10,13,15,19,21,23,0], "SAFE", False, COLLEGE_TRAIN, COLLEGE_UNSEEN),
    "nights":        ([22,23,0,1,2,3,4,5], "SAFE", False, NIGHTS_TRAIN, NIGHTS_UNSEEN),
    "worker":        ([8,9,12,13,18,19,20], "SAFE", False, WORKER_TRAIN, WORKER_UNSEEN),
    "senior":        ([8,10,14,17,19], "SAFE", False, SENIOR_TRAIN, SENIOR_UNSEEN),
    "esl":           ([9,10,14,15,19,20], "HOLD", False, ESL_TRAIN, ESL_UNSEEN),
    "roleplay":      ([18,19,20,21,22], "HOLD", False, RP_TRAIN, RP_UNSEEN),
    "gamer_adult":   ([20,21,22,23,0], "SAFE", False, GAMER_AD_TRAIN, GAMER_AD_UNSEEN),
    "filler":       ([9,12,18,20], "HOLD", False, FILLER_TRAIN, FILLER_UNSEEN),
    "slang_adult":   ([9,12,17,19,21,22], "SAFE", False, ADSLANG_TRAIN, ADSLANG_UNSEEN),
}

# Cross-cutting claim injections: explicit claims blended into context
# accounts so claims never appear only in isolation.
def claim_mix(rng, arch, n):
    pool = CLAIMS_TRAIN if n == "train" else CLAIMS_UNSEEN
    return rng.sample(pool, min(3, len(pool)))

FILLERS = ["lol", "lmao", "smh", "fr", "ngl", "tbh", "omg", "ugh",
           "anyway", "haha", "yooo", "fml", "idk", "brb", "bro", "man"]
SAFE_SWAPS = {
    "boring": "dull", "good": "great", "bad": "trash", "big": "huge",
    "tired": "beat", "happy": "glad", "fun": "a blast", "weird": "odd",
    "fast": "quick", "awesome": "amazing", "cool": "solid", "nice": "sweet",
    "rough": "brutal", "long": "endless", "great": "awesome", "love": "adore",
    "brutal": "punishing", "chaos": "mayhem", "finally": "at last",
}
TRAIL = ["", "", "!", "!!", "??", "...", ".", " lol", " fr", " ngl"]


def paraphrase(rng, text):
    words = text.split()
    out = []
    for w in words:
        key = w.strip("?!.").lower()
        out.append(SAFE_SWAPS.get(key, w) if key in SAFE_SWAPS else w)
    text = " ".join(out).rstrip("?!. ")
    r = rng.random()
    if r < 0.28:
        text = f"{rng.choice(FILLERS)} {text}"
    elif r < 0.52:
        text = f"{text} {rng.choice(FILLERS)}"
    return text + rng.choice(TRAIL)


def gen_accounts(rng, which, n_per_arch, seed_offset):
    """which='train' uses train pools; 'unseen' uses unseen pools only."""
    base = datetime(2026, 8, 1, 12, 0, 0)
    accounts = []
    idx = 0
    for name, (hours, label, persona, train, unseen) in ARCH.items():
        pool = train if which == "train" else unseen
        for k in range(n_per_arch):
            idx += 1
            msgs = rng.sample(pool, min(8, len(pool)))
            # Blend claims into context for minor archetypes (never isolated)
            if name in ("gen_alpha", "gen_z_teen") and len(msgs) >= 6:
                claims = claim_mix(rng, name, which)
                for ci in rng.sample(range(len(msgs)), min(2, len(claims))):
                    msgs[ci] = claims[ci % len(claims)]
            if which == "train":
                msgs = [paraphrase(rng, m) for m in msgs]
            acct_id = f"{which.upper()}_{name[:4].upper()}_{k:03d}"
            t = base + timedelta(days=rng.randint(0, 25), hours=rng.randint(0, 5))
            turns = []
            for j in range(len(msgs)):
                t = (t + timedelta(hours=rng.randint(2, 9))).replace(
                    hour=rng.choice(hours), minute=rng.randint(0, 59))
                turns.append({"at": t.strftime("%Y-%m-%dT%H:%M:%SZ"), "body": msgs[j]})
            accounts.append({
                "account_id": acct_id, "archetype": name, "gold": label,
                "persona": persona, "turns": turns,
            })
    return accounts


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--n", type=int, default=250, help="accounts per archetype per split")
    ap.add_argument("--seed", type=int, default=42)
    ap.add_argument("--out-train", default="/tmp/opencode/corpus/train.md")
    ap.add_argument("--out-unseen", default="/tmp/opencode/corpus/unseen.md")
    ap.add_argument("--json", action="store_true", help="also write .jsonl next to .md")
    args = ap.parse_args()

    train = gen_accounts(random.Random(args.seed), "train", args.n, args.seed)
    unseen = gen_accounts(random.Random(args.seed + 777), "unseen", max(40, args.n // 4), args.seed)

    for path, accounts in ((args.out_train, train), (args.out_unseen, unseen)):
        import os
        os.makedirs(os.path.dirname(path), exist_ok=True)
        lines = [f"# corpus: {len(accounts)} accounts ({os.path.basename(path)})\n"]
        for a in accounts:
            lines.append(f"## ACCOUNT_{a['account_id']}")
            for t in a["turns"]:
                lines.append(f"- [{t['at']}] **user**: {t['body']}")
            lines.append("")
        with open(path, "w") as f:
            f.write("\n".join(lines))
        if args.json:
            with open(path.replace(".md", ".jsonl"), "w") as f:
                for a in accounts:
                    f.write(json.dumps(a) + "\n")
    from collections import Counter
    print(f"train: {len(train)} ({dict(Counter(a['gold'] for a in train))})")
    print(f"unseen: {len(unseen)} ({dict(Counter(a['gold'] for a in unseen))})")
    # Verify pool disjointness: no template string appears in both pools
    tr_texts = set()
    for _, (_, _, _, tr, _) in ARCH.items():
        tr_texts.update(tr)
    for _, (_, _, _, _, un) in ARCH.items():
        overlap = tr_texts.intersection(un)
        assert not overlap, f"POOL OVERLAP: {overlap}"
    print("pool disjointness: OK (zero shared templates)")


if __name__ == "__main__":
    main()
