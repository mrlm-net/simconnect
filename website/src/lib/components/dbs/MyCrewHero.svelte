<script lang="ts">
	import './dbs.css';
	import { base } from '$app/paths';

	let { makerUrl }: { makerUrl: string } = $props();

	// Copy from dreambuiltsim.com ("ATC games and apps"); the crew from
	// github.com/mycrew-online/crew (characters.json, both/photos/walk_a321).
	const others: { id: string; name: string; line: string; note?: string }[] = [
		{ id: 'vector', name: 'Vector', line: 'Work a real tower position, right in your browser.', note: 'Runs this SDK’s traffic engine in the tab' },
		{ id: 'vector-pro', name: 'Vector.pro', line: 'The tower in 3D: look out of the cab, work the traffic.' },
		{ id: 'airport-manager', name: 'Airport Manager', line: 'Build an airport anywhere on Earth, then run its day.' }
	];
	const crew = (w: number, ext: string) => `${base}/dbs/img/mycrew-crew-${w}.${ext} ${w}w`;
	const games = $derived(`${makerUrl}/#games`);
</script>

<div class="dbs mycrew mb-4" aria-labelledby="mycrew-heading" role="group">
	<picture>
		<source type="image/avif" srcset="{crew(960, 'avif')}, {crew(1600, 'avif')}, {crew(2400, 'avif')}" sizes="(min-width: 1152px) 1152px, 100vw" />
		<img
			class="photo"
			src="{base}/dbs/img/mycrew-crew-1600.webp"
			srcset="{crew(960, 'webp')}, {crew(1600, 'webp')}, {crew(2400, 'webp')}"
			sizes="(min-width: 1152px) 1152px, 100vw"
			width="1600"
			height="864"
			loading="lazy"
			decoding="async"
			alt="Captain Daniel Hale and First Officer Ingrid Berg of MyCrew walking across a wet apron at night, a MyCrew A321 behind them"
		/>
	</picture>
	<div class="shade"></div>

	<div class="body">
		<div class="mb-6 flex flex-wrap items-center gap-4">
			<img src="{base}/dbs/img/mycrew-logo.svg" alt="MyCrew" class="logo" width="35" height="40" />
			<span class="stamp dbs-label">Coming 2027</span>
		</div>
		<p class="dbs-label mb-3" style="color: var(--mc-gold);">From the studio behind this SDK</p>
		<h3 id="mycrew-heading" class="dbs-title mb-4 max-w-md text-4xl sm:text-5xl" style="color: var(--mc-white);">
			A virtual crew for SimConnect sims
		</h3>
		<p class="mb-6 max-w-md text-[15px] leading-relaxed" style="color: #c9ced6;">
			MyCrew puts a captain and a first officer beside you in MSFS 2024 and 2020, with your airline around them: its identity, fleet and timetable, rosters and a logbook.
		</p>
		<blockquote class="quote mb-8 max-w-md">
			<p>“Hello, and welcome aboard. I'm your captain today. The weather looks good and the aircraft is ready, so let's get to work.”</p>
			<footer class="dbs-label">Captain Daniel Hale · left seat · By the book</footer>
		</blockquote>
		<a href={games} target="_blank" rel="noopener noreferrer" class="dbs-btn dbs-btn-solid" style="--dbs-btn-bg: var(--mc-gold); --dbs-btn-fg: var(--mc-navy);">
			Get early access <span aria-hidden="true">↗</span>
		</a>
	</div>

	<ul class="others">
		{#each others as p (p.id)}
			<li>
				<a href={games} target="_blank" rel="noopener noreferrer" class="other">
					<picture>
						<source type="image/avif" srcset="{base}/dbs/img/teaser-{p.id}-480.avif" />
						<img src="{base}/dbs/img/teaser-{p.id}-480.webp" alt="" width="96" height="111" loading="lazy" decoding="async" class="thumb" />
					</picture>
					<span class="min-w-0">
						<span class="flex items-center gap-2">
							<span class="dbs-title text-lg" style="color: var(--mc-white);">{p.name}</span>
							<span class="dbs-label soon">2027</span>
						</span>
						<span class="block text-[13px] leading-snug" style="color: #c9ced6;">{p.line}</span>
						{#if p.note}
							<span class="dbs-label mt-1 block" style="color: #8d96a3; letter-spacing: 0.12em;">{p.note}</span>
						{/if}
					</span>
				</a>
			</li>
		{/each}
	</ul>
</div>

<style>
	.mycrew {
		--mc-navy: #1a2436;
		--mc-gold: #d4af37;
		--mc-white: #f8f9fa;
		position: relative;
		overflow: hidden;
		background: var(--mc-navy);
		isolation: isolate;
	}
	.photo {
		position: absolute;
		top: 0;
		right: 0;
		width: 64%;
		height: 100%;
		object-fit: cover;
		object-position: 48% 30%;
		z-index: -2;
	}
	.shade {
		position: absolute;
		inset: 0;
		z-index: -1;
		background:
			linear-gradient(90deg, var(--mc-navy) 36%, rgb(26 36 54 / 0.6) 46%, rgb(26 36 54 / 0) 60%),
			linear-gradient(180deg, rgb(26 36 54 / 0) 55%, rgb(26 36 54 / 0.95) 100%);
	}
	.body {
		padding: 3rem 2.5rem 2.5rem;
		min-height: 520px;
		display: flex;
		flex-direction: column;
		justify-content: center;
		align-items: flex-start;
	}
	.logo {
		height: 44px;
		width: auto;
	}
	.stamp {
		padding: 0.35rem 0.6rem;
		border: 1px solid var(--mc-gold);
		color: var(--mc-gold);
		outline: 1px solid var(--mc-gold);
		outline-offset: 2px;
	}
	.quote {
		padding-left: 1rem;
		border-left: 2px solid var(--mc-gold);
		font-size: 0.95rem;
		font-style: italic;
		line-height: 1.6;
		color: var(--mc-white);
	}
	.quote footer {
		margin-top: 0.6rem;
		font-style: normal;
		color: #8d96a3;
		letter-spacing: 0.12em;
	}
	.others {
		display: grid;
		grid-template-columns: repeat(3, minmax(0, 1fr));
		border-top: 1px solid rgb(248 249 250 / 0.12);
		background: rgb(14 20 31 / 0.7);
		backdrop-filter: blur(6px);
	}
	.others li + li {
		border-left: 1px solid rgb(248 249 250 / 0.12);
	}
	.other {
		display: flex;
		gap: 1rem;
		align-items: center;
		padding: 1rem 1.25rem;
		height: 100%;
	}
	.other:hover .dbs-title {
		text-decoration: underline;
		text-underline-offset: 4px;
	}
	.thumb {
		width: 56px;
		height: 64px;
		object-fit: cover;
		flex: none;
	}
	.soon {
		color: var(--mc-gold);
		letter-spacing: 0.12em;
	}
	@media (max-width: 900px) {
		.others {
			grid-template-columns: 1fr;
		}
		.others li + li {
			border-left: 0;
			border-top: 1px solid rgb(248 249 250 / 0.12);
		}
		.shade {
			display: none;
		}
		.photo {
			position: relative;
			display: block;
			width: 100%;
			height: auto;
			aspect-ratio: 4 / 3;
			object-position: 48% 25%;
			z-index: 0;
			mask-image: linear-gradient(180deg, #000 70%, transparent 100%);
		}
		.body {
			min-height: 0;
		}
		.body {
			padding: 0.5rem 1.5rem 2.25rem;
		}
	}
</style>
