---
title: "ATC Game & Staffed Stations"
description: "Let a human controller work the World's traffic: staffed stations hand chosen positions to the player while the AI runs the rest, the per-aircraft manual toggle, and the airport map's scored ground-and-tower game."
order: 11
section: "traffic"
---

# ATC Game & Staffed Stations

A human can work the World's traffic as its controller. The usual way is to **staff stations**: the player takes chosen ATC positions of an airport and the AI keeps working the rest. A single aircraft can also be taken by hand, and the airport map has a small scored game of its own.

## Staffed stations

`World.SetStaffed([]world.StaffedStation{...})` (`PUT /api/stations/staffed`, a JSON list replacing the one in use) sets the stations players work; an empty list makes everything automatic again. `World.Staffed()` (`GET /api/stations/staffed`) lists them.

```go
w.SetStaffed([]world.StaffedStation{
    {ICAO: "LKPR", Position: "tower"},                 // the whole position
    {ICAO: "LKPR", Station: "Ruzyne Ground North"},    // one station of a position, by name
})
```

A `StaffedStation` is a whole position (`Position`: "delivery", "ground", "tower", "approach", …) or one station of it by its radio name (`Station`), at an airport (`ICAO`). Several entries make a band-box: one player working several stations. The stations of an airport and their sectors are its ATC stations (`GET /api/stations`, `PUT /api/stations`, a local `DataDir/stations.json` over the scenery's frequencies): a position may be split into sectors, such as Ground North and South by taxiway or an apron by area.

**What it does.** Once a second, every aircraft of ours is checked against the staffed stations by the position and station working it now:

- **On a staffed station** it is the player's: the AI gives it nothing (no clearances, speeds or vectors), as the per-aircraft manual toggle does. Its crew still calls on its own and flies its last clearance, and it keeps its place in the landing sequence.
- **Delivery staffed:** a departure calls for its en-route clearance, and the AI does not answer. The view offers the action `clearance`, which gives it (`World.Phrase(id, "clearance")` is its wording); delivery then hands it to ground. The view names delivery as its position until the clearance is given, the position allowed to clear it in network play.
  - **Amended:** `World.GiveClearance(id, ClearanceAmend{Runway, SID, LevelFt})` (`POST /api/control/{id}/clearance?runway=06&sid=…&level=4000`) gives it off another runway, with the SID named or the one off that runway from the same fix, and with a lower initial climb, which tower then keeps. It is said as applied: "DOBE 7D departure, runway 06, climb via SID to 4000 feet". `GET /api/control/{id}/clearance/phrase` with the same `?runway=&sid=&level=` says it the same way before it is given, applying nothing, and refuses (422) what the POST would refuse, such as a SID not off that runway.
- **Approach staffed:** an arrival's first call goes unanswered, and its STAR clearance waits for the action `clearance`. The crew flies its flight plan meanwhile. Without an approach clearance it asks for one about 3 minutes before the end of its STAR, its clearance limit, and holds there. The action `approach` clears it onto the approach.
- **Approach staffed, en route:** an arrival still en route to its STAR entry (flown by MSFS AI, not handed to approach yet) takes `speed`, `heading`, `descend` and `climb` from the player: `POST /api/approach/{icao}/{callsign}/{action}` with the same body as on its STAR (`{"kts":260}`, `{"heading":290}` with `"turn"`, `{"ft":11000}`, `"expedite"`). Approach says it and the crew reads it back. It is flown on its waypoint chain from where it is, at most the speed told, a heading for 30 NM and then "resume own navigation direct (fix)" to the named point of its route nearest there, a descent at about 3° (twice as steep when expedited) to the level told and held there. It keeps its place in the landing sequence and is handed over at its STAR entry as before; the AI no longer paces it behind the arrival ahead. Not staffed, an en-route arrival still answers 404/409 as before. In network play only the approach player, or the one staffing approach, may instruct it (403 otherwise).
- **Departure staffed:** handed over after take-off, a departure climbs to the level of its clearance and levels there. Its crew asks for its cruising level. The action `climb` (`?level=` feet) clears it on. A climb the conflict watch stopped, before departure was staffed or as the safety net, stays stopped at that level until the player clears it on, or the AI does once departure is not staffed (#1665).
- **Landing:** on a staffed station, the crew goes around without the player's `land`, as it does without the AI tower's.
- **Handing over:** leaving a staffed station, the crew stays on the player's frequency until the action `handoff` ("contact Ruzyne Tower 134.56"). A station with `AutoHandoff` hands off by itself, as the AI does.
- **Leaving the staffed stations** (handed to a position the AI works) it goes back to the AI from its current state, and a request still waiting is answered, a departure clearance too.
- **Its own toggle wins:** an aircraft set manual or automatic by hand (below) is left as set.

`ControlView.Actions` follows the crew: on the stand, nothing until it has its IFR clearance and has called, then what it called for. `ControlView.Request` says what it called for. A clearance ahead of the crew is still taken, as a controller can expedite; `ControlView.ClearedEarly` lists those, so a host can warn or score them. An aircraft cleared early gets no "contact ground" after its late IFR clearance (#1308).

`ControlView.ActionParams` names the offered actions that need a query parameter: `upto` and `vacate` need `node`, `climb` needs `level`. `upto` or `vacate` without `node` answers 400 (#1308).

A clearance is taken at once and said when the frequency clears. Until then `ControlView.SayingUntil` holds when what is booked for that aircraft has been said, so a host can show it as queued; `GET /api/radio` lists a queued transmission with its `at` in the future (#1312).

An arrival's `Actions` follow its phase the same way: `land` and `goaround` while it is in the air, `vacate` with them and on through the landing roll, and the ground clearances from the moment it is off the runway. It becomes ground's at `ArrivalVacating`, not at the full stop, so a staffed tower hands it on as it leaves the runway rather than after it has parked on a taxiway waiting.

`vacate` names the exit, as `taxi` and `upto` name a point: `POST /api/control/{id}/vacate?node=N`, where N is any node on the exit — the turn-off, the taxiway behind it, or the runway centreline where it begins. `?side=left` or `?side=right` takes the first exit on that side it can make, and is said with the exit it takes. It is the tower's word until the aircraft is off the runway (`ErrExitFixed` after that); on the roll the braking is planned again to the new exit. An exit already passed or one it cannot slow down for is refused (`ErrExitTooClose`), and so is one it cannot vacate by at any speed, because its wings do not fit or the turn is too sharp (`ErrExitTooTight`).

Some clearances take a word more:

- **Expedite:** `POST /api/control/{id}/climb?level=12000&expedite=1` is "expedite climb to FL 120", flown at 3000 ft/min; `&through=8000` is "climb to FL 120, expedite through FL 80", at that rate as far as 8000 ft. Approach takes the same in its body: `POST /api/approach/{icao}/{callsign}/descend` with `{"ft":4000,"expedite":true}` or `"throughFt"`, and `speed` with `"expedite":true`, which changes only what is said.
- **Transponder:** `POST /api/control/{id}/squawk?code=4521` gives any of ours a new SSR code: "squawk 4521", read back, and `ControlView.squawk` is that code from then on. Four octal digits, never 7500, 7600 or 7700, and not while it squawks its emergency (422). `POST /api/control/{id}/ident` is "squawk ident": `ControlView.ident` is true for 18 s (the Mode S identification pulse), in the air only. Neither takes the aircraft over from the automatic controller.
- **Direct to a fix by name:** an arrival on its STAR, `POST /api/approach/{icao}/{callsign}/direct` with `{"fix":"PR512"}`; a departure handed over, `POST /api/control/{id}/direct?fix=GOLOP`. The fix is one of its own route's, ahead of it; any other name is refused (`ErrFixNotAhead`). "Cleared direct to PR512", and it flies there and on along its route. An arrival may also be sent to a fix of its final, the ones `ControlView.airFixes` lists there (`CI24`, `FF24`): it flies to the fix, then the final from it. The turn onto the final at the fix may be at most 90° at an intermediate fix and 30° at the final approach fix (PANS-OPS, Doc 8168 Vol II); a sharper one is refused with `ErrFinalTurn`, a fix inside the point the final is joined at (8 NM and on) with `ErrFixInsideJoin`, and a fix it is already past with `ErrFixNotAhead`. Each says why ("FF24 from here is a 77° turn onto the final, at most 30° at the final approach fix").
- **Turn direction:** a heading may say which way to turn, "turn left heading 270" (Doc 4444 12.4.1.3): `POST /api/approach/{icao}/{callsign}/heading` with `{"heading":270,"turn":"left"}`, or `POST /api/control/{id}/heading?heading=270&turn=left` for a departure handed over (also on an en route arrival). It turns that way, the long way round if that is the way: its waypoints are laid on a standard turn. With no `turn` it takes the shorter turn, as before. Anything but `left` or `right` is 400 (`ErrTurn`). `GET /api/control/{id}/heading/phrase?heading=270&turn=left` says it.
- **Climb an arrival:** `POST /api/approach/{icao}/{callsign}/climb` with `{"ft":5000}` is "climb to 5000 feet": after a go-around, to stop a descent, for separation. It flies the rest of its STAR at that level until told to descend (the final's own points are not raised); a route re-planned on the way up keeps the climb. `"expedite"` and `"throughFt"` as for `descend`. A level at or below where it is (within 100 ft) is refused. A departure's `GET /api/control/{id}/climb/phrase?level=…` says its climb too.
- **Before the final, whatever brought it in:** an arrival with only its final's align and join points ahead (a STAR that ends where the final is joined, EDDM LAND2A at MIQ; one sent direct to the final) still takes a heading, a speed, a climb or descent and a direct to a fix of the final while more than 3 NM (`traffic.FinalOpenNM`) from the align point. A level is held to where a 3° descent meets the final; one below the final's height there, or with no room for it, is refused with the reason.
- **Present heading:** `POST /api/approach/{icao}/{callsign}/heading` with `{"present":true}`, or `POST /api/control/{id}/heading?present=1` for a departure handed over: "continue present heading", the heading it flies now, off its route, as any heading.
- **Take-off:** `takeoff?immediate=1` is "cleared for immediate take-off"; `takeoff?nodelay=1` is "no delay", with the distance of the nearest arrival on final within 10 NM. The crew does not linger on either. Both work on `GET …/takeoff/phrase` too.
- **Landing:** `land` names the traffic by itself: "cleared to land, traffic departing ahead" with a departure on its roll on that runway, "traffic landing ahead" with an arrival on its landing roll or under 3 NM from the threshold ahead in the sequence.
- **A limit by name:** `upto?taxiway=B` holds short where its route next meets B, instead of a node ("taxi via A, hold short of B"); 422 if the route does not meet it. A limit given by node is said as the taxiway crossing there, or "the marked point" where none does.
- **Line up while taxiing:** `lineup` is offered to a taxiing departure once the runway is the next thing it meets, with no limit or crossing on the way and 800 m or less to go. Further out it is still withheld, and `takeoff` stays withheld until the holding point.


The player gives clearances through the same calls as any host: `World.Clear(id, action)` (`POST /api/control/{id}/{action}`), `World.Approach(icao, callsign, action)` for the arrivals' sequence, `World.ApproachDescend(icao, callsign, ft)` for a lower level on the STAR (said against the transition altitude, never a climb), and `World.Phrase(id, action)` for what a clearance would say. Each is said on the radio with its readback, as the automatic controllers' are.

**Modes.** `StaffedStation.Mode` is what the AI does on the station when an aircraft on it is predicted to lose separation. In every mode the routine clearances, speeds, levels and vectors stay the player's, and the AI gives no traffic information there either.

- `assist` (also `""`, the default): an alert. `World.Alerts()` (`alerts` in `GET /api/separation`) lists each conflict of the player's aircraft with its pair, the time to the loss of separation, the staffed callsigns and their modes. `Suggested` is what the AI would say first, worded as on the radio: to an en-route aircraft or a departure its resolution (a level, a heading, a crossing restriction); to the arrival landing later of two on their STARs, a stop of its descent above the other well out, else a speed for spacing ("number 2, for spacing reduce speed to 180 knots"). The AI does nothing about it.
- `silent`: no alert, nothing from the AI.
- `safetynet` (`safety-net` too): an alert with a `Deadline`, at least 30 s after the alert, 1 minute after the player's last instruction to either aircraft, and 2 minutes before the earliest loss predicted. Is the conflict still predicted then, the AI resolves it as for its own aircraft: a level, a crossing restriction, a speed, a vector. The alert shows `SafetyNet`, the log says so, the resolution in `GET /api/separation` is marked `safetyNet`, and the safety net's calls carry `Params["by"] = "safetynet"` so a game can show who said them.

What follows the safety net's change is the player's again (#1662). To an aircraft en route, a level or speed change ends back on the level or speed the player cleared; with none cleared, and for a heading, the change is held until the player instructs it, or until its station is no longer staffed and the AI gives it its route again.

An aircraft taken over by hand (its manual toggle, or a clearance from the user off the staffed stations) has no station mode: silent.

**Network play.** Each player staffs their own stations. `PUT /api/stations/staffed?as=tower` (or the `X-ATC-Position` header), or `World.SetStaffedBy("tower", list)` in Go, sets the stations of the player playing as `tower` and leaves the other players' as they are; an empty list gives that player's stations back to the AI. Each entry is kept with `By`, the player. Without `as` (the host), the list replaces everything, as before.

- A player clears the aircraft on every station they staff, whatever position they play as: a tower player band-boxing ground gives the ground clearances too.
- On a station a player staffs, only that player clears. The position's own client is refused there as well.
- A single station staffed by one player (Ground North) wins over its whole position staffed by another (ground).

## One aircraft by hand

`POST /api/control/{id}/manual?on=1` puts a single aircraft under the user's control; `?on=0` gives it back to the automatic controllers, and a request it is waiting on is answered. On the airport map this is the aircraft card's manual switch. In network play only the position working the aircraft may change it.

## The airport map's game

The [airport map](airport-layout.md#seeing-it-on-a-map) has a small scored game of its own: you work ground and tower at one airport while the game spawns the traffic.

```bash
go run -C cmd/airport-map .
# open http://127.0.0.1:8080/?icao=LKPR, then Schedule → ATC game → Start game
```

- A new flight appears every few minutes (the interval ±30 %), alternating departures and arrivals, at most 8 at a time.
- **Departures** appear on a free stand that fits them (airline from the call sign) with a SID for the runway, and wait for your **Pushback**.
- **Arrivals** appear at the entry of a STAR for the runway; MSFS AI flies the STAR and the approach transition, the injected approach takes over on final. After landing they wait clear of the runway for your **Taxi**.
- Every aircraft holds at each clearance: pushback, taxi (or a progressive taxi by clicking route points), crossings, line up, take-off. When something is in the way: **Hold position**, **Go around**, **Abort take-off** ([ATC Commands](traffic-commands.md)).
- Aircraft keep their own distance on the ground (they queue and give way at crossings), but they do not think for you on the runway.

| Score | Points |
|---|---|
| Departure airborne, arrival on its stand | +10 |
| A flight waiting for your clearance over a minute: what its crew asked for, on a position you work (its IFR clearance on delivery, a pushback, a start-up or taxi once asked for, holding short, lined up, at its limit); not while a line-up or take-off you gave is held for traffic still on the runway | −1 every 30 s |
| Wingtip separation lost on the ground (safe zones overlap, one of them moving) | −50 |
| Two aircraft on one runway (lining up, lined up or rolling, landing or rolling out), one of them yours | −100 |
| An arrival within 10 NM of the threshold closer behind the one ahead than its spacing on final, with approach yours | −25 |
| An arrival going around for want of a landing clearance (one held for traffic still on the runway is not counted) | −50 |
| An arrival going around for runway lights you left off | −50 |

The same conflict counts again only after a minute. A spawn refused for want of a procedure on the runway (or any reason but stands) is tried again 10 s later as another flight, up to 3 times, before the next interval. With every suitable stand taken the field is full: the flight drawn waits for a stand, said once ("LKPR full: no free stand for …"), tried again every 20 s, and no other flight is drawn meanwhile. A game's departure boards until its IFR clearance is given (`turnaround` "boarding"); its doors then close (`closing`, `traffic.DoorsCloseTime`) and its crew calls for the push as it is `ready`, with its tug at the nose by then. A crew cleared to line up looks before it enters: with someone on the runway or entering it, or another departure cleared onto the same runway going first, it holds short (`departHeld`) and lines up once the runway is clear. Of the departures cleared onto one runway, one at a time goes, decided for all of them at once: one holding short before one still taxiing, then the first cleared; two lined up abreast never wait for each other (the first cleared goes). A go-around for a landing clearance you gave and the engine held for traffic still on the runway (`landHeld`) is not charged as no clearance. The panel shows the score, flights handled and the next flight; the events log what happened, and the traffic log file keeps every clearance.

`GET /api/game` returns the state (`on`, `icao`, `runway`, `intervalSec`, `score`, `handled`, `spawned`, `started`, `nextInSec`, the last 40 `events`, `waits`, `rules`, and for a debrief `tally`, `eventLog`, `lastSeq`, `endedAt` and `durationSec`); `POST /api/game` with `{"on": true, "icao": "LKPR", "runway": "24", "intervalSec": 180}` starts it, `{"on": false}` ends it. An empty `runway` means the runway in use. `waits` are the aircraft waiting on you now, as the game times them: one per aircraft, `{"id", "tail", "pos", "what", "since", "chargedFrom", "nextChargeAt"}`, `pos` and `what` as the charge's event says them ("delivery", "its IFR clearance"), the times in traffic time (`GET /api/schedule` `now`, RFC 3339): waiting since `since`, free until `chargedFrom` (60 s later), the next point due at `nextChargeAt` (then every 30 s), taken at the game's first tick (once a second) after it. One held for traffic on the runway it was cleared onto, or a departure before its STD, is not timed and not listed. Without `intervalSec` a flight comes about every 3 minutes; `"intervalSec": 0` spawns none and scores the traffic the host makes, from the schedule for example.

The table above is the game's default rules (`world.DefaultGameRules`). `POST /api/game` may override any of them for the game it starts with `"rules": {…}`; those not given keep their default, and `GET /api/game` serves the rules in force as `rules`, the defaults before any game:

| Rule | Default | Meaning |
|---|---|---|
| `flightPoints` | 10 | a departure airborne, an arrival on its stand |
| `waitGraceSec` | 60 | a flight waits for your clearance this long for free… |
| `waitEverySec` | 30 | …then costs `waitPenalty` this often (at least 1) |
| `waitPenalty` | 1 | |
| `separation` | 50 | wingtip separation lost on the ground |
| `incursion` | 100 | two aircraft on one runway |
| `spacing` | 25 | spacing on final short |
| `noLanding` | 50 | a go-around for want of a landing clearance, or for runway lights left off |
| `gapUnused` | 25 | a gap the player's tower asked approach for and left unused: the arrival behind it landed with its departures still waiting (#1780) |
| `gapRefused` | 25 | a gap the player's approach refused while an arrival could still lose the time (#1780) |
| `maxActive` | 8 | no new flight while this many of the game's are active (at least 1) |

Points and penalties are given as positive numbers (a penalty is taken off the score); 0 switches one off. A rule out of range is refused (400), and rules sent to a game already running are refused (409): they are set as it starts.

For a debrief, `GET /api/game` serves the score as data:

- `tally`: one row per scoring kind, always every scoring kind in this order, `{"kind", "label", "count", "points"}`: `flight` (Flights handled), `wait`, `separation`, `incursion`, `spacing`, `noLanding`, `lighting`, `gapUnused`, `gapRefused`; a kind that did not happen counts 0. The points sum to `score`.
- `eventLog`: the game's events as data, `{"seq", "at", "kind", "points", "tails", "text"}`: `at` in traffic time, `kind` a scoring kind or `started`, `over`, `spawned`, `full`, `refused`, `emergency`, `tails` the call signs it is about (two for a conflict, the one behind second on final), `text` the event's line without its points. The last 40 without a query; `GET /api/game?since=<seq>` serves every event after `seq` (the last 1000 are kept, `seq` rises across games), and `lastSeq` is the latest.
- `endedAt`: when the game was over, in traffic time (`null` while it runs); `durationSec`: from `started` to then, or to now while it runs.

The `events` lines are unchanged.

**Emergencies.** `POST /api/game` with `"emergencyMeanMin": 8` has the game's airport's arrivals declare emergencies by themselves, one every 8 traffic minutes on average; omitted or 0, none (the default). None comes in the first 3 traffic minutes of a game; the first within the mean after that, each next 0.5 to 1.5 means after the last. When one is due, an arrival on its way in (`approaching`) not already squawking 7700 is drawn and declares one of the six kinds as `POST /api/emergency` would, its MAYDAY or PAN PAN by the kind ([Emergencies](traffic-emergencies.md)); with none on its way in, the next is timed anew. Each is an `emergency` event (`tails` its call sign, no points). `GET /api/game` serves `emergencyMeanMin`.

**One flight now.** `POST /api/game/flight` spawns one of the game's flights at once, at its airport and runway, as a tutorial needs: `{"kind": "arrival", "model": "FSLTL_SBAI_BCS3_CSA-Lines", "tail": "CSA42T", "spawnNm": 15}`. It counts as the game's own: in `spawned`, a `spawned` event, handled and charged like the rest, the player's to clear, and back to automatic control at game over. Only `kind` (`arrival` or `departure`) is required; the rest are drawn as the game draws its flights. `tail` is taken when it is a call sign (2 to 8 letters and digits) no aircraft of ours flies, else the drawn one is; `spawnNm` (arrivals only) has it appear that far out on final, straight in, instead of at its STAR's first fix. It replies with the flight's `ControlView` (as `POST /api/control`); 409 with no game running, 400 for a request that is not one, 422 when it cannot be spawned (no stand, its way in blocked: try again).

The game spawns its own flights and gives you every clearance. For traffic that runs by itself from a timetable, with you on some stations only, use staffed stations with the [Traffic Manager](traffic-manager.md)'s schedule.
