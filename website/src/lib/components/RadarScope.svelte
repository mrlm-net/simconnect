<script lang="ts">
	import { onMount } from 'svelte';
	import {
		createTraffic,
		circuitOutline,
		rwy,
		toPx,
		windText,
		PX_PER_NM,
		RINGS_NM,
		type Target,
		type Transmission
	} from '$lib/radar/traffic';

	// Sim seconds per real second: a landing every 30 s, a circuit lap every 90 s.
	const TIME_SCALE = 5;
	// The server render and reduced motion show this moment of seed 1, the same on
	// both sides of hydration. With motion on, the page then takes a fresh seed.
	const SNAPSHOT_T = 285;

	let sim = createTraffic(1);
	let wx = $state(sim.wx);
	let targets = $state<Target[]>(sim.at(SNAPSHOT_T));
	let call = $state<Transmission | undefined>(sim.lastCall(SNAPSHOT_T));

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
			targets = sim.at(t);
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
			<linearGradient id="sweep-grad" x1="0" y1="0" x2="1" y2="0">
				<stop offset="0%" stop-color="#5ee0c1" stop-opacity="0" />
				<stop offset="100%" stop-color="#5ee0c1" stop-opacity="0.38" />
			</linearGradient>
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
			<g class="sweep">
				<path d="M200 200 L392 200 A192 192 0 0 0 366 104 Z" fill="url(#sweep-grad)" />
				<line x1="200" y1="200" x2="392" y2="200" stroke="#5ee0c1" stroke-opacity="0.8" stroke-width="1.2" />
			</g>

			<!-- Traffic: history dots, the target, a leader line and its label -->
			{#each targets as tg (tg.id)}
				{@const left = tg.x > 290 || (tg.kind === 'dep' && tg.x > 150)}
				{@const below = tg.kind === 'vfr' || tg.kind === 'dep'}
				<g class="blip {tg.kind}">
					{#each tg.trail as h, j (j)}
						<circle class="hist" cx={h.x} cy={h.y} r="1.3" opacity={0.55 - j * 0.1} />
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
	<div class="scope-tag mono" aria-hidden="true">
		LKPR · ATIS {wx.atis} · {windText(wx)} Q{wx.qnh} · RWY 24 · TWR
	</div>
</div>

<style>
	.scope {
		display: block;
		width: 100%;
		height: auto;
		filter: drop-shadow(0 0 30px rgba(94, 224, 193, 0.15));
	}
	.sweep {
		transform-box: view-box;
		transform-origin: 200px 200px;
		animation: sweep 4s linear infinite;
	}
	@keyframes sweep {
		to {
			transform: rotate(360deg);
		}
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
	}
</style>
