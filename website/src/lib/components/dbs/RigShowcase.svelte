<script lang="ts">
	import './dbs.css';
	import { base } from '$app/paths';

	let { makerUrl }: { makerUrl: string } = $props();

	const img = (w: number, ext: string) => `${base}/dbs/img/rig-${w}.${ext} ${w}w`;
	const sizes = '(min-width: 1024px) 560px, 100vw';
</script>

<section class="px-6 py-20" style="border-top: 1px solid var(--border);" aria-labelledby="showcase-heading">
	<div class="dbs rig mx-auto max-w-6xl">
		<div class="grid lg:grid-cols-[1fr_1.05fr] [&>*]:min-w-0">
			<div class="copy">
				<p class="dbs-label mb-5" style="color: var(--dbs-label);">Built with simconnect · Based near LKPR · Prague</p>
				<h2 id="showcase-heading" class="dbs-title mb-4 text-3xl sm:text-4xl" style="color: var(--dbs-ink);">
					A Cessna 172 cockpit rig in Prague
				</h2>
				<p class="mb-8 max-w-xl text-[15px] leading-relaxed" style="color: var(--dbs-fg);">
					A glass-cockpit Cessna 172 on Microsoft Flight Simulator, with a tablet instructor panel built on this SDK. Rent it, bring it to an event, or have one built.
				</p>
				<div class="flex flex-wrap gap-3">
					<a href="{base}/docs/showcase" class="dbs-btn dbs-btn-solid">Read the showcase <span aria-hidden="true">→</span></a>
					<a href="{makerUrl}/#simulator" target="_blank" rel="noopener noreferrer" class="dbs-btn" style="color: var(--dbs-ink);">dreambuiltsim.com <span aria-hidden="true">↗</span></a>
				</div>
			</div>
			<figure class="photo">
				<picture>
					<source type="image/avif" srcset="{img(640, 'avif')}, {img(960, 'avif')}, {img(1280, 'avif')}" {sizes} />
					<img
						src="{base}/dbs/img/rig-960.webp"
						srcset="{img(640, 'webp')}, {img(960, 'webp')}, {img(1280, 'webp')}"
						{sizes}
						width="1280"
						height="854"
						loading="lazy"
						decoding="async"
						alt="The DreamBuiltSim rig: seat, yoke, throttle quadrant and three screens"
					/>
				</picture>
				<figcaption class="dbs-label">The rig · MSFS 2024</figcaption>
			</figure>
		</div>
	</div>
</section>

<style>
	.rig {
		background: var(--dbs-cream);
		color: var(--dbs-fg);
		overflow: hidden;
	}
	.copy {
		padding: 2.5rem;
	}
	.photo {
		position: relative;
		margin: 0;
		min-height: 280px;
		background: #ebeae4;
	}
	.photo img {
		position: absolute;
		inset: 0;
		width: 100%;
		height: 100%;
		object-fit: cover;
		object-position: 55% 50%;
	}
	figcaption {
		position: absolute;
		left: 1.25rem;
		bottom: 1.1rem;
		padding: 0.4rem 0.6rem;
		background: var(--dbs-ink);
		color: #f2f1ec;
	}
	@media (max-width: 640px) {
		.copy {
			padding: 2.25rem 1.5rem;
		}
	}
</style>
