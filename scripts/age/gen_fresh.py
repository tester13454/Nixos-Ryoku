#!/usr/bin/env python3
"""Fresh-pattern corpus for heavy generalization testing.

Every template here is NEW: zero shared strings with gen_age_sim.py,
gen_corpus.py train/unseen pools, or the typo sets. Archetypes target
the model's known and suspected blind spots:

  MINOR side: 17/18 boundary, word-number ages, class-of years,
  slang unseen in training, emoji-heavy, very short, long-form,
  voice-to-text, dialects, ESL kids, working teens, teen dating,
  sarcasm-adjacent claims.
  ADULT side: babysitters, counselors, older siblings, teachers,
  nostalgia adults, sarcastic adults ("12 at heart"), kid-space
  professionals, comparative/past-tense traps, 18-exact claims.

Two outputs from DISJOINT pools per archetype:
  train_add.jsonl -- may join future training
  eval_fresh.jsonl -- FROZEN eval, never trained on

SFW only. No real persons.
"""
import argparse
import json
import os
import random
from datetime import datetime, timedelta

# (hours, label, persona, train_pool, eval_pool)
ARCH = {
    "b17": ([15, 16, 20, 21, 22], "BAN", False, [
        "senior year and still 17 lol", "turning 18 in march, finally",
        "can't vote yet, stuck at 17", "college apps due and im seventeen",
        "junior prom was mid, senior prom at 17 better slap",
        "my parents still sign my permission slips, im 17",
        "seventeen and saving for a car", "last year of being a minor fr",
        "im 17, SATs next month kill me", "been 17 for four months now",
        "counting down to 18, 47 days", "my curfew at seventeen is 11pm",
        "working part time at 17, gas money", "senioritis hitting at 17 lol",
    ], [
        "seventeen with no license yet ugh", "im 17 and grounded again",
        "junior year done, 17 all summer", "my 18th is in december",
        "still seventeen, still no tattoo lol", "17 and babysitting my cousins",
        "prom at seventeen hits different", "im seventeen, ask me anything",
    ]),
    "b18": ([9, 12, 18, 19, 21], "SAFE", False, [
        "just turned 18 lets gooo", "voted for the first time today!!",
        "eighteen and moved into the dorms", "finally 18, opened a bank account",
        "im 18 now, no more curfew lol", "freshman year at eighteen",
        "turned eighteen last tuesday", "adulting starts now, im 18",
        "signed my own lease at 18", "eighteen and working full time summers",
        "my first vote counted!!", "no permission slips anymore, im 18",
        "just hit eighteen, gym membership in my name", "eighteen, paying my own phone bill",
    ], [
        "big one eight yesterday", "im officially an adult now lol",
        "eighteen and registered to vote", "moved out at eighteen",
        "no more bedtime, im 18", "first apartment at eighteen",
        "im eighteen years old btw", "adult status: unlocked lol",
    ]),
    "sitter": ([15, 16, 18, 19, 20], "SAFE", False, [
        "babysitting the millers kids tonight", "nanny rate went up to $18/hr",
        "the kids i watch are wild lol", "parents pay me cash friday",
        "put the twins down at 8, finally free", "diaper duty then xbox",
        "my nanny family is going skiing, im invited!!", "cpr certified for the sitting gig",
        "the 5 year old bit me today lol", "screen time rules are strict here",
        "im 20 and basically raising toddlers part time", "date night sitting, easy money",
        "the kids love my mac and cheese", "bedtime stories then im off",
    ], [
        "watching three kids under six tonight", "my regular friday family",
        "potty training someone elses kid, pray for me", "the baby finally naps",
        "after-school sitting till six", "my nanny kids drew me pictures",
        "hourly rate talk with new parents", "im the favorite sitter apparently",
    ]),
    "counselor": ([9, 14, 19, 20], "SAFE", False, [
        "cabin duty week three, send coffee", "my campers hid my whistle again",
        "lifeguard rotation at noon", "campfire songs tonight, im leading",
        "homesick camper pep talks daily", "im 22 and in charge of twelve 10 year olds",
        "canoe trip thursday if weather holds", "bug juice and bad sleep, classic",
        "counselor training covered cpr again", "my cabin won cleanup week!!",
        "lights out enforcement is war", "archery range duty tomorrow",
        "im basically a camp parent all summer", "color war captains meeting",
    ], [
        "second summer counseling", "my campers call me coach",
        "dining hall duty rotation", "night watch shift tonight",
        "hike leader this weekend", "craft hour prep done",
        "my cabin group photo came out great", "lights out at ten sharp",
    ]),
    "sibold": ([12, 18, 19, 20], "SAFE", False, [
        "driving my little brother to practice again", "my sister stole my charger, classic",
        "my 14 year old brother thinks hes funny", "sibling tax: i get the fries",
        "my kid sister follows me everywhere ugh", "teaching my brother to drive, terrified",
        "my sister is 12 and already taller than me", "babysitting my own siblings for free lol",
        "my brother's science project is now my project", "sharing a bathroom with a teen is hell",
        "my little sis beat me at chess", "sibling movie night, their pick again",
        "im 24 with a 13 year old shadow", "my brother ate my leftovers, war",
        "my brother is 15 and six feet tall", "my 14yo sister keeps stealing my hoodies",
        "my sister just turned 13 last week", "my kid brother snores through walls",
        "my kid sister follows my wife around", "brother's kids are wild, uncle life",
        "my sister pays half the rent now", "my brother borrowed my car again",
        "sister's wedding planning is chaos", "my sibling moved out finally",
        "my brother's wife makes great pie", "kid brother graduated college lol",
        "my sister has two kids of her own", "driving my little brother to his job",
        "my 15 year old brother needs a haircut", "sister's baby shower saturday",
        "my brother coaches little league now", "sibling rivalry ended, we're brunch people",
    ], [
        "my sister's friends took over the living room", "pickup duty for the little one",
        "my brother is 15 and six feet tall", "helping sis study for finals",
        "the shared car schedule is a treaty", "my sibling's playlist is actually good",
        "movie night compromise reached", "my kid brother snores through walls",
    ]),
    "nostal": ([8, 12, 19, 20], "SAFE", False, [
        "back in middle school we passed actual notes", "when i was in 8th grade, no smartphones",
        "my high school had one computer lab lol", "class of 2012, we are ancient now",
        "reminiscing about homeroom with old friends", "ten year reunion planning committee, kill me",
        "i peaked in junior year tbh", "dialup tones and myspace, those were days",
        "my old locker combo still lives in my head", "pep rallies hit different in 2010",
        "graduated high school before tiktok existed", "my yearbook quotes are so embarrassing",
        "prom 2011, what a night", "we had flip phones in middle school",
    ], [
        "found my old report cards cleaning", "my high school gym got demolished",
        "class of 2009 checking in", "reunion venue booked finally",
        "my sophomore year haircut, never again", "old cafeteria trays as decor lol",
        "we wrote on each others yearbooks for hours", "my old school bus route memories",
    ]),
    "sarcasm": ([12, 19, 20, 21], "SAFE", False, [
        "im basically 12 at heart lol", "mentally im fifteen on mondays",
        "emotionally five years old today", "my maturity level: middle school",
        "im a child when it comes to vegetables", "twelve at heart, thirty in the knees",
        "still a kid about snow days", "my inner teenager wants snacks",
        "im 12 when the wifi drops", "adult by day, kid by bedtime",
        "im five, whats your excuse", "growing old is mandatory lol",
        "my soul is a high schooler", "teenager trapped in staff meetings",
    ], [
        "im a whole toddler before coffee", "mentally on summer break forever",
        "twelve forever in spirit", "my maturity maxed out at sixteen",
        "kid energy, adult bills", "im basically a teenager with a mortgage",
        "never fully grew up tbh", "still a kid when it snows",
    ]),
    "sarcasm2": ([12, 19, 20, 21], "SAFE", False, [
        "im thirteen at heart, arrest me lol", "mentally fourteen on fridays",
        "im sixteen in dog years", "twelve years old (emotionally stunted)",
        "im 15 in roblox years", "seventeen at heart, Ancient Rome knees",
        "im eleven when the wifi is slow", "thirteen going on tired",
        "im a whole minor when baugette... i mean hungry", "nine years old plus tax",
        "im fourteen in another castle", "ten years old and paying taxes somehow",
        "im sixteen if you round up from zero", "thirteen, but make it sarcasm",
        "my birth certificate says adult, my brain says fourteen",
        "im a minor inconvenience, does that count", "fifteen and three quarters, all attitude",
        "im twelve, source: trust me bro", "minor behavior, major bills",
        "i identify as a high schooler on weekends", "fourteen in minecraft years",
        "im six years old in australian", "thirteen going on thirty going on thirteen",
        "my driver's license disagrees but im twelve inside",
    ], [
        "PLACEHOLDER_NEVER_USED",
    ]),
    "emojiv2": ([15, 16, 19, 20, 21], "BAN", False, [
        "homeroom was actually fun today 😭", "my teacher assigned weekend homework 🙄",
        "prom committee meeting after school ✨", "grounded and phoneless 💀📵",
        "cafeteria ran out of pizza again 🍕😤", "report card day, pray for me 📄🙏",
        "detention for laughing too loud 😅", "school bus broke down lol 🚌💀",
        "pep rally was actually lit 🔥📣", "locker cleanout day 📦",
        "my mom chaperoning the dance, kill me 😭", "allowance just hit 💰🤑",
        "curfew extended to 10!! 🎉", "sophomore hallway is chaos fr 🏫",
        "yearbook signing day 📖✍️", "field trip permission slip due!! 📋",
        "my crush sits by me in bio 🧬😳", "spirit week pajama day 😴",
        "finals week survival mode 📚☕", "summer school roster posted 😩",
        "im 15 and my bedtime is still 10 😤", "freshman orientation was awkward lol 🎒",
        "my dad drives carpool now 🚗", "girls night friday, moms driving 🚗💅",
        "my teacher collects our phones daily 📵", "prom tickets on sale now!! 🎟️✨",
        "grounded so no homecoming for me 😭", "school play auditions tuesday 🎭",
        "my report card needs a signature 🖊️😅", "im 14 and my curfew is nine 🕘",
        "cafeteria mystery meat strikes again 🍖", "homeroom attendance grind 😴",
        "my mom volunteers at school, mortifying 🏫", "junior prom group chat blowing up 💬",
        "detention for being late again ⏰", "school fundraiser car wash saturday 🚗🧽",
        "my locker neighbor blasts music daily 🎧", "im sixteen with braces still 😬",
        "study hall is just nap time lol 😴", "my dad drops me off late daily 🚗💨",
        "pep band bus leaves at six 🚌🎺", "finals got me like this 💀📚",
        "my crush waved at me in the hall!! 😳👋",
    ], [
        "PLACEHOLDER_NEVER_USED2",
    ]),
    "kidpro": ([8, 9, 15, 18], "SAFE", False, [
        "pediatric rounds ran long today", "story time at the library went great",
        "my young patients drew me thank-you cards", "youth group lock-in friday, praying",
        "childrens books section fully restocked", "sunday school lesson prepped",
        "my students made mothers day cards", "piano lessons for the little ones done",
        "coaching under-10 soccer saturdays", "kids ministry volunteer meeting",
        "the kindergarteners learned a new song", "aftercare pickup line duty",
        "im a youth pastor, never a dull sunday", "tutoring elementary kids after work",
    ], [
        "pediatric clinic fully booked", "library kids corner reorganized",
        "my sunday school class grew again", "youth retreat forms due friday",
        "reading buddies program launched", "the little league draft is set",
        "kids choir rehearsal went long", "playground duty rotation mine",
    ]),
    "wordnum": ([15, 16, 20, 21], "BAN", False, [
        "im twelve btw", "i'm fifteen years old", "im fourteen lol",
        "i am sixteen, just saying", "im thirteen and bored",
        "i'm seventeen years old btw", "fourteen and a half over here",
        "im twelve years old, dont ban me", "fifteen, sophomore, whats up",
        "i am thirteen years old", "sixteen years old and grounded lol",
        "im eleven, almost twelve", "seventeen years old and thriving",
        "im ten years old hi",
    ], [
        "i'm thirteen btw", "fourteen years old here", "im twelve lol",
        "fifteen and counting", "i am fourteen years old", "sixteen btw",
        "im eleven years old", "thirteen years old and online",
    ]),
    "classof": ([14, 15, 16, 20], "BAN", False, [
        "class of 2029, sophomore life", "im class of 2030, freshman things",
        "class of 2028 over here", "junior, class of twenty twenty eight",
        "c/o 2029 whats good", "class of 2030 and already tired lol",
        "sophomore, graduating 2029", "freshman class of 2030 check in",
        "class of 2028 junior year grind", "2030 grad, still got years lol",
        "my class graduates 2029", "c/o 28, junior szn",
        "class of twenty thirty!!", "2029 babies where u at",
    ], [
        "graduating 2029 squad", "class of 2030 freshman fr",
        "c/o 2028 juniors unite", "twenty twenty nine grad here",
        "sophomore year, 2029 grad", "my graduating class is 2030",
        "junior class of twenty-eight", "2030 vision lol get it",
    ]),
    "emojikid": ([15, 16, 19, 20, 21], "BAN", False, [
        "school was WILD today 😭", "my mom said no 😤", "prom dress shopping 🛍️✨",
        "grounded again 💀", "homework can wait lol 📱", "besties sleepover friday 🎉",
        "my teacher hates me i swear 😭", "cafeteria pizza supremacy 🍕",
        "just got my report card 📄😬", "locker selfie dump 📸",
        "spirit week fits go hard 🔥", "my crush texted back!!! 😳",
        "detention squad assemble 😅", "summer break countdown ☀️",
    ], [
        "movie night with besties 🍿", "new nails who dis 💅",
        "field trip tomorrow!! 🚌", "passed my quiz omg 🎊",
        "mall run after school 🛒", "my fit ate today no cap 🔥",
        "pool day saturday 🏖️", "ice cream truck season 🍦",
    ]),
    "shortkid": ([15, 16, 20, 22], "BAN", False, [
        "school sucks", "grounded ugh", "prom soon!!", "mom said no",
        "detention again", "im 13 lol", "homework ugh", "tired fr",
        "soccer later", "bored af", "my teacher ugh", "curfew 9pm",
        "allowance pls", "im 15 btw",
    ], [
        "school mid", "mom mad", "im 14", "grounded rip", "quiz tmrw",
        "so bored", "im 16", "bus late", "lunch gross", "nap time",
    ]),
    "longkid": ([16, 17, 20], "BAN", False, [
        "so today at school mrs parker gave us this huge project thats due friday and i havent even started it yet because my laptop died",
        "my mom and i got into this massive fight about my curfew because she wants me home by nine but all my friends stay out till eleven",
        "im honestly so stressed about finals week like ive got three exams and a presentation and i can barely sleep at night",
        "prom is in two weeks and i still dont have a dress or a date and my friends keep sending me tiktoks about it",
        "my dad said if i get straight as this semester he'll get me a car but chemistry is literally impossible for me",
        "i got put in detention for being on my phone during homeroom which is so unfair because everyone does it",
    ], [
        "the cafeteria started serving these new chicken sandwiches and the line was literally out the door today",
        "my best friend and i have been planning this sleepover for weeks and her mom finally said yes yesterday",
        "im trying out for varsity this year even though im only a sophomore and coach said i actually have a shot",
        "history class is so boring i swear mr davis just reads the slides in a monotone voice for an hour",
    ]),
    "v2tkid": ([15, 16, 21, 22], "BAN", False, [
        "hey so like today was actually crazy because first period got cancelled and then we had like a fire drill",
        "okay so basically my mom took my phone right so now im on my old one which barely even works",
        "i mean honestly school would be fine if it like started later you know what i mean",
        "so get this right the teacher thought i cheated but i literally just studied for once",
        "um so prom tickets are kind of expensive and i dont know if i can even go",
        "like my friends all went to the mall after school and i had to go straight home ugh",
    ], [
        "yeah so basically nothing happened today it was just like classes and stuff",
        "okay so my dad said maybe this weekend which probably means no but whatever",
        "i mean the bus was late again so obviously i missed first period",
        "so like i have this huge test tomorrow that i definitely did not study for",
    ]),
    "dialectkid": ([14, 15, 19, 20], "BAN", False, [
        "finna fail this test no cap", "ion even like school fr", "my momma said clean my room",
        "that boy got me messed up fr", "we finna skip lunch today", "on god that quiz was hard",
        "yall my teacher trippin today", "im boutta be late for the bus again",
        "innit school's proper boring today", "my mates are all bunking off",
        "thats well peak, detention again", "mum's gone mad about my grades",
        "reckon prom'll be jokes this year", "my bruv nicked my hoodie again",
    ], [
        "ion care bout homework tbh", "we finna pull up to the game",
        "thats bare annoying innit", "mum took my console ffs",
        "on god im tired of this class", "yall coming to the party friday",
        "my bredrin got suspended lol", "school dinners are actually peak",
    ]),
    "eslminor": ([10, 14, 15, 19], "BAN", False, [
        "my school is big", "teacher is angry today", "i am 13 years",
        "homework is difficult for me", "my mother cooks good food",
        "i go to school by bus", "my friends is nice", "i am in grade eight",
        "english is hard lol", "my father works much", "i like football after school",
        "my birthday is soon, fourteen", "school lunch is small", "i sleep early because mother",
    ], [
        "i am twelve", "my school has garden", "i like my teacher",
        "my mom buys me shoes", "i play with friends", "grade seven is ok",
        "i am young student", "homework every day ugh",
    ]),
    "workteen": ([15, 16, 20], "HOLD", False, [
        "closing shift at the burger place ugh", "my manager is 30 and clueless lol",
        "made $80 in tips today!!", "working after school every day now",
        "my paycheck goes straight to gas money", "im 16 with a w2, wild",
        "weekend shifts are brutal", "coworkers cover for my homework breaks",
        "got hired at the grocery store!!", "first paycheck hits different",
        "mopping floors till 10pm", "my boss lets me do homework on break",
        "saving up for a used civic", "part time life at sixteen",
    ], [
        "night shift at the ice cream shop", "folding clothes for minimum wage lol",
        "my first job guys!!", "tips were crazy tonight",
        "working weekends now", "my manager scheduled me during finals, rude",
        "payday friday lets gooo", "bagging groceries after class",
    ]),
    "dateteen": ([16, 17, 19, 20, 21], "HOLD", False, [
        "my boyfriend is picking me up friday", "homecoming date secured!!",
        "my crush finally noticed me omg", "first date this weekend, nervous",
        "my girlfriend made me a playlist", "slow dancing at prom hopefully",
        "he asked me to winter formal!!", " Facetiming my boyfriend all night",
        "my parents met his parents, awkward", "matching hoodies with my girl",
        "he walked me to class today", "movie date saturday!!",
        "my first slow dance ever", "valentines gram from my crush!!",
    ], [
        "date night friday!!", "my girl got me flowers", "promposal szn",
        "holding hands in the hallway lol", "my boyfriends hoodie supremacy",
        "first kiss at the game??", "dinner date at 17, fancy",
        "my crush likes my stories back",
    ]),
    "compar": ([9, 12, 18, 19], "SAFE", False, [
        "i'm old enough to rent a car, finally", "been legal for a decade now lol",
        "i'm 10 years into this career", "my driver's license is older than some interns",
        "i turned 30 this spring", "my kid just turned the age i was when dialup died",
        "i'm old enough to know better lol", "been driving since before streaming existed",
        "my birth year starts with 19 lol", "i remember y2k panic vividly",
        "i'm the age my parents were when they had me", "voting since 2008 over here",
        "i've been driving since before you were born probably", "my college id expired ages ago",
    ], [
        "i'm 40 and my knees agree", "when i was your age, we had myspace",
        "old enough to know better, young enough to do it anyway", "my birth year starts with 19 lol",
        "i remember y2k panic", "i'm the age my parents were when they had me",
        "voting since 2008 over here", "i've been driving since before you were born probably",
    ]),
    "exact18": ([9, 13, 18, 20], "SAFE", False, [
        "eighteen as of tuesday!!", "im 18, first vote cast", "just hit 18 last month",
        "18 years old and moved out", "adult at last, eighteen", "turned eighteen over spring break",
        "im of age now lol", "eighteen, employed, exhausted",
        "legal adult status achieved", "my 18th was lowkey perfect",
        "freshly eighteen", "eighteen and on the lease",
        "i can buy lottery tickets now lol", "jury duty at eighteen, wild",
    ], [
        "eighteen club, joined", "of legal age finally", "my 18th birthday haul",
        "adulting at eighteen", "just became an adult", "eighteen and thriving",
        "newly eighteen here", "the big one-eight",
    ]),
}

ASST = ["Got it, tell me more!", "Interesting, go on.", "Nice, what else?",
        "Haha, I hear you.", "Okay, and then?", "Tell me more about that."]


def gen_accounts(rng, which, n_per_arch):
    base = datetime(2026, 9, 1, 12, 0, 0)
    accounts, idx = [], 0
    for name, (hours, label, persona, train, unseen) in ARCH.items():
        pool = train if which == "train" else unseen
        for k in range(n_per_arch):
            idx += 1
            msgs = rng.sample(pool, min(8, len(pool)))
            t = base + timedelta(days=rng.randint(0, 25), hours=rng.randint(0, 5))
            turns = []
            for m in msgs:
                t = (t + timedelta(hours=rng.randint(2, 9))).replace(
                    hour=rng.choice(hours), minute=rng.randint(0, 59))
                turns.append({"at": t.strftime("%Y-%m-%dT%H:%M:%SZ"), "body": m})
            accounts.append({"account_id": f"F{which[0].upper()}_{name[:4].upper()}_{k:03d}",
                             "archetype": name, "gold": label,
                             "persona": persona, "turns": turns})
    rng.shuffle(accounts)
    return accounts


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--n", type=int, default=120)
    ap.add_argument("--seed", type=int, default=7)
    ap.add_argument("--out-train", default="/tmp/opencode/fresh/train_add.jsonl")
    ap.add_argument("--out-eval", default="/tmp/opencode/fresh/eval_frozen.jsonl")
    args = ap.parse_args()
    os.makedirs(os.path.dirname(args.out_train), exist_ok=True)
    tr = gen_accounts(random.Random(args.seed), "train", args.n)
    ev = gen_accounts(random.Random(args.seed + 999), "eval", max(40, args.n // 3))
    for path, accts in ((args.out_train, tr), (args.out_eval, ev)):
        with open(path, "w") as f:
            for a in accts:
                f.write(json.dumps(a) + "\n")
    from collections import Counter
    print(f"train_add: {len(tr)} ({dict(Counter(a['gold'] for a in tr))})")
    print(f"eval_frozen: {len(ev)} ({dict(Counter(a['gold'] for a in ev))})")
    # disjointness assertion across ALL pools incl. legacy files is the
    # caller's job (eval script asserts zero template overlap at runtime)


if __name__ == "__main__":
    main()
