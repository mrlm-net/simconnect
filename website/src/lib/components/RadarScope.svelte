<script lang="ts">
	import { onMount } from 'svelte';
	import {
		createTraffic,
		circuitOutline,
		rwy,
		toPx,
		windText,
		atisBroadcast,
		PX_PER_NM,
		RINGS_NM,
		type Target,
		type Transmission
	} from '$lib/radar/traffic';

	// Sim seconds per real second: a landing a minute, a circuit lap every three.
	const TIME_SCALE = 2.5;
	// The antenna turns once every 3 s; targets are painted once per turn.
	const SWEEP_REAL = 3;
	const SWEEP = SWEEP_REAL * TIME_SCALE; // in sim seconds
	// The server render and reduced motion show this moment of seed 1, the same on
	// both sides of hydration. With motion on, the page then takes a fresh seed.
	const SNAPSHOT_T = 285;

	let sim = createTraffic(1);
	let wx = $state(sim.wx);
	let targets = $state<Target[]>(sim.at(SNAPSHOT_T, SWEEP));
	let sweepDeg = $state(((SNAPSHOT_T % SWEEP) / SWEEP) * 360);
	// The beam and its afterglow: thin slices fading behind the leading edge.
	const GLOW = Array.from({ length: 28 }, (_, i) => {
		const a0 = -i * 1.4 * (Math.PI / 180);
		const a1 = -(i + 1) * 1.4 * (Math.PI / 180) - 0.004;
		const p = (a: number) => `${(200 + 192 * Math.cos(a)).toFixed(2)} ${(200 + 192 * Math.sin(a)).toFixed(2)}`;
		return { d: `M200 200 L${p(a0)} A192 192 0 0 0 ${p(a1)} Z`, o: 0.3 * (1 - i / 28) ** 1.8 };
	});
	let call = $state<Transmission | undefined>(sim.lastCall(SNAPSHOT_T));

	// The ATIS tag opens the airport card. Frequencies and runways are the real ones
	// (AIP Czech Republic, VFR Manual WEF 24 DEC 26); weather and traffic are drawn.
	const AIP_URL = 'https://aim.rlp.cz/vfrmanual/actual/lkpr_text_en.html';
	const FREQS = [
		['ATIS', '122.160'],
		['Delivery', '120.060'],
		['Ground', '121.910'],
		['Tower', '134.560'],
		['Ruzyně Radar', '118.310 · 119.010'],
		['Praha Radar', '120.530 · 127.580']
	];
	const RUNWAYS = [
		['06/24', '3715 × 45 m', '060° / 240°'],
		['12/30', '3250 × 45 m', '122° / 302°']
	];
	let infoOpen = $state(false);
	let issued = $state(new Date());
	let tagEl = $state<HTMLButtonElement>();
	let closeEl = $state<HTMLButtonElement>();
	const atis = $derived(atisBroadcast(wx, issued));
	function openInfo() {
		issued = new Date();
		infoOpen = true;
		queueMicrotask(() => closeEl?.focus());
	}
	function closeInfo() {
		infoOpen = false;
		tagEl?.focus();
	}

	const px = (a: number, c: number) => toPx(rwy(a, c));
	const thr24 = px(-1, 0);
	const thr06 = px(1, 0);
	const finalEnd = px(-10, 0);
	const label24 = px(-1.25, -0.55);
	const label06 = px(1.25, 0.55);
	// Range marks on the final, every mile from the threshold; longer at 5.
	const ticks = Array.from({ length: 6 }, (_, i) => {
		const n = i + 1;
		const h = n % 5 === 0 ? 0.22 : 0.12;
		return { a: px(-1 - n, -h), b: px(-1 - n, h) };
	});
	const circuit = circuitOutline()
		.map((p, i) => `${i ? 'L' : 'M'}${p.x.toFixed(1)} ${p.y.toFixed(1)}`)
		.join(' ');

	// Data-block placement: each label takes the corner (NE, SE, NW, SW) that
	// overlaps least with the labels, targets and runway already on the scope,
	// and keeps its corner unless another is clearly better, so labels do not flap.
	type Box = { x0: number; y0: number; x1: number; y1: number };
	const corners = [
		{ left: false, below: false },
		{ left: false, below: true },
		{ left: true, below: false },
		{ left: true, below: true }
	];
	const sticky = new Map<number, number>();
	const fixed: Box[] = [label24, label06].map((p) => ({ x0: p.x - 6, y0: p.y - 5, x1: p.x + 6, y1: p.y + 5 }));
	for (let i = 0; i <= 8; i++) {
		const p = { x: thr24.x + ((thr06.x - thr24.x) * i) / 8, y: thr24.y + ((thr06.y - thr24.y) * i) / 8 };
		fixed.push({ x0: p.x - 2, y0: p.y - 2, x1: p.x + 2, y1: p.y + 2 });
	}
	const overlap = (a: Box, b: Box) =>
		Math.max(0, Math.min(a.x1, b.x1) - Math.max(a.x0, b.x0)) * Math.max(0, Math.min(a.y1, b.y1) - Math.max(a.y0, b.y0));
	function labelBox(tg: Target, c: { left: boolean; below: boolean }): Box {
		const w = Math.max(tg.callsign.length * 4.6, tg.line2.length * 3.8);
		const x0 = c.left ? tg.x - 9 - w : tg.x + 9;
		const y0 = c.below ? tg.y + 4 : tg.y - 19;
		return { x0, y0, x1: x0 + w, y1: y0 + 17 };
	}
	function place(list: Target[]) {
		const taken: Box[] = [...fixed, ...list.map((tg) => ({ x0: tg.x - 4, y0: tg.y - 4, x1: tg.x + 4, y1: tg.y + 4 }))];
		const out = new Map<number, { left: boolean; below: boolean }>();
		for (const tg of list) {
			const score = (i: number) => {
				const b = labelBox(tg, corners[i]);
				let s = taken.reduce((acc, t) => acc + overlap(b, t), 0);
				// stay inside the scope
				for (const [x, y] of [[b.x0, b.y0], [b.x1, b.y0], [b.x0, b.y1], [b.x1, b.y1]]) {
					if (Math.hypot(x - 200, y - 200) > 190) s += 60;
				}
				return s;
			};
			const prev = sticky.get(tg.id) ?? 0;
			let best = prev;
			let bestScore = score(prev) - 20;
			for (let i = 0; i < corners.length; i++) {
				const sc = score(i);
				if (sc < bestScore) {
					best = i;
					bestScore = sc;
				}
			}
			sticky.set(tg.id, best);
			out.set(tg.id, corners[best]);
			taken.push(labelBox(tg, corners[best]));
		}
		return out;
	}
	let placement = $derived(place(targets));

	onMount(() => {
		const q = window.matchMedia('(prefers-reduced-motion: reduce)');
		let raf = 0;
		let visible = true;
		let last = 0;
		let t = 60;

		function frame(now: number) {
			const dt = last ? Math.min(0.25, (now - last) / 1000) : 0;
			last = now;
			t += dt * TIME_SCALE;
			targets = sim.at(t, SWEEP);
			sweepDeg = ((t % SWEEP) / SWEEP) * 360;
			const c = sim.lastCall(t);
			if (c !== call) call = c;
			raf = requestAnimationFrame(frame);
		}
		const start = () => {
			if (!raf && visible && !q.matches) raf = requestAnimationFrame(frame);
		};
		const stop = () => {
			cancelAnimationFrame(raf);
			raf = 0;
			last = 0;
		};

		if (!q.matches) {
			sim = createTraffic((Math.random() * 2 ** 32) >>> 0);
			wx = sim.wx;
		}
		const io = new IntersectionObserver(([e]) => {
			visible = e.isIntersecting;
			if (visible) start();
			else stop();
		});
		io.observe(scope);
		const onMotion = () => (q.matches ? stop() : start());
		q.addEventListener('change', onMotion);
		start();
		return () => {
			stop();
			io.disconnect();
			q.removeEventListener('change', onMotion);
		};
	});

	let scope: SVGSVGElement;
</script>

<div class="scope-wrap relative mx-auto w-full max-w-[520px] pb-10 lg:pb-16">
	<svg
		bind:this={scope}
		class="scope"
		viewBox="0 0 400 400"
		role="img"
		aria-label="A tower radar scope at Prague: arrivals on the ILS for runway 24, departures climbing out behind them, a Cessna flying left-hand circuits and airliners crossing overhead"
	>
		<defs>
			<radialGradient id="scope-bg" cx="50%" cy="50%" r="50%">
				<stop offset="0%" stop-color="#0f2230" />
				<stop offset="100%" stop-color="#060b10" />
			</radialGradient>
			<clipPath id="scope-clip"><circle cx="200" cy="200" r="192" /></clipPath>
		</defs>

		<circle cx="200" cy="200" r="196" fill="url(#scope-bg)" stroke="#1f3b4b" stroke-width="2" />
		<g clip-path="url(#scope-clip)">
			<g class="rings" fill="none" stroke="#1d3a49" stroke-width="1">
				{#each RINGS_NM as nm (nm)}
					<circle cx="200" cy="200" r={nm * PX_PER_NM} />
				{/each}
				<path d="M200 4v392M4 200h392" stroke-dasharray="2 6" />
			</g>
			{#each RINGS_NM as nm (nm)}
				<text x="203" y={200 - nm * PX_PER_NM - 2} class="ring-label">{nm}</text>
			{/each}

			<!-- Runway 06/24, the extended centreline with mile marks, the left-hand circuit -->
			<line x1={thr24.x} y1={thr24.y} x2={finalEnd.x} y2={finalEnd.y} stroke="#2c5566" stroke-width="1" stroke-dasharray="6 5" />
			{#each ticks as tk, i (i)}
				<line x1={tk.a.x} y1={tk.a.y} x2={tk.b.x} y2={tk.b.y} stroke="#2c5566" stroke-width="1" />
			{/each}
			<path d={circuit} fill="none" stroke="#3a4f3c" stroke-width="1" stroke-dasharray="3 4" />
			<line x1={thr24.x} y1={thr24.y} x2={thr06.x} y2={thr06.y} stroke="#9fb3c2" stroke-width="3.5" stroke-linecap="butt" />
			<text x={label24.x} y={label24.y} class="rwy-label" text-anchor="middle" dominant-baseline="middle">24</text>
			<text x={label06.x} y={label06.y} class="rwy-label" text-anchor="middle" dominant-baseline="middle">06</text>

			<!-- The sweep: clockwise, like the real thing -->
			<g transform="rotate({sweepDeg.toFixed(2)} 200 200)">
				{#each GLOW as g, i (i)}
					<path d={g.d} fill="#5ee0c1" fill-opacity={g.o} />
				{/each}
				<line x1="200" y1="200" x2="392" y2="200" stroke="#7ff0d3" stroke-opacity="0.85" stroke-width="1.1" />
			</g>

			<!-- Traffic: history dots, the target, a leader line and its label -->
			{#each targets as tg (tg.id)}
				{@const { left, below } = placement.get(tg.id) ?? corners[0]}
				<g class="blip {tg.kind}" opacity={(1 - 0.45 * tg.age).toFixed(2)}>
					{#each tg.trail as h, j (j)}
						<circle class="hist" cx={h.x} cy={h.y} r="1.2" opacity={(0.6 - j * 0.09).toFixed(2)} />
					{/each}
					<g transform="translate({tg.x.toFixed(1)} {tg.y.toFixed(1)})">
						{#if tg.kind === 'vfr'}
							<circle r="2.8" class="sym" />
						{:else if tg.kind === 'ovf'}
							<rect x="-2.5" y="-2.5" width="5" height="5" transform="rotate(45)" class="sym" />
						{:else}
							<rect x="-2.8" y="-2.8" width="5.6" height="5.6" class="sym" />
						{/if}
						<line x1={left ? -3 : 3} y1={below ? 3 : -3} x2={left ? -8 : 8} y2={below ? 8 : -8} class="leader" />
						<text x={left ? -9 : 9} y={below ? 11 : -12} text-anchor={left ? 'end' : 'start'}>{tg.callsign}</text>
						<text x={left ? -9 : 9} y={below ? 19 : -3.5} text-anchor={left ? 'end' : 'start'} class="sub">{tg.line2}</text>
					</g>
				</g>
			{/each}
		</g>
		<circle cx="200" cy="200" r="2" fill="#5ee0c1" />
	</svg>

	{#if call}
		<div class="radio mono" aria-hidden="true">
			<span class="who" class:twr={call.who === 'TWR'}>{call.who}</span>&ldquo;{call.text}&rdquo;
		</div>
	{/if}
	<button
		type="button"
		class="scope-tag mono"
		bind:this={tagEl}
		aria-expanded={infoOpen}
		aria-controls="lkpr-info"
		title="LKPR airport information"
		onclick={() => (infoOpen ? closeInfo() : openInfo())}
	>
		LKPR · ATIS {wx.atis} · {windText(wx)} Q{wx.qnh} · RWY 24 · TWR
	</button>

	{#if infoOpen}
		<div
			id="lkpr-info"
			class="info mono"
			role="dialog"
			aria-label="LKPR airport information"
			tabindex="-1"
			onkeydown={(e) => e.key === 'Escape' && closeInfo()}
		>
			<div class="info-head">
				<span>LKPR / PRG · Václav Havel Airport Prague</span>
				<button type="button" class="info-close" bind:this={closeEl} onclick={closeInfo} aria-label="Close">×</button>
			</div>
			<p class="info-atis"><span class="who">ATIS {atis.time}Z</span>{atis.text}</p>
			<dl class="info-grid">
				<dt>ARP</dt><dd>50°06′03″N 014°15′36″E</dd>
				<dt>Elev</dt><dd>1234 ft / 376 m</dd>
				{#each RUNWAYS as [id, dim, hdg] (id)}
					<dt>RWY {id}</dt><dd>{dim} · {hdg}</dd>
				{/each}
			</dl>
			<dl class="info-grid freqs">
				{#each FREQS as [name, mhz] (name)}
					<dt>{name}</dt><dd>{mhz}</dd>
				{/each}
			</dl>
			<p class="info-src">
				Runways and frequencies:
				<a href={AIP_URL} target="_blank" rel="noopener noreferrer">AIP Czech Republic, VFR Manual</a>.
				Weather and traffic are simulated. Not for real-world navigation.
			</p>
		</div>
	{/if}
</div>

<style>
	.scope {
		display: block;
		width: 100%;
		height: auto;
		filter: drop-shadow(0 0 30px rgba(94, 224, 193, 0.15));
	}
	.rwy-label,
	.ring-label {
		font-family: var(--font-mono);
		font-size: 7px;
		fill: #6f8ea0;
	}
	.ring-label {
		font-size: 6px;
		fill: #3f6070;
	}
	.blip {
		font-family: var(--font-mono);
		font-size: 7.5px;
	}
	.blip text {
		fill: #cfe9e0;
	}
	.blip text.sub {
		fill: #6f9a8e;
		font-size: 6.2px;
	}
	.blip .sym,
	.blip .hist {
		fill: #5ee0c1;
	}
	.blip .leader {
		stroke: #5ee0c1;
		stroke-opacity: 0.5;
		stroke-width: 0.6;
	}
	.blip.dep .sym,
	.blip.dep .hist {
		fill: #9db6cc;
	}
	.blip.dep .leader {
		stroke: #9db6cc;
	}
	.blip.vfr .sym,
	.blip.vfr .hist {
		fill: #f0c36d;
	}
	.blip.vfr .leader {
		stroke: #f0c36d;
	}
	.blip.vfr text {
		fill: #f3dcaa;
	}
	.blip.vfr text.sub {
		fill: #b9a272;
	}
	.blip.ovf .sym,
	.blip.ovf .hist {
		fill: #7b8fa1;
	}
	.blip.ovf .leader {
		stroke: #7b8fa1;
	}
	.blip.ovf text {
		fill: #8fa3b5;
	}
	.blip.ovf text.sub {
		fill: #5f7385;
	}
	.radio,
	.scope-tag {
		position: absolute;
		padding: 0.2rem 0.5rem;
		border: 1px solid #1f3b4b;
		border-radius: 4px;
		background: rgba(6, 11, 16, 0.85);
		color: #6f9a8e;
		font-size: 0.68rem;
		letter-spacing: 0.04em;
	}
	.scope-tag {
		right: 4%;
		bottom: calc(2.5rem + 2%);
		cursor: help;
		transition: color 0.15s, border-color 0.15s;
	}
	.scope-tag:hover,
	.scope-tag[aria-expanded='true'] {
		color: #5ee0c1;
		border-color: #2f6b5e;
	}
	.scope-tag:focus-visible,
	.info-close:focus-visible,
	.info a:focus-visible {
		outline: 2px solid #5ee0c1;
		outline-offset: 2px;
	}
	.info {
		position: absolute;
		inset: 0 0 calc(2.5rem + 2% + 2.4rem) 0;
		z-index: 3;
		overflow-y: auto;
		padding: 0.9rem 1rem;
		border: 1px solid #1f3b4b;
		border-radius: 6px;
		background: rgba(6, 11, 16, 0.94);
		color: #9fc3b8;
		font-size: 0.72rem;
		line-height: 1.5;
	}
	.info-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 0.75rem;
		color: #5ee0c1;
		letter-spacing: 0.04em;
	}
	.info-close {
		min-width: 2rem;
		min-height: 2rem;
		border: 1px solid #1f3b4b;
		border-radius: 4px;
		background: transparent;
		color: #9fc3b8;
		font-size: 1rem;
		cursor: pointer;
	}
	.info-atis {
		margin: 0.7rem 0;
		color: #d7efe8;
	}
	.info-atis .who,
	.info dt {
		color: #6f9a8e;
	}
	.info-atis .who {
		margin-right: 0.5rem;
	}
	.info-grid {
		display: grid;
		grid-template-columns: 8.5rem minmax(0, 1fr);
		gap: 0.15rem 1rem;
		margin: 0 0 0.7rem;
		padding-top: 0.6rem;
		border-top: 1px solid #16303d;
	}
	.info dd {
		margin: 0;
		color: #d7efe8;
	}
	.info-src {
		margin: 0;
		color: #6f8ea0;
		font-size: 0.66rem;
	}
	.info-src a {
		color: #9fc3b8;
		text-decoration: underline;
	}
	@media (prefers-reduced-motion: reduce) {
		.scope-tag {
			transition: none;
		}
	}
	.radio {
		left: 0;
		top: 0;
		max-width: 78%;
		color: #a9c4bb;
		line-height: 1.35;
	}
	.radio .who {
		display: inline-block;
		margin-right: 0.45rem;
		padding: 0 0.3rem;
		border-radius: 3px;
		background: rgba(157, 182, 204, 0.12);
		color: #9db6cc;
	}
	.radio .who.twr {
		background: rgba(94, 224, 193, 0.14);
		color: #5ee0c1;
	}
	@media (min-width: 1024px) {
		.scope-tag {
			bottom: calc(4rem + 2%);
		}
		.info {
			bottom: calc(4rem + 2% + 2.4rem);
		}
	}
</style>
