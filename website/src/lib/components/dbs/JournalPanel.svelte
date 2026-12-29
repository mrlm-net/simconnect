<script lang="ts">
	import './dbs.css';
	import type { JournalArticle } from '$lib/dbs/journal.js';

	let { articles, url }: { articles: JournalArticle[]; url: string } = $props();

	const latest = $derived(articles[0]);
	const more = $derived(articles.slice(1, 4));
	const day = (iso: string) =>
		new Date(iso).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' });
</script>

<section class="px-6 py-16" aria-labelledby="journal-heading">
	<div class="dbs journal mx-auto max-w-6xl">
		<div class="grid lg:grid-cols-[1.25fr_1fr] [&>*]:min-w-0">
			{#if latest}
				<a href={latest.link} target="_blank" rel="noopener noreferrer" class="lead">
					{#if latest.image}
						<img src={latest.image} alt="" loading="lazy" decoding="async" class="lead-img" />
					{/if}
					<div class="lead-shade"></div>
					<div class="lead-text">
						<p class="dbs-label" style="color: #e8c46a;">Latest · {day(latest.date)}</p>
						<h3 class="dbs-title lead-title">{latest.title}</h3>
						<p class="lead-desc">{latest.description}</p>
					</div>
				</a>
			{/if}
			<div class="side">
				<p class="dbs-label mb-4" style="color: #a8a8ae;">DreamBuiltSim · Based near LKPR · Prague</p>
				<h2 id="journal-heading" class="dbs-title mb-4 text-4xl sm:text-5xl" style="color: #fff;">Hangar Journal</h2>
				<p class="mb-8 text-sm leading-relaxed" style="color: #a8a8ae;">
					Notes from the studio that builds on this SDK: the rig, the patches it waits out, the tools behind the cockpit, and what the sim world shipped this week.
				</p>
				{#if more.length}
					<ul class="mb-8">
						{#each more as a (a.link)}
							<li>
								<a href={a.link} target="_blank" rel="noopener noreferrer" class="entry">
									<span class="dbs-label entry-date">{day(a.date)}</span>
									<span class="entry-title">{a.title}</span>
								</a>
							</li>
						{/each}
					</ul>
				{/if}
				<a href={url} target="_blank" rel="noopener noreferrer" class="dbs-btn dbs-btn-solid" style="--dbs-btn-bg: #f2f1ec; --dbs-btn-fg: #070707;">
					Read the journal <span aria-hidden="true">→</span>
				</a>
			</div>
		</div>
	</div>
</section>

<style>
	.journal {
		background: #070707;
		color: #a8a8ae;
		border: 1px solid rgb(255 255 255 / 0.08);
		overflow: hidden;
	}
	.lead {
		position: relative;
		display: flex;
		align-items: flex-end;
		min-height: 420px;
		background: #15151a;
		overflow: hidden;
	}
	.lead-img {
		position: absolute;
		inset: 0;
		width: 100%;
		height: 100%;
		object-fit: cover;
	}
	.lead-shade {
		position: absolute;
		inset: 0;
		background: linear-gradient(180deg, rgb(7 7 7 / 0) 35%, rgb(7 7 7 / 0.92) 100%);
	}
	.lead-text {
		position: relative;
		padding: 2rem 2.25rem;
	}
	.lead-title {
		margin: 0.6rem 0 0.75rem;
		font-size: clamp(1.6rem, 3vw, 2.4rem);
		color: #fff;
	}
	.lead-desc {
		max-width: 34rem;
		font-size: 0.9rem;
		line-height: 1.6;
		color: #d8d7d2;
	}
	.side {
		padding: 2.5rem 2.25rem;
		display: flex;
		flex-direction: column;
		justify-content: center;
		align-items: flex-start;
	}
	.side ul {
		width: 100%;
		border-top: 1px solid rgb(255 255 255 / 0.08);
	}
	.entry {
		display: grid;
		gap: 0.25rem;
		padding: 0.85rem 0;
		border-bottom: 1px solid rgb(255 255 255 / 0.08);
	}
	.entry-date {
		color: #8a8a93;
	}
	.entry-title {
		font-size: 0.95rem;
		color: #f2f1ec;
	}
	.lead:hover .lead-title,
	.entry:hover .entry-title {
		text-decoration: underline;
		text-underline-offset: 3px;
	}
	@media (max-width: 640px) {
		.lead-shade {
			background: linear-gradient(180deg, rgb(7 7 7 / 0.1) 0%, rgb(7 7 7 / 0.85) 45%, rgb(7 7 7 / 0.97) 100%);
		}
		.lead-text {
			padding: 1.75rem 1.5rem;
		}
	}
</style>
