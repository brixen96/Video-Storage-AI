# AI Influence Mod — Project Reference

> Pointer target from `/memories/ai_influence_project.md`. Verified 2026-12-02 against SubModule.xml + save_data.

## Install
- **Game root**: `C:\SteamLibrary\steamapps\common\Mount & Blade II Bannerlord`
- **Active mod**: `Modules\AIInfluence\` — **v7.1.1**
- **Old backup**: `AIInfluence_old\` (v6.0.2, reference only — do not edit)

## Campaigns (`Modules\AIInfluence\save_data\`)
| ID | Status | Notes |
|---|---|---|
| `MvPoayqM6ssw` | 🟢 **ACTIVE** | Vanilla world, stock rulers. All RP/NSFW on Empress Rhagaea (`lord_1_14`). Player description written (Emil, 19, Battanian raised by Aserai Swordwomen). 292 files. |
| `Wcpm8LZyCUVL` | 🧪 Test | 7.1.x defaults, empty `playerdescription.txt`. Reference for the NEW prompt structure. 172 files. |

Old campaigns (`3JcqJ0M0O6P4`, `ixPXqtjKED5h`, `fKbwkqA8AcIB`) no longer exist on disk.

## Prompt layout (per-campaign, NOT module-level)
`save_data/<campaign>/prompts/` — subfolders: `actions`, `character_creation`, `character_development`, `dialogue_scene_images`, `diplomacy_internal_thoughts`, `dynamic_events_generator`, `dynamic_events_internal_thoughts`, `dynamic_event_images`, `group_conversation`, `internal_thoughts`, `json_output`, `kingdom_statement`, `memory`, `npc_initiative`, `player_lessons`, `rules`, `scene_conversations`, `unique_role_characters`, `world_data`.

`prompts/rules/`: `dialoguemission.txt` (verbatim mission), `actionrules.txt` (user rules, empty default), `battlecombatrules.txt`, `eventsgeneratorrules.txt`, `kingdomstatementrules.txt`.

Content Editor (Esc → AI Influence Settings) edits these same files; backups land in `.content_editor_backups/`.

## User Profile (mod context)
- Bannerlord AI Influence mod expert; non-native English speaker — use simple words
- Prefers raw, direct NSFW content
- **In-game AI max input: 2048 characters** — aim for ~2000 per paste-able dialogue unit
- **Longer = more details** — freeze time to stare, think, admire. No rush.

## CURRENT DIRECTION: "Me and Rhagaea against the world"
- **VANILLA world** — stock rulers, stock world.txt. NOT the old Amazon Calradia.
- **ALL RP + NSFW on ONE NPC: Empress Rhagaea** (Southern Empire, `lord_1_14`).
- Old campaigns + Amazon world = **abandoned**. Don't touch them.
- Reason: talking to many NPCs is too time-consuming. One deep relationship.

## 7.1.x facts
- **`actions[]` REMOVED (7.1.0) → "deeds form"** — NPCs answer a short deeds form built every turn from what they can really do. Deeds in a `deeds` field. In scenes some deeds happen at a word via `[[mark]]`. RAG: MCM → RAG → Action RAG → "Enable Action RAG" (Player2 backend) shows only relevant rare deeds; otherwise full form each time.
- **`navigate:`/`talk:` gone** → `go_to:<id>,lead:true` / `go_with:<id>` (7.0.x) → now just deeds-form `where`/`go` fields.
- **NPC meetings (7.1.0): happen on the map for real** — NPC rides to talk, both stay together, can hand troops/prisoners, can end in skirmish. MCM: News & Information → "NPC Meetings at the Same Time" (1–3).
- **NPCs can write real letters after meetings** — even with "NPC Initiative" off.
- **Rulers' statements (7.1.0): rewritten as a document of state** — ruler decides first, then writes; no abuse/stage remarks.
- **Crown tax (7.1.0):** share of fief income paid to ruling clan; base rate MCM 5-25% default 10%.
- **Births & children (7.1.1):** father can be named (mother's word + man's consent); out-of-wedlock child stays with mother until named.
- **Battle command rebuilt (7.1.1):** commanders act, chain of command, named captains, hearing distance 15m. MCM → Battle Tactics AI.
- **Quests have their own AI model** (7.1.0): MCM → AI Connection → Player2 → Models per Task → "Quests".
- **Diplomacy RAG (7.1.0):** latest situations shown in full, older found by archive search. MCM → RAG → Diplomacy RAG (on by default, 5 each). Needs Player2 backend.
- **News importance 1–4** (place/court/realm/world).
- Events/statements live in `aiinfluence_campaign_diplomacy.json`.
- Existing campaigns keep OLD prompts — must reset in Content Editor for new systems (deeds, statements, events, gestures, memory book, speech habits).

## 7.0.x facts (still mostly true)
- **No two-phase router** — single prompt assembly.
- **`CharacterDescription` deprecated** — use `AIGenerated*` fields (Personality, Backstory, Values, Drives, CognitiveStyle, SocialBehavior, Naivety, Religion, Reputation, Secret, SpeechQuirks, SampleLines). Only EMPTY fields filled by AI; filled ones never overwritten (except by character development).
- **New:** `CharacterArchetypes` (199 in `world_data/archetypes.json`), `CharacterMorality/Profanity/Piety`, `CharacterVoice` (speech habits in `world_data/voices.json`).
- **Romance (7.0.6+): NPC self-manages romantic interest** — raises when courting you, accepting courtship, or moved by your words. `romance:flirt|romance`; intimacy needs RomanceLevel ≥ 40.
- **Player lessons (7.0.5+):** correct Rhagaea; lesson persists in `save_data/player_lessons.txt` (20 lines default, 5-50 MCM).
- **NPC letters (7.0.4+):** paper UI; settings in NPC Initiative → NPC Letters and Requests to Talk.
- **Character growth:** NPCs change after meaningful events (motives, social, personality; NOT backstory/speech).
- 7.0.4: courts/judgement, dungeon+escape; 7.0.5: hospitals/herbs, diseases rebalanced; 7.0.6: NPC info exchange = face-to-face simulated meetings.

## Mod Architecture
- In-game AI = DeepSeek V4 Flash (same model as me)
- NPC schema: identity + AIGenerated* + Knowledge + Social (CounterpartySocial) + Romance + Combat + Pending + Location + Forces + Memory + Health + Quests
- Player = "main_hero"
- Hot reload: most prompt files reload without restart
- 9 kingdoms: empire(Northern/Lucon), empire_s(Southern/**Rhagaea**), empire_w(Western/Garios), aserai(Sultan Unqid), battania(High King Caladog), khuzait(Monchug Khan), sturgia(Grand Prince Raganvad), vlandia(King Derthert), nord(King Halthdar)
