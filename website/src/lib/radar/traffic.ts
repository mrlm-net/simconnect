// A small, deterministic picture of LKPR traffic for the home-page radar scope.
//
// Everything is a pure function of the clock: an aircraft is a path (waypoints
// with altitude and ground speed) and a start time, and its position at any t is
// solved in closed form. The static snapshot (server render, reduced motion) and
// the animation are the same code, and the circuit never drifts out of its slot.
//
// Geometry: nautical miles, origin at the aerodrome reference point, x east,
// y south (screen). Runway 06/24, 2 NM, landing direction 244° true.

export type Kind = 'arr' | 'dep' | 'vfr' | 'ovf';

export interface Waypoint {
	x: number;
	y: number;
	alt: number; // ft MSL
	gs: number; // kt
}

interface Path {
	wps: Waypoint[];
	len: number[]; // segment lengths, NM
	dur: number[]; // segment durations, s
	total: number; // NM
	time: number; // s
}

export interface Aircraft {
	id: number;
	kind: Kind;
	callsign: string;
	type: string; // ICAO type with wake category, e.g. B738/M
	path: Path;
	appear: number; // sim time the target shows
	t0: number; // sim time it starts along the path (holds at wps[0] before)
	gone: number; // sim time it leaves the picture
	loop?: number; // period, s: the circuit repeats
}

export interface Target {
	id: number;
	kind: Kind;
	callsign: string;
	line2: string;
	x: number; // scope px
	y: number;
	trail: { x: number; y: number }[];
}

export interface Transmission {
	t: number;
	who: string;
	text: string;
}

export const ELEV = 1247; // LKPR, ft
export const PX_PER_NM = 32; // scope radius 192 px = 6 NM
export const RINGS_NM = [2, 4, 6];
export const ARRIVAL_GAP = 150; // s between landings
export const CIRCUIT_EVERY = 3; // the Cessna takes the middle of every third gap
export const HISTORY_S = 16; // a history dot every 16 sim seconds
export const HISTORY_DOTS = 5;

const RAD = Math.PI / 180;
// Unit vector along the landing direction for 24, and to its left (where the
// left-hand circuit is flown).
const HDG = 244;
const D = { x: Math.sin(HDG * RAD), y: -Math.cos(HDG * RAD) };
const L = { x: Math.sin((HDG - 90) * RAD), y: -Math.cos((HDG - 90) * RAD) };

/** A point a NM along the landing direction (24 threshold at -1) and c NM left of it. */
export function rwy(a: number, c: number) {
	return { x: a * D.x + c * L.x, y: a * D.y + c * L.y };
}

export const toPx = (p: { x: number; y: number }) => ({ x: 200 + p.x * PX_PER_NM, y: 200 + p.y * PX_PER_NM });

// Altitude on a 3° glide (318 ft/NM), 50 ft over the 24 threshold at a = -1.
const glide = (a: number) => Math.round(ELEV + 50 + 318 * Math.max(0, -1 - a));

function wp(a: number, c: number, alt: number, gs: number): Waypoint {
	return { ...rwy(a, c), alt, gs };
}

function makePath(wps: Waypoint[], speedScale = 1): Path {
	const scaled = wps.map((w) => ({ ...w, gs: w.gs * speedScale }));
	const len: number[] = [];
	const dur: number[] = [];
	for (let i = 0; i < scaled.length - 1; i++) {
		const a = scaled[i];
		const b = scaled[i + 1];
		const l = Math.hypot(b.x - a.x, b.y - a.y);
		len.push(l);
		dur.push(segTime(l, a.gs / 3600, b.gs / 3600));
	}
	return { wps: scaled, len, dur, total: sum(len), time: sum(dur) };
}

const sum = (xs: number[]) => xs.reduce((s, x) => s + x, 0);

// Speed varies linearly with distance over a segment: v(s) = v0 + g·s.
// Then t(s) = ln(v(s)/v0)/g, and s(t) = v0·(e^(g·t) − 1)/g.
function segTime(l: number, v0: number, v1: number) {
	if (l === 0) return 0;
	const g = (v1 - v0) / l;
	return Math.abs(g) < 1e-9 ? l / v0 : Math.log(v1 / v0) / g;
}

function segDist(l: number, v0: number, v1: number, t: number) {
	const g = (v1 - v0) / l;
	return Math.abs(g) < 1e-9 ? v0 * t : (v0 * (Math.exp(g * t) - 1)) / g;
}

/** Where along the path, and how fast, how high, t seconds after it started. */
function stateAt(p: Path, t: number) {
	let i = 0;
	let rem = Math.max(0, t);
	while (i < p.dur.length - 1 && rem > p.dur[i]) {
		rem -= p.dur[i];
		i++;
	}
	const a = p.wps[i];
	const b = p.wps[i + 1];
	const l = p.len[i];
	const s = l === 0 ? 0 : Math.min(l, segDist(l, a.gs / 3600, b.gs / 3600, Math.min(rem, p.dur[i])));
	const f = l === 0 ? 1 : s / l;
	return {
		x: a.x + (b.x - a.x) * f,
		y: a.y + (b.y - a.y) * f,
		alt: a.alt + (b.alt - a.alt) * f,
		gs: a.gs + (b.gs - a.gs) * f,
		trend: Math.sign(Math.round((b.alt - a.alt) / 100))
	};
}

// --- Who flies ---------------------------------------------------------------

// ICAO designator, radiotelephony, types it brings to Prague, alphanumeric flight ids?
const AIRLINES: [string, string, string[], boolean][] = [
	['CSA', 'CSA Lines', ['A320/M', 'A20N/M', 'BCS3/M'], true],
	['TVS', 'Skytravel', ['B738/M', 'B38M/M'], true],
	['RYR', 'Ryanair', ['B738/M', 'B38M/M'], true],
	['WZZ', 'Wizz Air', ['A320/M', 'A321/M', 'A21N/M'], true],
	['EZY', 'Easy', ['A319/M', 'A320/M', 'A20N/M'], true],
	['DLH', 'Lufthansa', ['A320/M', 'A20N/M', 'CRJ9/M'], true],
	['AUA', 'Austrian', ['E195/M', 'A320/M'], false],
	['KLM', 'KLM', ['E190/M', 'E295/M', 'B738/M'], false],
	['AFR', 'Airfrans', ['A320/M', 'BCS3/M'], false],
	['BAW', 'Speedbird', ['A320/M', 'A20N/M', 'A321/M'], false],
	['SWR', 'Swiss', ['BCS3/M', 'A20N/M'], false],
	['LOT', 'Pollot', ['E195/M', 'B38M/M'], false],
	['FIN', 'Finnair', ['A321/M', 'A320/M'], false],
	['THY', 'Turkish', ['A321/M', 'A21N/M', 'B38M/M'], false],
	['SAS', 'Scandinavian', ['A20N/M'], false],
	['QTR', 'Qatari', ['B788/H', 'A359/H'], false],
	['UAE', 'Emirates', ['B77W/H'], true]
];

// Long-haul overhead, nowhere near the field.
const OVERFLIERS: [string, string[]][] = [
	['UAE', ['B77W/H', 'A388/J']],
	['QTR', ['B77W/H', 'A35K/H', 'B789/H']],
	['SIA', ['A359/H', 'B78X/H']],
	['ETD', ['B789/H', 'B78X/H']],
	['CPA', ['A35K/H', 'A359/H']],
	['KAL', ['B77W/H', 'B789/H']],
	['THY', ['A333/H', 'B77W/H']],
	['DLH', ['A359/H', 'B748/H']],
	['FDX', ['B77L/H', 'MD11/H']],
	['CAL', ['A359/H']],
	['AIC', ['B788/H']],
	['UPS', ['B763/H', 'B748/H']]
];

const GA_TYPES = ['C172/L', 'C152/L', 'P28A/L', 'DA40/L'];
const LETTERS = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ';
const PHONETIC: Record<string, string> = {
	A: 'Alfa', B: 'Bravo', C: 'Charlie', D: 'Delta', E: 'Echo', F: 'Foxtrot', G: 'Golf', H: 'Hotel',
	I: 'India', J: 'Juliett', K: 'Kilo', L: 'Lima', M: 'Mike', N: 'November', O: 'Oscar', P: 'Papa',
	Q: 'Quebec', R: 'Romeo', S: 'Sierra', T: 'Tango', U: 'Uniform', V: 'Victor', W: 'Whiskey',
	X: 'X-ray', Y: 'Yankee', Z: 'Zulu'
};
const spell = (s: string) => [...s].map((ch) => PHONETIC[ch] ?? ch).join(' ');

/** mulberry32: small, seedable, good enough for callsigns. */
export function rng(seed: number) {
	let a = seed >>> 0;
	return () => {
		a = (a + 0x6d2b79f5) >>> 0;
		let t = a;
		t = Math.imul(t ^ (t >>> 15), t | 1);
		t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
		return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
	};
}

type Rand = () => number;
const pick = <T>(r: Rand, xs: T[]) => xs[Math.floor(r() * xs.length)];
const int = (r: Rand, lo: number, hi: number) => lo + Math.floor(r() * (hi - lo + 1));

function flightId(r: Rand, alnum: boolean) {
	if (alnum && r() < 0.6) {
		// e.g. 4MK, 81CV — the alphanumeric ids airlines use to keep similar numbers apart
		return `${int(r, 1, 99)}${pick(r, [...LETTERS])}${r() < 0.7 ? pick(r, [...LETTERS]) : ''}`;
	}
	return String(int(r, 1, r() < 0.5 ? 999 : 9999));
}

// --- The airport today ---------------------------------------------------------

export interface Weather {
	atis: string;
	windDir: number;
	windKt: number;
	qnh: number;
}

export function weather(r: Rand): Weather {
	return {
		atis: pick(r, [...LETTERS.replace('X', '')]),
		windDir: int(r, 22, 27) * 10, // westerly: that is why 24 is in use
		windKt: int(r, 4, 14),
		qnh: int(r, 1004, 1027)
	};
}

export const windText = (w: Weather) => `${String(w.windDir).padStart(3, '0')}${String(w.windKt).padStart(2, '0')}KT`;

// --- Paths ---------------------------------------------------------------------

const TOUCHDOWN = -0.8;

function arrivalPath(r: Rand): Waypoint[] {
	const tail = [
		wp(-3, 0, glide(-3), 155),
		wp(TOUCHDOWN, 0, ELEV, 135),
		wp(-0.1, 0, ELEV, 25), // rollout
		wp(-0.02, -0.14, ELEV, 15) // vacate to the north
	];
	const entry = pick(r, ['straight', 'left', 'right']);
	if (entry === 'straight') {
		return [wp(-11, 0, 5000, 220), wp(-7, 0, glide(-7), 180), ...tail];
	}
	const side = entry === 'left' ? 1 : -1; // left base from the south-east, right base from the north-west
	return [
		wp(-6.5, side * 8, 5000, 220),
		wp(-8, side * 2.2, 3600, 190),
		wp(-6.8, 0, glide(-6.8), 170),
		...tail
	];
}

function departurePath(r: Rand): Waypoint[] {
	const roll = [
		wp(-0.97, 0, ELEV, 40), // lined up at the 24 threshold, released at 40 kt
		wp(-0.1, 0, ELEV, 150), // rotate
		wp(1.0, 0, ELEV + 900, 165),
		wp(2.6, 0, ELEV + 2200, 190)
	];
	const sid = pick(r, ['south', 'north', 'west']);
	if (sid === 'south') return [...roll, wp(4.2, 1.4, ELEV + 3300, 210), wp(5, 10, 5000, 250)];
	if (sid === 'north') return [...roll, wp(4.2, -1.4, ELEV + 3300, 210), wp(2.5, -10, 5000, 250)];
	return [...roll, wp(11, 0, 5000, 250)];
}

// Left-hand circuit for 24, 1.1 NM abeam, 1000 ft AGL, starting at touchdown.
// Speeds are a profile: they are scaled so one lap fits the slot exactly.
function circuitPath(): Waypoint[] {
	const pattern = ELEV + 1000;
	return [
		wp(TOUCHDOWN, 0, ELEV, 60), // touch and go
		wp(-0.2, 0, ELEV, 60), // airborne
		wp(1.6, 0, ELEV + 650, 75), // upwind
		wp(2.2, 0.4, ELEV + 850, 80), // crosswind
		wp(2.2, 1.1, pattern, 85),
		wp(1.8, 1.4, pattern, 90), // downwind
		wp(-1.8, 1.4, pattern, 90),
		wp(-2.4, 1.1, pattern - 150, 80), // base
		wp(-2.6, 0.4, pattern - 400, 70),
		wp(-2.2, 0, pattern - 550, 65), // final
		wp(TOUCHDOWN, 0, ELEV, 60)
	];
}

function overflightPath(r: Rand) {
	const hdg = int(r, 0, 359);
	const dir = { x: Math.sin(hdg * RAD), y: -Math.cos(hdg * RAD) };
	const off = (r() - 0.5) * 10;
	const cx = -dir.y * off;
	const cy = dir.x * off;
	// RVSM semicircular rule: eastbound odd flight levels, westbound even.
	const fl = hdg < 180 ? pick(r, [310, 330, 350, 370, 390]) : pick(r, [300, 320, 340, 360, 380]);
	const gs = int(r, 430, 510);
	const alt = fl * 100;
	return [
		{ x: cx - dir.x * 11, y: cy - dir.y * 11, alt, gs },
		{ x: cx + dir.x * 11, y: cy + dir.y * 11, alt, gs }
	];
}

/** The dashed circuit, for the scope to draw exactly what the Cessna flies. */
export const circuitOutline = () => circuitPath().map(toPx);

// --- The schedule --------------------------------------------------------------

/**
 * Traffic for a seed. Arrivals land every ARRIVAL_GAP seconds; a departure is
 * released behind each one once it has vacated, except in the gap the Cessna's
 * touch-and-go takes. Overflights cross at random.
 */
export function createTraffic(seed: number) {
	const r = rng(seed);
	const wx = weather(r);
	const used = new Set<string>();
	let nextId = 1;
	const fleet: Aircraft[] = [];
	const radio: Transmission[] = [];
	const wind = `wind ${String(wx.windDir).padStart(3, '0')} degrees ${wx.windKt} knots`;

	function airline(): { cs: string; say: string; type: string } {
		for (;;) {
			const [icao, tel, types, alnum] = pick(r, AIRLINES);
			const id = flightId(r, alnum);
			const cs = icao + id;
			if (used.has(cs)) continue;
			used.add(cs);
			return { cs, say: `${tel} ${spell(id)}`, type: pick(r, types) };
		}
	}

	// The Cessna: one aircraft, lap after lap.
	const reg = `OK${pick(r, [...LETTERS])}${pick(r, [...LETTERS])}${pick(r, [...LETTERS])}`;
	const gaPath = circuitPath();
	const profile = makePath(gaPath);
	const lap = ARRIVAL_GAP * CIRCUIT_EVERY;
	const cessna: Aircraft = {
		id: nextId++,
		kind: 'vfr',
		callsign: reg,
		type: pick(r, GA_TYPES),
		path: makePath(gaPath, profile.time / lap),
		appear: -Infinity,
		t0: ARRIVAL_GAP / 2, // touchdown in the middle of gap 0, then every third gap
		gone: Infinity,
		loop: lap
	};
	fleet.push(cessna);
	const gaSay = `${spell(reg.slice(0, 1))} ${spell(reg.slice(-2))}`;

	let k = 0; // next landing index scheduled
	let nextOvf = -400;

	function schedule(until: number) {
		while (k * ARRIVAL_GAP - 400 < until) {
			const land = k * ARRIVAL_GAP;
			// Arrival
			const a = airline();
			const ap = makePath(arrivalPath(r));
			// Time from the start of the path to touchdown: all segments up to it.
			const td = ap.wps.findIndex((w) => w.alt === ELEV && w.gs === 135);
			const toTd = sum(ap.dur.slice(0, td));
			const t0 = land - toTd;
			fleet.push({ id: nextId++, kind: 'arr', callsign: a.cs, type: a.type, path: ap, appear: t0, t0, gone: t0 + ap.time });
			radio.push(
				{ t: land - 100, who: a.cs, text: `Praha Tower, ${a.say}, established ILS 24` },
				{ t: land - 92, who: 'TWR', text: `${a.say}, Praha Tower, ${wind}, runway 24, cleared to land` },
				{ t: land - 86, who: a.cs, text: `Cleared to land runway 24, ${a.say}` },
				{ t: land + 30, who: 'TWR', text: `${a.say}, vacate left, contact Ground` }
			);

			if (k % CIRCUIT_EVERY === 0) {
				const tdGa = land + ARRIVAL_GAP / 2;
				const call = tdGa - 240;
				const lead = stateAt(ap, call - t0);
				const thr = rwy(-1, 0);
				const miles = Math.max(1, Math.round(Math.hypot(lead.x - thr.x, lead.y - thr.y)));
				radio.push(
					{ t: call - 8, who: reg, text: `${gaSay}, downwind 24, touch and go` },
					{ t: call, who: 'TWR', text: `${gaSay}, number 2, follow the ${a.type.split('/')[0]} on ${miles} mile final, report final` },
					{ t: call + 6, who: reg, text: `Number 2, traffic in sight, ${gaSay}` },
					{ t: tdGa - 55, who: 'TWR', text: `${gaSay}, runway 24, ${wind}, cleared touch and go` }
				);
			} else {
				// Departure behind the arrival: line up, then release.
				const d = airline();
				const dp = makePath(departurePath(r));
				const roll = land + 45;
				fleet.push({ id: nextId++, kind: 'dep', callsign: d.cs, type: d.type, path: dp, appear: land + 15, t0: roll, gone: roll + dp.time });
				radio.push(
					{ t: land - 20, who: 'TWR', text: `${d.say}, behind the landing ${a.type.split('/')[0]}, line up runway 24 behind` },
					{ t: roll - 6, who: 'TWR', text: `${d.say}, ${wind}, runway 24, cleared for take-off` },
					{ t: roll - 1, who: d.cs, text: `Cleared for take-off runway 24, ${d.say}` },
					{ t: roll + 75, who: 'TWR', text: `${d.say}, contact Praha Radar, good day` }
				);
			}
			k++;
		}
		while (nextOvf < until) {
			const o = pick(r, OVERFLIERS);
			let cs = o[0] + flightId(r, true);
			while (used.has(cs)) cs += pick(r, [...LETTERS]);
			used.add(cs);
			const op = makePath(overflightPath(r));
			fleet.push({ id: nextId++, kind: 'ovf', callsign: cs, type: pick(r, o[1]), path: op, appear: nextOvf, t0: nextOvf, gone: nextOvf + op.time });
			nextOvf += int(r, 45, 110);
		}
		radio.sort((x, y) => x.t - y.t);
	}

	function pos(ac: Aircraft, t: number) {
		const rel = ac.loop ? (((t - ac.t0) % ac.loop) + ac.loop) % ac.loop : t - ac.t0;
		const s = stateAt(ac.path, rel);
		return rel < 0 ? { ...s, gs: 0, trend: 0 } : s; // lined up, holding
	}

	/** The picture at sim time t. */
	function at(t: number): Target[] {
		schedule(t + 60);
		const out: Target[] = [];
		for (let i = fleet.length - 1; i >= 0; i--) {
			const ac = fleet[i];
			if (t > ac.gone + HISTORY_S * HISTORY_DOTS) {
				fleet.splice(i, 1);
				continue;
			}
			if (t < ac.appear || t > ac.gone) continue;
			const s = pos(ac, t);
			const p = toPx(s);
			if (Math.hypot(p.x - 200, p.y - 200) > 200) continue; // off the scope
			const trail: { x: number; y: number }[] = [];
			const last = Math.floor(t / HISTORY_S) * HISTORY_S;
			for (let j = 0; j < HISTORY_DOTS; j++) {
				const th = last - j * HISTORY_S;
				if (th < ac.appear || th >= t) continue;
				trail.push(toPx(pos(ac, th)));
			}
			const lvl = String(Math.max(0, Math.round(s.alt / 100))).padStart(3, '0');
			const arrow = s.trend > 0 ? '↑' : s.trend < 0 ? '↓' : ' ';
			const gs = String(Math.round(s.gs / 10)).padStart(2, '0');
			out.push({
				id: ac.id,
				kind: ac.kind,
				callsign: ac.callsign,
				line2: `${lvl}${arrow} ${gs} ${ac.type}`,
				x: p.x,
				y: p.y,
				trail
			});
		}
		return out.sort((a, b) => a.id - b.id);
	}

	/** The latest transmission at or before t. */
	function lastCall(t: number): Transmission | undefined {
		schedule(t + 60);
		let hit: Transmission | undefined;
		for (const m of radio) {
			if (m.t > t) break;
			hit = m;
		}
		// keep the list short
		while (radio.length > 40 && radio[0].t < t - 300) radio.shift();
		return hit;
	}

	return { wx, at, lastCall };
}
